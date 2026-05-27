// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package datadog provides tools for interacting with Datadog metrics and monitors.
package datadog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	defaultTimeout = 30 * time.Second
	maxQueryLen    = 2000
)

// ─── Shared Helpers ──────────────────────────────────────────────────────────

func notConfigured() (tools.Envelope, error) {
	return tools.Envelope{
		Outcome: tools.OutcomeError,
		Summary: "Datadog not configured; start opsllama with --enable-datadog --datadog-headers <headers>",
	}, nil
}

func withDatadogBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.Datadog != nil {
		return guard.Execute(deps.Breakers.Datadog, fn)
	}
	return fn()
}

func doRequest(ctx context.Context, deps tools.Deps, method, path string, queryParams url.Values, body io.Reader) ([]byte, int, error) {
	baseURL := deps.DatadogURL
	if baseURL == "" {
		baseURL = "https://api.datadoghq.com"
	}

	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid datadog url: %w", err)
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + path
	if len(queryParams) > 0 {
		u.RawQuery = queryParams.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create request: %w", err)
	}

	// Set user-configured headers
	for k, v := range deps.DatadogHeaders {
		req.Header.Set(k, v)
	}

	// Always ensure Accept header is JSON
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	client := &http.Client{
		Timeout: defaultTimeout,
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	limit := int64(deps.Limits.MaxToolBytes) * 2
	if limit <= 0 {
		limit = 10 * 1024 * 1024 // 10MB default fallback
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("failed to read response body: %w", err)
	}
	if int64(len(respBody)) > limit {
		return nil, resp.StatusCode, fmt.Errorf("response body exceeded limit of %d bytes", limit)
	}

	return respBody, resp.StatusCode, nil
}

func mapResponseError(statusCode int, body []byte) (tools.Envelope, error) {
	bodyStr := tools.ScrubRedact(string(body))
	if len(bodyStr) > 512 {
		bodyStr = bodyStr[:512] + "..."
	}

	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return tools.Envelope{
			Outcome:   tools.OutcomeBlocked,
			Summary:   "access denied to Datadog API (verify --datadog-headers)",
			Error:     fmt.Sprintf("HTTP %d: %s", statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	if statusCode >= 400 && statusCode < 500 {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("Datadog client error (HTTP %d)", statusCode),
			Error:     fmt.Sprintf("HTTP %d: %s", statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	// For 5xx or server errors, trip breaker by returning a real error
	return tools.Envelope{}, fmt.Errorf("datadog server error: HTTP %d: %s", statusCode, bodyStr)
}

func toRFC3339(msOrSec float64) string {
	sec := int64(msOrSec)
	var nsec int64
	// Datadog API v1 metrics query usually returns timestamps in milliseconds
	if msOrSec > 1e11 {
		sec = int64(msOrSec / 1000)
		nsec = (int64(msOrSec) % 1000) * 1000000
	}
	return time.Unix(sec, nsec).UTC().Format(time.RFC3339)
}

// ─── datadog_query_metrics ───────────────────────────────────────────────────

// QueryMetricsArgs holds the arguments for the datadog_query_metrics tool.
type QueryMetricsArgs struct {
	Query string `json:"query"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// QueryMetricsTool implements the datadog_query_metrics tool.
type QueryMetricsTool struct{}

// Name returns the tool identifier used by the LLM.
func (QueryMetricsTool) Name() string { return "datadog_query_metrics" }

// Description returns a human-readable description of the tool.
func (QueryMetricsTool) Description() string {
	return "Query timeseries metrics from Datadog API v1. Start and end times must be RFC3339 timestamps. Enforces read-only access. Requires --enable-datadog."
}

// Schema returns the JSON schema for the tool arguments.
func (QueryMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"query": {
				"type": "string",
				"description": "The Datadog query string (e.g. 'avg:system.cpu.user{*}by{host}')",
				"minLength": 1,
				"maxLength": 2000
			},
			"from": {
				"type": "string",
				"description": "RFC3339 start time (e.g. '2026-05-26T22:00:00Z')",
				"minLength": 1
			},
			"to": {
				"type": "string",
				"description": "RFC3339 end time (e.g. '2026-05-26T23:00:00Z')",
				"minLength": 1
			}
		},
		"required": ["query", "from", "to"]
	}`)
}

// Validate parses and validates the raw JSON arguments.
func (QueryMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a QueryMetricsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.Query = strings.TrimSpace(a.Query)
	if a.Query == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "query is required"}
	}
	if len(a.Query) > maxQueryLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("query exceeds maximum length of %d characters", maxQueryLen)}
	}
	fromT, err := time.Parse(time.RFC3339, a.From)
	if err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "from must be RFC3339 format", Error: err.Error()}
	}
	toT, err := time.Parse(time.RFC3339, a.To)
	if err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "to must be RFC3339 format", Error: err.Error()}
	}
	if !toT.After(fromT) {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "to must be after from"}
	}
	return a, nil
}

