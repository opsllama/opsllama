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
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/prompt"
	"github.com/devops-thiago/opsllama/internal/testutil"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// ─── helpers ─────────────────────────────────────────────────────────────────

func buildDeps() tools.Deps {
	logger, _ := testutil.NewCaptureLogger()
	return tools.Deps{
		Kube:    k8sfake.NewSimpleClientset(),
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test", Region: "us-east-1", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024, MaxLogBytes: 64 * 1024, MaxItems: 50},
		Clock:   tools.RealClock{},
		State:   &tools.ToolState{},
		Audit:   &testutil.CaptureAudit{},
		Logger:  logger,
	}
}

func minBudget() guard.BudgetConfig {
	cfg := guard.DefaultBudget()
	cfg.MaxIterations = 10
	cfg.MaxToolCalls = 20
	return cfg
}

// stubTool is a configurable test double for the tools.Tool interface.
// validate defaults to a raw passthrough; execute defaults to OutcomeOK.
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

// newEchoTool returns a stubTool that echoes its raw args in the Data field.
func newEchoTool(name string) stubTool {
	return stubTool{
		name: name,
		execute: func(_ context.Context, args any, _ tools.Deps) (tools.Envelope, error) {
			raw := args.(json.RawMessage)
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "echo", Data: raw}, nil
		},
	}
}

// panic tool stubs — each exercises a different panic-guard path in executeTool.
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

// assertToolOutcome searches captured log records for a "tool executed" entry
// matching toolName and asserts its outcome equals want.
func assertToolOutcome(t *testing.T, recs []testutil.LogRecord, toolName string, want tools.Outcome) {
	t.Helper()
	var found bool
	for _, rec := range recs {
		if rec.Message == "tool executed" && rec.Attrs["tool_name"] == toolName {
			assert.Equal(t, want, rec.Attrs["outcome"])
			found = true
		}
	}
	assert.True(t, found, "expected 'tool executed' log entry for %s", toolName)
}

// assertPanicLogged asserts that at least one "tool panicked" record exists.
func assertPanicLogged(t *testing.T, recs []testutil.LogRecord) {
	t.Helper()
	for _, rec := range recs {
		if rec.Message == "tool panicked" {
			return
		}
	}
	t.Error("expected at least one 'tool panicked' log entry")
}

// runLoop spins up a fake Ollama server, creates a real client pointed at it,
// and runs the agent loop with the provided turns.
func runLoop(
	t *testing.T,
	turns []testutil.OllamaTurn,
	reg *tools.Registry,
	deps tools.Deps,
	budget guard.BudgetConfig,
) (agent.FinalReport, error) {
	t.Helper()
	report, _, err := runLoopCapture(t, turns, reg, deps, budget)
	return report, err
}

// runLoopCapture is like runLoop but returns a CaptureHandler shared across
// both RunConfig.Logger and deps.Logger, enabling assertions on all log output.
// It always overwrites deps.Logger; tests that need deps.Logger=nil must bypass
// this helper and call agent.Run directly.
func runLoopCapture(
	t *testing.T,
	turns []testutil.OllamaTurn,
	reg *tools.Registry,
	deps tools.Deps,
	budget guard.BudgetConfig,
) (agent.FinalReport, *testutil.CaptureHandler, error) {
	t.Helper()
	srv := testutil.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	logger, captureH := testutil.NewCaptureLogger()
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

// ─── tests ───────────────────────────────────────────────────────────────────

// TestLoop_DirectFinalReport — happy path: model emits final_report at once.
func TestLoop_DirectFinalReport(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
	assert.Equal(t, "All clear", report.Summary)
}

func TestLoop_MultiToolThenFinalReport(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"x": 1}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}

