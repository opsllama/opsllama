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

package prometheus

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	prometheusmodel "github.com/prometheus/common/model"

	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	defaultQueryTimeout = 30 * time.Second
	maxQueryTimeout     = 60 * time.Second
	maxRangeWindow      = time.Hour
	minStep             = 30 * time.Second
	defaultStep         = time.Minute
)

// ─── prometheus_query ────────────────────────────────────────────────────────

// QueryArgs holds arguments for prometheus_query.
type QueryArgs struct {
	Query   string `json:"query"`
	Timeout string `json:"timeout,omitempty"`
}

// QueryTool implements tools.Tool for prometheus_query.
type QueryTool struct{}

// Name returns the tool identifier.
func (QueryTool) Name() string { return "prometheus_query" }

// Description returns a short summary for the model.
func (QueryTool) Description() string {
	return "Execute a PromQL instant query against Prometheus and return the result. Use prometheus_list_metrics and prometheus_get_label_names first to discover correct metric names and labels. Requires --enable-prometheus."
}

// Schema returns the JSON Schema for the tool's arguments.
func (QueryTool) Schema() json.RawMessage { return json.RawMessage(schemaQuery) }

// Validate parses and validates raw JSON arguments.
func (QueryTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[QueryArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateQueryString(a.Query); env != nil {
		return nil, env
	}
	if a.Timeout != "" {
		d, env := parseDuration("timeout", a.Timeout)
		if env != nil {
			return nil, env
		}
		if d <= 0 {
			return nil, &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: "timeout must be positive (e.g. 5s, 30s)",
			}
		}
		if d > maxQueryTimeout {
			return nil, &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: fmt.Sprintf("timeout exceeds maximum of %s", maxQueryTimeout),
			}
		}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (QueryTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return withPrometheus(deps, func() (tools.Envelope, error) {
		a := args.(QueryArgs)

		timeout := defaultQueryTimeout
		if a.Timeout != "" {
			// Already validated in Validate(); ignoring error here.
			if d, env := parseDuration("timeout", a.Timeout); env == nil {
				timeout = d
			}
		}

		qctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		// Cap the number of returned series server-side so a broad LLM-generated
		// PromQL expression cannot materialise an unbounded result before
		// TruncateForModel has a chance to trim it.
		val, warnings, err := deps.Prometheus.Query(qctx, a.Query, deps.Clock.Now(),
			prometheusv1.WithLimit(maxLimitCap))
		return buildQueryEnvelope(ctx, val, warnings, err, "query returned", deps.Limits.MaxToolBytes)
	})
}

// ─── prometheus_query_range ──────────────────────────────────────────────────

// QueryRangeArgs holds arguments for prometheus_query_range.
type QueryRangeArgs struct {
	Query string `json:"query"`
	Start string `json:"start"`
	End   string `json:"end"`
	Step  string `json:"step,omitempty"`
}

// QueryRangeTool implements tools.Tool for prometheus_query_range.
type QueryRangeTool struct{}

// Name returns the tool identifier.
func (QueryRangeTool) Name() string { return "prometheus_query_range" }

// Description returns a short summary for the model.
func (QueryRangeTool) Description() string {
	return "Execute a PromQL range query against Prometheus and return time-series results. Range is capped at 1 hour; step must be >= 30s. Use for trend analysis and rate queries over time. Requires --enable-prometheus."
}

// Schema returns the JSON Schema for the tool's arguments.
func (QueryRangeTool) Schema() json.RawMessage { return json.RawMessage(schemaQueryRange) }

// Validate parses and validates raw JSON arguments.
func (QueryRangeTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[QueryRangeArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateQueryString(a.Query); env != nil {
		return nil, env
	}
	startT, env := parseRFC3339("start", a.Start)
	if env != nil {
		return nil, env
	}
	endT, env := parseRFC3339("end", a.End)
	if env != nil {
		return nil, env
	}
	if !endT.After(startT) {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "end must be after start"}
	}
	if endT.Sub(startT) > maxRangeWindow {
		return nil, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("range exceeds maximum of %s (got %s)", maxRangeWindow, endT.Sub(startT).Round(time.Second)),
		}
	}

	if a.Step != "" {
		d, env := parseDuration("step", a.Step)
		if env != nil {
			return nil, env
		}
		if d < minStep {
			return nil, &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: fmt.Sprintf("step must be >= %s (got %s)", minStep, d),
			}
		}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (QueryRangeTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return withPrometheus(deps, func() (tools.Envelope, error) {
		a := args.(QueryRangeArgs)

		startT, err := time.Parse(time.RFC3339, a.Start)
		if err != nil {
			return tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: "start time must be in RFC3339 format",
				Error:   err.Error(),
			}, nil
		}
		endT, err := time.Parse(time.RFC3339, a.End)
		if err != nil {
			return tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: "end time must be in RFC3339 format",
				Error:   err.Error(),
			}, nil
		}

		step := defaultStep
		if a.Step != "" {
			d, env := parseDuration("step", a.Step)
			if env != nil {
				return *env, nil
			}
			step = d
		}

		qctx, cancel := context.WithTimeout(ctx, defaultQueryTimeout)
		defer cancel()

		// Cap the number of returned series server-side for the same reason as
		// in QueryTool — the one-hour / 30s window already bounds samples per
		// series, but not the number of series themselves.
		val, warnings, err := deps.Prometheus.QueryRange(qctx, a.Query, prometheusv1.Range{
			Start: startT,
			End:   endT,
			Step:  step,
		}, prometheusv1.WithLimit(maxLimitCap))
		return buildQueryEnvelope(ctx, val, warnings, err, "range query returned", deps.Limits.MaxToolBytes)
	})
}

