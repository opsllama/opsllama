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
	require.Empty(t, dispatched, "incomplete args must not dispatch")

	err = acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "", map[string]any{"namespace": "default"}),
	}, true)
	require.NoError(t, err)
	require.Len(t, dispatched, 1)

	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	require.Equal(t, "k8s_list_pods", assembled[0].Function.Name)
	v, ok := assembled[0].Function.Arguments.Get("namespace")
	require.True(t, ok)
	require.Equal(t, "default", v)
}

func TestToolCallAccumulator_SameIndexCompleteCalls(t *testing.T) {
	var count int
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		count++
		require.Equal(t, "my_tool", tc.Function.Name)
		return nil
	})

	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "my_tool", map[string]any{"a": 1}),
		toolCallChunk(0, "my_tool", map[string]any{"b": 2}),
	}, true)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Len(t, acc.assembled(), 2)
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
	require.Equal(t, []string{"tool_a", "tool_b"}, names)
	require.Len(t, acc.assembled(), 2)
}

func TestToolCallAccumulator_NegativeIndexAllocatesSlot(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(-1, "tool_a", map[string]any{"k": "v"}),
	}, true)
	require.NoError(t, err)
	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	require.Equal(t, "tool_a", assembled[0].Function.Name)
}

func TestToolCallAccumulator_DispatchErrorPropagates(t *testing.T) {
	acc := newToolCallAccumulator(func(_ ollamaapi.ToolCall) error {
		return context.Canceled
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "tool_a", map[string]any{"k": "v"}),
	}, false)
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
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
	require.Equal(t, []string{"tool_a", "tool_b"}, names)
}

func TestStreamChunkCountsTowardHook(t *testing.T) {
	require.True(t, streamChunkCountsTowardHook(ollamaapi.ChatResponse{
		Message: ollamaapi.Message{Content: "thinking"},
	}))
	require.True(t, streamChunkCountsTowardHook(ollamaapi.ChatResponse{
		Message: ollamaapi.Message{ToolCalls: []ollamaapi.ToolCall{{Function: ollamaapi.ToolCallFunction{Name: "echo"}}}},
	}))
	require.False(t, streamChunkCountsTowardHook(ollamaapi.ChatResponse{Done: true}))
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
	require.Empty(t, names)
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
	require.Empty(t, names, "mixed final_report chunk must not dispatch during stream")
}

func TestToolCallAccumulator_PreservesExplicitIndex(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(1, "echo", map[string]any{"x": 1}),
	}, true)
	require.NoError(t, err)
	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	require.Equal(t, 1, assembled[0].Function.Index)
}

func TestToolCallAccumulator_SkipsDispatchAfterLaterFinalReportChunk(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	require.NoError(t, acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "list_pods", map[string]any{}),
	}, false))
	require.NoError(t, acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "", map[string]any{"namespace": "default"}),
	}, false))
	require.NoError(t, acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(1, "final_report", map[string]any{"status": "ok"}),
	}, true))
	require.Empty(t, names)
}

func TestToolCallAccumulator_LargeIndexAppendsAtEnd(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(99, "far_tool", map[string]any{"k": "v"}),
	}, true)
	require.NoError(t, err)
	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	require.Equal(t, 0, assembled[0].Function.Index)
	require.Equal(t, "far_tool", assembled[0].Function.Name)
}

func TestHasValidToolCallJSON(t *testing.T) {
	require.False(t, hasValidToolCallJSON(toolCallChunk(0, "", map[string]any{"a": 1})))
	require.True(t, hasValidToolCallJSON(toolCallChunk(0, "fn", map[string]any{})))
	require.True(t, hasValidToolCallJSON(toolCallChunk(0, "fn", map[string]any{"a": 1})))
}

func TestShouldDispatchAfterChunk(t *testing.T) {
	merged := toolCallChunk(0, "slow_tool", map[string]any{"namespace": "default"})
	require.True(t, shouldDispatchAfterChunk(
		merged,
		toolCallChunk(0, "slow_tool", map[string]any{"namespace": "default"}),
	))
	require.False(t, shouldDispatchAfterChunk(
		merged,
		toolCallChunk(0, "", map[string]any{"namespace": "default"}),
	))
	require.False(t, shouldDispatchAfterChunk(
		toolCallChunk(0, "slow_tool", map[string]any{}),
		toolCallChunk(0, "slow_tool", map[string]any{}),
	))
}

func TestToolCallAccumulator_DispatchUndispatchedBeforeIndexError(t *testing.T) {
	acc := newToolCallAccumulator(func(_ ollamaapi.ToolCall) error {
		return context.Canceled
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "ping", map[string]any{}),
		toolCallChunk(1, "echo", map[string]any{"x": 1}),
	}, false)
	require.ErrorIs(t, err, context.Canceled)
}

func TestToolCallAccumulator_DispatchesZeroArgOnNextIndex(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "ping", map[string]any{}),
		toolCallChunk(1, "echo", map[string]any{"x": 1}),
	}, false)
	require.NoError(t, err)
	require.Equal(t, []string{"ping", "echo"}, names)
}

func TestToolCallAccumulator_FlushRemainingSkipsNameless(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "", map[string]any{"only": "args"}),
		toolCallChunk(1, "echo", map[string]any{"x": 1}),
	}, true)
	require.NoError(t, err)
	require.Equal(t, []string{"echo"}, names)
}

func TestToolCallAccumulator_ResolveIndexAfterDispatched(t *testing.T) {
	var count int
	acc := newToolCallAccumulator(func(_ ollamaapi.ToolCall) error {
		count++
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "tool_a", map[string]any{"a": 1}),
	}, false)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	err = acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "tool_a", map[string]any{"b": 2}),
	}, true)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Len(t, acc.assembled(), 2)
}

