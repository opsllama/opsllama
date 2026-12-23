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
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/tools"
)

type fakeLLMClient struct {
	backend string
	model   string
	numCtx  int

	mu    sync.Mutex
	turns []llm.TurnResult
	calls [][]llm.Message
}

func (f *fakeLLMClient) Backend() string            { return f.backend }
func (f *fakeLLMClient) Model() string              { return f.model }
func (f *fakeLLMClient) NumCtx() int                { return f.numCtx }
func (f *fakeLLMClient) Ping(context.Context) error { return nil }
func (f *fakeLLMClient) Version(context.Context) (string, error) {
	return "1.0.0-fake", nil
}
func (f *fakeLLMClient) InspectModel(context.Context) (llm.ModelInfo, error) {
	return llm.ModelInfo{ToolSupport: llm.ToolSupportYes}, nil
}
func (f *fakeLLMClient) CheckToolCapability(context.Context) error { return nil }
func (f *fakeLLMClient) Close()                                    {}

func (f *fakeLLMClient) Chat(
	ctx context.Context,
	msgs []llm.Message,
	reg *tools.Registry,
	isFinalTurn bool,
) (llm.TurnResult, error) {
	return f.ChatWithOptions(ctx, msgs, reg, isFinalTurn, llm.ChatOptions{})
}

func (f *fakeLLMClient) ChatWithOptions(
	_ context.Context,
	msgs []llm.Message,
	_ *tools.Registry,
	_ bool,
	_ llm.ChatOptions,
) (llm.TurnResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	copied := make([]llm.Message, len(msgs))
	copy(copied, msgs)
	f.calls = append(f.calls, copied)

	if len(f.turns) == 0 {
		return llm.TurnResult{}, nil
	}
	turn := f.turns[0]
	f.turns = f.turns[1:]
	return turn, nil
}

type countingEchoTool struct {
	executions atomic.Int32
}

func (e *countingEchoTool) Name() string                                        { return "echo" }
func (e *countingEchoTool) Description() string                                 { return "echo" }
func (e *countingEchoTool) Schema() json.RawMessage                             { return json.RawMessage(`{"type":"object"}`) }
func (e *countingEchoTool) Validate(raw json.RawMessage) (any, *tools.Envelope) { return raw, nil }
func (e *countingEchoTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	e.executions.Add(1)
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "echoed"}, nil
}

func TestLoop_RawToolCallText_SurfacesHintWithoutExecuting(t *testing.T) {
	t.Run("nudges with parser hint and never executes raw tool call", func(t *testing.T) {
		echo := &countingEchoTool{}
		reg := tools.NewRegistry()
		reg.Register(echo)
		reg.Register(agent.FinalReportTool{})

		client := &fakeLLMClient{
			backend: "openai",
			model:   "qwen3-coder",
			turns: []llm.TurnResult{
				{
					Message: llm.Message{
						Role:    "assistant",
						Content: "<tool_call>{\"name\":\"echo\",\"arguments\":{}}</tool_call>",
					},
					Usage: llm.TokenUsage{PromptEvalCount: 10, EvalCount: 10},
				},
				{
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:        "final_1",
							Index:     0,
							Name:      "final_report",
							Arguments: json.RawMessage(`{"status":"no_findings","summary":"done","next_action":"none","confidence":"high"}`),
						}},
					},
					Usage: llm.TokenUsage{PromptEvalCount: 10, EvalCount: 10},
				},
			},
		}

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

		report, err := agent.Run(context.Background(), agent.RunConfig{
			Task:         "check",
			SystemPrompt: "sys",
			Budget:       guard.DefaultBudget(),
			Out:          io.Discard,
			Logger:       logger,
		}, client, reg, tools.Deps{})
		require.NoError(t, err)
		require.Equal(t, agent.StatusNoFindings, report.Status)
		require.Equal(t, int32(0), echo.executions.Load(), "raw <tool_call> text must never execute")
		require.Contains(t, logBuf.String(), "<tool_call>")
		require.Contains(t, logBuf.String(), "parser")
		require.Len(t, client.calls, 2)
		nudge := client.calls[1][len(client.calls[1])-1].Content
		require.Contains(t, nudge, "tool-call")
	})

	t.Run("forced report on exhausted iterations includes parser hint", func(t *testing.T) {
		echo := &countingEchoTool{}
		reg := tools.NewRegistry()
		reg.Register(echo)
		reg.Register(agent.FinalReportTool{})

		client := &fakeLLMClient{
			backend: "openai",
			model:   "qwen3-coder",
			turns: []llm.TurnResult{
				{
					Message: llm.Message{
						Role:    "assistant",
						Content: "<tool_call>{\"name\":\"echo\",\"arguments\":{}}</tool_call>",
					},
					Usage: llm.TokenUsage{PromptEvalCount: 10, EvalCount: 10},
				},
			},
		}

		budget := guard.DefaultBudget()
		budget.MaxIterations = 1

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

		report, err := agent.Run(context.Background(), agent.RunConfig{
			Task:         "check",
			SystemPrompt: "sys",
			Budget:       budget,
			Out:          io.Discard,
			Logger:       logger,
		}, client, reg, tools.Deps{})
		require.NoError(t, err)
		require.Equal(t, agent.StatusBudgetExhausted, report.Status)
		require.Equal(t, int32(0), echo.executions.Load(), "raw <tool_call> text must never execute")
		require.Contains(t, report.Summary, "<tool_call>")
		require.Contains(t, report.Summary, "--tool-call-parser")
	})
}