// TestLoop_NoToolCallsExhaustsBudget — model returns plain text repeatedly.
func TestLoop_NoToolCallsExhaustsBudget(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	plainTextTurns := make([]testutil.OllamaTurn, 15)
	for i := range plainTextTurns {
		plainTextTurns[i] = testutil.OllamaTurn{Content: "everything looks fine"}
	}

	budget := minBudget()
	budget.MaxIterations = 3

	report, err := runLoop(t, plainTextTurns, reg, buildDeps(), budget)
	require.NoError(t, err)
	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
}

// TestLoop_FinalReportNotAlone_ForceClose — final_report alongside another
// call twice → force-close.
func TestLoop_FinalReportNotAlone_ForceClose(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	notAlone := testutil.OllamaTurn{
		ToolCalls: []testutil.OllamaToolCall{
			{Name: "echo", Arguments: map[string]any{}},
			{Name: "final_report", Arguments: goodFinalReport()},
		},
	}

	report, err := runLoop(t, []testutil.OllamaTurn{notAlone, notAlone, notAlone}, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	assert.Equal(t, agent.StatusInconclusive, report.Status)
}

// TestLoop_FinalReportNotAlone_ThenCorrect — first attempt mixed, second clean.
func TestLoop_FinalReportNotAlone_ThenCorrect(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "echo", Arguments: map[string]any{}},
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}

// TestLoop_SchemaRetry_ThenOK — invalid schema, then corrected.
func TestLoop_SchemaRetry_ThenOK(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "final_report", Arguments: map[string]any{
				"status": "no_findings", "summary": "ok",
				"next_action": "done", "confidence": "ultra", // invalid
			}},
		}},
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}

// TestLoop_SplitRetryBudgets — both failure modes get independent retries.
func TestLoop_SplitRetryBudgets(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		// 1. Not alone — consumes finalNotAloneRetried
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "echo", Arguments: map[string]any{}},
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
		// 2. Schema invalid — consumes finalSchemaRetried
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "final_report", Arguments: map[string]any{
				"status": "no_findings", "summary": "ok",
				"next_action": "done", "confidence": "ultra",
			}},
		}},
		// 3. Valid — both retries were independent, so this should succeed
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "final_report", Arguments: goodFinalReport()},
		}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status,
		"independent retry budgets: hitting one mode should not exhaust the other")
}

func TestLoop_BudgetExhaustion(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	turns := make([]testutil.OllamaTurn, 30)
	for i := range turns {
		turns[i] = testutil.OllamaTurn{
			ToolCalls: []testutil.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"i": i}}},
		}
	}

	budget := minBudget()
	budget.MaxToolCalls = 3

	report, err := runLoop(t, turns, reg, buildDeps(), budget)
	require.NoError(t, err)
	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
}

// TestLoop_NudgeShortCircuitsWhenBudgetCritical — when only 1 iteration remains
// and the model returns plain text, the loop synthesises a forced report
// instead of spending the last iteration on a nudge that may never be honoured.
func TestLoop_NudgeShortCircuitsWhenBudgetCritical(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	budget := guard.DefaultBudget()
	budget.MaxIterations = 1

	report, err := runLoop(t, []testutil.OllamaTurn{
		{Content: "I investigated but found nothing suspicious."},
	}, reg, buildDeps(), budget)

	require.NoError(t, err)
	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
	assert.Contains(t, report.Summary, "investigated")
}

// TestLoop_NudgeShortCircuitsEmptyContent — when the model returns an empty
// plain-text turn on the last iteration, the fallback summary is used.
func TestLoop_NudgeShortCircuitsEmptyContent(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	budget := guard.DefaultBudget()
	budget.MaxIterations = 1

	report, err := runLoop(t, []testutil.OllamaTurn{
		{Content: ""}, // empty content → fallback summary
	}, reg, buildDeps(), budget)

	require.NoError(t, err)
	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
	assert.Equal(t, "Budget exhausted before final_report was called.", report.Summary)
}

// TestLoop_NudgeFiresWhenBudgetNonCritical — when iterations are still available
// the nudge path runs normally and the model can comply on the next turn.
func TestLoop_NudgeFiresWhenBudgetNonCritical(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	budget := guard.DefaultBudget()
	budget.MaxIterations = 2

	report, err := runLoop(t, []testutil.OllamaTurn{
		{Content: "I investigated the cluster."},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), budget)

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}

