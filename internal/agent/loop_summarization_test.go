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
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/prompt"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
)

func setupFakeClient(t *testing.T, turns []testfakes.OllamaTurn) (*ollama.Client, tools.Deps, *testfakes.CaptureHandler) {
	t.Helper()
	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, captureH := testfakes.NewCaptureLogger()
	deps := buildDeps()
	deps.Logger = logger
	deps.RunID = "test-run-123"

	return client, deps, captureH
}

func setupSummarizationTest(t *testing.T) (*ollama.Client, *tools.Registry, tools.Deps, guard.BudgetConfig, *testfakes.CaptureHandler) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	// 1. Program the Ollama turns
	turns := []testfakes.OllamaTurn{
		// Main Turn 1: Call echo tool. PromptTokens=200, EvalTokens=100 -> ContextToks=300
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first " + strings.Repeat("a", 300)}}},
			PromptTokens: 200,
			EvalTokens:   100,
		},
		// Main Turn 2: Call echo tool. PromptTokens=600, EvalTokens=100 -> ActiveContextSize=700 (crosses 640 threshold)
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "second"}}},
			PromptTokens: 600,
			EvalTokens:   100,
		},
		// Summarization Turn: Return a summary. PromptTokens=700, EvalTokens=50.
		// After summarisation the message list is replaced and ActiveContextSize is
		// reset to 0 (unknown until the next real LLM call via AddTokens).
		{
			Content:      "Summary: ok",
			PromptTokens: 700,
			EvalTokens:   50,
		},
		// Main Turn 3: Call final_report. PromptTokens=100, EvalTokens=50
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
			PromptTokens: 100,
			EvalTokens:   50,
		},
	}

	client, deps, captureH := setupFakeClient(t, turns)

	budget := minBudget()
	budget.MaxContextTokens = 800

	return client, reg, deps, budget, captureH
}

func TestLoop_ContextSummarizationFlow(t *testing.T) {
	client, reg, deps, budget, captureH := setupSummarizationTest(t)

	var out bytes.Buffer
	cfg := agent.RunConfig{
		Task:                          "test task",
		SystemPrompt:                  prompt.SystemPrompt,
		Budget:                        budget,
		Logger:                        deps.Logger,
		Out:                           &out,
		ContextSummarizationThreshold: 0.8,
		NoContextSummarization:        false,
	}

	// 2. Run the agent
	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)

	// Print captured log records
	t.Log("CAPTURED LOGS:")
	for _, rec := range captureH.Records() {
		t.Logf("[%s] %s %v", rec.Level, rec.Message, rec.Attrs)
	}

	require.NoError(t, runErr)
	require.Equal(t, agent.StatusNoFindings, report.Status)

	// 3. Verify turn progress output format and comma formatting
	output := out.String()
	require.Contains(t, output, "[turn 1/10 | 0 / 800 tokens]")
	require.Contains(t, output, "[turn 2/10 | 431 / 800 tokens]")
	require.Contains(t, output, "[turn 3/10 | 731 / 800 tokens]")
	require.Contains(t, output, "[turn 3/10 | summarising history...]")

	// 4. Assert that the context summarisation audit event was emitted
	auditor := deps.Audit.(*testfakes.CaptureAudit)
	require.NotEmpty(t, auditor.Events)
	var foundSummarisation bool
	for _, ev := range auditor.Events {
		if ev.Action == "context_summarisation" {
			foundSummarisation = true
			require.Equal(t, "ok", ev.Outcome)
			require.Equal(t, "test-run-123", ev.RunID)
			require.Equal(t, "test", ev.Cluster)
		}
	}
	require.True(t, foundSummarisation, "Should have emitted a context_summarisation audit event")
}

