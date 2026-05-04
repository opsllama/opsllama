package agent

import (
	"context"
	"encoding/json"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// FinalReportTool is a special terminal tool the model calls to end the session.
// The harness intercepts it before Execute() is ever invoked.
type FinalReportTool struct{}

// Name returns the tool identifier.
func (FinalReportTool) Name() string { return "final_report" }

// Description returns a short summary for the model.
func (FinalReportTool) Description() string {
	return "Call this tool to end the diagnostic session and report your findings. You MUST call this as the last and only tool call. Include status, scope, summary, evidence, actions_taken, limitations, next_action, and confidence."
}

// Schema returns the JSON Schema for the tool's arguments.
// This schema is intentionally kept in sync with finalReportSchema in report.go
// so the model receives accurate constraints when forming the call.
func (FinalReportTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"required": ["status","summary","next_action","confidence"],
		"properties": {
			"status": {
				"type": "string",
				"enum": ["resolved","findings_only","no_findings","inconclusive","blocked","action_not_supported","budget_exhausted"],
				"description": "Terminal status of this diagnostic session"
			},
			"scope": {
				"type": "object",
				"additionalProperties": false,
				"properties": {
					"cluster":           {"type":"string"},
					"region":            {"type":"string"},
					"namespace":         {"type":"string"},
					"workload":          {"type":"string"},
					"pod":               {"type":"string"},
					"time_window":       {"type":"string"},
					"metrics_available": {"type":"boolean"},
					"logs_available":    {"type":"boolean"}
				}
			},
			"summary":      {"type":"string","minLength":1,"description":"One paragraph describing what was found or not found"},
			"evidence":     {
				"type": ["array","null"],
				"items": {
					"type": "object",
					"additionalProperties": false,
					"required": ["tool","finding"],
					"properties": {
						"tool":    {"type":"string"},
						"finding": {"type":"string"}
					}
				}
			},
			"actions_taken": {"type":["array","null"],"items":{"type":"string"}},
			"limitations":   {"type":"string"},
			"next_action":   {"type":"string","minLength":1,"description":"One concrete recommended next step"},
			"confidence":    {"type":"string","enum":["high","medium","low"]}
		}
	}`)
}

// Validate parses and validates raw JSON arguments.
func (FinalReportTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	// Validation is handled by the harness, not here
	return raw, nil
}

// Execute runs the tool and returns an envelope.
func (FinalReportTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	// Never called — the harness terminates before reaching Execute
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "final_report intercepted"}, nil
}
