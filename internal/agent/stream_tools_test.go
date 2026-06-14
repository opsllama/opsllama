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
	"testing"

	ollamaapi "github.com/ollama/ollama/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestIncrementalToolBatch_QueuesPendingOnSingleChunk(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}}

	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.onToolCall(context.Background(), tc))

	batch.mu.Lock()
	assert.Len(t, batch.pending, 1)
	assert.False(t, batch.dispatched)
	batch.mu.Unlock()
	assert.False(t, batch.isUsable())
}

type streamTestEchoTool struct{}

func (streamTestEchoTool) Name() string                                        { return "echo" }
func (streamTestEchoTool) Description() string                                 { return "test echo" }
func (streamTestEchoTool) Schema() json.RawMessage                             { return json.RawMessage(`{}`) }
func (streamTestEchoTool) Validate(raw json.RawMessage) (any, *tools.Envelope) { return raw, nil }
func (streamTestEchoTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "echo"}, nil
}

func TestIncrementalToolBatch_FlushesPendingOnSecondChunk(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	tc1 := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}}
	tc1.Function.Arguments.Set("x", 1)
	tc2 := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 1, Name: "echo"}}
	tc2.Function.Arguments.Set("y", 2)

	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.onToolCall(context.Background(), tc1))
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.onToolCall(context.Background(), tc2))

	assert.True(t, batch.isUsable())
	results := batch.toolResults([]ollamaapi.ToolCall{tc1, tc2})
	require.Len(t, results, 2)
	assert.Equal(t, "echo", results[0].Envelope.Summary)
}

func TestIncrementalToolBatch_CountsContentChunks(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	batch.mu.Lock()
	assert.Equal(t, 2, batch.streamChunks)
	batch.mu.Unlock()
}

func TestIncrementalToolBatch_BeginChunkDoesNotExecutePending(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}}

	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.onToolCall(context.Background(), tc))
	require.NoError(t, batch.beginChunk())

	batch.mu.Lock()
	assert.Len(t, batch.pending, 1)
	assert.False(t, batch.dispatched)
	batch.mu.Unlock()
}

func TestIncrementalToolBatch_IsUsableRequiresMultipleChunks(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	batch.mu.Lock()
	batch.dispatched = true
	batch.mu.Unlock()
	assert.False(t, batch.isUsable())

	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	assert.True(t, batch.isUsable())
}

func TestIncrementalToolBatch_SkipsFinalReport(t *testing.T) {
	s := &runState{
		reg:    tools.NewRegistry(),
		budget: guard.NewBudget(guard.DefaultBudget()),
	}
	batch := newIncrementalToolBatch(s, context.Background())
	err := batch.onToolCall(context.Background(), ollamaapi.ToolCall{
		Function: ollamaapi.ToolCallFunction{Name: finalReportTool},
	})
	require.NoError(t, err)
	assert.False(t, batch.isUsable())
}