func TestLoop_NoContextSummarizationFlag(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	// ContextToks exceeds MaxContextTokens (700 > 600) but summarization is disabled.
	// It should directly trigger budget_exhausted.
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 400,
			EvalTokens:   300,
		},
	}

	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, _ := testfakes.NewCaptureLogger()
	deps := buildDeps()
	deps.Logger = logger

	budget := minBudget()
	budget.MaxContextTokens = 600

	cfg := agent.RunConfig{
		Task:                          "test task",
		SystemPrompt:                  prompt.SystemPrompt,
		Budget:                        budget,
		Logger:                        logger,
		Out:                           io.Discard,
		ContextSummarizationThreshold: 0.8,
		NoContextSummarization:        true, // summarization disabled!
	}

	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
	require.Contains(t, report.Summary, "context tokens")
}

// TestLoop_NoContextSummarization_PreCallContextExhaustion drives the pre-call
// context-token guard in checkPreCallBudget. With summarization disabled, turn 1
// reports tiny token usage (so AddTokens keeps the active context low) but
// echoes a large blob; the next iteration's estimateActiveContextSize counts the
// appended tool output and pushes the active context over MaxContextTokens, which
// must force-close the run before any further model call.
func TestLoop_NoContextSummarization_PreCallContextExhaustion(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{
			ToolCalls: []testfakes.OllamaToolCall{
				{Name: "echo", Arguments: map[string]any{"blob": strings.Repeat("x", 30000)}},
			},
			PromptTokens: 5,
			EvalTokens:   5,
		},
	}

	client, deps, _ := setupFakeClient(t, turns)

	budget := minBudget()
	budget.MaxContextTokens = 1000

	cfg := agent.RunConfig{
		Task:                   "test task",
		SystemPrompt:           prompt.SystemPrompt,
		Budget:                 budget,
		Logger:                 deps.Logger,
		Out:                    io.Discard,
		NoContextSummarization: true,
	}

	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
	require.Contains(t, report.Summary, "context tokens")
}

func TestLoop_ContextSummarizationJSONOutput(t *testing.T) {
	client, reg, deps, budget, _ := setupSummarizationTest(t)

	var out bytes.Buffer
	cfg := agent.RunConfig{
		Task:                          "test task",
		SystemPrompt:                  prompt.SystemPrompt,
		Budget:                        budget,
		Logger:                        deps.Logger,
		Out:                           &out,
		ContextSummarizationThreshold: 0.8,
		NoContextSummarization:        false,
		JSONOutput:                    true, // JSON Output mode is active!
	}

	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusNoFindings, report.Status)

	// Since JSONOutput is true, out should remain completely clean
	require.Empty(t, out.String(), "Out should be empty under JSONOutput=true to avoid breaking parser consumers")
}

type summarizationTestParams struct {
	Turns            []testfakes.OllamaTurn
	Threshold        float64
	MaxIterations    int
	MaxContextTokens int
}

func runSummarizationTest(t *testing.T, params summarizationTestParams) (agent.FinalReport, *testfakes.CaptureHandler, error) {
	t.Helper()
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	client, deps, captureH := setupFakeClient(t, params.Turns)

	budget := minBudget()
	if params.MaxContextTokens > 0 {
		budget.MaxContextTokens = params.MaxContextTokens
	} else {
		budget.MaxContextTokens = 800
	}
	if params.MaxIterations > 0 {
		budget.MaxIterations = params.MaxIterations
	}

	cfg := agent.RunConfig{
		Task:                          "test task",
		SystemPrompt:                  prompt.SystemPrompt,
		Budget:                        budget,
		Logger:                        deps.Logger,
		Out:                           io.Discard,
		ContextSummarizationThreshold: params.Threshold,
		NoContextSummarization:        false,
	}

	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	return report, captureH, runErr
}

func assertSummarizationWarning(t *testing.T, params summarizationTestParams, expectedWarningSubstring string) {
	t.Helper()
	report, captureH, runErr := runSummarizationTest(t, params)
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusNoFindings, report.Status)

	var foundWarning bool
	for _, rec := range captureH.Records() {
		if rec.Message == "failed to summarise history; proceeding without compression" {
			foundWarning = true
			require.Contains(t, rec.Attrs["error"].(error).Error(), expectedWarningSubstring)
		}
	}
	require.True(t, foundWarning, "expected warning to contain: "+expectedWarningSubstring)
}

