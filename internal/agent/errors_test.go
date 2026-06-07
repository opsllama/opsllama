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
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/prompt"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestSummarization_ErrSummarizationFailed(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 200,
			EvalTokens:   100,
		},
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "second"}}},
			PromptTokens: 600,
			EvalTokens:   100,
		},
	}

	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, captureH := testfakes.NewCaptureLogger()
	deps := buildDeps()
	deps.Logger = logger

	budget := minBudget()
	budget.MaxContextTokens = 800

	cfg := agent.RunConfig{
		Task:                          "test task",
		SystemPrompt:                  prompt.SystemPrompt,
		Budget:                        budget,
		Logger:                        logger,
		Out:                           io.Discard,
		ContextSummarizationThreshold: 0.8,
	}

	_, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)

	var sumErr error
	for _, rec := range captureH.Records() {
		if rec.Message == "failed to summarise history; proceeding without compression" {
			sumErr = rec.Attrs["error"].(error)
		}
	}
	require.Error(t, sumErr)
	require.ErrorIs(t, sumErr, agent.ErrSummarizationFailed)
	assert.Contains(t, sumErr.Error(), "summarisation model call:")
}

func TestSummarization_ErrSummarizationEmpty(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 200,
			EvalTokens:   100,
		},
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "second"}}},
			PromptTokens: 600,
			EvalTokens:   100,
		},
		{Content: "   ", PromptTokens: 100, EvalTokens: 50},
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
			PromptTokens: 100,
			EvalTokens:   50,
		},
	}

	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, captureH := testfakes.NewCaptureLogger()
	deps := buildDeps()
	deps.Logger = logger

	budget := minBudget()
	budget.MaxContextTokens = 800

	cfg := agent.RunConfig{
		Task:                          "test task",
		SystemPrompt:                  prompt.SystemPrompt,
		Budget:                        budget,
		Logger:                        logger,
		Out:                           io.Discard,
		ContextSummarizationThreshold: 0.8,
	}

	_, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)

	var sumErr error
	for _, rec := range captureH.Records() {
		if rec.Message == "failed to summarise history; proceeding without compression" {
			sumErr = rec.Attrs["error"].(error)
		}
	}
	require.Error(t, sumErr)
	require.ErrorIs(t, sumErr, agent.ErrSummarizationEmpty)
	assert.Equal(t, "summarisation returned empty text", sumErr.Error())
}

// Ensure context.Canceled checks remain unaffected by sentinel wrapping.
func TestSummarization_ContextCanceledNotSummarizationFailed(t *testing.T) {
	err := context.Canceled
	require.NotErrorIs(t, err, agent.ErrSummarizationFailed)
	require.ErrorIs(t, err, context.Canceled)
}
