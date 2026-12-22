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
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/prompt"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
)

func buildDeps() tools.Deps {
	logger, _ := testfakes.NewCaptureLogger()
	return tools.Deps{
		Kube:    k8sfake.NewSimpleClientset(),
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test", Region: "us-east-1", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024, MaxLogBytes: 64 * 1024, MaxItems: 50},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
		Audit:   &testfakes.CaptureAudit{},
		Logger:  logger,
	}
}

func minBudget() guard.BudgetConfig {
	cfg := guard.DefaultBudget()
	cfg.MaxIterations = 10
	cfg.MaxToolCalls = 20
	return cfg
}

type stubTool struct {
	name     string
	validate func(json.RawMessage) (any, *tools.Envelope)
	execute  func(context.Context, any, tools.Deps) (tools.Envelope, error)
}

func (s stubTool) Name() string            { return s.name }
func (s stubTool) Description() string     { return s.name }
func (s stubTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (s stubTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	if s.validate != nil {
		return s.validate(raw)
	}
	return raw, nil
}

func (s stubTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if s.execute == nil {
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "done"}, nil
	}
	return s.execute(ctx, args, deps)
}

func newEchoTool(name string) stubTool {
	return stubTool{
		name: name,
		execute: func(_ context.Context, args any, _ tools.Deps) (tools.Envelope, error) {
			raw := args.(json.RawMessage)
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "echo", Data: raw}, nil
		},
	}
}

var (
	panicTool = stubTool{
		name: "panic_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			panic("simulated bug")
		},
	}
	ctxPanicTool = stubTool{
		name: "ctx_panic_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			panic(context.Canceled)
		},
	}
	longPanicTool = stubTool{
		name: "long_panic_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			panic(strings.Repeat("x", 150))
		},
	}
	panicNilTool = stubTool{
		name: "panic_nil_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			panic(nil)
		},
	}
	validatePanicTool = stubTool{
		name: "validate_panic_tool",
		validate: func(_ json.RawMessage) (any, *tools.Envelope) {
			panic("validate panic")
		},
	}
)

func goodFinalReport() map[string]any {
	return map[string]any{
		"status":        "no_findings",
		"summary":       "All clear",
		"next_action":   "none",
		"confidence":    "high",
		"evidence":      []any{},
		"actions_taken": []any{},
	}
}

func assertToolOutcome(t *testing.T, recs []testfakes.LogRecord, toolName string, want tools.Outcome) {
	t.Helper()
	var found bool
	for _, rec := range recs {
		if rec.Message == "tool executed" && rec.Attrs["tool_name"] == toolName {
			require.Equal(t, want, rec.Attrs["outcome"])
			found = true
		}
	}
	require.True(t, found, "expected 'tool executed' log entry for %s", toolName)
}

func assertPanicLogged(t *testing.T, recs []testfakes.LogRecord) {
	t.Helper()
	for _, rec := range recs {
		if rec.Message == "tool panicked" {
			return
		}
	}
	t.Error("expected at least one 'tool panicked' log entry")
}

func runLoop(
	t *testing.T,
	turns []testfakes.OllamaTurn,
	reg *tools.Registry,
	deps tools.Deps,
	budget guard.BudgetConfig,
) (agent.FinalReport, error) {
	t.Helper()
	report, _, err := runLoopCapture(t, turns, reg, deps, budget)
	return report, err
}

func runLoopCapture(
	t *testing.T,
	turns []testfakes.OllamaTurn,
	reg *tools.Registry,
	deps tools.Deps,
	budget guard.BudgetConfig,
) (agent.FinalReport, *testfakes.CaptureHandler, error) {
	t.Helper()
	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, captureH := testfakes.NewCaptureLogger()
	deps.Logger = logger
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       budget,
		Logger:       logger,
	}
	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	return report, captureH, runErr
}

func TestLoop_DirectFinalReport(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
	require.Equal(t, "All clear", report.Summary)
}

func TestLoop_MultiToolThenFinalReport(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"x": 1}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_NoToolCallsExhaustsBudget(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	plainTextTurns := make([]testfakes.OllamaTurn, 15)
	for i := range plainTextTurns {
		plainTextTurns[i] = testfakes.OllamaTurn{Content: "everything looks fine"}
	}

	budget := minBudget()
	budget.MaxIterations = 3

	report, err := runLoop(t, plainTextTurns, reg, buildDeps(), budget)
	require.NoError(t, err)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
}

