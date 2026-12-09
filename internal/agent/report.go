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
	"errors"
	"fmt"
	"regexp"
	"strings"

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
	Status       FinalStatus      `json:"status"`
	Scope        Scope            `json:"scope"`
	Summary      string           `json:"summary"`
	Evidence     []EvidenceItem   `json:"evidence"`
	Hypotheses   []HypothesisItem `json:"hypotheses,omitempty"`
	ActionsTaken []string         `json:"actions_taken"`
	Limitations  string           `json:"limitations,omitempty"`
	NextAction   string           `json:"next_action"`
	Confidence   string           `json:"confidence"` // "high" | "medium" | "low"
}

// EvidenceItem is a single tool-backed observation.
type EvidenceItem struct {
	Tool      string `json:"tool"`
	Finding   string `json:"finding"`
	Arguments string `json:"arguments,omitempty"`
}

// HypothesisItem is an unconfirmed candidate cause or explanation that has not
// been proven by tool output. Each hypothesis must state what would confirm it.
type HypothesisItem struct {
	Claim     string `json:"claim"`
	ConfirmBy string `json:"confirm_by"`
}

var (
	speculativeEvidenceRe  = regexp.MustCompile(`(?i)\b(likely|probably|presumably|possibly|suspect(?:ed)?|maybe|perhaps|hypothesis|might|(?:may|could)\s+(?:be|have|explain|indicate|reflect|coincide|follow|account\s+for)|appear(?:s|ed)?\s+to|apparently|seem(?:s|ed)?|look(?:s|ed)?\s+(?:like|to\s+be)|i\s+(?:would\s+)?(?:think|believe|guess)|suggests?|conceivably|not\s+sure)\b`)
	causalEvidenceRe       = regexp.MustCompile(`(?i)\b(caus(?:es|ed|ing|e)|due\s+to|because|the\s+result\s+of|results?\s+(?:from|in)|resulting\s+(?:from|in)|resulted\s+in|root\s+cause|traffic\s+(?:(?:is|was|being|been)\s+)*black[\s-]?hol(?:e|es|ed|ing)|owing\s+to|leads?\s+to|leading\s+to|led\s+to|stems?\s+from|triggered\s+by|the\s+cause\s+of|attributable\s+to|attributed\s+to|explained\s+by|a\s+consequence\s+of)\b`)
	negatedCausalRe        = regexp.MustCompile(`(?i)\b(?:(?:no|never|without|not\s+(?:a|the))\s+(?:root\s+)?caus(?:e|es|ed|ing)|(?:do|does|did)\s+not\s+(?:show|indicate|reveal|contain|identify|confirm)\s+(?:a\s+|the\s+|any\s+)?(?:root\s+)?caus(?:e|es)|(?:the\s+)?(?:root\s+)?cause\s+(?:is|was)\s+not)\b`)
	nounResultsRe          = regexp.MustCompile(`(?i)(?:^|[.;:]\s+|\b(?:\d+|no|any|some|empty|zero|returned|returning|has|have|had|with|of)\s+)results?\s+(?:from|in)\b`)
	nounResultsVerbRe      = regexp.MustCompile(`(?i)\bthe\s+results?\s+(?:of|from|in)\s+[^.;!?\n]+\b(?:was|is|were|returned|showed|indicated)\b`)
	trafficBlackholeRe     = regexp.MustCompile(`(?i)\btraffic\s+(?:(?:is|was|being|been)\s+)*black[\s-]?hol(?:e|es|ed|ing)\b`)
	quotedEvidenceRe       = regexp.MustCompile("`[^`]*`|\"[^\"]*\"")
	truncatedQuotedSpanRe  = regexp.MustCompile("(?i)(?:`[^`]*|\\\"[^\\\"]*)\\((?:output\\s+)?truncated\\)")
	truncatedQuotedAfterRe = regexp.MustCompile("(?i)\\((?:output\\s+)?truncated\\):?\\s+(?:`[^`—;\\n]*|\\\"[^\\\"—;\\n]*)")
)

