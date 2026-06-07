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

func TestIncrementalToolBatch_TerminalReport(t *testing.T) {
	report := forceReport(StatusBudgetExhausted, "done", Scope{})
	batch := newIncrementalToolBatch(&runState{}, context.Background())
	batch.mu.Lock()
	batch.terminal = &report
	batch.mu.Unlock()
	assert.Equal(t, &report, batch.terminalReport())
}
