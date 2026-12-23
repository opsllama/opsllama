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

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/opsllama/opsllama/internal/audit"
	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
	cwtools "github.com/opsllama/opsllama/internal/tools/cloudwatch"
	rdstools "github.com/opsllama/opsllama/internal/tools/rds"
)

func TestHandlePanic_SummaryWithinCap_LongName(t *testing.T) {
	// A very long tool name forces the summary past maxPanicSummaryLen so the
	// truncation branch runs; the result must still fit within the rune cap.
	name := strings.Repeat("n", maxPanicSummaryLen+50)
	env, err := handlePanic(context.Background(), name, tools.Deps{}, "boom")
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.LessOrEqual(t, utf8.RuneCountInString(env.Summary), maxPanicSummaryLen,
		"truncated panic summary must not exceed the rune cap")
	require.True(t, strings.HasSuffix(env.Summary, "…"),
		"an over-long summary must be marked as truncated")
}

func TestHandlePanic_ExactCap_NotTruncated(t *testing.T) {
	// Pad the tool name so the formatted summary is exactly maxPanicSummaryLen
	// runes; an inclusive cap must leave it unmodified (no ellipsis).
	base := utf8.RuneCountInString(fmt.Sprintf("tool %q panicked (type: %T)", "", "x"))
	name := strings.Repeat("n", maxPanicSummaryLen-base)
	env, err := handlePanic(context.Background(), name, tools.Deps{}, "x")
	require.NoError(t, err)
	require.Equal(t, maxPanicSummaryLen, utf8.RuneCountInString(env.Summary),
		"summary should be exactly at the cap")
	require.False(t, strings.HasSuffix(env.Summary, "…"),
		"a summary exactly at the cap must not be truncated")
}

func TestTruncateLogBody_ShortContent(t *testing.T) {
	require.JSONEq(t, `{"key":"value"}`, truncateLogBody(`{"key":"value"}`))
}

func TestTruncateLogBody_Empty(t *testing.T) {
	require.Empty(t, truncateLogBody(""))
}

func TestTruncateLogBody_AtLimit(t *testing.T) {
	s := strings.Repeat("a", maxLogBodyBytes)
	require.Equal(t, s, truncateLogBody(s))
}

func TestTruncateLogBody_OverLimit(t *testing.T) {
	const extra = 1000
	s := strings.Repeat("a", maxLogBodyBytes+extra)
	result := truncateLogBody(s)
	require.Contains(t, result, "bytes truncated")
	require.Less(t, len(result), len(s))
}

func TestTruncateLogBody_AlwaysTruncates(t *testing.T) {
	s := strings.Repeat("a", maxLogBodyBytes+1)
	result := truncateLogBody(s)
	require.NotEqual(t, s, result)
	require.Contains(t, result, "bytes truncated")
}

func TestTruncateLogBody_RuneBoundary(t *testing.T) {
	prefix := strings.Repeat("a", maxLogBodyBytes-1)
	s := prefix + "é" + strings.Repeat("b", 100)
	result := truncateLogBody(s)
	require.LessOrEqual(t, len(result), maxLogBodyBytes+50, "result should be near cap")
	require.Contains(t, result, "bytes truncated")
}

// TestTruncateLogBody_NeverExceedsCap verifies the returned string, including
// the appended truncation suffix, never exceeds maxLogBodyBytes regardless of
// how far the input overshoots the cap.
func TestTruncateLogBody_NeverExceedsCap(t *testing.T) {
	for _, extra := range []int{1, 100, 1000, 1_000_000} {
		s := strings.Repeat("a", maxLogBodyBytes+extra)
		result := truncateLogBody(s)
		require.LessOrEqualf(t, len(result), maxLogBodyBytes,
			"result (incl. suffix) must stay within cap for extra=%d", extra)
		require.Contains(t, result, "bytes truncated")
	}
}

// TestScrubLogBody_CapsOversizedBody verifies scrubLogBody enforces the final
// size cap on an oversized payload.
func TestScrubLogBody_CapsOversizedBody(t *testing.T) {
	s := strings.Repeat("a", maxLogBodyBytes+scrubMarginBytes+5000)
	result := scrubLogBody(s)
	require.LessOrEqual(t, len(result), maxLogBodyBytes)
	require.Contains(t, result, "bytes truncated")
}

