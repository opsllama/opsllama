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

	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// ─── prometheus_list_alerts ──────────────────────────────────────────────────

// ListAlertsArgs holds arguments for prometheus_list_alerts.
type ListAlertsArgs struct {
	Severity string `json:"severity,omitempty"`
	State    string `json:"state,omitempty"`
}

// alertRow is the model-facing representation of an active alert.
type alertRow struct {
	Name        string            `json:"name"`
	State       string            `json:"state"`
	Severity    string            `json:"severity,omitempty"`
	Namespace   string            `json:"namespace,omitempty"`
	Summary     string            `json:"summary,omitempty"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	ActiveSince string            `json:"active_since,omitempty"`
	Value       string            `json:"value,omitempty"`
}

// ListAlertsTool implements tools.Tool for prometheus_list_alerts.
type ListAlertsTool struct{}

// Name returns the tool identifier.
func (ListAlertsTool) Name() string { return "prometheus_list_alerts" }

// Description returns a short summary for the model.
func (ListAlertsTool) Description() string {
	return "List active Prometheus alerts (firing and pending). Optionally filter by severity or state. Provides cross-service visibility into what is currently alerting. Requires --enable-prometheus."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListAlertsTool) Schema() json.RawMessage { return json.RawMessage(schemaListAlerts) }

// Validate parses and validates raw JSON arguments.
func (ListAlertsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[ListAlertsArgs](raw)
	if env != nil {
		return nil, env
	}
	switch a.State {
	case "", "firing", "pending":
	default:
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "state must be 'firing', 'pending', or empty"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListAlertsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return withPrometheus(deps, func() (tools.Envelope, error) {
		a := args.(ListAlertsArgs)

		tctx, cancel := context.WithTimeout(ctx, defaultToolTimeout)
		defer cancel()

		res, err := deps.Prometheus.Alerts(tctx)
		if err != nil {
			return mapPrometheusError(ctx, err)
		}

		severityFilter := strings.ToLower(a.Severity)
		stateFilter := strings.ToLower(a.State)

		rows := make([]alertRow, 0, len(res.Alerts))
		for _, al := range res.Alerts {
			if matchesFilter(al, stateFilter, severityFilter) {
				rows = append(rows, mapAlertToRow(al))
			}
		}

		data, truncated := tools.TruncateForModel(rows, deps.Limits.MaxToolBytes)

		sumText := fmt.Sprintf("%d active alert(s)%s", len(rows), buildAlertFilterDesc(a.Severity, a.State))
		if truncated {
			sumText += tools.OutputTruncatedSuffix
		}

		return tools.Envelope{
			Outcome:   tools.OutcomeOK,
			Summary:   sumText,
			Data:      data,
			Truncated: truncated,
		}, nil
	})
}

// buildAlertFilterDesc builds the parenthesised filter description appended to
// the summary string, e.g. " (state=firing, severity=critical)". Returns an
// empty string when both filters are unset.
func buildAlertFilterDesc(severity, state string) string {
	if severity == "" && state == "" {
		return ""
	}
	parts := make([]string, 0, 2)
	if state != "" {
		parts = append(parts, "state="+state)
	}
	if severity != "" {
		parts = append(parts, "severity="+severity)
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func matchesFilter(al prometheusv1.Alert, stateFilter, severityFilter string) bool {
	state := strings.ToLower(string(al.State))
	severity := strings.ToLower(string(al.Labels["severity"]))

	if stateFilter != "" && state != stateFilter {
		return false
	}
	if severityFilter != "" && severity != severityFilter {
		return false
	}
	return true
}

func mapAlertToRow(al prometheusv1.Alert) alertRow {
	lblMap := make(map[string]string, len(al.Labels))
	for k, v := range al.Labels {
		// Redact by key name first (e.g. "secret", "token"); fall back to
		// pattern-based ScrubRedact for values whose key is not inherently sensitive.
		lblMap[tools.ScrubRedact(string(k))] = scrubLabelValue(string(k), string(v))
	}

	row := alertRow{
		Name:        tools.ScrubRedact(string(al.Labels["alertname"])),
		State:       tools.ScrubRedact(string(al.State)),
		Severity:    tools.ScrubRedact(string(al.Labels["severity"])),
		Namespace:   tools.ScrubRedact(string(al.Labels["namespace"])),
		Summary:     tools.ScrubRedact(string(al.Annotations["summary"])),
		Description: tools.ScrubRedact(string(al.Annotations["description"])),
		Labels:      lblMap,
		Value:       tools.ScrubRedact(al.Value),
	}
	if !al.ActiveAt.IsZero() {
		row.ActiveSince = al.ActiveAt.UTC().Format(time.RFC3339)
	}
	return row
}

// ─── prometheus_list_rules ───────────────────────────────────────────────────

// ListRulesArgs holds arguments for prometheus_list_rules.
type ListRulesArgs struct {
	Type       string `json:"type,omitempty"`
	NameFilter string `json:"name_filter,omitempty"`
}

// ruleRow is the model-facing representation of an alerting or recording rule.
type ruleRow struct {
	Group  string `json:"group"`
	Type   string `json:"type"`
	Name   string `json:"name"`
	Query  string `json:"query"`
	State  string `json:"state,omitempty"` // alerting rules only
	Health string `json:"health,omitempty"`
	Error  string `json:"error,omitempty"`
}

// ListRulesTool implements tools.Tool for prometheus_list_rules.
type ListRulesTool struct{}

// Name returns the tool identifier.
func (ListRulesTool) Name() string { return "prometheus_list_rules" }

// Description returns a short summary for the model.
func (ListRulesTool) Description() string {
	return "List alerting and recording rules currently loaded in Prometheus. Useful for understanding what is being monitored and discovering recording rule metric names. Requires --enable-prometheus."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListRulesTool) Schema() json.RawMessage { return json.RawMessage(schemaListRules) }

// Validate parses and validates raw JSON arguments.
func (ListRulesTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[ListRulesArgs](raw)
	if env != nil {
		return nil, env
	}
	switch a.Type {
	case "", "alerting", "recording":
	default:
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "type must be 'alerting', 'recording', or empty"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListRulesTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return withPrometheus(deps, func() (tools.Envelope, error) {
		a := args.(ListRulesArgs)

		tctx, cancel := context.WithTimeout(ctx, defaultToolTimeout)
		defer cancel()

		res, err := deps.Prometheus.Rules(tctx)
		if err != nil {
			return mapPrometheusError(ctx, err)
		}

		typeFilter := strings.ToLower(a.Type)
		nameFilter := strings.ToLower(a.NameFilter)

		rows := make([]ruleRow, 0)
		for _, group := range res.Groups {
			for _, rule := range group.Rules {
				if row, ok := mapRuleToRow(group.Name, rule, typeFilter, nameFilter); ok {
					rows = append(rows, row)
				}
			}
		}

		data, truncated := tools.TruncateForModel(rows, deps.Limits.MaxToolBytes)
		sumText := fmt.Sprintf("%d rule(s) found", len(rows))
		if typeFilter != "" {
			sumText += " (type=" + typeFilter + ")"
		}
		if truncated {
			sumText += tools.OutputTruncatedSuffix
		}

		return tools.Envelope{
			Outcome:   tools.OutcomeOK,
			Summary:   sumText,
			Data:      data,
			Truncated: truncated,
		}, nil
	})
}

func mapRuleToRow(groupName string, rule any, typeFilter, nameFilter string) (ruleRow, bool) {
	var rName, rQuery, rType, rState, rHealth, rError string

	switch r := rule.(type) {
	case prometheusv1.AlertingRule:
		if typeFilter == "recording" {
			return ruleRow{}, false
		}
		rName = r.Name
		rQuery = r.Query
		rType = "alerting"
		rState = r.State
		rHealth = string(r.Health)
		rError = r.LastError
	case prometheusv1.RecordingRule:
		if typeFilter == "alerting" {
			return ruleRow{}, false
		}
		rName = r.Name
		rQuery = r.Query
		rType = "recording"
		rHealth = string(r.Health)
		rError = r.LastError
	default:
		return ruleRow{}, false
	}

	if nameFilter != "" && !strings.Contains(strings.ToLower(rName), nameFilter) {
		return ruleRow{}, false
	}

	return ruleRow{
		Group:  tools.ScrubRedact(groupName),
		Type:   rType,
		Name:   tools.ScrubRedact(rName),
		Query:  tools.ScrubRedact(rQuery),
		State:  tools.ScrubRedact(rState),
		Health: rHealth,
		Error:  tools.ScrubRedact(rError),
	}, true
}