func TestLoop_FinalReportNotAlone_ForceClose(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	notAlone := testfakes.OllamaTurn{
		ToolCalls: []testfakes.OllamaToolCall{
			{Name: "echo", Arguments: map[string]any{}},
			{Name: "final_report", Arguments: goodFinalReport()},
		},
	}

	report, err := runLoop(t, []testfakes.OllamaTurn{notAlone, notAlone, notAlone}, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusInconclusive, report.Status)
}

func TestLoop_FinalReportNotAlone_ThenCorrect(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "echo", Arguments: map[string]any{}},
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_SchemaRetry_ThenOK(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "final_report", Arguments: map[string]any{
				"status": "no_findings", "summary": "ok",
				"next_action": "done", "confidence": "ultra",
			}},
		}},
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}

// TestLoop_SchemaRetry_StillInvalid_ForceCloses covers the force-close branch of
// retryFinalSchema: when the model returns an invalid final_report schema a
// second time (after the retry nudge), the run closes as inconclusive instead of
// looping forever.
func TestLoop_SchemaRetry_StillInvalid_ForceCloses(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	invalid := testfakes.OllamaTurn{ToolCalls: []testfakes.OllamaToolCall{
		{Name: "final_report", Arguments: map[string]any{
			"status": "no_findings", "summary": "ok",
			"next_action": "done", "confidence": "ultra",
		}},
	}}

	report, err := runLoop(t, []testfakes.OllamaTurn{invalid, invalid}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusInconclusive, report.Status)
	require.Contains(t, report.Summary, "schema invalid after retry")
}

func TestLoop_SplitRetryBudgets(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "echo", Arguments: map[string]any{}},
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "final_report", Arguments: map[string]any{
				"status": "no_findings", "summary": "ok",
				"next_action": "done", "confidence": "ultra",
			}},
		}},
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status,
		"independent retry budgets: hitting one mode should not exhaust the other")
}

func TestLoop_BudgetExhaustion(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	turns := make([]testfakes.OllamaTurn, 30)
	for i := range turns {
		turns[i] = testfakes.OllamaTurn{
			ToolCalls: []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"i": i}}},
		}
	}

	budget := minBudget()
	budget.MaxToolCalls = 3

	report, err := runLoop(t, turns, reg, buildDeps(), budget)
	require.NoError(t, err)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
}

func TestLoop_NudgeShortCircuitsWhenBudgetCritical(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	budget := guard.DefaultBudget()
	budget.MaxIterations = 1

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{Content: "I investigated but found nothing suspicious."},
	}, reg, buildDeps(), budget)

	require.NoError(t, err)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
	require.Contains(t, report.Summary, "investigated")
}

func TestLoop_NudgeShortCircuitsEmptyContent(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	budget := guard.DefaultBudget()
	budget.MaxIterations = 1

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{Content: ""},
	}, reg, buildDeps(), budget)

	require.NoError(t, err)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
	require.Equal(t, "Budget exhausted before final_report was called.", report.Summary)
}

func TestLoop_NudgeFiresWhenBudgetNonCritical(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	budget := guard.DefaultBudget()
	budget.MaxIterations = 2

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{Content: "I investigated the cluster."},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), budget)

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_UnknownToolEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "ghost_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_PanicToolReturnsErrorEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(panicTool)
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
	assertToolOutcome(t, captureH.Records(), "panic_tool", tools.OutcomeError)
}

func TestLoop_PanicWithContextCanceled_ReturnsError(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(ctxPanicTool)
	reg.Register(agent.FinalReportTool{})

	_, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "ctx_panic_tool", Arguments: map[string]any{}}}},
	}, reg, buildDeps(), minBudget())

	require.ErrorIs(t, err, context.Canceled)
}

func TestLoop_PanicToolLongMessage_ContinuesLoop(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(longPanicTool)
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "long_panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)

	recs := captureH.Records()
	assertPanicLogged(t, recs)
	for _, rec := range recs {
		if rec.Message == "tool panicked" {
			panicAttr, _ := rec.Attrs["panic"].(string)
			require.Len(t, panicAttr, 150, "panic value under log cap must be logged in full")
		}
		if rec.Message == "tool executed" && rec.Attrs["tool_name"] == "long_panic_tool" {
			summary, _ := rec.Attrs["summary"].(string)
			require.Contains(t, summary, "(type: string)", "summary must include the panic value type")
			require.NotContains(t, summary, strings.Repeat("x", 150), "summary must not contain the raw panic payload")
			require.LessOrEqual(t, utf8.RuneCountInString(summary), agent.MaxPanicSummaryLen,
				"panic summary must not exceed the declared cap")
		}
	}
	assertToolOutcome(t, recs, "long_panic_tool", tools.OutcomeError)
}

