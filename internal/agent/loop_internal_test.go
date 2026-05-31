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
	"unicode/utf8"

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
	assert.True(t, len(result) <= maxLogBodyBytes, "result should be <= maxLogBodyBytes")
	assert.Contains(t, result, "bytes truncated")
}

func TestTruncateLogBody_StrictCap(t *testing.T) {
	sizes := []int{
		maxLogBodyBytes + 1,
		maxLogBodyBytes + 10,
		maxLogBodyBytes + 100,
		maxLogBodyBytes + 1000,
		maxLogBodyBytes * 2,
		maxLogBodyBytes * 10,
	}
	for _, sz := range sizes {
		s := strings.Repeat("a", sz)
		res := truncateLogBody(s)
		assert.True(t, len(res) <= maxLogBodyBytes, "For input size %d, output length %d exceeded maxLogBodyBytes (%d)", sz, len(res), maxLogBodyBytes)
		assert.Contains(t, res, "bytes truncated")
	}
}

func TestTruncateAndScrubBody_SecretBoundary(t *testing.T) {
	jwt := "aaaaaaaaaa.bbbbbbbbbb.cccccccccc" // 32 characters
	prefix := strings.Repeat("a", maxLogBodyBytes-30)
	s := prefix + jwt + strings.Repeat("b", 500)

	res := truncateAndScrubBody(s)
	assert.Contains(t, res, "[REDACT")
	assert.NotContains(t, res, "bbbbbbbbbb")
	assert.True(t, len(res) <= maxLogBodyBytes)
}

func TestTruncateLogString_ExtremelySmallLimit(t *testing.T) {
	s := strings.Repeat("a", 100)
	for limit := 0; limit <= 10; limit++ {
		res := truncateLogString(s, limit)
		assert.True(t, len(res) <= limit, "For limit %d, output length %d exceeded limit", limit, len(res))
		assert.True(t, utf8.ValidString(res), "For limit %d, output was not valid UTF-8", limit)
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
