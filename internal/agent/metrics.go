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
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

// agentMetrics holds all OTel metric instruments for a single agent run.
// Use newAgentMetrics to construct; all instruments are no-op safe.
type agentMetrics struct {
	iterations             metric.Int64Counter
	toolCalls              metric.Int64Counter
	llmCalls               metric.Int64Counter
	breakerTrips           metric.Int64Counter
	runDuration            metric.Float64Histogram
	llmRequestDuration     metric.Float64Histogram
	promptTokens           metric.Int64Histogram
	completionTokens       metric.Int64Histogram
	contextTokensRemaining metric.Int64UpDownCounter

	// lastContextToksRemaining is used to compute the delta for the UpDownCounter.
	lastContextToksRemaining int64
}

// newAgentMetrics creates metric instruments under m. If m is nil a noop meter
// is used so callers without an OTel provider incur no panics or errors.
func newAgentMetrics(m metric.Meter) (*agentMetrics, error) {
	if m == nil {
		m = noop.NewMeterProvider().Meter("")
	}

	iterations, err := m.Int64Counter("opsllama.iterations",
		metric.WithDescription("Number of agent loop iterations completed"))
	if err != nil {
		return nil, err
	}

	toolCalls, err := m.Int64Counter("opsllama.tool_calls",
		metric.WithDescription("Number of tool executions"))
	if err != nil {
		return nil, err
	}

	llmCalls, err := m.Int64Counter("opsllama.llm_calls",
		metric.WithDescription("Number of Ollama chat requests"))
	if err != nil {
		return nil, err
	}

	breakerTrips, err := m.Int64Counter("opsllama.breaker_trips",
		metric.WithDescription("Number of circuit breaker trips (repeated-call or dependency breaker)"))
	if err != nil {
		return nil, err
	}

	runDuration, err := m.Float64Histogram("opsllama.run.duration_seconds",
		metric.WithDescription("Total agent run wall-clock duration"),
		metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}

	llmRequestDuration, err := m.Float64Histogram("opsllama.llm.request_duration_seconds",
		metric.WithDescription("Per-call Ollama chat request duration"),
		metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}

	promptTokens, err := m.Int64Histogram("opsllama.prompt_tokens",
		metric.WithDescription("Prompt (input) token count per LLM call"),
		metric.WithUnit("{token}"))
	if err != nil {
		return nil, err
	}

	completionTokens, err := m.Int64Histogram("opsllama.completion_tokens",
		metric.WithDescription("Completion (output) token count per LLM call"),
		metric.WithUnit("{token}"))
	if err != nil {
		return nil, err
	}

	contextTokensRemaining, err := m.Int64UpDownCounter("opsllama.context_tokens_remaining",
		metric.WithDescription("Estimated remaining context token budget after each LLM call"),
		metric.WithUnit("{token}"))
	if err != nil {
		return nil, err
	}

	return &agentMetrics{
		iterations:             iterations,
		toolCalls:              toolCalls,
		llmCalls:               llmCalls,
		breakerTrips:           breakerTrips,
		runDuration:            runDuration,
		llmRequestDuration:     llmRequestDuration,
		promptTokens:           promptTokens,
		completionTokens:       completionTokens,
		contextTokensRemaining: contextTokensRemaining,
	}, nil
}

func (am *agentMetrics) addIteration(ctx context.Context) {
	am.iterations.Add(ctx, 1)
}

func (am *agentMetrics) addToolCall(ctx context.Context, toolName string) {
	am.toolCalls.Add(ctx, 1, metric.WithAttributes(attribute.String("tool", toolName)))
}

func (am *agentMetrics) addBreakerTrip(ctx context.Context) {
	am.breakerTrips.Add(ctx, 1)
}

func (am *agentMetrics) recordLLMCall(ctx context.Context, dur time.Duration, promptToks, evalToks int) {
	am.llmCalls.Add(ctx, 1)
	am.llmRequestDuration.Record(ctx, dur.Seconds())
	am.promptTokens.Record(ctx, int64(promptToks))
	am.completionTokens.Record(ctx, int64(evalToks))
}

// setContextTokensRemaining updates the gauge to the given absolute value.
// When remaining is math.MaxInt (uncapped budget) the update is skipped.
func (am *agentMetrics) setContextTokensRemaining(ctx context.Context, remaining int) {
	if remaining == math.MaxInt {
		return
	}
	current := int64(remaining)
	delta := current - am.lastContextToksRemaining
	am.contextTokensRemaining.Add(ctx, delta)
	am.lastContextToksRemaining = current
}

func (am *agentMetrics) recordRunDuration(ctx context.Context, start time.Time) {
	am.runDuration.Record(ctx, time.Since(start).Seconds())
}