func TestIncrementalToolBatch_CancelledContext(t *testing.T) {
	s := &runState{
		reg:    tools.NewRegistry(),
		budget: guard.NewBudget(guard.DefaultBudget()),
	}
	batch := newIncrementalToolBatch(s, context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := batch.onToolCall(ctx, ollamaapi.ToolCall{
		Function: ollamaapi.ToolCallFunction{Name: "any_tool"},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestIncrementalToolBatch_ToolResultsMatchToolCalls(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	batch.mu.Lock()
	batch.dispatched = true
	batch.byIndex = map[int]incrementalToolOutcome{
		0: {envelope: tools.Envelope{Outcome: tools.OutcomeOK, Summary: "a"}},
		5: {envelope: tools.Envelope{Outcome: tools.OutcomeOK, Summary: "sparse"}},
	}
	batch.mu.Unlock()

	calls := []ollamaapi.ToolCall{
		{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}},
		{Function: ollamaapi.ToolCallFunction{Index: 5, Name: "other"}},
	}
	results := batch.toolResults(calls)
	require.Len(t, results, 2)
	assert.Equal(t, "a", results[0].Envelope.Summary)
	assert.Equal(t, "sparse", results[1].Envelope.Summary)
}

func TestIncrementalToolBatch_ExecutedCalls(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	batch.mu.Lock()
	batch.byIndex = map[int]incrementalToolOutcome{
		0: {envelope: tools.Envelope{Outcome: tools.OutcomeOK}},
	}
	batch.mu.Unlock()

	calls := []ollamaapi.ToolCall{
		{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}},
		{Function: ollamaapi.ToolCallFunction{Index: 1, Name: finalReportTool}},
	}
	assert.Len(t, batch.executedCalls(calls), 1)
}

func TestIncrementalToolBatch_TerminalReport(t *testing.T) {
	report := forceReport(StatusBudgetExhausted, "done", Scope{})
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	batch.mu.Lock()
	batch.terminal = &report
	batch.mu.Unlock()
	assert.Equal(t, &report, batch.terminalReport())
}

func TestIncrementalToolBatch_HasDispatchedOutcomes(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	assert.False(t, batch.hasDispatchedOutcomes())

	batch.mu.Lock()
	batch.dispatched = true
	batch.byIndex = map[int]incrementalToolOutcome{0: {}}
	batch.mu.Unlock()
	assert.True(t, batch.hasDispatchedOutcomes())

	batch.mu.Lock()
	batch.invalid = true
	batch.mu.Unlock()
	assert.False(t, batch.hasDispatchedOutcomes())
}

func TestIncrementalToolBatch_InvalidSkipsQueuedOnFirstChunk(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	require.NoError(t, batch.onToolCall(context.Background(), ollamaapi.ToolCall{
		Function: ollamaapi.ToolCallFunction{Name: finalReportTool},
	}))
	require.NoError(t, batch.beginChunk())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}}
	tc.Function.Arguments.Set("x", 1)
	require.NoError(t, batch.onToolCall(context.Background(), tc))
	batch.mu.Lock()
	assert.Empty(t, batch.pending)
	assert.True(t, batch.invalid)
	assert.False(t, batch.dispatched)
	batch.mu.Unlock()
}

func TestIncrementalToolBatch_InvalidSkipsLaterTools(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	require.NoError(t, batch.onToolCall(context.Background(), ollamaapi.ToolCall{
		Function: ollamaapi.ToolCallFunction{Name: finalReportTool},
	}))
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}}
	tc.Function.Arguments.Set("x", 1)
	require.NoError(t, batch.onToolCall(context.Background(), tc))
	assert.False(t, batch.isUsable())
}

func TestIncrementalToolBatch_ToolCtxCancelled(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	toolCtx, cancel := context.WithCancel(context.Background())
	cancel()
	batch := newIncrementalToolBatch(s, toolCtx)
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}}
	tc.Function.Arguments.Set("x", 1)
	err := batch.onToolCall(context.Background(), tc)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

type streamCancelTool struct{}

func (streamCancelTool) Name() string            { return "cancel_tool" }
func (streamCancelTool) Description() string     { return "cancels" }
func (streamCancelTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (streamCancelTool) Validate(json.RawMessage) (any, *tools.Envelope) {
	return json.RawMessage(`{}`), nil
}
func (streamCancelTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{}, context.Canceled
}

func TestIncrementalToolBatch_OnToolCallFlushPendingError(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamCancelTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	tc1 := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "cancel_tool"}}
	tc1.Function.Arguments.Set("x", 1)

	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.onToolCall(context.Background(), tc1))
	require.NoError(t, batch.beginChunk())
	err := batch.onToolCall(context.Background(), ollamaapi.ToolCall{
		Function: ollamaapi.ToolCallFunction{Index: 1, Name: "cancel_tool"},
	})
	require.ErrorIs(t, err, context.Canceled)
}