func TestLoop_PanicToolNilLogger_UsesDefault(t *testing.T) {
	defaultCapture, captureH := testfakes.NewCaptureLogger()
	orig := slog.Default()
	slog.SetDefault(defaultCapture)
	t.Cleanup(func() { slog.SetDefault(orig) })

	deps := buildDeps()
	deps.Logger = nil

	reg := tools.NewRegistry()
	reg.Register(panicTool)
	reg.Register(agent.FinalReportTool{})

	srv := testfakes.NewFakeOllamaServer(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	})
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	cfgLogger, _ := testfakes.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       minBudget(),
		Logger:       cfgLogger,
	}
	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)
	require.Equal(t, agent.StatusNoFindings, report.Status)

	assertPanicLogged(t, captureH.Records())
}

func TestLoop_PanicNilReturnsErrorEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(panicNilTool)
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "panic_nil_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
	assertToolOutcome(t, captureH.Records(), "panic_nil_tool", tools.OutcomeError)
}

func TestLoop_ValidatePanicReturnsErrorEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(validatePanicTool)
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "validate_panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_LogToolBodies_EmitsDebugEntries(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	srv := testfakes.NewFakeOllamaServer(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"x": "1"}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	})
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, capture := testfakes.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:          "test task",
		SystemPrompt:  prompt.SystemPrompt,
		Budget:        minBudget(),
		Logger:        logger,
		LogToolBodies: true,
	}
	deps := buildDeps()
	deps.Logger = logger
	_, err = agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, err)

	var inputSeen, outputSeen bool
	for _, r := range capture.Records() {
		if r.Message == "tool input" {
			inputSeen = true
		}
		if r.Message == "tool output" {
			outputSeen = true
		}
	}
	require.True(t, inputSeen, "expected 'tool input' debug log entry")
	require.True(t, outputSeen, "expected 'tool output' debug log entry")
}

func TestLoop_ToolExecutedSummaryTruncation(t *testing.T) {
	reg := tools.NewRegistry()

	longSummaryTool := stubTool{
		name: "long_summary_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome: tools.OutcomeOK,
				Summary: "password=s3cr3tP@ss " + strings.Repeat("A", 600),
			}, nil
		},
	}
	reg.Register(longSummaryTool)
	reg.Register(agent.FinalReportTool{})

	srv := testfakes.NewFakeOllamaServer(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "long_summary_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	})
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, capture := testfakes.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       minBudget(),
		Logger:       logger,
	}
	deps := buildDeps()
	deps.Logger = logger
	_, err = agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, err)

	var found bool
	for _, rec := range capture.Records() {
		if rec.Message == "tool executed" && rec.Attrs["tool_name"] == "long_summary_tool" {
			summary, ok := rec.Attrs["summary"].(string)
			require.True(t, ok)
			// Verify that the secret was scrubbed
			require.Contains(t, summary, "password=[REDACTED]")
			require.NotContains(t, summary, "s3cr3tP@ss")
			// Verify truncation
			require.Contains(t, summary, "bytes truncated")
			require.Contains(t, summary, "…")
			found = true
		}
	}
	require.True(t, found, "expected 'tool executed' log entry for long_summary_tool")
}

func slowStubTool(name string, delay time.Duration, summary string) stubTool {
	return stubTool{
		name: name,
		execute: func(ctx context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			select {
			case <-time.After(delay):
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: summary}, nil
			case <-ctx.Done():
				return tools.Envelope{}, ctx.Err()
			}
		},
	}
}