// TestScrubLogBody_RedactsSecretWithinWindow verifies a secret comfortably
// inside the logged window is redacted (scrub runs before truncation).
func TestScrubLogBody_RedactsSecretWithinWindow(t *testing.T) {
	// Synthetic 20-byte AWS access key id (matches the AKIA[0-9A-Z]{16} pattern),
	// built at runtime so it is not flagged as a hardcoded credential.
	secret := "AKIA" + strings.Repeat("Q", 16)
	body := strings.Repeat("a", maxLogBodyBytes-200) + secret +
		strings.Repeat("b", scrubMarginBytes+2000)

	result := scrubLogBody(body)

	require.NotContains(t, result, secret, "raw secret must not leak")
	require.Contains(t, result, "[REDACTED]", "secret should be redacted")
	require.LessOrEqual(t, len(result), maxLogBodyBytes)
}

// TestScrubLogBody_SecretNeverLeaksAcrossBoundary sweeps a secret across the
// maxLogBodyBytes cut point. The scrub margin guarantees ScrubRedact always sees
// the key in full (it sits within the cap+margin window), so neither the full
// key nor any raw prefix of it may appear in the logged output — covering the
// case of a secret straddling the truncation boundary.
func TestScrubLogBody_SecretNeverLeaksAcrossBoundary(t *testing.T) {
	// Synthetic 20-byte AWS access key id (matches the AKIA[0-9A-Z]{16} pattern),
	// built at runtime so it is not flagged as a hardcoded credential.
	secret := "AKIA" + strings.Repeat("Q", 16)
	// A short prefix of the key (< the 16 trailing chars AKIA requires) would not
	// match the pattern on its own — exactly what could leak if the key were cut
	// before scrubbing.
	rawPrefix := secret[:12]

	for start := maxLogBodyBytes - 40; start <= maxLogBodyBytes+10; start++ {
		body := strings.Repeat("a", start) + secret +
			strings.Repeat("b", scrubMarginBytes+2000)
		result := scrubLogBody(body)

		require.NotContainsf(t, result, secret, "raw secret leaked at start=%d", start)
		require.NotContainsf(t, result, rawPrefix, "raw secret prefix leaked at start=%d", start)
		require.LessOrEqualf(t, len(result), maxLogBodyBytes, "cap exceeded at start=%d", start)
	}
}

// TestTruncateLogStringOrig_Branches exercises the origLen-aware truncation
// helper directly, including the defensive bounds the body-path cap never hits.
func TestTruncateLogStringOrig_Branches(t *testing.T) {
	// Nothing dropped: returned unchanged.
	require.Equal(t, "hello", truncateLogStringOrig("hello", 4096, 5))

	// Scrubbed window shorter than the reserved cut, but the original body was
	// larger (tail dropped before scrubbing): keep all of s, report against orig.
	got := truncateLogStringOrig("short", 4096, 100_000)
	require.True(t, strings.HasPrefix(got, "short"))
	require.Contains(t, got, "[99995 bytes truncated]")

	// limit smaller than the suffix forces cut to clamp at 0.
	got = truncateLogStringOrig("hello world", 5, 100)
	require.Equal(t, "…[100 bytes truncated]", got)

	// Cut landing on a multibyte rune steps back to the UTF-8 boundary so no
	// partial rune is emitted. The suffix for origLen=100 reserves 24 bytes, so a
	// limit of 30 leaves cut=6 — the second byte of "é" — forcing a step back to 5.
	s := strings.Repeat("a", 5) + "é" + strings.Repeat("b", 1000)
	got = truncateLogStringOrig(s, 30, 100)
	require.True(t, utf8.ValidString(got), "result must be valid UTF-8")
	require.True(t, strings.HasPrefix(got, "aaaaa…["), "should cut before the é")
}

// TestScrubLogBody_JWTNeverLeaksAcrossBoundary covers the non-prefix JWT matcher:
// a token whose first segment is long enough to span the cap+margin window must
// still be redacted, since scrubWindow extends to the next whitespace and never
// bisects the token. A bisected JWT would hide the later dot/segment from the
// regex and leak raw token bytes.
func TestScrubLogBody_JWTNeverLeaksAcrossBoundary(t *testing.T) {
	// Long first segment so the token crosses cap+margin; valid 3-part JWT shape.
	seg1 := strings.Repeat("A", scrubMarginBytes+2000)
	jwt := seg1 + ".bbbbbbbbbb.cccccccccc"
	// The first segment alone (no dots) is not matched by any pattern, so it is
	// exactly what would leak if the token were cut before scrubbing.
	rawSegPrefix := seg1[:64]

	body := strings.Repeat("a", maxLogBodyBytes-32) + jwt
	result := scrubLogBody(body)

	require.NotContains(t, result, rawSegPrefix, "raw JWT segment leaked")
	require.Contains(t, result, "[REDACTED]", "JWT should be redacted")
	require.LessOrEqual(t, len(result), maxLogBodyBytes)
}

