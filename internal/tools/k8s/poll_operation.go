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

package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// PollOperationArgs holds the arguments for the k8s_poll_operation tool.
type PollOperationArgs struct {
	OperationID string `json:"operation_id"`
}

// PollOperationTool implements tools.Tool for k8s_poll_operation.
type PollOperationTool struct{}

// Name returns the tool identifier.
func (PollOperationTool) Name() string { return "k8s_poll_operation" }

// Description returns a short summary for the model.
func (PollOperationTool) Description() string {
	return "Poll an async operation started by a previous tool call. Returns the final result when done, or next_poll_after when still running."
}

// Schema returns the JSON Schema for the tool's arguments.
func (PollOperationTool) Schema() json.RawMessage {
	return json.RawMessage(schemaAsyncPoll)
}

// Validate parses and validates raw JSON arguments.
func (PollOperationTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[PollOperationArgs](raw)
	if env != nil {
		return nil, env
	}
	parsed, err := uuid.Parse(a.OperationID)
	if err != nil {
		return nil, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "operation_id must be a valid UUID",
			Error:   err.Error(),
		}
	}
	// Canonicalize to the lowercase-hyphenated form used when storing job IDs so
	// that non-canonical input (uppercase, URN, no-hyphen) still matches stored
	// entries rather than silently returning "not found".
	a.OperationID = parsed.String()
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (PollOperationTool) Execute(_ context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(PollOperationArgs)

	if deps.Jobs == nil {
		return tools.Envelope{
			Outcome: tools.OutcomeError,
			Summary: "async operations are not enabled",
			Error:   "deps.Jobs is nil; the async job store was not wired into this run",
		}, nil
	}

	snap, ok := deps.Jobs.Poll(a.OperationID)
	if !ok {
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("operation %s not found or expired", a.OperationID),
		}, nil
	}

	switch snap.State {
	case "running":
		nextStr := snap.NextPollAfter.UTC().Format(time.RFC3339)
		return tools.Envelope{
			Outcome:       tools.OutcomePending,
			Summary:       fmt.Sprintf("operation %s still running; check after %s", a.OperationID, nextStr),
			OperationID:   &snap.ID,
			NextPollAfter: &nextStr,
		}, nil
	case "done":
		if snap.Result == nil {
			return tools.Envelope{
				Outcome: tools.OutcomeError,
				Summary: fmt.Sprintf("operation %s completed but result is missing", a.OperationID),
			}, nil
		}
		return *snap.Result, nil
	case "failed":
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("operation %s failed: %s", a.OperationID, snap.Error),
			Error:     snap.Error,
			Retryable: false,
		}, nil
	default:
		return tools.Envelope{
			Outcome: tools.OutcomeError,
			Summary: fmt.Sprintf("operation %s has unknown state %q", a.OperationID, snap.State),
		}, nil
	}
}
