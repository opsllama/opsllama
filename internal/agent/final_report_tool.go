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

package agent

import (
	"context"
	"encoding/json"

	"github.com/opsllama/opsllama/internal/tools"
)

// FinalReportTool is a special terminal tool the model calls to end the session.
// The harness intercepts it before Execute() is ever invoked.
type FinalReportTool struct{}

// Name returns the tool identifier.
func (FinalReportTool) Name() string { return "final_report" }

// Description returns a short summary for the model.
func (FinalReportTool) Description() string {
	return "Call this tool to end the diagnostic session and report your findings. You MUST call this as the last and only tool call. Include status, scope, summary, evidence (direct observations from tools executed in this session), hypotheses (unconfirmed candidate causes with confirm_by), actions_taken, limitations, next_action, and confidence."
}

// Schema returns the JSON Schema for the tool's arguments.
// Must stay in sync with finalReportSchema in report.go so the tool schema
// presented to the model matches the harness-side validation.
func (FinalReportTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"required": ["status","summary","next_action","confidence"],
		"properties": {
			"status": {
				"type": "string",
				"enum": ["resolved","findings_only","no_findings","inconclusive","blocked","action_not_supported","budget_exhausted"],
				"description": "Terminal status: use 'findings_only' for read-only diagnostics where issues were found without executing remediation, 'no_findings' when checked resources are healthy, 'resolved' ONLY when recovery actions were executed and confirmed the issue fixed, 'inconclusive' when root cause could not be determined, 'blocked' when access/dependencies prevented investigation, 'action_not_supported' when a requested mutation is disabled, or 'budget_exhausted'."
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
			"summary":      {"type":"string","minLength":1,"description":"One paragraph summarizing only confirmed observations (explicitly mark any unconfirmed hypotheses as unconfirmed)"},
			"evidence":     {
				"type": ["array","null"],
                                "description": "List of direct tool-backed observations from tools actually executed in this session. Do NOT include guesses, unconfirmed root causes, or speculative phrasing; put those in 'hypotheses'. Wrap any verbatim log or event messages in double quotes or backticks. Every item MUST be an object with ONLY the exact keys 'tool' (string), 'finding' (string) and the optional 'arguments' (string, canonical JSON of the tool call arguments); no other properties are allowed.",
				"items": {
					"type": "object",
					"additionalProperties": false,
					"required": ["tool","finding"],
					"properties": {
						"tool":    {"type":"string","minLength":1},
						"finding": {"type":"string","minLength":1},
						"arguments": {"type":"string"}
					}
				}
			},
			"hypotheses": {
				"type": ["array","null"],
				"description": "Unconfirmed candidate causes or explanations not directly proven by tool output. Never present these as confirmed facts in summary or evidence.",
				"items": {
					"type": "object",
					"additionalProperties": false,
					"required": ["claim","confirm_by"],
					"properties": {
						"claim":      {"type":"string","minLength":1,"description":"Candidate explanation or unconfirmed cause"},
						"confirm_by": {"type":"string","minLength":1,"description":"Specific check, tool call, or inspection that would confirm or rule out the claim"}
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
