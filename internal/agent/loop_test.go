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

// echoTool echoes its raw args in the Data field.
type echoTool struct{ name string }

func (e echoTool) Name() string            { return e.name }
func (e echoTool) Description() string     { return "echo" }
func (e echoTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (e echoTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	return raw, nil
}
func (e echoTool) Execute(_ context.Context, args any, _ tools.Deps) (tools.Envelope, error) {
	raw := args.(json.RawMessage)
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "echo", Data: raw}, nil
}

// panicTool always panics in Execute to test the panic recovery path.
type panicTool struct{}

func (panicTool) Name() string            { return "panic_tool" }
func (panicTool) Description() string     { return "always panics" }
func (panicTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (panicTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	return raw, nil
}
func (panicTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	panic("simulated bug")
}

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

// TestLoop_MultiToolThenFinalReport — model calls a tool, then final_report.
func TestLoop_MultiToolThenFinalReport(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(echoTool{"echo"})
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
	reg.Register(echoTool{"echo"})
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
	reg.Register(echoTool{"echo"})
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
	reg.Register(echoTool{"echo"})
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

// TestLoop_BudgetExhaustion — tool call budget is respected.
func TestLoop_BudgetExhaustion(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(echoTool{"echo"})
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
	reg.Register(panicTool{})
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)

	// The loop logs "tool executed" with the envelope outcome — assert OutcomeError.
	var found bool
	for _, rec := range captureH.Records() {
		if rec.Message == "tool executed" && rec.Attrs["tool_name"] == "panic_tool" {
			assert.Equal(t, tools.OutcomeError, rec.Attrs["outcome"], "panic_tool envelope must be OutcomeError")
			found = true
		}
	}
	assert.True(t, found, "expected a 'tool executed' log entry for panic_tool")
}

// ctxPanicTool panics with context.Canceled to test the re-propagation path.
type ctxPanicTool struct{}

func (ctxPanicTool) Name() string            { return "ctx_panic_tool" }
func (ctxPanicTool) Description() string     { return "panics with context.Canceled" }
func (ctxPanicTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (ctxPanicTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	return raw, nil
}
func (ctxPanicTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	panic(context.Canceled)
}

// TestLoop_PanicWithContextCanceled_ReturnsError — a panic(context.Canceled)
// is re-propagated as an error rather than being wrapped in an error envelope.
func TestLoop_PanicWithContextCanceled_ReturnsError(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(ctxPanicTool{})
	reg.Register(agent.FinalReportTool{})

	_, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "ctx_panic_tool", Arguments: map[string]any{}}}},
	}, reg, buildDeps(), minBudget())

	require.ErrorIs(t, err, context.Canceled)
}

// longPanicTool panics with a message longer than 120 characters.
type longPanicTool struct{}

func (longPanicTool) Name() string            { return "long_panic_tool" }
func (longPanicTool) Description() string     { return "panics with a long message" }
func (longPanicTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (longPanicTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	return raw, nil
}
func (longPanicTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	panic(strings.Repeat("x", 150))
}

// TestLoop_PanicToolLongMessage_ContinuesLoop — a panic with a >120-char message
// is truncated in the model-facing summary; the full value must still appear in
// the structured log so operators can diagnose it.
func TestLoop_PanicToolLongMessage_ContinuesLoop(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(longPanicTool{})
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "long_panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)

	// The full (un-truncated) panic value must appear in the structured log;
	// the model-facing summary must be capped and end with the ellipsis rune.
	var panicLogged, outcomeLogged bool
	for _, rec := range captureH.Records() {
		if rec.Message == "tool panicked" {
			panicAttr, _ := rec.Attrs["panic"].(string)
			assert.Len(t, panicAttr, 150, "full panic value must be logged without truncation")
			panicLogged = true
		}
		if rec.Message == "tool executed" && rec.Attrs["tool_name"] == "long_panic_tool" {
			assert.Equal(t, tools.OutcomeError, rec.Attrs["outcome"], "long_panic_tool envelope must be OutcomeError")
			summary, _ := rec.Attrs["summary"].(string)
			assert.True(t, strings.HasSuffix(summary, "…"), "model-facing summary must be truncated with ellipsis")
			outcomeLogged = true
		}
	}
	assert.True(t, panicLogged, "expected a 'tool panicked' ERROR log entry")
	assert.True(t, outcomeLogged, "expected a 'tool executed' log entry for long_panic_tool")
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
	reg.Register(panicTool{})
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

	// Panic must have been logged via slog.Default() since deps.Logger was nil.
	var found bool
	for _, rec := range captureH.Records() {
		if rec.Message == "tool panicked" {
			found = true
		}
	}
	assert.True(t, found, "expected panic to be logged via slog.Default()")
}

// panicNilTool calls panic(nil) to verify that the guard handles it correctly.
// Since Go 1.21 recover() returns *runtime.PanicNilError (non-nil) for panic(nil),
// so the r != nil guard catches it and produces an OutcomeError envelope.
type panicNilTool struct{}

func (panicNilTool) Name() string            { return "panic_nil_tool" }
func (panicNilTool) Description() string     { return "calls panic(nil)" }
func (panicNilTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (panicNilTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	return raw, nil
}
func (panicNilTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	panic(nil)
}

// TestLoop_PanicNilReturnsErrorEnvelope — panic(nil) is caught by the guard because
// Go 1.21+ recover() returns *runtime.PanicNilError (non-nil) for panic(nil).
func TestLoop_PanicNilReturnsErrorEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(panicNilTool{})
	reg.Register(agent.FinalReportTool{})

	report, captureH, err := runLoopCapture(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "panic_nil_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)

	var found bool
	for _, rec := range captureH.Records() {
		if rec.Message == "tool executed" && rec.Attrs["tool_name"] == "panic_nil_tool" {
			assert.Equal(t, tools.OutcomeError, rec.Attrs["outcome"])
			found = true
		}
	}
	assert.True(t, found, "expected 'tool executed' log entry for panic_nil_tool with OutcomeError")
}

// validatePanicTool panics inside Validate to test the Validate guard path.
type validatePanicTool struct{}

func (validatePanicTool) Name() string            { return "validate_panic_tool" }
func (validatePanicTool) Description() string     { return "panics inside Validate" }
func (validatePanicTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (validatePanicTool) Validate(_ json.RawMessage) (any, *tools.Envelope) {
	panic("validate panic")
}
func (validatePanicTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK}, nil
}

// TestLoop_ValidatePanicReturnsErrorEnvelope — a panic inside Validate is caught
// by its own guard and returned as an OutcomeError envelope.
func TestLoop_ValidatePanicReturnsErrorEnvelope(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(validatePanicTool{})
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "validate_panic_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	assert.Equal(t, agent.StatusNoFindings, report.Status)
}
