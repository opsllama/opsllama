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
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	ollamaclient "github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/prompt"

	"github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// runLoopWithCtx is like runLoop but accepts an explicit context.
func runLoopWithCtx(
	ctx context.Context,
	t *testing.T,
	turns []testfakes.OllamaTurn,
	reg *tools.Registry,
	deps tools.Deps,
	budget guard.BudgetConfig,
) (agent.FinalReport, error) {
	t.Helper()
	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollamaclient.New("test-model", ollamaclient.Options{})
	require.NoError(t, err)

	logger, _ := testfakes.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       budget,
		Logger:       logger,
	}
	return agent.Run(ctx, cfg, client, reg, deps)
}

// ─── FinalReportTool unit tests ───────────────────────────────────────────────

func TestFinalReportTool_Validate(t *testing.T) {
	tool := agent.FinalReportTool{}
	raw := json.RawMessage(`{"status":"no_findings","summary":"ok","next_action":"none","confidence":"high"}`)
	args, failEnv := tool.Validate(raw)
	require.Nil(t, failEnv)
	require.Equal(t, raw, args.(json.RawMessage))
}

func TestFinalReportTool_Execute(t *testing.T) {
	tool := agent.FinalReportTool{}
	env, err := tool.Execute(context.Background(), json.RawMessage(`{}`), tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestFinalReportTool_Metadata(t *testing.T) {
	tool := agent.FinalReportTool{}
	require.Equal(t, "final_report", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

// ─── Render: wrap and println coverage ───────────────────────────────────────

func TestRender_LongSummaryWraps(t *testing.T) {
	// Assert the summary is actually wrapped, not merely present. Checking only
	// Contains(out, "deliberately long") passed even with wrapping removed
	// entirely, since the words survive either way.
	//
	// Summary wraps at column 56 with a two-space indent (render.go), so no
	// rendered line may exceed 58 columns. The input is a single long run of
	// short words, so every word fits and no line can legitimately overflow.
	const (
		wrapWidth  = 56
		indentCols = 2
	)
	long := "This is a deliberately long summary string that will definitely exceed the fifty-six character column width used in the wrap helper"
	r := agent.FinalReport{
		Status:     agent.StatusFindingsOnly,
		Summary:    long,
		NextAction: "investigate further",
		Confidence: "medium",
	}
	var sb strings.Builder
	require.NoError(t, agent.Render(&sb, r, false))
	out := sb.String()
	require.Contains(t, out, "deliberately long")

	// Collect the lines the summary was wrapped onto. The horizontal rules are
	// decorative and intentionally wider, so the column bound applies to the
	// wrapped text itself.
	var summaryLines []string
	for _, line := range strings.Split(out, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && strings.Contains(long, trimmed) {
			summaryLines = append(summaryLines, line)
		}
	}

	require.Greaterf(t, len(summaryLines), 1,
		"a %d-char summary must wrap onto multiple lines at width %d", len(long), wrapWidth)

	for i, line := range summaryLines {
		require.LessOrEqualf(t, utf8.RuneCountInString(line), wrapWidth+indentCols,
			"wrapped summary line %d exceeds the wrap column: %q", i, line)
	}

	// Reassembling the wrapped lines must reproduce the original text — wrapping
	// must not drop or duplicate words.
	var joined []string
	for _, line := range summaryLines {
		joined = append(joined, strings.TrimSpace(line))
	}
	require.Equal(t, long, strings.Join(joined, " "),
		"wrapping must preserve the summary text exactly")
}

func TestRender_ActionsTaken_CallsPrintln(t *testing.T) {
	r := agent.FinalReport{
		Status:       agent.StatusResolved,
		Summary:      "fixed",
		NextAction:   "none",
		Confidence:   "high",
		ActionsTaken: []string{"restarted deployment", "scaled up replicas"},
	}
	var sb strings.Builder
	require.NoError(t, agent.Render(&sb, r, false))
	out := sb.String()
	require.Contains(t, out, "restarted deployment")
	require.Contains(t, out, "scaled up replicas")
}

func TestRender_Limitations(t *testing.T) {
	r := agent.FinalReport{
		Status:      agent.StatusBlocked,
		Summary:     "access denied",
		Limitations: "No access to metrics server.",
		NextAction:  "request RBAC permissions",
		Confidence:  "low",
	}
	var sb strings.Builder
	require.NoError(t, agent.Render(&sb, r, false))
	out := sb.String()
	require.Contains(t, out, "Limitations")
	require.Contains(t, out, "metrics server")
}

func TestRender_AllStatusEmojis(t *testing.T) {
	statuses := []agent.FinalStatus{
		agent.StatusResolved,
		agent.StatusFindingsOnly,
		agent.StatusNoFindings,
		agent.StatusInconclusive,
		agent.StatusBlocked,
		agent.StatusActionNotSupported,
		agent.StatusBudgetExhausted,
	}
	// Assert the specific icon per status. NotEmpty could never fail — the
	// report header, summary and next-action text are always written, so a
	// missing or wrong emoji went undetected.
	wantEmoji := map[agent.FinalStatus]string{
		agent.StatusResolved:           "✅",
		agent.StatusFindingsOnly:       "🔍",
		agent.StatusNoFindings:         "✓",
		agent.StatusInconclusive:       "⚠️",
		agent.StatusBlocked:            "🚫",
		agent.StatusActionNotSupported: "ℹ️",
		agent.StatusBudgetExhausted:    "⏱",
	}
	for _, s := range statuses {
		t.Run(string(s), func(t *testing.T) {
			var sb strings.Builder
			r := agent.FinalReport{Status: s, Summary: "ok", NextAction: "done", Confidence: "high"}
			require.NoError(t, agent.Render(&sb, r, false))
			want, known := wantEmoji[s]
			require.Truef(t, known, "status %s has no expected icon in this test", s)
			require.Containsf(t, sb.String(), want+"  SRE Agent Report",
				"status %s must render icon %q in the report header", s, want)
			require.NotContains(t, sb.String(), "•  SRE Agent Report",
				"a known status must not fall back to the placeholder icon")
		})
	}
}

func TestRender_WriterError(t *testing.T) {
	r := agent.FinalReport{
		Status:     agent.StatusNoFindings,
		Summary:    "ok",
		NextAction: "done",
		Confidence: "high",
	}
	err := agent.Render(errorWriter{}, r, false)
	require.Error(t, err)
}

type errorWriter struct{}

func (errorWriter) Write(_ []byte) (int, error) { return 0, io.ErrClosedPipe }

// ─── Loop: callModel error path ───────────────────────────────────────────────

func TestLoop_ModelError_ReturnsBlockedReport(t *testing.T) {
	// Zero programmed turns → server returns 500 → callModel maps the HTTP error
	// to a StatusBlocked force-report (not a Go error).
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	report, runErr := runLoopWithCtx(context.Background(), t, nil, reg, buildDeps(), minBudget())
	require.NoError(t, runErr, "model HTTP error is converted to a blocked force-report, not a Go error")
	require.Equal(t, agent.StatusBlocked, report.Status)
}

// ─── Loop: updateScopeFromTool — LogsAvailable path ──────────────────────────

func TestLoop_LogToolSetsLogsAvailable(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(stubTool{name: "k8s_get_pod_logs"})
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "k8s_get_pod_logs", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.True(t, report.Scope.LogsAvailable, "scope.logs_available should be true after successful log tool")
}

func TestLoop_RestartEvidenceToolSetsLogsAvailable(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(stubTool{name: "k8s_get_pod_restart_evidence"})
	reg.Register(agent.FinalReportTool{})

	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "k8s_get_pod_restart_evidence", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, buildDeps(), minBudget())

	require.NoError(t, err)
	require.True(t, report.Scope.LogsAvailable)
}

// ─── Loop: context cancelled ──────────────────────────────────────────────────

func TestLoop_ContextCancelled_ReturnsError(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before the loop even starts

	_, runErr := runLoopWithCtx(ctx, t, nil, reg, buildDeps(), minBudget())
	require.Error(t, runErr)
}

// ─── Loop: newAgentMetrics error fallback ─────────────────────────────────────

// failingMeter is a metric.Meter that returns an error on the first Int64Counter
// call, exercising the newAgentMetrics error-fallback path inside Run.
// It embeds noop.Meter so all other instrument methods are no-ops.
type failingMeter struct{ noop.Meter }

func (failingMeter) Int64Counter(_ string, _ ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	return noop.Int64Counter{}, errors.New("simulated meter failure")
}

// TestLoop_MetricsError_FallsBackToNoop verifies that when newAgentMetrics
// returns an error (meter failure), Run logs a warning, falls back to a
// noop meter, and still completes successfully.
func TestLoop_MetricsError_FallsBackToNoop(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	deps := buildDeps()
	deps.Meter = failingMeter{}

	report, err := runLoopWithCtx(context.Background(), t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, deps, minBudget())

	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status,
		"Run should complete normally even when meter initialisation fails")
}
