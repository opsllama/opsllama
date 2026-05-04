package tools

import "encoding/json"

// Outcome represents the result state of a tool call.
type Outcome string

// Outcome values for tool results.
const (
	OutcomeOK          Outcome = "ok"
	OutcomeInvalidArgs Outcome = "invalid_args"
	OutcomeBlocked     Outcome = "blocked"
	OutcomeNotFound    Outcome = "not_found"
	OutcomeBreakerOpen Outcome = "breaker_open"
	OutcomeError       Outcome = "error"
)

// Envelope is the shared result type returned by every tool.
// Use status (reserved) only in final_report; use Outcome here.
// When Truncated is true, Summary must describe what was elided.
// OperationID and NextPollAfter are omitted from JSON output in the
// synchronous MVP (omitempty); they are reserved for future async operations.
type Envelope struct {
	Outcome       Outcome         `json:"outcome"`
	Summary       string          `json:"summary"`
	Data          json.RawMessage `json:"data,omitempty"`
	Truncated     bool            `json:"truncated"`
	Retryable     bool            `json:"retryable"`
	Error         string          `json:"error,omitempty"`
	OperationID   *string         `json:"operation_id,omitempty"`
	NextPollAfter *string         `json:"next_poll_after,omitempty"`
}