func TestLoop_ToolCallIDPairingInHistory(t *testing.T) {
	echo := &countingEchoTool{}
	reg := tools.NewRegistry()
	reg.Register(echo)
	reg.Register(agent.FinalReportTool{})

	client := &fakeLLMClient{
		backend: "ollama",
		model:   "qwen3",
		turns: []llm.TurnResult{
			{
				Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:        "",
						Index:     0,
						Name:      "echo",
						Arguments: json.RawMessage(`{}`),
					}},
				},
				Usage: llm.TokenUsage{PromptEvalCount: 5, EvalCount: 5},
			},
			{
				Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:        "srv_1",
						Index:     0,
						Name:      "echo",
						Arguments: json.RawMessage(`{}`),
					}},
				},
				Usage: llm.TokenUsage{PromptEvalCount: 5, EvalCount: 5},
			},
			{
				Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:        "final_1",
						Index:     0,
						Name:      "final_report",
						Arguments: json.RawMessage(`{"status":"no_findings","summary":"ok","next_action":"none","confidence":"high"}`),
					}},
				},
				Usage: llm.TokenUsage{PromptEvalCount: 5, EvalCount: 5},
			},
		},
	}

	report, err := agent.Run(context.Background(), agent.RunConfig{
		Task:         "check",
		SystemPrompt: "sys",
		Budget:       guard.DefaultBudget(),
		Out:          io.Discard,
	}, client, reg, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
	require.Len(t, client.calls, 3)

	// Turn 2 received turn 1's assistant+tool pair with synthesized non-empty ID.
	turn2Msgs := client.calls[1]
	require.Len(t, turn2Msgs, 4)
	synID := turn2Msgs[2].ToolCalls[0].ID
	require.NotEmpty(t, synID)
	require.Equal(t, "tool", turn2Msgs[3].Role)
	require.Equal(t, synID, turn2Msgs[3].ToolCallID)
	require.Equal(t, "echo", turn2Msgs[3].ToolName)

	// Turn 3 received turn 2's assistant+tool pair with runtime-supplied ID.
	turn3Msgs := client.calls[2]
	require.Len(t, turn3Msgs, 6)
	require.Equal(t, "srv_1", turn3Msgs[4].ToolCalls[0].ID)
	require.Equal(t, "tool", turn3Msgs[5].Role)
	require.Equal(t, "srv_1", turn3Msgs[5].ToolCallID)
	require.Equal(t, "echo", turn3Msgs[5].ToolName)
}