// ─── shared result builder ───────────────────────────────────────────────────

// buildQueryEnvelope maps an error (if any) or formats a successful Prometheus
// result value into a tool Envelope, applying truncation and summary text.
func buildQueryEnvelope(ctx context.Context, val prometheusmodel.Value, warnings []string, err error, sumPrefix string, maxBytes int) (tools.Envelope, error) {
	if err != nil {
		return mapPrometheusError(ctx, err)
	}
	result := formatValue(val)
	data, truncated := tools.TruncateForModel(result, maxBytes)
	sumText := fmt.Sprintf("%s %s", sumPrefix, val.Type())
	if truncated {
		sumText += tools.OutputTruncatedSuffix
	}
	if len(warnings) > 0 {
		sumText += " (warnings: " + strings.Join(scrubWarnings(warnings), "; ") + ")"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      data,
		Truncated: truncated,
	}, nil
}

// ─── value formatting ────────────────────────────────────────────────────────

// sampleRow is the model-facing row for a scalar or single-label sample.
type sampleRow struct {
	Metric map[string]string `json:"metric,omitempty"`
	Value  string            `json:"value,omitempty"`
	Time   string            `json:"time,omitempty"`
}

// streamRow is a time series with multiple timestamped values.
type streamRow struct {
	Metric map[string]string `json:"metric,omitempty"`
	Values [][]string        `json:"values"` // [[RFC3339, value], ...]
}

// formatValue converts a Prometheus model.Value to a JSON-friendly structure.
func formatValue(val prometheusmodel.Value) any {
	switch v := val.(type) {
	case prometheusmodel.Vector:
		rows := make([]sampleRow, 0, len(v))
		for _, s := range v {
			rows = append(rows, sampleRow{
				Metric: labelSetToMap(s.Metric),
				Value:  s.Value.String(),
				Time:   s.Timestamp.Time().UTC().Format(time.RFC3339),
			})
		}
		return rows

	case prometheusmodel.Matrix:
		streams := make([]streamRow, 0, len(v))
		for _, s := range v {
			row := streamRow{
				Metric: labelSetToMap(s.Metric),
				Values: make([][]string, 0, len(s.Values)),
			}
			for _, p := range s.Values {
				row.Values = append(row.Values, []string{
					p.Timestamp.Time().UTC().Format(time.RFC3339),
					p.Value.String(),
				})
			}
			streams = append(streams, row)
		}
		return streams

	case *prometheusmodel.Scalar:
		return sampleRow{
			Value: v.Value.String(),
			Time:  v.Timestamp.Time().UTC().Format(time.RFC3339),
		}

	case *prometheusmodel.String:
		return sampleRow{
			Value: tools.ScrubRedact(v.Value),
			Time:  v.Timestamp.Time().UTC().Format(time.RFC3339),
		}

	default:
		return fmt.Sprintf("unsupported result type: %T", val)
	}
}

// labelSetToMap converts a model.Metric (or any map[LabelName]LabelValue) to a
// plain string map, excluding internal __ labels. Both keys and values are
// passed through scrubLabelValue so that externally-supplied label data is
// redacted before it reaches the model (e.g. a label key "token" causes its
// value to be fully replaced with "[REDACTED]").
func labelSetToMap(ls prometheusmodel.Metric) map[string]string {
	if len(ls) == 0 {
		return nil
	}
	m := make(map[string]string, len(ls))
	for k, v := range ls {
		if !strings.HasPrefix(string(k), "__") {
			m[tools.ScrubRedact(string(k))] = scrubLabelValue(string(k), string(v))
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}
