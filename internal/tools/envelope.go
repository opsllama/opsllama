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

package tools

import "encoding/json"

// Outcome represents the result state of a tool call.
type Outcome string

// Outcome values for tool results.
const (
	OutcomeOK              Outcome = "ok"
	OutcomePending         Outcome = "pending"
	OutcomeInvalidArgs     Outcome = "invalid_args"
	OutcomeBlocked         Outcome = "blocked"
	OutcomeNotFound        Outcome = "not_found"
	OutcomeBreakerOpen     Outcome = "breaker_open"
	OutcomeBudgetExhausted Outcome = "budget_exhausted"
	OutcomeError           Outcome = "error"
)

// OutputTruncatedSuffix is a common suffix appended to tool summaries when Data is truncated.
const OutputTruncatedSuffix = " (output truncated)"

// Envelope is the shared result type returned by every tool.
// Use status (reserved) only in final_report; use Outcome here.
// When Truncated is true, Summary must describe what was elided.
// When Outcome is OutcomePending, OperationID identifies the background
// operation and NextPollAfter is an RFC3339 timestamp after which the
// caller should poll via k8s_poll_operation. Both fields are omitted from
// JSON output when empty.
type Envelope struct {
	Outcome       Outcome         `json:"outcome"`
	Summary       string          `json:"summary"`
	Data          json.RawMessage `json:"data,omitempty"`
	Truncated     bool            `json:"truncated"`
	Retryable     bool            `json:"retryable"`
	Error         string          `json:"error,omitempty"`
	OperationID   *string         `json:"operation_id,omitempty"`
	NextPollAfter *string         `json:"next_poll_after,omitempty"`
	// NextTools lists tool names the model should consider calling next to make
	// progress on the investigation. Hints only; omitted from JSON when empty.
	NextTools []string `json:"next_tools,omitempty"`
}
