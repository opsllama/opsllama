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

// Package newrelic provides tools for interacting with NewRelic GraphQL APIS.
package newrelic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
		Summary: "NewRelic not configured; start opsllama with --enable-newrelic --newrelic-headers <headers>",
	}, nil
}

func withNewRelicBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.NewRelic != nil {
		return guard.Execute(deps.Breakers.NewRelic, fn)
	}
	return fn()
}

func doRequest(ctx context.Context, deps tools.Deps, payload any) ([]byte, int, error) {
	baseURL := deps.NewRelicURL
	if baseURL == "" {
		baseURL = "https://api.newrelic.com/graphql"
	}

	_, err := url.Parse(baseURL)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid newrelic url: %w", err)
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to marshal request payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", baseURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create request: %w", err)
	}

	// Set user-configured headers
	for k, v := range deps.NewRelicHeaders {
		req.Header.Set(k, v)
	}

	// Standard GraphQL API headers
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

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
			Summary:   "access denied to NewRelic API (verify --newrelic-headers)",
			Error:     fmt.Sprintf("HTTP %d: %s", statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	if statusCode >= 400 && statusCode < 500 {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("NewRelic client error (HTTP %d)", statusCode),
			Error:     fmt.Sprintf("HTTP %d: %s", statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	// For 5xx or server errors, trip breaker by returning a real error
	return tools.Envelope{}, fmt.Errorf("NewRelic server error: HTTP %d: %s", statusCode, bodyStr)
}

// ─── newrelic_nrql_query ─────────────────────────────────────────────────────

// NRQLQueryArgs holds the arguments for the newrelic_nrql_query tool.
type NRQLQueryArgs struct {
	Query     string `json:"query"`
	AccountID int    `json:"account_id"`
}

// NRQLQueryTool implements the newrelic_nrql_query tool.
type NRQLQueryTool struct{}

// Name returns the tool identifier used by the LLM.
func (NRQLQueryTool) Name() string { return "newrelic_nrql_query" }

// Description returns a human-readable description of the tool.
func (NRQLQueryTool) Description() string {
	return "Execute a read-only NRQL query against the NewRelic GraphQL API. Start and end times can be specified using standard NRQL SINCE/UNTIL clauses. Requires --enable-newrelic."
}

// Schema returns the JSON schema for the tool arguments.
func (NRQLQueryTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"query": {
				"type": "string",
				"description": "The NRQL query string (e.g. 'SELECT average(cpuPercent) FROM SystemSample SINCE 30 minutes ago')",
				"minLength": 1,
				"maxLength": 2000
			},
			"account_id": {
				"type": "integer",
				"description": "The NewRelic account ID to run the query against"
			}
		},
		"required": ["query", "account_id"]
	}`)
}

// Validate parses and validates the raw JSON arguments.
func (NRQLQueryTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a NRQLQueryArgs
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
	if a.AccountID <= 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "account_id must be a positive integer"}
	}
	return a, nil
}

type gqlQueryPayload struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

type gqlError struct {
	Message string `json:"message"`
}

type gqlResponse struct {
	Errors []gqlError      `json:"errors,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// Execute runs the newrelic_nrql_query tool.
func (NRQLQueryTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if len(deps.NewRelicHeaders) == 0 {
		return notConfigured()
	}

	a := args.(NRQLQueryArgs)

	payload := gqlQueryPayload{
		Query: `query($accountId: Int!, $nrql: String!) {
			actor {
				account(id: $accountId) {
					nrql(query: $nrql) {
						results
					}
				}
			}
		}`,
		Variables: map[string]any{
			"accountId": a.AccountID,
			"nrql":      a.Query,
		},
	}

	res, err := withNewRelicBreaker(deps, func() (any, error) {
		body, code, rErr := doRequest(ctx, deps, payload)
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

		var resp gqlResponse
		if uErr := json.Unmarshal(body, &resp); uErr != nil {
			return nil, fmt.Errorf("failed to unmarshal GraphQL response: %w", uErr)
		}
		return resp, nil
	})

	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "NewRelic NRQL query failed",
			Error:     tools.ScrubRedact(err.Error()),
			Retryable: true,
		}, nil
	}

	if env, ok := res.(tools.Envelope); ok {
		return env, nil
	}

	resp := res.(gqlResponse)

	// If there are top-level GraphQL errors, report them
	if len(resp.Errors) > 0 {
		errMsgs := make([]string, len(resp.Errors))
		for i, ge := range resp.Errors {
			errMsgs[i] = tools.ScrubRedact(ge.Message)
		}
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "NewRelic GraphQL error",
			Error:     strings.Join(errMsgs, "; "),
			Retryable: false,
		}, nil
	}

	return parseAndScrubResults(resp.Data, deps.Limits.MaxToolBytes)
}

func parseAndScrubResults(data json.RawMessage, maxToolBytes int) (tools.Envelope, error) {
	// Traverse response: data -> actor -> account -> nrql -> results
	type nrqlResults struct {
		Results []map[string]any `json:"results"`
	}
	type accountData struct {
		NRQL nrqlResults `json:"nrql"`
	}
	type actorData struct {
		Account accountData `json:"account"`
	}
	type dataRoot struct {
		Actor actorData `json:"actor"`
	}

	var d dataRoot
	if err := json.Unmarshal(data, &d); err != nil {
		return tools.Envelope{
			Outcome: tools.OutcomeError,
			Summary: "Failed to parse NewRelic data payload",
			Error:   tools.ScrubRedact(err.Error()),
		}, nil
	}

	results := d.Actor.Account.NRQL.Results
	scrubbed := make([]map[string]any, len(results))
	for i, r := range results {
		scrubbedRow := make(map[string]any, len(r))
		for k, v := range r {
			scrubbedK := tools.ScrubRedact(k)
			if s, isStr := v.(string); isStr {
				scrubbedRow[scrubbedK] = tools.ScrubRedact(s)
			} else {
				scrubbedRow[scrubbedK] = v
			}
		}
		scrubbed[i] = scrubbedRow
	}

	resData, truncated := tools.TruncateForModel(scrubbed, maxToolBytes)
	sumText := fmt.Sprintf("NRQL query returned %d row(s)", len(scrubbed))
	if truncated {
		sumText += " (output truncated)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      resData,
		Truncated: truncated,
	}, nil
}
