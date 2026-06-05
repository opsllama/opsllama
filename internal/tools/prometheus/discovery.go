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
	"sort"
	"strconv"
	"strings"

	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"
	prometheusmodel "github.com/prometheus/common/model"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// metricRow is the model-facing representation of a discovered metric.
type metricRow struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Help string `json:"help,omitempty"`
	Unit string `json:"unit,omitempty"`
}

// ─── prometheus_list_metrics ─────────────────────────────────────────────────

// ListMetricsArgs holds arguments for prometheus_list_metrics.
type ListMetricsArgs struct {
	Filter string `json:"filter,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// ListMetricsTool implements tools.Tool for prometheus_list_metrics.
type ListMetricsTool struct{}

// Name returns the tool identifier.
func (ListMetricsTool) Name() string { return "prometheus_list_metrics" }

// Description returns a short summary for the model.
func (ListMetricsTool) Description() string {
	return "Discover available Prometheus metric names with their type (counter/gauge/histogram/summary) and help text. Use this before writing PromQL to find the correct metric name. Requires --enable-prometheus."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListMetricsTool) Schema() json.RawMessage { return json.RawMessage(schemaListMetrics) }

// Validate parses and validates raw JSON arguments.
func (ListMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[ListMetricsArgs](raw)
	if env != nil {
		return nil, env
	}
	a.Limit = clampLimit(a.Limit, maxLimitDefault, maxLimitCap)
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return withPrometheus(deps, func() (tools.Envelope, error) {
		return listMetrics(ctx, args.(ListMetricsArgs), deps)
	})
}

// listMetrics fetches, filters, and formats the metric catalogue.
func listMetrics(ctx context.Context, a ListMetricsArgs, deps tools.Deps) (tools.Envelope, error) {
	tctx, cancel := context.WithTimeout(ctx, defaultToolTimeout)
	defer cancel()

	// For unfiltered requests, pass the limit server-side so Prometheus bounds
	// the response itself and the agent avoids holding the full metric catalogue
	// in memory before truncating. For filtered requests we fetch everything
	// and filter/truncate locally, accepting the higher initial payload.
	filter := strings.ToLower(a.Filter)
	serverLimit := ""
	if filter == "" {
		serverLimit = strconv.Itoa(a.Limit)
	}
	meta, err := deps.Prometheus.Metadata(tctx, "", serverLimit)
	if err != nil {
		return mapPrometheusError(ctx, err)
	}
	rows := make([]metricRow, 0, len(meta))
	for name, entries := range meta {
		if row, ok := buildMetricRow(filter, name, entries); ok {
			rows = append(rows, row)
		}
	}

	// Stable ordering so the model gets consistent output.
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })

	// Apply limit and detect truncation.
	// For unfiltered requests the server was already capped at a.Limit; if it
	// returned exactly a.Limit rows Prometheus may have had more — treat as
	// truncated so the model knows the list could be incomplete.
	// For filtered requests the server returned everything and we truncate
	// locally, so len(rows) > a.Limit is the correct check there.
	truncated := filter == "" && len(rows) >= a.Limit
	if len(rows) > a.Limit {
		rows = rows[:a.Limit]
		truncated = true
	}

	data, dataTrunc := tools.TruncateForModel(rows, deps.Limits.MaxToolBytes)
	sumText := fmt.Sprintf("%d metric(s) found", len(rows))
	if filter != "" {
		sumText += fmt.Sprintf(" matching %q", a.Filter)
	}
	truncated = truncated || dataTrunc
	if truncated {
		sumText += fmt.Sprintf(" (limited to %d; use filter or increase limit)", a.Limit)
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      data,
		Truncated: truncated,
	}, nil
}

// ─── prometheus_get_label_names ──────────────────────────────────────────────

// GetLabelNamesArgs holds arguments for prometheus_get_label_names.
type GetLabelNamesArgs struct {
	Metric string `json:"metric,omitempty"`
}

// GetLabelNamesTool implements tools.Tool for prometheus_get_label_names.
type GetLabelNamesTool struct{}

// Name returns the tool identifier.
func (GetLabelNamesTool) Name() string { return "prometheus_get_label_names" }

// Description returns a short summary for the model.
func (GetLabelNamesTool) Description() string {
	return "Discover which label names are attached to a metric (e.g. namespace, pod, status_code). Use this after prometheus_list_metrics to learn the correct label names before building a PromQL filter. Requires --enable-prometheus."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetLabelNamesTool) Schema() json.RawMessage { return json.RawMessage(schemaGetLabelNames) }

// Validate parses and validates raw JSON arguments.
func (GetLabelNamesTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[GetLabelNamesArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateMetricName(a.Metric); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetLabelNamesTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return withPrometheus(deps, func() (tools.Envelope, error) {
		a := args.(GetLabelNamesArgs)

		now := deps.Clock.Now()
		start := now.Add(-lookbackWindow)

		var matches []string
		if a.Metric != "" {
			// validateMetricName in Validate ensures a.Metric is safe to embed here.
			matches = []string{`{__name__="` + a.Metric + `"}`}
		}

		tctx, cancel := context.WithTimeout(ctx, defaultToolTimeout)
		defer cancel()

		names, warnings, err := deps.Prometheus.LabelNames(tctx, matches, start, now)
		if err != nil {
			return mapPrometheusError(ctx, err)
		}

		// Filter out internal __ labels — the model should not use them in filters.
		userLabels := make([]string, 0, len(names))
		for _, n := range names {
			if !strings.HasPrefix(n, "__") {
				userLabels = append(userLabels, n)
			}
		}

		data, truncated := tools.TruncateForModel(userLabels, deps.Limits.MaxToolBytes)
		scope := "all metrics"
		if a.Metric != "" {
			scope = fmt.Sprintf("metric %q", a.Metric)
		}
		sumText := fmt.Sprintf("%d label name(s) on %s", len(userLabels), scope)
		if truncated {
			sumText += tools.OutputTruncatedSuffix
		}
		if len(warnings) > 0 {
			sumText += fmt.Sprintf(" (warnings: %s)", strings.Join(scrubWarnings(warnings), "; "))
		}

		return tools.Envelope{
			Outcome:   tools.OutcomeOK,
			Summary:   sumText,
			Data:      data,
			Truncated: truncated,
		}, nil
	})
}

// ─── prometheus_get_label_values ─────────────────────────────────────────────

// GetLabelValuesArgs holds arguments for prometheus_get_label_values.
type GetLabelValuesArgs struct {
	Label  string `json:"label"`
	Metric string `json:"metric,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// GetLabelValuesTool implements tools.Tool for prometheus_get_label_values.
type GetLabelValuesTool struct{}

// Name returns the tool identifier.
func (GetLabelValuesTool) Name() string { return "prometheus_get_label_values" }

// Description returns a short summary for the model.
func (GetLabelValuesTool) Description() string {
	return "Fetch the actual values a label takes on a given metric (e.g. which namespaces or pods exist). Use this to ensure your PromQL filter uses correct label values. Requires --enable-prometheus."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetLabelValuesTool) Schema() json.RawMessage { return json.RawMessage(schemaGetLabelValues) }

// Validate parses and validates raw JSON arguments.
func (GetLabelValuesTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[GetLabelValuesArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateLabelName(&a.Label); env != nil {
		return nil, env
	}
	if env := validateMetricName(a.Metric); env != nil {
		return nil, env
	}
	a.Limit = clampLimit(a.Limit, maxLimitDefault, maxLimitCap)
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetLabelValuesTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return withPrometheus(deps, func() (tools.Envelope, error) {
		a := args.(GetLabelValuesArgs)

		now := deps.Clock.Now()
		start := now.Add(-lookbackWindow)

		var matches []string
		if a.Metric != "" {
			// validateMetricName in Validate ensures a.Metric is safe to embed here.
			matches = []string{`{__name__="` + a.Metric + `"}`}
		}

		tctx, cancel := context.WithTimeout(ctx, defaultToolTimeout)
		defer cancel()

		// Pass the limit server-side so Prometheus bounds the response before it
		// reaches the agent, preventing high-cardinality labels (pod, container,
		// instance) from overloading either side. If the server returns exactly
		// a.Limit entries it may have had more; we treat that as truncated.
		//
		// a.Limit is clamped to [1, maxLimitCap] by Validate; the guard below
		// makes the non-negativity explicit so the compiler and security scanners
		// can confirm the uint64 conversion is safe.
		limitOpt := prometheusv1.WithLimit(0)
		if a.Limit > 0 {
			limitOpt = prometheusv1.WithLimit(uint64(a.Limit))
		}
		vals, warnings, err := deps.Prometheus.LabelValues(tctx, a.Label, matches, start, now, limitOpt)
		if err != nil {
			return mapPrometheusError(ctx, err)
		}

		// len(vals) >= a.Limit means Prometheus returned its maximum — likely truncated.
		truncated := len(vals) >= a.Limit
		strVals := filterLabelValues(vals, a.Label)
		if len(strVals) > a.Limit {
			strVals = strVals[:a.Limit]
			truncated = true
		}

		data, dataTrunc := tools.TruncateForModel(strVals, deps.Limits.MaxToolBytes)
		truncated = truncated || dataTrunc

		scope := "all metrics"
		if a.Metric != "" {
			scope = fmt.Sprintf("metric %q", a.Metric)
		}
		sumText := fmt.Sprintf("%d value(s) for label %q on %s", len(strVals), a.Label, scope)
		if truncated {
			sumText += tools.OutputTruncatedSuffix
		}
		if len(warnings) > 0 {
			sumText += fmt.Sprintf(" (warnings: %s)", strings.Join(scrubWarnings(warnings), "; "))
		}

		return tools.Envelope{
			Outcome:   tools.OutcomeOK,
			Summary:   sumText,
			Data:      data,
			Truncated: truncated,
		}, nil
	})
}

// buildMetricRow constructs a metricRow for the given metric name and metadata
// entries, applying the filter and redacting help/unit text. Returns (row, false)
// when the metric is excluded by the filter.
func buildMetricRow(filter, name string, entries []prometheusv1.Metadata) (metricRow, bool) {
	if filter != "" && !strings.Contains(strings.ToLower(name), filter) {
		return metricRow{}, false
	}
	if len(entries) == 0 {
		return metricRow{Name: name}, true
	}
	e := entries[0]
	return metricRow{
		Name: name,
		Type: string(e.Type),
		Help: tools.ScrubRedact(e.Help),
		Unit: tools.ScrubRedact(e.Unit),
	}, true
}

// filterLabelValues converts a raw slice of label values into scrubbed strings,
// skipping any values longer than 1024 bytes to avoid bloating the context window.
// Values are redacted via scrubLabelValue with the given label key context so that
// sensitive labels (e.g. "token", "password") are fully replaced with [REDACTED].
func filterLabelValues(vals []prometheusmodel.LabelValue, label string) []string {
	result := make([]string, 0, len(vals))
	for _, v := range vals {
		s := string(v)
		if len(s) > 1024 {
			continue
		}
		result = append(result, scrubLabelValue(label, s))
	}
	return result
}
