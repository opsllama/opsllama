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
	"encoding/json"
	"fmt"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// FinalStatus is the terminal state reported by the agent.
type FinalStatus string

const (
	// StatusResolved indicates the issue was fully diagnosed and resolved.
	StatusResolved FinalStatus = "resolved"
	// StatusFindingsOnly indicates findings were identified but not resolved.
	StatusFindingsOnly FinalStatus = "findings_only"
	// StatusNoFindings indicates no issues were found.
	StatusNoFindings FinalStatus = "no_findings"
	// StatusInconclusive indicates the diagnosis was inconclusive.
	StatusInconclusive FinalStatus = "inconclusive"
	// StatusBlocked indicates the agent was blocked from completing the run.
	StatusBlocked FinalStatus = "blocked"
	// StatusActionNotSupported indicates the requested action is not supported.
	StatusActionNotSupported FinalStatus = "action_not_supported"
	// StatusBudgetExhausted indicates the run budget was exhausted before completion.
	StatusBudgetExhausted FinalStatus = "budget_exhausted"
)

// Scope describes what was inspected during the run.
type Scope struct {
	Cluster          string `json:"cluster"`
	Region           string `json:"region"`
	Namespace        string `json:"namespace"`
	Workload         string `json:"workload,omitempty"`
	Pod              string `json:"pod,omitempty"`
	TimeWindow       string `json:"time_window,omitempty"`
	MetricsAvailable bool   `json:"metrics_available"`
	LogsAvailable    bool   `json:"logs_available"`
}

// FinalReport is the structured output produced at the end of every run.
// It is produced by the model calling the special "final_report" tool.
type FinalReport struct {
	Status       FinalStatus    `json:"status"`
	Scope        Scope          `json:"scope"`
	Summary      string         `json:"summary"`
	Evidence     []EvidenceItem `json:"evidence"`
	ActionsTaken []string       `json:"actions_taken"`
	Limitations  string         `json:"limitations,omitempty"`
	NextAction   string         `json:"next_action"`
	Confidence   string         `json:"confidence"` // "high" | "medium" | "low"
}

// EvidenceItem is a single tool-backed observation.
type EvidenceItem struct {
	Tool    string `json:"tool"`
	Finding string `json:"finding"`
}

// finalReportSchema is the JSON Schema used to validate the final_report payload.
const finalReportSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["status", "summary", "next_action", "confidence"],
  "additionalProperties": false,
  "properties": {
    "status": {
      "type": "string",
      "enum": ["resolved","findings_only","no_findings","inconclusive","blocked","action_not_supported","budget_exhausted"]
    },
    "summary": {"type": "string", "minLength": 1},
    "next_action": {"type": "string", "minLength": 1},
    "confidence": {"type": "string", "enum": ["high","medium","low"]},
    "evidence": {
      "type": ["array", "null"],
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["tool","finding"],
        "properties": {
          "tool": {"type": "string"},
          "finding": {"type": "string"}
        }
      }
    },
    "actions_taken": {"type": ["array", "null"], "items": {"type": "string"}},
    "scope": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "cluster": {"type": "string"},
        "region": {"type": "string"},
        "namespace": {"type": "string"},
        "workload": {"type": "string"},
        "pod": {"type": "string"},
        "time_window": {"type": "string"},
        "metrics_available": {"type": "boolean"},
        "logs_available": {"type": "boolean"}
      }
    },
    "limitations": {"type": "string"}
  }
}`

// compiledSchema is the compiled JSON Schema for final_report validation.
var compiledSchema *jsonschema.Schema

func init() {
	// v6 AddResource requires a pre-decoded JSON value (map/slice/etc.), not a reader.
	var schemaDoc any
	if err := json.Unmarshal([]byte(finalReportSchema), &schemaDoc); err != nil {
		panic("final_report schema decode: " + err.Error())
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("final_report.json", schemaDoc); err != nil {
		panic("final_report schema resource: " + err.Error())
	}
	var err error
	compiledSchema, err = c.Compile("final_report.json")
	if err != nil {
		panic("final_report schema compile: " + err.Error())
	}
}

// validateFinalReport deserialises and validates a raw JSON final_report using
// the compiled JSON Schema. Returns the typed report or a descriptive error.
func validateFinalReport(raw json.RawMessage) (FinalReport, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return FinalReport{}, fmt.Errorf("final_report: invalid JSON: %w", err)
	}

	if err := compiledSchema.Validate(v); err != nil {
		return FinalReport{}, fmt.Errorf("final_report validation: %w", err)
	}

	var r FinalReport
	if err := json.Unmarshal(raw, &r); err != nil {
		return FinalReport{}, fmt.Errorf("final_report: struct decode: %w", err)
	}
	return r, nil
}

// forceReport builds an internally generated report for harness-forced close.
func forceReport(status FinalStatus, reason string, scope Scope) FinalReport {
	return FinalReport{
		Status:     status,
		Scope:      scope,
		Summary:    reason,
		NextAction: "Review agent logs and re-run with a narrower scope or additional flags.",
		Confidence: "low",
	}
}
