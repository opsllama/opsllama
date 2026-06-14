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
	"math"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/guard"
)

// unitToken is the OTel unit string for token-count instruments.
const unitToken = "{token}"

// DroppedEventsReporter defines the interface to report dropped audit events.
type DroppedEventsReporter interface {
	DroppedEvents() int64
}

// agentMetrics holds all OTel metric instruments for a single agent run.
// Use newAgentMetrics to construct; all instruments are no-op safe when
// deps.Meter is nil.
//
// Instrument names follow the opsllama.* convention from issue #4.
// Labels never include user-controlled strings (namespace, pod name, etc.)
// to prevent cardinality explosions.
type agentMetrics struct {
	model string // used as the "model" label on llm_calls
	reg   metric.Registration

	// Counters
	iterations      metric.Int64Counter // opsllama.iterations
	toolCalls       metric.Int64Counter // opsllama.tool_calls [tool, outcome]
	llmCalls        metric.Int64Counter // opsllama.llm_calls [model, outcome]
	breakerTrips    metric.Int64Counter // opsllama.breaker_trips [breaker]
	budgetExhausted metric.Int64Counter // opsllama.budget_exhausted [budget]

	// Histograms
	toolCallDuration metric.Float64Histogram // opsllama.tool_call_duration
	llmCallDuration  metric.Float64Histogram // opsllama.llm_call_duration
	llmEvalCount     metric.Int64Histogram   // opsllama.llm_eval_count
	toolOutputBytes  metric.Int64Histogram   // opsllama.tool_output_bytes

	// Observable gauges — recorded asynchronously via OTel callbacks backed by atomic values
	contextTokensRemaining atomic.Int64
	contextTokensUsed      atomic.Int64
	toolBytesAccumulated   atomic.Int64
	iterationsRemaining    atomic.Int64

	droppedReporter DroppedEventsReporter
}

// newAgentMetrics creates metric instruments under m tagged with model.
// If m is nil a noop meter is used, so callers without an OTel provider
// incur no panics or errors.
func newAgentMetrics(m metric.Meter, model string, auditWriter audit.Emitter) (*agentMetrics, error) {
	if m == nil {
		m = noop.NewMeterProvider().Meter("")
	}

	iterations, err := m.Int64Counter("opsllama.iterations",
		metric.WithDescription("Number of agent loop iterations started"))
	if err != nil {
		return nil, err
	}

	toolCalls, err := m.Int64Counter("opsllama.tool_calls",
		metric.WithDescription("Number of tool executions; labels: tool (registered name or __unknown__), outcome"))
	if err != nil {
		return nil, err
	}

	llmCalls, err := m.Int64Counter("opsllama.llm_calls",
		metric.WithDescription("Number of Ollama chat requests; labels: model, outcome"))
	if err != nil {
		return nil, err
	}

	breakerTrips, err := m.Int64Counter("opsllama.breaker_trips",
		metric.WithDescription("Circuit breaker trips; label: breaker (repeated-call | dependency)"))
	if err != nil {
		return nil, err
	}

	budgetExhausted, err := m.Int64Counter("opsllama.budget_exhausted",
		metric.WithDescription("Budget limit hits that terminate or block the run; label: budget"))
	if err != nil {
		return nil, err
	}

	toolCallDuration, err := m.Float64Histogram("opsllama.tool_call_duration",
		metric.WithDescription("Wall-clock time for a single tool execution"),
		metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}

	llmCallDuration, err := m.Float64Histogram("opsllama.llm_call_duration",
		metric.WithDescription("Wall-clock time for a single Ollama chat request"),
		metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}

	llmEvalCount, err := m.Int64Histogram("opsllama.llm_eval_count",
		metric.WithDescription("Generated (eval) token count per LLM call"),
		metric.WithUnit(unitToken))
	if err != nil {
		return nil, err
	}

	toolOutputBytes, err := m.Int64Histogram("opsllama.tool_output_bytes",
		metric.WithDescription("Serialised byte size of each tool result envelope"),
		metric.WithUnit("By"))
	if err != nil {
		return nil, err
	}

	contextTokensRemaining, err := m.Int64ObservableGauge("opsllama.context_tokens_remaining",
		metric.WithDescription("Estimated remaining context token budget after each LLM call"),
		metric.WithUnit(unitToken))
	if err != nil {
		return nil, err
	}

	toolBytesAccumulated, err := m.Int64ObservableGauge("opsllama.tool_bytes_accumulated",
		metric.WithDescription("Cumulative serialised bytes of tool result envelopes accumulated in the run so far"),
		metric.WithUnit("By"))
	if err != nil {
		return nil, err
	}

	iterationsRemaining, err := m.Int64ObservableGauge("opsllama.iterations_remaining",
		metric.WithDescription("Agent loop iterations remaining before the iteration budget is hit"),
		metric.WithUnit("{iteration}"))
	if err != nil {
		return nil, err
	}

	contextTokensUsed, err := m.Int64ObservableGauge("opsllama.context_tokens_used",
		metric.WithDescription("Active context tokens consumed by the current conversation history in the run"),
		metric.WithUnit(unitToken))
	if err != nil {
		return nil, err
	}
	var droppedReporter DroppedEventsReporter
	var auditEventsDropped metric.Int64ObservableCounter
	if reporter, ok := auditWriter.(DroppedEventsReporter); ok {
		droppedReporter = reporter
		var err error
		auditEventsDropped, err = m.Int64ObservableCounter("opsllama.audit_events_dropped_total",
			metric.WithDescription("Number of audit events dropped due to write or marshal failures"))
		if err != nil {
			return nil, err
		}
	}

	am := &agentMetrics{
		model:            model,
		iterations:       iterations,
		toolCalls:        toolCalls,
		llmCalls:         llmCalls,
		breakerTrips:     breakerTrips,
		budgetExhausted:  budgetExhausted,
		toolCallDuration: toolCallDuration,
		llmCallDuration:  llmCallDuration,
		llmEvalCount:     llmEvalCount,
		toolOutputBytes:  toolOutputBytes,
		droppedReporter:  droppedReporter,
	}

	// Initialize atomic values
	am.contextTokensRemaining.Store(math.MaxInt64)
	am.contextTokensUsed.Store(0)
	am.toolBytesAccumulated.Store(0)
	am.iterationsRemaining.Store(math.MaxInt64)

	// Register multi-instrument callback for asynchronous gauges/counters
	var instruments []metric.Observable
	instruments = append(instruments, contextTokensRemaining, contextTokensUsed, toolBytesAccumulated, iterationsRemaining)
	if auditEventsDropped != nil {
		instruments = append(instruments, auditEventsDropped)
	}

	reg, err := m.RegisterCallback(func(_ context.Context, obs metric.Observer) error {
		obs.ObserveInt64(contextTokensRemaining, am.contextTokensRemaining.Load())
		obs.ObserveInt64(contextTokensUsed, am.contextTokensUsed.Load())
		obs.ObserveInt64(toolBytesAccumulated, am.toolBytesAccumulated.Load())
		obs.ObserveInt64(iterationsRemaining, am.iterationsRemaining.Load())
		if auditEventsDropped != nil {
			obs.ObserveInt64(auditEventsDropped, am.droppedReporter.DroppedEvents())
		}
		return nil
	}, instruments...)
	if err != nil {
		return nil, err
	}
	am.reg = reg

	return am, nil
}