type ddQuerySeries struct {
	Metric    string      `json:"metric"`
	Scope     string      `json:"scope,omitempty"`
	TagSet    []string    `json:"tag_set,omitempty"`
	Pointlist [][]float64 `json:"pointlist,omitempty"`
}

type ddQueryResponse struct {
	Series []ddQuerySeries `json:"series"`
}

type modelSeriesPoint struct {
	Time  string `json:"time"`
	Value string `json:"value"`
}

type modelSeries struct {
	Metric string             `json:"metric"`
	Scope  string             `json:"scope,omitempty"`
	Tags   []string           `json:"tags,omitempty"`
	Points []modelSeriesPoint `json:"points,omitempty"`
}

// Execute runs the datadog_query_metrics tool.
func (QueryMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if len(deps.DatadogHeaders) == 0 {
		return notConfigured()
	}

	a := args.(QueryMetricsArgs)
	fromT, _ := time.Parse(time.RFC3339, a.From)
	toT, _ := time.Parse(time.RFC3339, a.To)

	params := url.Values{}
	params.Set("from", strconv.FormatInt(fromT.Unix(), 10))
	params.Set("to", strconv.FormatInt(toT.Unix(), 10))
	params.Set("query", a.Query)

	res, err := withDatadogBreaker(deps, func() (any, error) {
		body, code, rErr := doRequest(ctx, deps, "GET", "/api/v1/query", params, nil)
		if rErr != nil {
			return nil, rErr
		}
		if code != http.StatusOK {
			env, mapErr := mapResponseError(code, body)
			if mapErr != nil {
				return nil, mapErr
			}
			return env, nil
		}
		var resp ddQueryResponse
		if uErr := json.Unmarshal(body, &resp); uErr != nil {
			return nil, fmt.Errorf("failed to unmarshal JSON: %w", uErr)
		}
		return resp, nil
	})

	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "Datadog query failed",
			Error:     tools.ScrubRedact(err.Error()),
			Retryable: true,
		}, nil
	}

	if env, ok := res.(tools.Envelope); ok {
		return env, nil
	}

	resp := res.(ddQueryResponse)
	return parseAndScrubQueryResponse(resp, deps.Limits.MaxToolBytes)
}

func parseAndScrubQueryResponse(resp ddQueryResponse, maxToolBytes int) (tools.Envelope, error) {
	output := make([]modelSeries, 0, len(resp.Series))
	for _, s := range resp.Series {
		pts := make([]modelSeriesPoint, 0, len(s.Pointlist))
		for _, p := range s.Pointlist {
			if len(p) < 2 {
				continue
			}
			pts = append(pts, modelSeriesPoint{
				Time:  toRFC3339(p[0]),
				Value: strconv.FormatFloat(p[1], 'f', -1, 64),
			})
		}
		output = append(output, modelSeries{
			Metric: tools.ScrubRedact(s.Metric),
			Scope:  tools.ScrubRedact(s.Scope),
			Tags:   scrubSlice(s.TagSet),
			Points: pts,
		})
	}

	data, truncated := tools.TruncateForModel(output, maxToolBytes)
	sumText := fmt.Sprintf("Query returned %d metrics series", len(output))
	if truncated {
		sumText += " (output truncated)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      data,
		Truncated: truncated,
	}, nil
}

// ─── datadog_list_monitors ───────────────────────────────────────────────────

// ListMonitorsArgs holds the arguments for the datadog_list_monitors tool.
type ListMonitorsArgs struct {
	Tags  string `json:"tags,omitempty"`
	Scope string `json:"scope,omitempty"`
}