// TestScrubLogBody_SuffixReportsOriginalSize verifies the truncation suffix
// reports bytes omitted relative to the original body, not the scrub window, so
// large bodies are not under-reported.
func TestScrubLogBody_SuffixReportsOriginalSize(t *testing.T) {
	// Whitespace-separated so the scrub window stops near cap+margin rather than
	// scanning the whole body.
	body := strings.Repeat("a ", 200_000) // ~400 KB, all whitespace-delimited
	result := scrubLogBody(body)

	require.Contains(t, result, "bytes truncated")
	require.LessOrEqual(t, len(result), maxLogBodyBytes)

	var omitted int
	_, err := fmt.Sscanf(result[strings.LastIndex(result, "…"):], "…[%d bytes truncated]", &omitted)
	require.NoError(t, err)
	// Must reflect the original ~400 KB body, far beyond the scrub window size.
	require.Greater(t, omitted, len(body)-maxLogBodyBytes-scrubMarginBytes-100,
		"omitted count should be relative to the original body")
}

// ─── newAgentMetrics error paths ─────────────────────────────────────────────

// countingMeter is a metric.Meter that returns an error on exactly the Nth
// instrument-creation call (1-indexed). All other calls delegate to the
// embedded noop.Meter.  A pointer receiver is required so that the seen
// counter is shared across method calls.
type countingMeter struct {
	noop.Meter
	failOn int
	seen   int
}

func (m *countingMeter) next() error {
	m.seen++
	if m.seen == m.failOn {
		return fmt.Errorf("simulated meter error at instrument #%d", m.seen)
	}
	return nil
}

func (m *countingMeter) Int64Counter(name string, opts ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	if err := m.next(); err != nil {
		return noop.Int64Counter{}, err
	}
	return m.Meter.Int64Counter(name, opts...)
}

func (m *countingMeter) Float64Histogram(name string, opts ...metric.Float64HistogramOption) (metric.Float64Histogram, error) {
	if err := m.next(); err != nil {
		return noop.Float64Histogram{}, err
	}
	return m.Meter.Float64Histogram(name, opts...)
}

func (m *countingMeter) Int64Histogram(name string, opts ...metric.Int64HistogramOption) (metric.Int64Histogram, error) {
	if err := m.next(); err != nil {
		return noop.Int64Histogram{}, err
	}
	return m.Meter.Int64Histogram(name, opts...)
}

func (m *countingMeter) Int64ObservableGauge(name string, opts ...metric.Int64ObservableGaugeOption) (metric.Int64ObservableGauge, error) {
	if err := m.next(); err != nil {
		return nil, err
	}
	return m.Meter.Int64ObservableGauge(name, opts...)
}

func (m *countingMeter) Int64ObservableCounter(name string, opts ...metric.Int64ObservableCounterOption) (metric.Int64ObservableCounter, error) {
	if err := m.next(); err != nil {
		return nil, err
	}
	return m.Meter.Int64ObservableCounter(name, opts...)
}

func (m *countingMeter) RegisterCallback(f metric.Callback, instruments ...metric.Observable) (metric.Registration, error) {
	if err := m.next(); err != nil {
		return nil, err
	}
	return m.Meter.RegisterCallback(f, instruments...)
}

// TestNewAgentMetrics_InstrumentErrors verifies that a meter failure at any
// of the 14 instrument-creation and registration points causes newAgentMetrics to propagate
// the error immediately.  This exercises every `if err != nil { return nil, err }`
// block in newAgentMetrics.
func TestNewAgentMetrics_InstrumentErrors(t *testing.T) {
	for i := 1; i <= 14; i++ {
		t.Run(fmt.Sprintf("fail_at_instrument_%d", i), func(t *testing.T) {
			m := &countingMeter{failOn: i}
			am, err := newAgentMetrics(m, "test-model", nil)
			require.Error(t, err)
			require.Nil(t, am)
		})
	}
}