func TestToolCallAccumulator_MergeIntoNameMismatchAllocatesNewSlot(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "tool_a", map[string]any{"a": 1}),
		toolCallChunk(0, "tool_b", map[string]any{"b": 2}),
	}, false)
	require.NoError(t, err)
	err = acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(1, "tool_c", map[string]any{"c": 3}),
	}, true)
	require.NoError(t, err)
	require.Equal(t, []string{"tool_a", "tool_b", "tool_c"}, names)
}

func TestToolCallAccumulator_MergeIntoSetsID(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	tc := toolCallChunk(0, "echo", map[string]any{"k": "v"})
	tc.ID = "call-1"
	err := acc.ingest([]ollamaapi.ToolCall{tc}, true)
	require.NoError(t, err)
	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	require.Equal(t, "call-1", assembled[0].ID)
}

func TestToolCallAccumulator_SkipDispatchMidStreamWithFinalReport(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "echo", map[string]any{"x": 1}),
		toolCallChunk(1, "final_report", map[string]any{"status": "ok"}),
	}, false)
	require.NoError(t, err)
	require.Empty(t, names)
}

func TestToolCallAccumulator_TryDispatchNilHandler(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "echo", map[string]any{"x": 1}),
	}, true)
	require.NoError(t, err)
	require.Len(t, acc.assembled(), 1)
}

func TestToolCallAccumulator_FlushRemainingHonorsSkipDispatch(t *testing.T) {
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
	require.Empty(t, names)
}

func TestToolCallAccumulator_ResolveIndexOverMax(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(99, "far_tool", map[string]any{"k": "v"}),
	}, true)
	require.NoError(t, err)
	require.Len(t, acc.assembled(), 1)
}

func TestToolCallAccumulator_ArgOnlyFragmentAfterDispatchIsIgnored(t *testing.T) {
	var dispatchedArgs map[string]any
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		dispatchedArgs = make(map[string]any)
		for k, v := range tc.Function.Arguments.All() {
			dispatchedArgs[k] = v
		}
		return nil
	})
	// First fragment is complete (name + args) and dispatches immediately.
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "list_pods", map[string]any{"namespace": "prod"}),
	}, false)
	require.NoError(t, err)
	require.Equal(t, "prod", dispatchedArgs["namespace"])
	_, hasLimit := dispatchedArgs["limit"]
	require.False(t, hasLimit)

	// Trailing arg-only fragments after dispatch must be ignored so assembled()
	// stays aligned with what onComplete executed.
	err = acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "", map[string]any{"limit": 5}),
	}, true)
	require.NoError(t, err)

	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	require.Equal(t, "list_pods", assembled[0].Function.Name)
	ns, ok := assembled[0].Function.Arguments.Get("namespace")
	require.True(t, ok)
	require.Equal(t, "prod", ns)
	_, ok = assembled[0].Function.Arguments.Get("limit")
	require.False(t, ok)
}

func TestToolCallAccumulator_ReassemblesHighIndexAcrossChunks(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(33, "list_pods", map[string]any{}),
	}, false)
	require.NoError(t, err)
	err = acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(33, "", map[string]any{"namespace": "prod"}),
	}, true)
	require.NoError(t, err)
	assembled := acc.assembled()
	require.Len(t, assembled, 1)
	require.Equal(t, "list_pods", assembled[0].Function.Name)
	v, ok := assembled[0].Function.Arguments.Get("namespace")
	require.True(t, ok)
	require.Equal(t, "prod", v)
}

func TestToolCallAccumulator_ResolveIndexZeroArgCollision(t *testing.T) {
	var names []string
	acc := newToolCallAccumulator(func(tc ollamaapi.ToolCall) error {
		names = append(names, tc.Function.Name)
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "ping", map[string]any{}),
		toolCallChunk(0, "pong", map[string]any{}),
	}, true)
	require.NoError(t, err)
	require.Equal(t, []string{"ping", "pong"}, names)
	require.Len(t, acc.assembled(), 2)
}

func TestToolCallAccumulator_FlushRemainingDispatchError(t *testing.T) {
	acc := newToolCallAccumulator(func(_ ollamaapi.ToolCall) error {
		return context.Canceled
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "echo", map[string]any{"x": 1}),
	}, true)
	require.ErrorIs(t, err, context.Canceled)
}

func TestToolCallAccumulator_DispatchUndispatchedSkipDispatch(t *testing.T) {
	acc := newToolCallAccumulator(func(_ ollamaapi.ToolCall) error {
		t.Fatal("must not dispatch when final_report present in chunk")
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "ping", map[string]any{}),
		toolCallChunk(1, "final_report", map[string]any{"status": "ok"}),
	}, false)
	require.NoError(t, err)
}

func TestToolCallAccumulator_WaitsForArgFragments(t *testing.T) {
	var dispatched int
	acc := newToolCallAccumulator(func(_ ollamaapi.ToolCall) error {
		dispatched++
		return nil
	})
	err := acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "list_pods", map[string]any{}),
	}, false)
	require.NoError(t, err)
	require.Equal(t, 0, dispatched)
	err = acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "", map[string]any{"namespace": "default"}),
	}, false)
	require.NoError(t, err)
	require.Equal(t, 0, dispatched)
	err = acc.ingest([]ollamaapi.ToolCall{
		toolCallChunk(0, "", map[string]any{"limit": 5}),
	}, true)
	require.NoError(t, err)
	require.Equal(t, 1, dispatched)
	v, ok := acc.assembled()[0].Function.Arguments.Get("limit")
	require.True(t, ok)
	require.Equal(t, 5, v)
}
