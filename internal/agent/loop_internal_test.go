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
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestTruncateLogBody_ShortContent(t *testing.T) {
	assert.Equal(t, `{"key":"value"}`, truncateLogBody(`{"key":"value"}`))
}

func TestTruncateLogBody_Empty(t *testing.T) {
	assert.Equal(t, "", truncateLogBody(""))
}

func TestTruncateLogBody_AtLimit(t *testing.T) {
	s := strings.Repeat("a", maxLogBodyBytes)
	assert.Equal(t, s, truncateLogBody(s))
}

func TestTruncateLogBody_OverLimit(t *testing.T) {
	const extra = 1000
	s := strings.Repeat("a", maxLogBodyBytes+extra)
	result := truncateLogBody(s)
	assert.Contains(t, result, "bytes truncated")
	assert.Less(t, len(result), len(s))
}

func TestTruncateLogBody_AlwaysTruncates(t *testing.T) {
	s := strings.Repeat("a", maxLogBodyBytes+1)
	result := truncateLogBody(s)
	assert.NotEqual(t, s, result)
	assert.Contains(t, result, "bytes truncated")
}

func TestTruncateLogBody_RuneBoundary(t *testing.T) {
	prefix := strings.Repeat("a", maxLogBodyBytes-1)
	s := prefix + "é" + strings.Repeat("b", 100)
	result := truncateLogBody(s)
	assert.True(t, len(result) <= maxLogBodyBytes+50, "result should be near cap")
	assert.Contains(t, result, "bytes truncated")
}

// TestTruncateLogBody_NeverExceedsCap verifies the returned string, including
// the appended truncation suffix, never exceeds maxLogBodyBytes regardless of
// how far the input overshoots the cap.
func TestTruncateLogBody_NeverExceedsCap(t *testing.T) {
	for _, extra := range []int{1, 100, 1000, 1_000_000} {
		s := strings.Repeat("a", maxLogBodyBytes+extra)
		result := truncateLogBody(s)
		assert.LessOrEqualf(t, len(result), maxLogBodyBytes,
			"result (incl. suffix) must stay within cap for extra=%d", extra)
		assert.Contains(t, result, "bytes truncated")
	}
}

// TestScrubLogBody_CapsOversizedBody verifies scrubLogBody enforces the final
// size cap on an oversized payload.
func TestScrubLogBody_CapsOversizedBody(t *testing.T) {
	s := strings.Repeat("a", maxLogBodyBytes+scrubMarginBytes+5000)
	result := scrubLogBody(s)
	assert.LessOrEqual(t, len(result), maxLogBodyBytes)
	assert.Contains(t, result, "bytes truncated")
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

	assert.NotContains(t, result, secret, "raw secret must not leak")
	assert.Contains(t, result, "[REDACTED]", "secret should be redacted")
	assert.LessOrEqual(t, len(result), maxLogBodyBytes)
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

		assert.NotContainsf(t, result, secret, "raw secret leaked at start=%d", start)
		assert.NotContainsf(t, result, rawPrefix, "raw secret prefix leaked at start=%d", start)
		assert.LessOrEqualf(t, len(result), maxLogBodyBytes, "cap exceeded at start=%d", start)
	}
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
			am, err := newAgentMetrics(m, "test-model")
			require.Error(t, err)
			assert.Nil(t, am)
		})
	}
}

// TestMetrics_ExpectedInstrumentNames verifies that all 12 expected instruments
// are successfully created, register correctly, and are emitted upon collection.
func TestMetrics_ExpectedInstrumentNames(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	am, err := newAgentMetrics(mp.Meter("opsllama"), "test-model")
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
		assert.True(t, names[want], "expected metric %q to be emitted", want)
	}
}