// ListMonitorsTool implements the datadog_list_monitors tool.
type ListMonitorsTool struct{}

// Name returns the tool identifier used by the LLM.
func (ListMonitorsTool) Name() string { return "datadog_list_monitors" }

// Description returns a human-readable description of the tool.
func (ListMonitorsTool) Description() string {
	return "List currently triggered monitors in Datadog (overall state Alert, Warn, or No Data). Optionally filter by monitor tags or scope. Requires --enable-datadog."
}

// Schema returns the JSON schema for the tool arguments.
func (ListMonitorsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"tags": {
				"type": "string",
				"description": "Optional comma-separated list of tags to filter by (e.g. 'team:sre,service:api')"
			},
			"scope": {
				"type": "string",
				"description": "Optional scope substring to filter by (case-insensitive, matched against overall monitor query/tags/name, e.g. 'env:prod')"
			}
		},
		"required": []
	}`)
}

// Validate parses and validates the raw JSON arguments.
func (ListMonitorsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListMonitorsArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
		}
	}
	return a, nil
}

type ddMonitor struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Query        string   `json:"query"`
	OverallState string   `json:"overall_state"`
	Tags         []string `json:"tags,omitempty"`
}

// Execute runs the datadog_list_monitors tool.
func (ListMonitorsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if len(deps.DatadogHeaders) == 0 {
		return notConfigured()
	}

	a := args.(ListMonitorsArgs)
	params := url.Values{}
	if strings.TrimSpace(a.Tags) != "" {
		params.Set("monitor_tags", a.Tags)
	}

	res, err := withDatadogBreaker(deps, func() (any, error) {
		body, code, rErr := doRequest(ctx, deps, "GET", "/api/v1/monitor", params, nil)
		if rErr != nil {
			return nil, rErr
		}
		if code != http.StatusOK {
			env, mapErr := mapResponseError(code, body)
			if mapErr != nil {
				return nil, mapErr
			}
			return env, nil
		}
		var monitors []ddMonitor
		if uErr := json.Unmarshal(body, &monitors); uErr != nil {
			return nil, fmt.Errorf("failed to unmarshal monitors: %w", uErr)
		}
		return monitors, nil
	})

	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "Datadog list monitors failed",
			Error:     tools.ScrubRedact(err.Error()),
			Retryable: true,
		}, nil
	}

	if env, ok := res.(tools.Envelope); ok {
		return env, nil
	}

	monitors := res.([]ddMonitor)
	return filterAndScrubMonitors(monitors, a.Scope, deps.Limits.MaxToolBytes)
}

func filterAndScrubMonitors(monitors []ddMonitor, scope string, maxToolBytes int) (tools.Envelope, error) {
	triggered := make([]ddMonitor, 0)
	scopeLower := strings.ToLower(strings.TrimSpace(scope))

	for _, m := range monitors {
		state := strings.ToLower(m.OverallState)
		// Only list triggered states: Alert, Warn, No Data (ignoring OK, Ignored, Skipped)
		if state == "ok" || state == "ignored" || state == "skipped" {
			continue
		}

		if scopeLower != "" {
			match := false
			if strings.Contains(strings.ToLower(m.Query), scopeLower) || strings.Contains(strings.ToLower(m.Name), scopeLower) {
				match = true
			} else {
				for _, t := range m.Tags {
					if strings.Contains(strings.ToLower(t), scopeLower) {
						match = true
						break
					}
				}
			}
			if !match {
				continue
			}
		}

		triggered = append(triggered, ddMonitor{
			ID:           m.ID,
			Name:         tools.ScrubRedact(m.Name),
			Type:         tools.ScrubRedact(m.Type),
			Query:        tools.ScrubRedact(m.Query),
			OverallState: m.OverallState,
			Tags:         scrubSlice(m.Tags),
		})
	}

	data, truncated := tools.TruncateForModel(triggered, maxToolBytes)
	sumText := fmt.Sprintf("Found %d triggered monitor(s)", len(triggered))
	if scopeLower != "" {
		sumText += fmt.Sprintf(" matching scope %q", scope)
	}
	if truncated {
		sumText += " (output truncated)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      data,
		Truncated: truncated,
	}, nil
}

func scrubSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = tools.ScrubRedact(s)
	}
	return out
}