func TestNewAgentMetrics_AuditDroppedEventsInstrumentError(t *testing.T) {
	// With the fakeDroppedEventsReporter present, there are 15 creation points (14 instruments + 1 register callback).
	// If it fails on the 14th point (which is opsllama.audit_events_dropped_total), newAgentMetrics should return an error.
	m := &countingMeter{failOn: 14}
	reporter := &fakeDroppedEventsReporter{}
	am, err := newAgentMetrics(m, "test-model", reporter)
	require.Error(t, err)
	require.Nil(t, am)
	require.Contains(t, err.Error(), "simulated meter error at instrument #14")
}

// TestMetrics_ExpectedInstrumentNames verifies that all 12 expected instruments
// are successfully created, register correctly, and are emitted upon collection.
func TestMetrics_ExpectedInstrumentNames(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	am, err := newAgentMetrics(mp.Meter("opsllama"), "test-model", nil)
	require.NoError(t, err)
	defer func() { _ = am.Close() }()

	ctx := context.Background()
	// Trigger synchronous counters/histograms so they are recorded and emitted
	am.addIteration(ctx)
	am.addToolCall(ctx, "tool", "success")
	am.recordLLMCall(ctx, time.Millisecond, "success", 10)
	am.addBreakerTrip(ctx, "repeated-call")
	am.addBudgetExhausted(ctx, "wall_clock")
	am.recordToolCall(ctx, "tool", "success", time.Millisecond, 20)

	var rm metricdata.ResourceMetrics
	err = reader.Collect(ctx, &rm)
	require.NoError(t, err)

	names := make(map[string]bool)
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			names[m.Name] = true
		}
	}

	expected := []string{
		"opsllama.iterations",
		"opsllama.tool_calls",
		"opsllama.llm_calls",
		"opsllama.breaker_trips",
		"opsllama.budget_exhausted",
		"opsllama.tool_call_duration",
		"opsllama.llm_call_duration",
		"opsllama.llm_eval_count",
		"opsllama.tool_output_bytes",
		"opsllama.context_tokens_remaining",
		"opsllama.tool_bytes_accumulated",
		"opsllama.iterations_remaining",
		"opsllama.context_tokens_used",
	}

	for _, want := range expected {
		require.True(t, names[want], "expected metric %q to be emitted", want)
	}
}

func TestFirstToolBatchError_PrefersConcreteFailure(t *testing.T) {
	boom := errors.New("boom")
	outcomes := []toolExecOutcome{
		{err: context.Canceled},
		{err: boom},
		{err: context.Canceled},
	}
	require.Equal(t, boom, firstToolBatchError(outcomes, context.Canceled))
}

func TestFirstToolBatchError_FallsBackToSubmissionOrder(t *testing.T) {
	first := context.Canceled
	second := context.DeadlineExceeded
	outcomes := []toolExecOutcome{
		{err: first},
		{err: second},
	}
	require.Equal(t, first, firstToolBatchError(outcomes, context.Canceled))
}

func TestFirstToolBatchError_UsesWaitErrWhenNoOutcomes(t *testing.T) {
	waitErr := errors.New("wait")
	require.Equal(t, waitErr, firstToolBatchError(nil, waitErr))
}

func TestIsContextErr(t *testing.T) {
	require.True(t, isContextErr(context.Canceled))
	require.True(t, isContextErr(context.DeadlineExceeded))
	require.False(t, isContextErr(errors.New("boom")))
}

func TestCloseUnfinalizedToolSpans_SkipsErroredTerminalAndNil(t *testing.T) {
	closeUnfinalizedToolSpans([]toolExecOutcome{
		{err: errors.New("x")},
		{terminal: &FinalReport{}},
		{span: nil},
	})
}

func TestCloseUnfinalizedToolSpans_EndsOpenSpan(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	tr := tp.Tracer("test")
	_, span := tr.Start(context.Background(), "tool")

	closeUnfinalizedToolSpans([]toolExecOutcome{{
		env:     tools.Envelope{Outcome: tools.OutcomeOK},
		toolDur: 5 * time.Millisecond,
		span:    span,
	}})

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	require.False(t, spans[0].EndTime.IsZero())
}

type batchTestTool struct {
	name string
}