// TestLoop_UnknownToolEnvelope — loop handles unregistered tool names gracefully.
func TestLoop_UnknownToolEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "ghost_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}

// TestLoop_PanicToolReturnsErrorEnvelope — a panicking Execute returns an
// OutcomeError envelope (not a crash) and the loop continues to completion.
func TestLoop_PanicToolReturnsErrorEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(panicTool)
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
	assertToolOutcome(t, captureH.Records(), "panic_tool", tools.OutcomeError)
}

// TestLoop_PanicWithContextCanceled_ReturnsError — a panic(context.Canceled)
// is re-propagated as an error rather than being wrapped in an error envelope.
func TestLoop_PanicWithContextCanceled_ReturnsError(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(ctxPanicTool)
	reg.Register(agent.FinalReportTool{})

	_, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "ctx_panic_tool", Arguments: map[string]any{}}}},
	}, reg, buildDeps(), minBudget())

	require.ErrorIs(t, err, context.Canceled)
}

// TestLoop_PanicToolLongMessage_ContinuesLoop — the full value (150 chars) is
// logged intact (under the 512-rune cap); the model-facing summary is type-only.
func TestLoop_PanicToolLongMessage_ContinuesLoop(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(longPanicTool)
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "long_panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)

	recs := captureH.Records()
	assertPanicLogged(t, recs)
	for _, rec := range recs {
		if rec.Message == "tool panicked" {
			panicAttr, _ := rec.Attrs["panic"].(string)
			assert.Len(t, panicAttr, 150, "panic value under log cap must be logged in full")
		}
		if rec.Message == "tool executed" && rec.Attrs["tool_name"] == "long_panic_tool" {
			summary, _ := rec.Attrs["summary"].(string)
			assert.Contains(t, summary, "(type: string)", "summary must include the panic value type")
			assert.NotContains(t, summary, strings.Repeat("x", 150), "summary must not contain the raw panic payload")
		}
	}
	assertToolOutcome(t, recs, "long_panic_tool", tools.OutcomeError)
}

// TestLoop_PanicToolNilLogger_UsesDefault — when deps.Logger is nil the panic
// guard falls back to slog.Default() rather than panicking itself.
// runLoopCapture always overwrites deps.Logger, so this test bypasses it and
// temporarily replaces slog.Default() to capture the fallback log output.
func TestLoop_PanicToolNilLogger_UsesDefault(t *testing.T) {
	defaultCapture, captureH := testutil.NewCaptureLogger()
	orig := slog.Default()
	slog.SetDefault(defaultCapture)
	t.Cleanup(func() { slog.SetDefault(orig) })

	deps := buildDeps()
	deps.Logger = nil

	reg := tools.NewRegistry()
	reg.Register(panicTool)
	reg.Register(agent.FinalReportTool{})

	srv := testutil.NewFakeOllamaServer(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	})
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	cfgLogger, _ := testutil.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       minBudget(),
		Logger:       cfgLogger,
	}
	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)
	assert.Equal(t, agent.StatusNoFindings, report.Status)

	assertPanicLogged(t, captureH.Records())
}

// TestLoop_PanicNilReturnsErrorEnvelope — panic(nil) is caught by the guard because
// Go 1.21+ recover() returns *runtime.PanicNilError (non-nil) for panic(nil).
func TestLoop_PanicNilReturnsErrorEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(panicNilTool)
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "panic_nil_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
	assertToolOutcome(t, captureH.Records(), "panic_nil_tool", tools.OutcomeError)
}

// TestLoop_ValidatePanicReturnsErrorEnvelope — a panic inside Validate is caught
// by its own guard and returned as an OutcomeError envelope.
func TestLoop_ValidatePanicReturnsErrorEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(validatePanicTool)
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "validate_panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}
