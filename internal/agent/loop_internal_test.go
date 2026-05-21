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
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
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
// of the 13 instrument-creation and registration points causes newAgentMetrics to propagate
// the error immediately.  This exercises every `if err != nil { return nil, err }`
// block in newAgentMetrics.
func TestNewAgentMetrics_InstrumentErrors(t *testing.T) {
	for i := 1; i <= 13; i++ {
		t.Run(fmt.Sprintf("fail_at_instrument_%d", i), func(t *testing.T) {
			m := &countingMeter{failOn: i}
			am, err := newAgentMetrics(m, "test-model")
			require.Error(t, err)
			assert.Nil(t, am)
		})
	}
}
