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

package agent_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/testutil"
	"github.com/devops-thiago/opsllama/internal/tools"
)

func strPtr(s string) *string { return &s }

// pastPollAfter returns an RFC3339 timestamp 1 second in the past so the
// auto-poll loop does not need to wait.
func pastPollAfter() string {
	return time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
}

// fakeAsyncJobStore is a simple in-memory store for loop tests.
type fakeAsyncJobStore struct {
	snaps map[string]tools.AsyncJobSnapshot
}

func newFakeAsyncStore() *fakeAsyncJobStore {
	return &fakeAsyncJobStore{snaps: make(map[string]tools.AsyncJobSnapshot)}
}

func (f *fakeAsyncJobStore) Submit(_ context.Context, _ func(context.Context) (tools.Envelope, error), interval time.Duration) (string, time.Time, error) {
	return "test-op-id", time.Now().Add(interval), nil
}
func (f *fakeAsyncJobStore) Poll(id string) (tools.AsyncJobSnapshot, bool) {
	snap, ok := f.snaps[id]
	return snap, ok
}
func (f *fakeAsyncJobStore) Close() {}

// buildAsyncDeps wires a fakeAsyncJobStore into deps.
func buildAsyncDeps(store tools.AsyncJobStore) tools.Deps {
	d := buildDeps()
	d.Jobs = store
	return d
}

// pollToolStub is a reusable stub for k8s_poll_operation that reads state
// from deps.Jobs.
var pollToolStub = stubTool{
	name: "k8s_poll_operation",
	validate: func(raw json.RawMessage) (any, *tools.Envelope) {
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: err.Error()}
		}
		return m, nil
	},
	execute: func(_ context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
		m := args.(map[string]string)
		if deps.Jobs == nil {
			return tools.Envelope{Outcome: tools.OutcomeError, Summary: "no job store"}, nil
		}
		snap, ok := deps.Jobs.Poll(m["operation_id"])
		if !ok {
			return tools.Envelope{Outcome: tools.OutcomeNotFound, Summary: "not found"}, nil
		}
		switch snap.State {
		case "done":
			if snap.Result != nil {
				return *snap.Result, nil
			}
			return tools.Envelope{Outcome: tools.OutcomeOK}, nil
		case "running":
			next := pastPollAfter()
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "still running",
				OperationID:   &snap.ID,
				NextPollAfter: &next,
			}, nil
		default:
			return tools.Envelope{Outcome: tools.OutcomeError, Summary: snap.Error}, nil
		}
	},
}

func TestLoop_AutoPoll_ResolvesToFinalResult(t *testing.T) {
	// watch_tool returns OutcomePending; k8s_poll_operation resolves to OutcomeOK.
	// The model should never see OutcomePending.
	const opID = "test-op-id"
	past := pastPollAfter()

	watchTool := stubTool{
		name: "watch_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "watching async",
				OperationID:   strPtr(opID),
				NextPollAfter: &past,
			}, nil
		},
	}

	store := newFakeAsyncStore()
	doneResult := tools.Envelope{Outcome: tools.OutcomeOK, Summary: "rollout complete"}
	store.snaps[opID] = tools.AsyncJobSnapshot{ID: opID, State: "done", Result: &doneResult}

	reg := tools.NewRegistry()
	reg.Register(watchTool)
	reg.Register(pollToolStub)
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "watch_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildAsyncDeps(store), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_AutoPoll_MultiplePolls_ThenDone(t *testing.T) {
	// k8s_poll_operation returns OutcomePending once, then OutcomeOK.
	const opID = "test-op-id"

	var pollCount atomic.Int32
	past := pastPollAfter()

	watchTool := stubTool{
		name: "watch_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "watching",
				OperationID:   strPtr(opID),
				NextPollAfter: &past,
			}, nil
		},
	}

	multiPollTool := stubTool{
		name: "k8s_poll_operation",
		validate: func(raw json.RawMessage) (any, *tools.Envelope) {
			var m map[string]string
			_ = json.Unmarshal(raw, &m)
			return m, nil
		},
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			n := pollCount.Add(1)
			if n < 2 {
				next := pastPollAfter()
				return tools.Envelope{
					Outcome:       tools.OutcomePending,
					Summary:       "still running",
					OperationID:   strPtr(opID),
					NextPollAfter: &next,
				}, nil
			}
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "done after retries"}, nil
		},
	}

	reg := tools.NewRegistry()
	reg.Register(watchTool)
	reg.Register(multiPollTool)
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "watch_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildAsyncDeps(newFakeAsyncStore()), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
	assert.GreaterOrEqual(t, pollCount.Load(), int32(2), "should have polled at least twice")
}