// TestLoop_ParallelToolBatch verifies independent tool calls in one turn run
// concurrently rather than sequentially.
func TestLoop_ParallelToolBatch(t *testing.T) {
	// Prove concurrency with a start barrier rather than a wall-clock budget.
	// The previous version asserted elapsed < 450ms for 3x150ms tools plus two
	// fake-LLM round trips, which a loaded runner can blow through with no real
	// bug. Here each tool blocks until all three have started: if the batch ran
	// sequentially the first tool would never be released, so the barrier times
	// out and the run fails with a specific message instead of a flaky duration.
	const (
		toolCount      = 3
		barrierTimeout = 10 * time.Second
	)

	var (
		mu         sync.Mutex
		started    int
		allStarted = make(chan struct{})
	)
	waitForAll := func(ctx context.Context) error {
		mu.Lock()
		started++
		if started == toolCount {
			close(allStarted)
		}
		mu.Unlock()

		select {
		case <-allStarted:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(barrierTimeout):
			return errors.New("tool batch did not run concurrently: timed out waiting for all tools to start")
		}
	}

	reg := tools.NewRegistry()
	for i := range toolCount {
		idx := i
		reg.Register(stubTool{
			name: fmt.Sprintf("slow_%d", idx),
			execute: func(ctx context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				if err := waitForAll(ctx); err != nil {
					return tools.Envelope{}, err
				}
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: fmt.Sprintf("done-%d", idx)}, nil
			},
		})
	}
	reg.Register(agent.FinalReportTool{})

	toolCalls := make([]testfakes.OllamaToolCall, toolCount)
	for i := range toolCount {
		toolCalls[i] = testfakes.OllamaToolCall{Name: fmt.Sprintf("slow_%d", i), Arguments: map[string]any{}}
	}

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: toolCalls},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)

	select {
	case <-allStarted:
	default:
		t.Fatal("tools did not all start: the batch was not executed concurrently")
	}
}

// TestLoop_ParallelToolBatch_PreservesOrder verifies tool results are recorded
// in the same order as the model's tool_calls list.
func TestLoop_ParallelToolBatch_PreservesOrder(t *testing.T) {
	// Force completion order to be the exact reverse of call order, then assert
	// results are still recorded in call order. The previous version relied on a
	// 50/100/150ms stagger, which scheduler jitter can reorder — masking an
	// ordering bug. Chaining each tool on the next one's completion makes the
	// reversal deterministic, and also proves the batch is concurrent: tool 0
	// cannot finish until tool 2 has, which is impossible if they run serially.
	const (
		toolCount = 3
		chainWait = 10 * time.Second
	)

	finished := make([]chan struct{}, toolCount)
	for i := range finished {
		finished[i] = make(chan struct{})
	}

	reg := tools.NewRegistry()
	for i := range toolCount {
		idx := i
		reg.Register(stubTool{
			name: fmt.Sprintf("order_%d", idx),
			execute: func(ctx context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				if idx+1 < toolCount {
					select {
					case <-finished[idx+1]:
					case <-ctx.Done():
						return tools.Envelope{}, ctx.Err()
					case <-time.After(chainWait):
						return tools.Envelope{}, fmt.Errorf(
							"tool order_%d timed out waiting for order_%d: batch is not concurrent", idx, idx+1)
					}
				}
				close(finished[idx])
				return tools.Envelope{
					Outcome: tools.OutcomeOK,
					Summary: fmt.Sprintf("result-%d", idx),
					Data:    json.RawMessage(fmt.Sprintf(`{"idx":%d}`, idx)),
				}, nil
			},
		})
	}
	reg.Register(agent.FinalReportTool{})

	toolCalls := []testfakes.OllamaToolCall{
		{Name: "order_0", Arguments: map[string]any{}},
		{Name: "order_1", Arguments: map[string]any{}},
		{Name: "order_2", Arguments: map[string]any{}},
	}

	_, capture, err := runLoopCapture(t, []testfakes.OllamaTurn{
		{ToolCalls: toolCalls},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())
	require.NoError(t, err)

	var summaries []string
	for _, rec := range capture.Records() {
		if rec.Message == "tool executed" && strings.HasPrefix(rec.Attrs["tool_name"].(string), "order_") {
			summaries = append(summaries, rec.Attrs["summary"].(string))
		}
	}
	require.Len(t, summaries, toolCount)
	require.Equal(t, []string{"result-0", "result-1", "result-2"}, summaries,
		"results must be recorded in call order even though completion order was reversed")
}

// TestLoop_ParallelToolBatch_ContextErrorAborts verifies a context error from
// one tool in a multi-tool batch aborts the run instead of continuing.
func TestLoop_ParallelToolBatch_ContextErrorAborts(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(slowStubTool("slow_ok", 200*time.Millisecond, "ok"))
	reg.Register(stubTool{
		name: "ctx_fail",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{}, context.Canceled
		},
	})
	reg.Register(agent.FinalReportTool{})

	_, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "slow_ok", Arguments: map[string]any{}},
			{Name: "ctx_fail", Arguments: map[string]any{}},
		}},
	}, reg, buildDeps(), minBudget())
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
}