func (batchTestTool) Description() string     { return "batch test tool" }
func (batchTestTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (t batchTestTool) Name() string          { return t.name }
func (batchTestTool) Validate(json.RawMessage) (any, *tools.Envelope) {
	return json.RawMessage(`{}`), nil
}
func (batchTestTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ok"}, nil
}

func newBatchTestRunState(t *testing.T, reg *tools.Registry) *runState {
	t.Helper()
	am, err := newAgentMetrics(noop.NewMeterProvider().Meter("test"), "test-model", nil)
	require.NoError(t, err)
	logger := slog.New(slog.DiscardHandler)
	return &runState{
		cfg:       RunConfig{Budget: guard.DefaultBudget(), Logger: logger},
		reg:       reg,
		deps:      tools.Deps{Logger: logger},
		budget:    guard.NewBudget(guard.DefaultBudget()),
		logger:    logger,
		am:        am,
		toolCache: newToolResultCache(defaultToolCacheSize),
	}
}

func TestChatWithTiming_DelegatesToClient(t *testing.T) {
	srv := testfakes.NewFakeOllamaServer(t, []testfakes.OllamaTurn{{Content: "ok"}})
	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	s := newBatchTestRunState(t, tools.NewRegistry())
	s.client = client
	turn, err := s.chatWithTiming(context.Background(), []llm.Message{
		{Role: "user", Content: "hi"},
	}, false)
	require.NoError(t, err)
	require.Equal(t, "ok", turn.Message.Content)
}

func TestExecuteToolBatch_EmptyCalls(t *testing.T) {
	reg := tools.NewRegistry()
	s := newBatchTestRunState(t, reg)

	_, done, err := s.executeToolBatch(context.Background(), llm.TurnResult{
		Message: llm.Message{Role: "assistant", ToolCalls: nil},
	})
	require.NoError(t, err)
	require.False(t, done)
}

func TestAssistantMessageWithOnlyFinalReport(t *testing.T) {
	msg := llm.Message{
		Content: "wrap-up",
		ToolCalls: []llm.ToolCall{
			{Index: 0, Name: "echo"},
			{Index: 1, Name: finalReportTool},
		},
	}
	out := assistantMessageWithOnlyFinalReport(msg)
	require.Equal(t, "wrap-up", out.Content)
	require.Len(t, out.ToolCalls, 1)
	require.Equal(t, finalReportTool, out.ToolCalls[0].Name)
}

func TestProcessModelTurn_PreservesIncrementalOnMixedFinalReport(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	reg.Register(FinalReportTool{})
	s := newBatchTestRunState(t, reg)

	batch := newIncrementalToolBatch(s, context.Background())
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	echoTC := llm.ToolCall{Index: 0, Name: "echo", Arguments: json.RawMessage(`{"x":1}`)}
	require.NoError(t, batch.executeToolCall(echoTC))
	s.pendingToolBatch = batch

	finalTC := llm.ToolCall{Name: finalReportTool, Arguments: json.RawMessage(`{"status":"no_findings","summary":"ok","next_action":"none","confidence":"high"}`)}

	turn := llm.TurnResult{
		Message: llm.Message{
			Role:      "assistant",
			ToolCalls: []llm.ToolCall{echoTC, finalTC},
		},
	}
	_, done, err := s.processModelTurn(context.Background(), turn)
	require.NoError(t, err)
	require.False(t, done)
	require.True(t, s.incrementalToolResultsFlushed)
	require.Nil(t, s.pendingToolBatch)
	require.GreaterOrEqual(t, len(s.msgs), 2)
}

func TestProcessModelTurn_MixedFinalReportPreservesToolCallIDPairing(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	reg.Register(FinalReportTool{})
	s := newBatchTestRunState(t, reg)

	batch := newIncrementalToolBatch(s, context.Background())
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	echoTC := llm.ToolCall{ID: "tc_1", Index: 0, Name: "echo", Arguments: json.RawMessage(`{"x":1}`)}
	require.NoError(t, batch.executeToolCall(echoTC))
	s.pendingToolBatch = batch

	finalTC := llm.ToolCall{ID: "tc_final", Index: 1, Name: finalReportTool, Arguments: json.RawMessage(`{"status":"no_findings","summary":"ok","next_action":"none","confidence":"high"}`)}

	turn := llm.TurnResult{
		Message: llm.Message{
			Role:      "assistant",
			ToolCalls: []llm.ToolCall{echoTC, finalTC},
		},
	}
	_, done, err := s.processModelTurn(context.Background(), turn)
	require.NoError(t, err)
	require.False(t, done)
	require.True(t, s.incrementalToolResultsFlushed)
	require.GreaterOrEqual(t, len(s.msgs), 2)
	assistantMsg := s.msgs[0]
	toolMsg := s.msgs[1]
	require.Len(t, assistantMsg.ToolCalls, 1)
	require.Equal(t, "tc_1", assistantMsg.ToolCalls[0].ID)
	require.Equal(t, "echo", assistantMsg.ToolCalls[0].Name)
	require.Equal(t, "tool", toolMsg.Role)
	require.Equal(t, "tc_1", toolMsg.ToolCallID)
	require.Equal(t, "echo", toolMsg.ToolName)
}

func TestProcessModelTurn_DispatchedButNoMatchingExecutedCalls(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	reg.Register(FinalReportTool{})
	s := newBatchTestRunState(t, reg)

	batch := newIncrementalToolBatch(s, context.Background())
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	echoTC := llm.ToolCall{Index: 0, Name: "echo", Arguments: json.RawMessage(`{"x":1}`)}
	require.NoError(t, batch.executeToolCall(echoTC))
	s.pendingToolBatch = batch

	finalTC := llm.ToolCall{Name: finalReportTool, Arguments: json.RawMessage(`{"status":"no_findings","summary":"ok","next_action":"none","confidence":"high"}`)}

	_, done, err := s.processModelTurn(context.Background(), llm.TurnResult{
		Message: llm.Message{ToolCalls: []llm.ToolCall{finalTC}},
	})
	require.NoError(t, err)
	require.True(t, done)
	require.Nil(t, s.pendingToolBatch)
	require.False(t, s.incrementalToolResultsFlushed)
}

func TestProcessModelTurn_ClearsInvalidBatchOnFinalReport(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(FinalReportTool{})
	s := newBatchTestRunState(t, reg)
	batch := newIncrementalToolBatch(s, context.Background())
	batch.mu.Lock()
	batch.invalid = true
	batch.mu.Unlock()
	s.pendingToolBatch = batch

	finalTC := llm.ToolCall{Name: finalReportTool, Arguments: json.RawMessage(`{"status":"no_findings","summary":"ok","next_action":"none","confidence":"high"}`)}

	_, done, err := s.processModelTurn(context.Background(), llm.TurnResult{
		Message: llm.Message{ToolCalls: []llm.ToolCall{finalTC}},
	})
	require.NoError(t, err)
	require.True(t, done)
	require.Nil(t, s.pendingToolBatch)
	require.False(t, s.incrementalToolResultsFlushed)
}

func TestRetryFinalNotAlone_IncrementalFlushedAppendsOnlyFinalReport(t *testing.T) {
	s := newBatchTestRunState(t, tools.NewRegistry())
	s.incrementalToolResultsFlushed = true
	turn := llm.TurnResult{Message: llm.Message{
		ToolCalls: []llm.ToolCall{
			{Name: "echo"},
			{Name: finalReportTool},
		},
	}}
	_, force := s.retryFinalNotAlone(context.Background(), turn)
	require.False(t, force)
	require.Len(t, s.msgs, 2)
	require.Len(t, s.msgs[0].ToolCalls, 1)
	require.Equal(t, finalReportTool, s.msgs[0].ToolCalls[0].Name)
	require.True(t, s.needsFinalTurn)
}

func TestRecoverAndRetryCallModel_DiscardsPendingToolBatch(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)
	s.cfg.NoContextSummarization = true

	batch := newIncrementalToolBatch(s, context.Background())
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	tc := llm.ToolCall{Index: 0, Name: "echo", Arguments: json.RawMessage(`{"x":1}`)}
	require.NoError(t, batch.executeToolCall(tc))
	s.pendingToolBatch = batch
	s.incrementalToolResultsFlushed = true

	_, report, err := s.recoverAndRetryCallModel(context.Background(), false, errors.New("context tokens exceeded"))
	require.NoError(t, err)
	require.NotNil(t, report)
	require.Nil(t, s.pendingToolBatch)
	require.False(t, s.incrementalToolResultsFlushed)
}

