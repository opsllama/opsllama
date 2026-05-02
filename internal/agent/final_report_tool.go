package agent

import (
	"context"
	"encoding/json"

	"github.com/thiago-gonzaga/sre-agent/internal/tools"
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
func (FinalReportTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"status": {
				"type": "string",
				"enum": ["resolved","findings_only","no_findings","inconclusive","blocked","action_not_supported","budget_exhausted"],
				"description": "Terminal status of this diagnostic session"
			},
			"scope": {
				"type": "object",
				"properties": {
					"cluster":    {"type":"string"},
					"region":     {"type":"string"},
					"namespace":  {"type":"string"},
					"workload":   {"type":"string"},
					"pod":        {"type":"string"},
					"metrics_available": {"type":"boolean"},
					"logs_available":    {"type":"boolean"}
				}
			},
			"summary":     {"type":"string", "description":"One paragraph describing what was found or not found"},
			"evidence":    {"type":"array",  "items":{"type":"object","properties":{"tool":{"type":"string"},"finding":{"type":"string"}}}},
			"actions_taken": {"type":"array","items":{"type":"string"}},
			"limitations": {"type":"string"},
			"next_action": {"type":"string","description":"One concrete recommended next step"},
			"confidence":  {"type":"string","enum":["high","medium","low"]}
		},
		"required": ["status","summary","next_action","confidence"]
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