func TestLoop_Summarization_SingleAssistant(t *testing.T) {
	turns := []testfakes.OllamaTurn{
		// Turn 1: Uses 700 tokens, which exceeds 0.5 * 800 = 400 threshold.
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 400,
			EvalTokens:   300,
		},
		// Turn 2: Summarisation call since threshold exceeded (700 > 400).
		{
			Content:      "Summary: first echo call completed",
			PromptTokens: 700,
			EvalTokens:   50,
		},
		// Turn 3: Completes the run.
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
			PromptTokens: 100,
			EvalTokens:   50,
		},
	}

	report, captureH, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:     turns,
		Threshold: 0.5,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusNoFindings, report.Status)

	// Verify "context summarisation completed" debug log was written
	var foundSummarisation bool
	for _, rec := range captureH.Records() {
		if rec.Message == "context summarisation completed" {
			foundSummarisation = true
		}
	}
	require.True(t, foundSummarisation, "summarization should have triggered and completed on a single assistant message")
}

func TestLoop_Summarization_ChatError(t *testing.T) {
	// Only 2 turns programmed.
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

	report, captureH, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:     turns,
		Threshold: 0.8,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBlocked, report.Status)

	var foundWarning bool
	for _, rec := range captureH.Records() {
		if rec.Message == "failed to summarise history; proceeding without compression" {
			foundWarning = true
			require.Contains(t, rec.Attrs["error"].(error).Error(), "no more turns programmed")
		}
	}
	require.True(t, foundWarning, "expected warning about summarization client.Chat failure")
}

func TestLoop_Summarization_LargeSummaryCallDoesNotExhaustBudget(t *testing.T) {
	// Regression test for #189: the summarisation LLM call itself is large
	// (prompt+eval = 700+150 = 850 tokens, exceeding MaxContextTokens of 800).
	// Previously this pushed cumulative usage over the limit and aborted with
	// StatusBudgetExhausted before history was ever compressed. The
	// summarisation call must now be excluded from the context-budget limit so
	// compression completes and the run proceeds.
	turns := []testfakes.OllamaTurn{
		// Turn 1: Uses 700 tokens, exceeding the 0.5 * 800 = 400 threshold.
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 400,
			EvalTokens:   300,
		},
		// Summarization turn: prompt+eval = 700+150 = 850 tokens, exceeding
		// MaxContextTokens of 800, yet it must not abort the compression.
		{
			Content:      "Summary: first echo call completed",
			PromptTokens: 700,
			EvalTokens:   150,
		},
		// Turn 3: Completes the run after successful compression.
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
			PromptTokens: 100,
			EvalTokens:   50,
		},
	}

	report, captureH, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:     turns,
		Threshold: 0.5,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusNoFindings, report.Status)
	require.NotContains(t, report.Summary, "max context tokens")

	var foundSummarisation bool
	for _, rec := range captureH.Records() {
		if rec.Message == "context summarisation completed" {
			foundSummarisation = true
		}
	}
	require.True(t, foundSummarisation, "summarization should complete even when the summarisation call itself is large")
}

func TestLoop_Summarization_CompressedHistoryStillOverBudget(t *testing.T) {
	// Regression for PR #211 review: excluding the summarisation call from the
	// budget must not let an over-budget *compressed* history slip through. If
	// the resulting active context still exceeds MaxContextTokens (here the
	// summary's EvalCount of 900 alone exceeds the 800 limit), the run must
	// stop with StatusBudgetExhausted rather than proceeding to another call.
	turns := []testfakes.OllamaTurn{
		// Turn 1: Uses 700 tokens, exceeding the 0.5 * 800 = 400 threshold.
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 400,
			EvalTokens:   300,
		},
		// Summarization turn: EvalCount alone (900) exceeds MaxContextTokens of
		// 800, so the compressed active context cannot fit under the limit.
		{
			Content:      "Summary: first echo call completed",
			PromptTokens: 700,
			EvalTokens:   900,
		},
		// Turn 3 would complete the run, but must never be reached.
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
			PromptTokens: 100,
			EvalTokens:   50,
		},
	}

	report, _, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:     turns,
		Threshold: 0.5,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
	require.Contains(t, report.Summary, "after summarisation")
	require.Contains(t, report.Summary, "summary output")
}