func TestExecuteToolBatch_IncrementalFastPath(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(streamTestEchoTool{})
	s := newBatchTestRunState(t, reg)

	batch := newIncrementalToolBatch(s, context.Background())
	require.NoError(t, batch.beginChunk())
	require.NoError(t, batch.beginChunk())
	tc := llm.ToolCall{Index: 0, Name: "echo", Arguments: json.RawMessage(`{"k":"v"}`)}
	require.NoError(t, batch.executeToolCall(tc))
	s.pendingToolBatch = batch

	before := len(s.msgs)
	_, done, err := s.executeToolBatch(context.Background(), llm.TurnResult{
		Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}},
	})
	require.NoError(t, err)
	require.False(t, done)
	require.Nil(t, s.pendingToolBatch)
	require.Greater(t, len(s.msgs), before)
}

func TestExecuteToolBatch_GWaitNonContextError(t *testing.T) {
	boom := errors.New("boom")
	reg := tools.NewRegistry()
	reg.Register(batchTestTool{name: "tool_a"})
	reg.Register(batchTestTool{name: "tool_b"})
	s := newBatchTestRunState(t, reg)

	toolExecTestHook = func(callIndex int, out *toolExecOutcome) {
		if callIndex == 1 {
			out.err = boom
		}
	}
	t.Cleanup(func() { toolExecTestHook = nil })

	_, done, err := s.executeToolBatch(context.Background(), llm.TurnResult{
		Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{Name: "tool_a"},
			{Name: "tool_b"},
		}},
	})
	require.ErrorIs(t, err, boom)
	require.True(t, done)
}