// Close unregisters the asynchronous multi-instrument callback to prevent resource leaks.
func (am *agentMetrics) Close() error {
	if am.reg != nil {
		return am.reg.Unregister()
	}
	return nil
}

func (am *agentMetrics) addIteration(ctx context.Context) {
	am.iterations.Add(ctx, 1)
}

// addToolCall records one tool execution. toolName must be a registered tool
// name (or the sentinel "__unknown__" for hallucinated names) to bound
// cardinality; outcome is the string form of tools.Outcome.
func (am *agentMetrics) addToolCall(ctx context.Context, toolName, outcome string) {
	am.toolCalls.Add(ctx, 1,
		metric.WithAttributes(
			attribute.String("tool", toolName),
			attribute.String("outcome", outcome),
		))
}

// addBreakerTrip increments the breaker trip counter. kind is one of
// "repeated-call" (loop-level repeated-action breaker) or "dependency"
// (gobreaker circuit breaker for Kubernetes / EKS / etc.).
func (am *agentMetrics) addBreakerTrip(ctx context.Context, kind string) {
	am.breakerTrips.Add(ctx, 1, metric.WithAttributes(attribute.String("breaker", kind)))
}

// addBudgetExhausted increments the budget exhausted counter. budgetKind is
// one of: "wall_clock", "iterations", "tool_calls", "context_tokens", "tool_bytes".
func (am *agentMetrics) addBudgetExhausted(ctx context.Context, budgetKind string) {
	am.budgetExhausted.Add(ctx, 1, metric.WithAttributes(attribute.String("budget", budgetKind)))
}

// recordLLMCall records one Ollama chat call with its outcome, duration, and
// generated token count. outcome is "success" or "error".
func (am *agentMetrics) recordLLMCall(ctx context.Context, dur time.Duration, outcome string, evalToks int) {
	am.llmCalls.Add(ctx, 1,
		metric.WithAttributes(
			attribute.String("model", am.model),
			attribute.String("outcome", outcome),
		))
	am.llmCallDuration.Record(ctx, dur.Seconds())
	if outcome == "success" {
		am.llmEvalCount.Record(ctx, int64(evalToks))
	}
}

// recordToolCall records timing and output size for one completed tool
// execution. toolName and outcome must be low-cardinality safe values.
func (am *agentMetrics) recordToolCall(ctx context.Context, toolName, outcome string, dur time.Duration, outputBytes int) {
	am.toolCallDuration.Record(ctx, dur.Seconds())
	am.toolOutputBytes.Record(ctx, int64(outputBytes))
	am.addToolCall(ctx, toolName, outcome)
}

// setGauges updates all three absolute-value gauges from the current budget
// snapshot. Call after each LLM call or tool execution.
func (am *agentMetrics) setGauges(_ context.Context, budget *guard.Budget) {
	if remaining := budget.ContextTokensRemaining(); remaining != math.MaxInt {
		am.contextTokensRemaining.Store(int64(remaining))
	} else {
		am.contextTokensRemaining.Store(math.MaxInt64)
	}
	am.contextTokensUsed.Store(int64(budget.ActiveContext()))
	am.toolBytesAccumulated.Store(int64(budget.ToolBytesUsed()))
	if ir := budget.IterationsRemaining(); ir != math.MaxInt {
		am.iterationsRemaining.Store(int64(ir))
	} else {
		am.iterationsRemaining.Store(math.MaxInt64)
	}
}