func TestLoop_Summarization_EstimatedOverBudgetSkipsExtraCall(t *testing.T) {
	// Regression for issue #231: after summarisation, the EvalCount guard only
	// catches the summary *output* exceeding the budget. When the summary output
	// fits (EvalCount under the limit) but the *estimated* compressed active
	// context is still over budget, the loop must stop immediately rather than
	// issuing one more over-budget LLM call and relying on the next real
	// AddTokens accounting to recover.
	//
	// The estimate is character-based, so a summary whose text is enormous in
	// characters but whose programmed EvalCount is small reproduces exactly this
	// case: the EvalCount guard cannot fire, yet the estimated active context
	// lands far above MaxContextTokens.
	turns := []testfakes.OllamaTurn{
		// Turn 1: Uses 700 tokens, exceeding the 0.5 * 800 = 400 threshold.
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 400,
			EvalTokens:   300,
		},
		// Summarization turn: EvalCount (50) is well under MaxContextTokens, but
		// the summary text is huge in characters, so the estimated compressed
		// active context exceeds the 800-token limit.
		{
			Content:      strings.Repeat("x", 8000),
			PromptTokens: 700,
			EvalTokens:   50,
		},
		// Turn 3 would complete the run, but must never be reached — proving no
		// extra LLM round-trip is issued.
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

	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	logger, _ := testfakes.NewCaptureLogger()
	deps := buildDeps()
	deps.Logger = logger
	deps.RunID = "test-run-estimate-overshoot"

	budget := minBudget()
	budget.MaxContextTokens = 800

	cfg := agent.RunConfig{
		Task:                          "test task",
		SystemPrompt:                  prompt.SystemPrompt,
		Budget:                        budget,
		Logger:                        logger,
		Out:                           io.Discard,
		ContextSummarizationThreshold: 0.5,
		NoContextSummarization:        false,
	}

	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)

	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
	require.Contains(t, report.Summary, "still exceeded after summarisation")
	require.Contains(t, report.Summary, "estimated active")

	// Exactly two chat turns — the initial tool call and the summarisation call —
	// must have been consumed. A third turn would mean an extra over-budget LLM
	// round-trip, which is precisely what issue #231 asks us to avoid.
	require.Equal(t, 2, srv.TurnsConsumed(),
		"no extra LLM call must be issued after an estimated over-budget summarisation")
}

func TestLoop_Summarization_EmptySummary(t *testing.T) {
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
		// Summarization turn: returns an empty summary.
		{
			Content:      "   ",
			PromptTokens: 100,
			EvalTokens:   50,
		},
		// Turn 4: Completes the run.
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
			PromptTokens: 100,
			EvalTokens:   50,
		},
	}

	assertSummarizationWarning(t, summarizationTestParams{
		Turns:     turns,
		Threshold: 0.8,
	}, "summarisation returned empty text")
}

func baseRecoveryTurns() []testfakes.OllamaTurn {
	return []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 100,
			EvalTokens:   200,
		},
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "second"}}},
			PromptTokens: 300,
			EvalTokens:   300,
		},
		{
			Content:      "Summary.",
			PromptTokens: 300,
			EvalTokens:   50,
		},
	}
}

func TestLoop_ContextSummarizationRecovery(t *testing.T) {
	turns := append(baseRecoveryTurns(), testfakes.OllamaTurn{
		ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
		PromptTokens: 100,
		EvalTokens:   50,
	})

	report, captureH, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:            turns,
		Threshold:        0.8,
		MaxContextTokens: 500,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusNoFindings, report.Status)

	var foundRecoveryMsg, foundRetryMsg bool
	for _, rec := range captureH.Records() {
		if rec.Message == "context tokens exceeded; attempting history summarisation and retry" {
			foundRecoveryMsg = true
		}
		if rec.Message == "history summarised successfully; retrying agent turn" {
			foundRetryMsg = true
		}
	}
	require.True(t, foundRecoveryMsg, "expected log message about attempting recovery")
	require.True(t, foundRetryMsg, "expected log message about retrying agent turn")
}