func TestIncrementalToolBatch_FlushPendingError(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamCancelTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "cancel_tool"}}
	tc.Function.Arguments.Set("x", 1)
	batch.pending = []ollamaapi.ToolCall{tc}

	err := batch.flushPending()
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestIncrementalToolBatch_ExecutedCallsNegativeIndex(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	batch.mu.Lock()
	batch.byIndex = map[int]incrementalToolOutcome{
		0: {envelope: tools.Envelope{Outcome: tools.OutcomeOK}},
	}
	batch.mu.Unlock()

	calls := []ollamaapi.ToolCall{
		{Function: ollamaapi.ToolCallFunction{Index: -1, Name: "echo"}},
	}
	assert.Len(t, batch.executedCalls(calls), 1)
}

func TestIncrementalToolBatch_ExecuteToolCallSetsTerminal(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	cfg := guard.DefaultBudget()
	cfg.MaxToolCalls = 1
	s.budget = guard.NewBudget(cfg)
	batch := newIncrementalToolBatch(s, context.Background())
	tc1 := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}}
	tc1.Function.Arguments.Set("x", 1)
	tc2 := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 1, Name: "echo"}}
	tc2.Function.Arguments.Set("y", 2)
	require.NoError(t, batch.executeToolCall(tc1))
	require.NoError(t, batch.executeToolCall(tc2))
	assert.NotNil(t, batch.terminalReport())
}

func TestIncrementalToolBatch_ExecuteToolCallNegativeIndex(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: -1, Name: "echo"}}
	tc.Function.Arguments.Set("x", 1)
	require.NoError(t, batch.executeToolCall(tc))
	results := batch.toolResults([]ollamaapi.ToolCall{tc})
	require.Len(t, results, 1)
	assert.Equal(t, "echo", results[0].Envelope.Summary)
}

func TestIncrementalToolBatch_InvalidatesToolCache(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	s.toolCache = newToolResultCache(defaultToolCacheSize)
	s.toolCache.put("echo", tools.Envelope{Outcome: tools.OutcomeOK, Summary: "cached"})
	batch := newIncrementalToolBatch(s, context.Background())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "helm_rollback"}}
	tc.Function.Arguments.Set("release", "app")
	require.NoError(t, batch.executeToolCall(tc))
	_, ok := s.toolCache.get("echo")
	assert.False(t, ok)
}

func TestIncrementalToolBatch_CancelToolsOnHandlerAbort(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := batch.onToolCall(ctx, ollamaapi.ToolCall{
		Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"},
	})
	require.Error(t, err)
	assert.ErrorIs(t, batch.toolCtx.Err(), context.Canceled)
}

func TestIncrementalToolBatch_OnToolCallSkipsWhenInvalidAfterSecondChunk(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	require.NoError(t, batch.onToolCall(context.Background(), ollamaapi.ToolCall{
		Function: ollamaapi.ToolCallFunction{Name: finalReportTool},
	}))
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}}
	tc.Function.Arguments.Set("x", 1)
	require.NoError(t, batch.onToolCall(context.Background(), tc))
	assert.False(t, batch.dispatched)
}

func TestIncrementalToolBatch_ToolResultsSkipsMissingIndex(t *testing.T) {
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	batch.mu.Lock()
	batch.byIndex = map[int]incrementalToolOutcome{
		0: {envelope: tools.Envelope{Outcome: tools.OutcomeOK, Summary: "hit"}},
	}
	batch.mu.Unlock()

	calls := []ollamaapi.ToolCall{
		{Function: ollamaapi.ToolCallFunction{Index: 0, Name: "echo"}},
		{Function: ollamaapi.ToolCallFunction{Index: 9, Name: "missing"}},
		{Function: ollamaapi.ToolCallFunction{Index: 1, Name: finalReportTool}},
	}
	results := batch.toolResults(calls)
	require.Len(t, results, 1)
	assert.Equal(t, "hit", results[0].Envelope.Summary)
}