type metricPrefetchCW struct {
	calls int
}

func (m *metricPrefetchCW) GetMetricData(_ context.Context, _ *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	m.calls++
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	return &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id: aws.String("connections"), Timestamps: []time.Time{ts}, Values: []float64{1},
		}},
	}, nil
}

func (m *metricPrefetchCW) DescribeAlarms(context.Context, *cloudwatch.DescribeAlarmsInput, ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return &cloudwatch.DescribeAlarmsOutput{}, nil
}

func TestExecuteToolBatch_PrefetchesMetricCalls(t *testing.T) {
	cw := &metricPrefetchCW{}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})
	s := newBatchTestRunState(t, reg)
	s.deps.AWS = &clients.AWSClients{CloudWatch: cw}
	s.deps.Breakers = guard.NewBreakers()
	s.deps.State = &tools.ToolState{}
	s.deps.Limits = tools.Limits{MaxToolBytes: 64 * 1024}

	rawArgs := json.RawMessage(`{"db_instance_identifier":"prod-db","period":300}`)

	_, done, err := s.executeToolBatch(context.Background(), llm.TurnResult{
		Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{
			Name:      "rds_get_connections_metric",
			Arguments: rawArgs,
		}}},
	})
	require.NoError(t, err)
	require.False(t, done)
	require.Equal(t, 1, cw.calls)
	require.True(t, cwtools.TurnBatchActive(s.deps))
}

func TestExecuteToolBatch_SkipsMetricPrefetchOnCacheHit(t *testing.T) {
	cw := &metricPrefetchCW{}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})
	s := newBatchTestRunState(t, reg)
	s.deps.AWS = &clients.AWSClients{CloudWatch: cw}
	s.deps.Breakers = guard.NewBreakers()
	s.deps.State = &tools.ToolState{}
	s.deps.Limits = tools.Limits{MaxToolBytes: 64 * 1024}

	rawArgs := json.RawMessage(`{"db_instance_identifier":"prod-db","period":300}`)

	cacheKey := toolCacheKey("rds_get_connections_metric", rawArgs, s.deps.Target)
	s.toolCache.put(cacheKey, tools.Envelope{Outcome: tools.OutcomeOK, Summary: "cached"})

	_, done, err := s.executeToolBatch(context.Background(), llm.TurnResult{
		Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{
			Name:      "rds_get_connections_metric",
			Arguments: rawArgs,
		}}},
	})
	require.NoError(t, err)
	require.False(t, done)
	require.Equal(t, 0, cw.calls)
}

type fakeDroppedEventsReporter struct {
	audit.Emitter
	dropped int64
}

func (f *fakeDroppedEventsReporter) DroppedEvents() int64 {
	return f.dropped
}

func TestMetrics_DroppedEventsCounter(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	reporter := &fakeDroppedEventsReporter{dropped: 42}
	am, err := newAgentMetrics(mp.Meter("opsllama"), "test-model", reporter)
	require.NoError(t, err)
	defer func() { _ = am.Close() }()

	ctx := context.Background()
	var rm metricdata.ResourceMetrics
	err = reader.Collect(ctx, &rm)
	require.NoError(t, err)

	found := false
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "opsllama.audit_events_dropped_total" {
				found = true
				sum, ok := m.Data.(metricdata.Sum[int64])
				require.True(t, ok)
				require.Len(t, sum.DataPoints, 1)
				require.Equal(t, int64(42), sum.DataPoints[0].Value)
			}
		}
	}
	require.True(t, found, "expected metric opsllama.audit_events_dropped_total to be emitted")
}