func TestLoop_ContextSummarizationRecovery_NoHistory(t *testing.T) {
	// budget.MaxContextTokens = 100
	// Turn 1: Call echo. Prompt=150, Eval=50 -> 200 (exceeds limit on first turn!)
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 150,
			EvalTokens:   50,
		},
	}

	report, captureH, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:            turns,
		Threshold:        0.8,
		MaxContextTokens: 100,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)

	var foundNoHistoryMsg bool
	for _, rec := range captureH.Records() {
		if rec.Message == "no history available to summarize for recovery" {
			foundNoHistoryMsg = true
		}
	}
	require.True(t, foundNoHistoryMsg, "expected warning log about no history available for recovery")
}

func TestLoop_ContextSummarizationRecovery_SummarizationError(t *testing.T) {
	// Program only 2 turns. The 3rd Chat call (summarization) will fail.
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 100,
			EvalTokens:   200,
		},
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "second"}}},
			PromptTokens: 300,
			EvalTokens:   300,
		},
	}

	report, captureH, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:            turns,
		Threshold:        0.8,
		MaxContextTokens: 500,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)

	var foundSumErrorMsg bool
	for _, rec := range captureH.Records() {
		if rec.Message == "failed to summarise history during recovery" {
			foundSumErrorMsg = true
		}
	}
	require.True(t, foundSumErrorMsg, "expected warning log about failed history summarization during recovery")
}

func TestLoop_ContextSummarizationRecovery_ChatRetryError(t *testing.T) {
	report, captureH, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:            baseRecoveryTurns(),
		Threshold:        0.8,
		MaxContextTokens: 500,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBlocked, report.Status)

	var foundRetryErrorMsg bool
	for _, rec := range captureH.Records() {
		if rec.Message == "ollama chat error on retry" {
			foundRetryErrorMsg = true
		}
	}
	require.True(t, foundRetryErrorMsg, "expected error log about ollama chat error on retry")
}

func TestLoop_ContextSummarizationRecovery_AddTokensRetryError(t *testing.T) {
	turns := append(baseRecoveryTurns(), testfakes.OllamaTurn{
		ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
		PromptTokens: 400,
		EvalTokens:   200,
	})

	report, _, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:            turns,
		Threshold:        0.8,
		MaxContextTokens: 500,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
}

func handleMockChatRequest(
	ctx context.Context,
	w http.ResponseWriter,
	cancel func(),
	currentChat, cancelAtChatTurn int,
) bool {
	if currentChat == cancelAtChatTurn {
		cancel()
		<-ctx.Done()
		http.Error(w, "context canceled", http.StatusGatewayTimeout)
		return true
	}

	if currentChat == 1 || currentChat == 2 {
		argVal := "first"
		promptEval := 100
		eval := 200
		if currentChat == 2 {
			argVal = "second"
			promptEval = 300
			eval = 300
		}

		w.Header().Set("Content-Type", "application/x-ndjson")
		chunk := map[string]any{
			"model": "test-model",
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{
					{
						"function": map[string]any{
							"name":      "echo",
							"arguments": map[string]any{"arg": argVal},
						},
					},
				},
			},
		}
		b, _ := json.Marshal(chunk)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))

		done := map[string]any{
			"model":             "test-model",
			"done":              true,
			"prompt_eval_count": promptEval,
			"eval_count":        eval,
		}
		b, _ = json.Marshal(done)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))
		return true
	}
	if currentChat == 3 {
		w.Header().Set("Content-Type", "application/x-ndjson")
		chunk := map[string]any{
			"model": "test-model",
			"message": map[string]any{
				"role":    "assistant",
				"content": "Summary.",
			},
		}
		b, _ := json.Marshal(chunk)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))

		done := map[string]any{
			"model":             "test-model",
			"done":              true,
			"prompt_eval_count": 300,
			"eval_count":        50,
		}
		b, _ = json.Marshal(done)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))
		return true
	}
	return false
}