// TestLoop_ParallelToolBatch_BudgetExhausted verifies concurrent tool starts
// still respect the tool-call budget atomically.
func TestLoop_ParallelToolBatch_BudgetExhausted(t *testing.T) {
	reg := tools.NewRegistry()
	for i := range 3 {
		reg.Register(newEchoTool(fmt.Sprintf("echo_%d", i)))
	}
	reg.Register(agent.FinalReportTool{})

	budget := minBudget()
	budget.MaxToolCalls = 2

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "echo_0", Arguments: map[string]any{}},
			{Name: "echo_1", Arguments: map[string]any{}},
			{Name: "echo_2", Arguments: map[string]any{}},
		}},
	}, reg, buildDeps(), budget)
	require.NoError(t, err)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
}

func TestLoop_MultiChunkIncrementalToolDispatch(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	var turn int
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"capabilities":["tools"]}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		flush := func() {
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		switch turn {
		case 0:
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","content":"checking"}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{}}}]}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{"msg":"hi"}}}]}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":5,"eval_count":3}` + "\n"))
		default:
			b, _ := json.Marshal(map[string]any{
				"model": "test-model",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"function": map[string]any{
							"name":      "final_report",
							"arguments": goodFinalReport(),
						},
					}},
				},
			})
			_, _ = w.Write(b)
			_, _ = w.Write([]byte("\n"))
			done, _ := json.Marshal(map[string]any{
				"model": "test-model", "done": true, "prompt_eval_count": 5, "eval_count": 3,
			})
			_, _ = w.Write(done)
			_, _ = w.Write([]byte("\n"))
		}
		turn++
		flush()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)
	deps := buildDeps()
	logger, _ := testfakes.NewCaptureLogger()
	deps.Logger = logger
	report, err := agent.Run(context.Background(), agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       minBudget(),
		Logger:       logger,
	}, client, reg, deps)
	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_IncrementalFinalReportNotAlone_RetriesWithOnlyFinal(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	var turn int
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"capabilities":["tools"]}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		flush := func() {
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		switch turn {
		case 0:
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","content":"checking"}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{}}}]}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{"msg":"hi"}}}]}}` + "\n"))
			flush()
			finalChunk, _ := json.Marshal(map[string]any{
				"model": "test-model",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"function": map[string]any{
							"name":      "final_report",
							"arguments": goodFinalReport(),
						},
					}},
				},
			})
			_, _ = w.Write(finalChunk)
			_, _ = w.Write([]byte("\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":5,"eval_count":3}` + "\n"))
		default:
			b, _ := json.Marshal(map[string]any{
				"model": "test-model",
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"function": map[string]any{
							"name":      "final_report",
							"arguments": goodFinalReport(),
						},
					}},
				},
			})
			_, _ = w.Write(b)
			_, _ = w.Write([]byte("\n"))
			done, _ := json.Marshal(map[string]any{
				"model": "test-model", "done": true, "prompt_eval_count": 5, "eval_count": 3,
			})
			_, _ = w.Write(done)
			_, _ = w.Write([]byte("\n"))
		}
		turn++
		flush()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)
	deps := buildDeps()
	logger, _ := testfakes.NewCaptureLogger()
	deps.Logger = logger
	report, err := agent.Run(context.Background(), agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       minBudget(),
		Logger:       logger,
	}, client, reg, deps)
	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}

func TestLoop_MultiChunkIncrementalBudgetTerminal(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))

	var turns atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"capabilities":["tools"]}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		flush := func() {
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		if turns.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","content":"checking"}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{}}}]}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{"msg":"hi"}}}]}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":1,"name":"echo","arguments":{"msg":"second"}}}]}}` + "\n"))
			flush()
			_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":5,"eval_count":3}` + "\n"))
		} else {
			_, _ = w.Write([]byte(`{"model":"test-model","done":true}` + "\n"))
		}
		flush()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)
	deps := buildDeps()
	logger, _ := testfakes.NewCaptureLogger()
	deps.Logger = logger
	budget := minBudget()
	budget.MaxToolCalls = 1
	report, err := agent.Run(context.Background(), agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       budget,
		Logger:       logger,
	}, client, reg, deps)
	require.NoError(t, err)
	require.Equal(t, agent.StatusBudgetExhausted, report.Status)
	require.Contains(t, report.Summary, "max tool calls")
	require.Equal(t, int32(1), turns.Load())
}

