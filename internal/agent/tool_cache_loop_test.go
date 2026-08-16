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

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestLoop_ToolOutputCacheHit(t *testing.T) {
	var execCount atomic.Int32
	reg := tools.NewRegistry()
	reg.Register(stubTool{
		name: "counted_echo",
		execute: func(_ context.Context, args any, _ tools.Deps) (tools.Envelope, error) {
			execCount.Add(1)
			raw := args.(json.RawMessage)
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "echo", Data: raw}, nil
		},
	})
	reg.Register(agent.FinalReportTool{})

	args := map[string]any{"pod": "web-1"}
	_, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "counted_echo", Arguments: args}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "counted_echo", Arguments: args}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), minBudget())

	require.Equal(t, int32(1), execCount.Load(), "second identical call should be served from cache")
	require.Contains(t, attributeValues(rm, "opsllama.tool_calls", "outcome"), "cache_hit")
}

func TestLoop_ToolOutputCacheSkipsRetryable(t *testing.T) {
	var execCount atomic.Int32
	reg := tools.NewRegistry()
	reg.Register(stubTool{
		name: "flaky",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			execCount.Add(1)
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   "temporary",
				Retryable: true,
			}, nil
		},
	})
	reg.Register(agent.FinalReportTool{})

	_, _ = runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "flaky", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "flaky", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), minBudget())

	require.Equal(t, int32(2), execCount.Load(), "retryable outcomes must not be cached")
}

func TestLoop_ToolOutputCacheInvalidatedByMutation(t *testing.T) {
	var execCount atomic.Int32
	reg := tools.NewRegistry()
	reg.Register(stubTool{
		name: "read_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			execCount.Add(1)
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "read"}, nil
		},
	})
	reg.Register(stubTool{
		name: "k8s_rollout_restart",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "restarted"}, nil
		},
	})
	reg.Register(agent.FinalReportTool{})

	readArgs := map[string]any{"pod": "web-1"}
	_, _ = runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "read_tool", Arguments: readArgs}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "k8s_rollout_restart", Arguments: map[string]any{"namespace": "default", "kind": "Deployment", "name": "web"}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "read_tool", Arguments: readArgs}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), minBudget())

	require.Equal(t, int32(2), execCount.Load(), "cache must be cleared after a mutation tool runs")
}

func TestLoop_ToolOutputCacheSkippedWhenBatchHasMutation(t *testing.T) {
	var execCount atomic.Int32
	reg := tools.NewRegistry()
	reg.Register(stubTool{
		name: "read_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			execCount.Add(1)
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "read"}, nil
		},
	})
	reg.Register(stubTool{
		name: "k8s_rollout_restart",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "restarted"}, nil
		},
	})
	reg.Register(agent.FinalReportTool{})

	readArgs := map[string]any{"pod": "web-1"}
	_, _ = runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "read_tool", Arguments: readArgs}}},
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "read_tool", Arguments: readArgs},
			{Name: "k8s_rollout_restart", Arguments: map[string]any{"namespace": "default", "kind": "Deployment", "name": "web"}},
		}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), minBudget())

	require.Equal(t, int32(2), execCount.Load(),
		"parallel batch with a mutation tool must not serve or retain cached reads")
}