func runCancellationTest(t *testing.T, cancelAtChatTurn int) {
	t.Helper()
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var chatCount int
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Logf("SERVER RECEIVED REQUEST: %s %s", r.Method, r.URL.Path)
		if r.URL.Path == "/api/version" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
			return
		}

		if r.URL.Path == "/api/chat" {
			mu.Lock()
			chatCount++
			currentChat := chatCount
			mu.Unlock()
			t.Logf("API_CHAT CALL: currentChat=%d", currentChat)

			if handleMockChatRequest(ctx, w, cancel, currentChat, cancelAtChatTurn) {
				return
			}
		}
		t.Logf("UNEXPECTED REQUEST: %s", r.URL.Path)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}))
	defer server.Close()

	t.Setenv("OLLAMA_HOST", server.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, _ := testfakes.NewCaptureLogger()
	deps := buildDeps()
	deps.Logger = logger

	budget := minBudget()
	budget.MaxContextTokens = 500

	cfg := agent.RunConfig{
		Task:                          "test task",
		SystemPrompt:                  prompt.SystemPrompt,
		Budget:                        budget,
		Logger:                        deps.Logger,
		Out:                           io.Discard,
		ContextSummarizationThreshold: 0.8,
		NoContextSummarization:        false,
	}

	report, runErr := agent.Run(ctx, cfg, client, reg, deps)
	t.Logf("CANCELLATION TEST (cancelAt=%d) REPORT: %+v, ERROR: %v", cancelAtChatTurn, report, runErr)
	require.ErrorIs(t, runErr, context.Canceled)
}

func TestLoop_ContextSummarizationRecovery_SummarizationCancel(t *testing.T) {
	runCancellationTest(t, 3)
}

func TestLoop_ContextSummarizationRecovery_RetryChatCancel(t *testing.T) {
	runCancellationTest(t, 4)
}

func TestLoop_ContextSummarizationRecovery_SummarizationIterationBudget(t *testing.T) {
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "first"}}},
			PromptTokens: 100,
			EvalTokens:   200,
		},
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"arg": "second"}}},
			PromptTokens: 300,
			EvalTokens:   300,
		},
	}

	report, _, runErr := runSummarizationTest(t, summarizationTestParams{
		Turns:            turns,
		Threshold:        0.8,
		MaxContextTokens: 500,
		MaxIterations:    2,
	})
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
	require.Contains(t, report.Summary, "max iterations (2) reached")
}

func TestLoop_DefaultOutIsStderr(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}
	client, deps, _ := setupFakeClient(t, turns)

	stdoutR, stdoutW, err := os.Pipe()
	require.NoError(t, err)
	stderrR, stderrW, err := os.Pipe()
	require.NoError(t, err)

	origStdout, origStderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdoutW, stderrW
	t.Cleanup(func() {
		os.Stdout, os.Stderr = origStdout, origStderr
	})

	var stdoutBuf, stderrBuf bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&stdoutBuf, stdoutR)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&stderrBuf, stderrR)
	}()

	cfg := agent.RunConfig{
		Task:         "test default progress stream",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       minBudget(),
		Logger:       deps.Logger,
		// Out intentionally nil to verify default is os.Stderr.
	}
	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)

	require.NoError(t, stdoutW.Close())
	require.NoError(t, stderrW.Close())
	os.Stdout, os.Stderr = origStdout, origStderr
	wg.Wait()
	require.NoError(t, stdoutR.Close())
	require.NoError(t, stderrR.Close())

	require.NoError(t, runErr)
	require.Equal(t, agent.StatusNoFindings, report.Status)
	require.NotContains(t, stdoutBuf.String(), "[turn ")
	require.Contains(t, stderrBuf.String(), "[turn 1/")
}