// TestLoop_Prewarm verifies that the pre-warm Chat call is made asynchronously,
// can be cancelled, and functions correctly with or without the flag.
func TestLoop_Prewarm(t *testing.T) {
	var prewarmCalls int32
	var realCalls int32
	var prewarmCancelled int32

	// The pre-warm request races the real request: agent.Run only gives the
	// pre-warm goroutine a short head start before proceeding, and cancels it
	// once the run finishes. On a loaded machine the pre-warm request can be
	// cancelled before it ever reaches this server, which used to make the
	// "pre-warm was triggered" assertions flaky. The gate below removes the
	// race: when a sub-case expects a pre-warm, the real request handler waits
	// for the pre-warm request to arrive before responding, so the run cannot
	// complete (and therefore cannot cancel the pre-warm) beforehand.
	var gateMu sync.Mutex
	var prewarmSeen chan struct{} // non-nil only while a pre-warm is expected

	armPrewarmGate := func(expected bool) {
		gateMu.Lock()
		defer gateMu.Unlock()
		if expected {
			prewarmSeen = make(chan struct{})
		} else {
			prewarmSeen = nil
		}
	}
	signalPrewarmSeen := func() {
		gateMu.Lock()
		defer gateMu.Unlock()
		select {
		case <-prewarmSeen: // already closed
		default:
			if prewarmSeen != nil {
				close(prewarmSeen)
			}
		}
	}
	awaitPrewarmSeen := func() {
		gateMu.Lock()
		ch := prewarmSeen
		gateMu.Unlock()
		if ch == nil {
			return
		}
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			// Give up rather than hang; the sub-case assertions report the failure.
		}
	}

	var prewarmWg sync.WaitGroup
	releasePrewarm := make(chan struct{})
	var releaseOnce sync.Once
	closeRelease := func() {
		releaseOnce.Do(func() { close(releasePrewarm) })
	}

	hasLogMessage := func(h *testfakes.CaptureHandler, want string) bool {
		for _, rec := range h.Records() {
			if rec.Message == want {
				return true
			}
		}
		return false
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models": []}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"capabilities": ["tools"]}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		isPrewarm := false
		systemPrompt := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				systemPrompt = m.Content
			}
			if m.Role == "user" && m.Content == "acknowledge" {
				isPrewarm = true
			}
		}

		w.Header().Set("Content-Type", "application/x-ndjson")
		if isPrewarm {
			prewarmWg.Add(1)
			defer prewarmWg.Done()
			atomic.AddInt32(&prewarmCalls, 1)
			signalPrewarmSeen()
			if systemPrompt == "fail" {
				http.Error(w, "simulated prewarm error", http.StatusInternalServerError)
				return
			}
			if systemPrompt == "success" {
				_, _ = w.Write([]byte("{\"message\":{\"role\":\"assistant\",\"content\":\"acknowledged\"}}\n"))
				_, _ = w.Write([]byte("{\"done\":true}\n"))
				return
			}
			// Block deterministically until the run cancels the pre-warm request
			// (or test cleanup releases the handler if the test exits early).
			select {
			case <-r.Context().Done():
				atomic.AddInt32(&prewarmCancelled, 1)
			case <-releasePrewarm:
			}
			return
		}

		awaitPrewarmSeen()
		atomic.AddInt32(&realCalls, 1)
		// Return final report
		finalTurn := map[string]any{
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{
					map[string]any{
						"function": map[string]any{
							"name": "final_report",
							"arguments": map[string]any{
								"status":        "no_findings",
								"summary":       "All clear",
								"next_action":   "none",
								"confidence":    "high",
								"evidence":      []any{},
								"actions_taken": []any{},
							},
						},
					},
				},
			},
		}
		b, _ := json.Marshal(finalTurn)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))
		_, _ = w.Write([]byte("{\"done\":true}\n"))
	})

	srv := httptest.NewServer(mux)
	// Register cleanups so releasePrewarm closes (LIFO) before srv.Close waits
	// for any active handlers to return.
	t.Cleanup(srv.Close)
	t.Cleanup(closeRelease)

	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	resetSubcase := func(expectPrewarm bool) {
		prewarmWg.Wait()
		atomic.StoreInt32(&prewarmCalls, 0)
		atomic.StoreInt32(&realCalls, 0)
		atomic.StoreInt32(&prewarmCancelled, 0)
		armPrewarmGate(expectPrewarm)
	}

	// Test case 1: Prewarm enabled - Cancellation path
	{
		resetSubcase(true)

		cfg := agent.RunConfig{
			Task:         "test task",
			SystemPrompt: "test system prompt",
			Budget:       minBudget(),
			Prewarm:      true,
		}

		report, err := agent.Run(context.Background(), cfg, client, reg, buildDeps())
		require.NoError(t, err)
		require.Equal(t, agent.StatusNoFindings, report.Status)

		// Prewarm must have been triggered and cancelled. The handler observes
		// the cancellation on its own goroutine, so poll instead of reading the
		// counter once immediately after Run returns.
		require.GreaterOrEqual(t, atomic.LoadInt32(&prewarmCalls), int32(1))
		require.Eventually(t, func() bool {
			return atomic.LoadInt32(&prewarmCancelled) >= int32(1)
		}, 10*time.Second, 5*time.Millisecond, "pre-warm request was not cancelled")
		// Wait for the active pre-warm handler to exit before asserting final state.
		prewarmWg.Wait()
		// Real call must have been made
		require.Equal(t, int32(1), atomic.LoadInt32(&realCalls))
	}

	// Test case 2: Prewarm enabled - Success path
	{
		resetSubcase(true)
		logger, captureH := testfakes.NewCaptureLogger()

		cfg := agent.RunConfig{
			Task:         "test task",
			SystemPrompt: "success",
			Budget:       minBudget(),
			Prewarm:      true,
			Logger:       logger,
		}

		report, err := agent.Run(context.Background(), cfg, client, reg, buildDeps())
		require.NoError(t, err)
		require.Equal(t, agent.StatusNoFindings, report.Status)

		// Prewarm must have been triggered and completed successfully without cancellation
		require.GreaterOrEqual(t, atomic.LoadInt32(&prewarmCalls), int32(1))
		require.Equal(t, int32(0), atomic.LoadInt32(&prewarmCancelled))
		require.Eventually(t, func() bool {
			return hasLogMessage(captureH, "async Ollama model pre-warming completed successfully")
		}, 10*time.Second, 5*time.Millisecond, "pre-warm success log was not emitted")
		// Real call must have been made
		require.Equal(t, int32(1), atomic.LoadInt32(&realCalls))
	}

	// Test case 3: Prewarm enabled - Failure path
	{
		resetSubcase(true)
		logger, captureH := testfakes.NewCaptureLogger()

		cfg := agent.RunConfig{
			Task:         "test task",
			SystemPrompt: "fail",
			Budget:       minBudget(),
			Prewarm:      true,
			Logger:       logger,
		}

		report, err := agent.Run(context.Background(), cfg, client, reg, buildDeps())
		require.NoError(t, err)
		require.Equal(t, agent.StatusNoFindings, report.Status)

		// Prewarm must have been triggered and failed
		require.GreaterOrEqual(t, atomic.LoadInt32(&prewarmCalls), int32(1))
		require.Equal(t, int32(0), atomic.LoadInt32(&prewarmCancelled))
		require.Eventually(t, func() bool {
			return hasLogMessage(captureH, "async Ollama model pre-warming failed")
		}, 10*time.Second, 5*time.Millisecond, "pre-warm failure log was not emitted")
		// Real call must have been made
		require.Equal(t, int32(1), atomic.LoadInt32(&realCalls))
	}

	// Test case 4: Prewarm disabled (default)
	{
		resetSubcase(false)

		cfg := agent.RunConfig{
			Task:         "test task",
			SystemPrompt: "test system prompt",
			Budget:       minBudget(),
			Prewarm:      false,
		}

		report, err := agent.Run(context.Background(), cfg, client, reg, buildDeps())
		require.NoError(t, err)
		require.Equal(t, agent.StatusNoFindings, report.Status)

		// Prewarm must not have been triggered
		require.Equal(t, int32(0), atomic.LoadInt32(&prewarmCalls))
		// Real call must have been made
		require.Equal(t, int32(1), atomic.LoadInt32(&realCalls))
	}
}