func stripQuotedSpans(s string) string {
	out := quotedEvidenceRe.ReplaceAllString(s, " ")
	out = truncatedQuotedSpanRe.ReplaceAllString(out, " ")
	return truncatedQuotedAfterRe.ReplaceAllString(out, " ")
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
          "tool": {"type": "string", "minLength": 1},
          "finding": {"type": "string", "minLength": 1},
          "arguments": {"type": "string"}
        }
      }
    },
    "hypotheses": {
      "type": ["array", "null"],
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["claim", "confirm_by"],
        "properties": {
          "claim": {"type": "string", "minLength": 1},
          "confirm_by": {"type": "string", "minLength": 1}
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

	if strings.TrimSpace(r.Summary) == "" {
		return FinalReport{}, errors.New("final_report validation: summary must not be blank")
	}
	if strings.TrimSpace(r.NextAction) == "" {
		return FinalReport{}, errors.New("final_report validation: next_action must not be blank")
	}

	for i, e := range r.Evidence {
		toolName := strings.TrimSpace(e.Tool)
		finding := strings.TrimSpace(e.Finding)
		if toolName == "" || finding == "" {
			return FinalReport{}, fmt.Errorf("final_report validation: evidence[%d] tool and finding must be non-empty", i)
		}
		r.Evidence[i].Tool = toolName
		if toolName == finalReportTool || toolName == "read_skill" {
			return FinalReport{}, fmt.Errorf("final_report validation: evidence[%d] tool %q is not a diagnostic observation tool; cite the tool that observed cluster state", i, toolName)
		}
		unquotedFinding := stripQuotedSpans(finding)
		if match := speculativeEvidenceRe.FindString(unquotedFinding); match != "" {
			return FinalReport{}, fmt.Errorf("final_report validation: evidence[%d].finding uses speculative phrasing (%q); state only direct tool observations in evidence (wrap verbatim log quotes in double quotes or backticks) and move unconfirmed causes to hypotheses with confirm_by", i, match)
		}
		nonCausalFinding := negatedCausalRe.ReplaceAllString(unquotedFinding, " ")
		nonCausalFinding = nounResultsRe.ReplaceAllString(nonCausalFinding, " ")
		nonCausalFinding = nounResultsVerbRe.ReplaceAllString(nonCausalFinding, " ")
		if match := causalEvidenceRe.FindString(nonCausalFinding); match != "" {
			return FinalReport{}, fmt.Errorf("final_report validation: evidence[%d].finding asserts a cause (%q); keep evidence strictly observational (wrap verbatim log/event quotes in double quotes or backticks), place unconfirmed causes in hypotheses with confirm_by, and synthesize confirmed causes in summary", i, match)
		}
	}

	for i, h := range r.Hypotheses {
		if strings.TrimSpace(h.Claim) == "" || strings.TrimSpace(h.ConfirmBy) == "" {
			return FinalReport{}, fmt.Errorf("final_report validation: hypotheses[%d] claim and confirm_by must be non-empty", i)
		}
	}

	if len(r.Hypotheses) == 0 {
		if match := speculativeEvidenceRe.FindString(stripQuotedSpans(r.Summary)); match != "" {
			return FinalReport{}, fmt.Errorf("final_report validation: summary uses speculative phrasing (%q) without any hypotheses; list each unconfirmed cause in hypotheses with confirm_by or remove speculation from summary", match)
		}
	}

	if (r.Status == StatusFindingsOnly || r.Status == StatusResolved) && len(r.Evidence) == 0 {
		return FinalReport{}, fmt.Errorf("final_report validation: status %q requires at least one evidence item citing a tool result; use hypotheses with confirm_by and status inconclusive/no_findings if no tool evidence supports a cause", r.Status)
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
