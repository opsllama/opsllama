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

package ollama

import (
	"context"
	"testing"

	ollamaapi "github.com/ollama/ollama/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func toolCallChunk(index int, name string, args map[string]any) ollamaapi.ToolCall {
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Index: index, Name: name}}
	for k, v := range args {
		tc.Function.Arguments.Set(k, v)
	}
	return tc
}

func TestToolCallAccumulator_MergesPartialArguments(t *testing.T) {
	var dispatched []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		dispatched = append(dispatched, tc.Function.Name)
		return nil
	})

	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "k8s_list_pods", map[string]any{}),
	}, false)
	require.NoError(t, err)
	assert.Empty(t, dispatched, "incomplete args must not dispatch")

	err = acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "", map[string]any{"namespace": "default"}),
	}, true)
	require.NoError(t, err)
	require.Len(t, dispatched, 1)

	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	assert.Equal(t, "k8s_list_pods", assembled[0].Function.Name)
	v, ok := assembled[0].Function.Arguments.Get("namespace")
	require.True(t, ok)
	assert.Equal(t, "default", v)
}

func TestToolCallAccumulator_SameIndexCompleteCalls(t *testing.T) {
	var count int
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		count++
		assert.Equal(t, "my_tool", tc.Function.Name)
		return nil
	})

	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "my_tool", map[string]any{"a": 1}),
		toolCallChunk(0, "my_tool", map[string]any{"b": 2}),
	}, true)
	require.NoError(t, err)
	assert.Equal(t, 2, count)
	assert.Len(t, acc.assembled(), 2)
}

func TestToolCallAccumulator_MultipleIndices(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})

	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "tool_a", map[string]any{"x": 1}),
		toolCallChunk(1, "tool_b", map[string]any{"y": 2}),
	}, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"tool_a", "tool_b"}, names)
	assert.Len(t, acc.assembled(), 2)
}

func TestToolCallAccumulator_NegativeIndexAllocatesSlot(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(-1, "tool_a", map[string]any{"k": "v"}),
	}, true)
	require.NoError(t, err)
	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	assert.Equal(t, "tool_a", assembled[0].Function.Name)
}

func TestToolCallAccumulator_DispatchErrorPropagates(t *testing.T) {
	acc := newToolCallAccumulator(func(_ ollamaapi.ToolCall) error {
		return context.Canceled
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "tool_a", map[string]any{"k": "v"}),
	}, false)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestToolCallAccumulator_DifferentNamesSameIndex(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "tool_a", map[string]any{"a": 1}),
		toolCallChunk(0, "tool_b", map[string]any{"b": 2}),
	}, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"tool_a", "tool_b"}, names)
}

func TestStreamChunkCountsTowardHook(t *testing.T) {
	assert.True(t, streamChunkCountsTowardHook(ollamaapi.ChatResponse{
		Message: ollamaapi.Message{Content: "thinking"},
	}))
	assert.True(t, streamChunkCountsTowardHook(ollamaapi.ChatResponse{
		Message: ollamaapi.Message{ToolCalls: []ollamaapi.ToolCall{{Function: ollamaapi.ToolCallFunction{Name: "echo"}}}},
	}))
	assert.False(t, streamChunkCountsTowardHook(ollamaapi.ChatResponse{Done: true}))
}

func TestToolCallAccumulator_SkipsFinalReportInTryDispatch(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "final_report", map[string]any{"status": "ok"}),
	}, false)
	require.NoError(t, err)
	assert.Empty(t, names)
}

func TestToolCallAccumulator_SkipsDispatchOnMixedFinalReportDoneChunk(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "echo", map[string]any{"x": 1}),
		toolCallChunk(1, "final_report", map[string]any{"status": "ok"}),
	}, true)
	require.NoError(t, err)
	assert.Empty(t, names, "mixed final_report chunk must not dispatch during stream")
}

func TestToolCallAccumulator_LargeIndexAppendsAtEnd(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(99, "far_tool", map[string]any{"k": "v"}),
	}, true)
	require.NoError(t, err)
	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	assert.Equal(t, 0, assembled[0].Function.Index)
	assert.Equal(t, "far_tool", assembled[0].Function.Name)
}

func TestIsCompleteToolCall(t *testing.T) {
	assert.False(t, isCompleteToolCall(toolCallChunk(0, "", map[string]any{"a": 1})))
	assert.False(t, isCompleteToolCall(toolCallChunk(0, "fn", map[string]any{})))
	assert.True(t, isCompleteToolCall(toolCallChunk(0, "fn", map[string]any{"a": 1})))
}