func TestLoop_AutoPoll_BudgetExhaustedDuringPoll(t *testing.T) {
	// k8s_poll_operation always returns OutcomePending until tool-call budget is exhausted.
	const opID = "test-op-id"
	past := pastPollAfter()

	watchTool := stubTool{
		name: "watch_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "watching",
				OperationID:   strPtr(opID),
				NextPollAfter: &past,
			}, nil
		},
	}

	alwaysPendingPoll := stubTool{
		name: "k8s_poll_operation",
		validate: func(raw json.RawMessage) (any, *tools.Envelope) {
			var m map[string]string
			_ = json.Unmarshal(raw, &m)
			return m, nil
		},
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			next := pastPollAfter()
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "always running",
				OperationID:   strPtr(opID),
				NextPollAfter: &next,
			}, nil
		},
	}

	reg := tools.NewRegistry()
	reg.Register(watchTool)
	reg.Register(alwaysPendingPoll)
	reg.Register(agent.FinalReportTool{})

	budget := minBudget()
	budget.MaxToolCalls = 3

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "watch_tool", Arguments: map[string]any{}}}},
	}, reg, buildAsyncDeps(newFakeAsyncStore()), budget)

	require.NoError(t, err)
	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
}

func TestLoop_AutoPoll_ContextCancelledDuringWait(t *testing.T) {
	// watch_tool returns OutcomePending with a far-future next_poll_after.
	// Cancelling the context mid-wait should produce context.Canceled.
	const opID = "test-op-id"
	far := time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)

	watchTool := stubTool{
		name: "watch_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "watching far future",
				OperationID:   strPtr(opID),
				NextPollAfter: &far,
			}, nil
		},
	}

	reg := tools.NewRegistry()
	reg.Register(watchTool)
	reg.Register(pollToolStub)
	reg.Register(agent.FinalReportTool{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	_, err := runLoopWithCtx(ctx, t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "watch_tool", Arguments: map[string]any{}}}},
	}, reg, buildAsyncDeps(newFakeAsyncStore()), minBudget())

	assert.ErrorIs(t, err, context.Canceled)
}

func TestLoop_AutoPoll_MalformedNextPollAfter(t *testing.T) {
	// watch_tool returns OutcomePending with a malformed next_poll_after timestamp.
	// The auto-poll loop must break (not panic) and pass the pending envelope
	// to the model, which then calls final_report.
	malformed := "not-a-timestamp"

	watchTool := stubTool{
		name: "watch_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "watching",
				OperationID:   strPtr("some-op-id"),
				NextPollAfter: &malformed,
			}, nil
		},
	}

	reg := tools.NewRegistry()
	reg.Register(watchTool)
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "watch_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_AutoPoll_PollToolExecError(t *testing.T) {
	// watch_tool returns OutcomePending; k8s_poll_operation returns context.Canceled.
	// executeTool propagates context errors as execErr, so the auto-poll loop must
	// return that error out of Run. (Non-context errors are converted to envelopes
	// by executeTool and never reach the execErr != nil branch.)
	const opID = "test-op-id"
	past := pastPollAfter()

	watchTool := stubTool{
		name: "watch_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "watching",
				OperationID:   strPtr(opID),
				NextPollAfter: &past,
			}, nil
		},
	}

	ctxErrPollTool := stubTool{
		name: "k8s_poll_operation",
		validate: func(raw json.RawMessage) (any, *tools.Envelope) {
			var m map[string]string
			_ = json.Unmarshal(raw, &m)
			return m, nil
		},
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			// Returning context.Canceled causes executeTool to propagate it as execErr.
			return tools.Envelope{}, context.Canceled
		},
	}

	reg := tools.NewRegistry()
	reg.Register(watchTool)
	reg.Register(ctxErrPollTool)
	reg.Register(agent.FinalReportTool{})

	_, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "watch_tool", Arguments: map[string]any{}}}},
	}, reg, buildDeps(), minBudget())

	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestLoop_AutoPoll_ShortTimerFires(t *testing.T) {
	// watch_tool returns OutcomePending with a next_poll_after 100 ms in the
	// future. The auto-poll loop must wait for the timer (case <-timer.C) rather
	// than skipping the wait because the timestamp is already past.
	if testing.Short() {
		t.Skip("skipping 100 ms timer test in -short mode")
	}
	const opID = "test-op-id"
	// Compute the future timestamp just before we build the registry so the
	// fake LLM can return it fast enough for the timer to still be in the future.
	shortFuture := time.Now().Add(100 * time.Millisecond).UTC().Format(time.RFC3339)

	watchTool := stubTool{
		name: "watch_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome:       tools.OutcomePending,
				Summary:       "watching with short future timer",
				OperationID:   strPtr(opID),
				NextPollAfter: &shortFuture,
			}, nil
		},
	}

	store := newFakeAsyncStore()
	doneResult := tools.Envelope{Outcome: tools.OutcomeOK, Summary: "done after timer"}
	store.snaps[opID] = tools.AsyncJobSnapshot{ID: opID, State: "done", Result: &doneResult}

	reg := tools.NewRegistry()
	reg.Register(watchTool)
	reg.Register(pollToolStub)
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "watch_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildAsyncDeps(store), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}

// Ensure guard is imported (used by minBudget which is defined in loop_test.go).
var _ guard.BudgetConfig