func TestAgentMetrics_UncoveredBranches(t *testing.T) {
	// 1. Cover Close when am.reg is nil
	am := &agentMetrics{}
	require.NoError(t, am.Close())

	// 2. Cover setGauges else branches when limits are not configured
	am = &agentMetrics{}

	// Create budget with zero limits (unlimited, i.e., <= 0)
	budget := guard.NewBudget(guard.BudgetConfig{})

	// setGauges should hit both else branches
	am.setGauges(context.Background(), budget)

	require.Equal(t, int64(math.MaxInt64), am.contextTokensRemaining.Load())
	require.Equal(t, int64(math.MaxInt64), am.iterationsRemaining.Load())
}

// TestSummarizeHistory_ContextCanceledNotSummarizationFailed exercises the real
// summarisation path with a cancelled context.
//
// summarizeHistory wraps model-call failures in ErrSummarizationFailed, but
// guards that with an explicit `if ctx.Err() != nil { return ctx.Err() }` so a
// cancelled run is reported as cancellation rather than as a summarisation
// fault. The previous version of this test asserted
// `require.ErrorIs(context.Canceled, context.Canceled)` — it constructed the
// sentinel itself, ran no opsllama code, and would have kept passing if that
// guard were deleted.
func TestSummarizeHistory_ContextCanceledNotSummarizationFailed(t *testing.T) {
	srv := testfakes.NewFakeOllamaServer(t, []testfakes.OllamaTurn{{Content: "summary"}})
	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	s := newBatchTestRunState(t, tools.NewRegistry())
	s.client = client
	s.cfg.Out = io.Discard // summarizeHistory prints progress to cfg.Out
	// At least one assistant message at index >= 2 so a split point exists and
	// summarizeHistory proceeds to the model call.
	s.msgs = []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "task"},
		{Role: "assistant", Content: "first"},
		{Role: "user", Content: "more"},
		{Role: "assistant", Content: "second"},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the model call fails and ctx.Err() is set

	_, err = s.summarizeHistory(ctx, false)
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled,
		"a cancelled run must surface as cancellation")
	require.NotErrorIs(t, err, ErrSummarizationFailed,
		"cancellation must not be reported as a summarisation fault")
}

func TestTrackBreakerTurns(t *testing.T) {
	s := newBatchTestRunState(t, tools.NewRegistry())
	ctx := context.Background()
	breakerRes := []llm.ToolResult{{Envelope: tools.Envelope{Outcome: tools.OutcomeBreakerOpen}}}
	okRes := []llm.ToolResult{{Envelope: tools.Envelope{Outcome: tools.OutcomeOK}}}

	// 1 breaker_open turn must not force final_report yet.
	s.trackBreakerTurns(ctx, breakerRes)
	require.False(t, s.needsFinalTurn)
	require.Equal(t, 1, s.consecutiveBreakerTurns)

	// A successful turn resets the consecutive counter.
	s.trackBreakerTurns(ctx, okRes)
	require.False(t, s.needsFinalTurn)
	require.Equal(t, 0, s.consecutiveBreakerTurns)

	// 2 consecutive breaker_open turns nudge final_report and reset the counter.
	s.trackBreakerTurns(ctx, breakerRes)
	require.False(t, s.needsFinalTurn)
	initialMsgs := len(s.msgs)
	s.trackBreakerTurns(ctx, breakerRes)
	require.True(t, s.needsFinalTurn)
	require.Equal(t, 0, s.consecutiveBreakerTurns)
	require.Len(t, s.msgs, initialMsgs+1)
	require.Equal(t, "user", s.msgs[len(s.msgs)-1].Role)
	require.Contains(t, s.msgs[len(s.msgs)-1].Content, "final_report")
}

func TestBackendDisplayName(t *testing.T) {
	require.Equal(t, "Ollama", backendDisplayName("ollama"))
	require.Equal(t, "LLM", backendDisplayName(""))
	require.Equal(t, "vllm", backendDisplayName("vllm"))
}
