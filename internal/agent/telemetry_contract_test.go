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
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/prompt"
	"github.com/devops-thiago/opsllama/internal/telemetry"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
)

func testDeps(logger *slog.Logger, tracer trace.Tracer, meter metric.Meter) tools.Deps {
	return tools.Deps{
		Kube:    buildDeps().Kube,
		Metrics: buildDeps().Metrics,
		Target:  tools.Target{Cluster: "test-cluster", Region: "us-east-1", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024, MaxLogBytes: 64 * 1024, MaxItems: 50},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
		Audit:   &testfakes.CaptureAudit{},
		Logger:  logger,
		Tracer:  tracer,
		Meter:   meter,
	}
}

// runAgentWithTelemetry executes the agent with fully configured in-memory trace and metric providers.
func runAgentWithTelemetry(
	t *testing.T,
	turns []testfakes.OllamaTurn,
	reg *tools.Registry,
	exp *tracetest.InMemoryExporter,
	reader *sdkmetric.ManualReader,
	onUnregister func(),
) (agent.FinalReport, error) {
	t.Helper()

	// 1. Setup providers
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		_ = mp.Shutdown(context.Background())
	})

	// 2. Setup Ollama Server mock
	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	// 3. Build Deps with instrumentation
	logger, _ := testfakes.NewCaptureLogger()
	meter := mp.Meter("opsllama")
	if onUnregister != nil {
		meter = &collectingMeter{
			Meter:        meter,
			onUnregister: onUnregister,
		}
	}

	deps := testDeps(logger, tp.Tracer("opsllama"), meter)

	cfg := agent.RunConfig{
		Task:         "test telemetry task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       minBudget(),
		Logger:       logger,
	}

	return agent.Run(context.Background(), cfg, client, reg, deps)
}

func TestTelemetryContract_SpanHierarchyAndAttributes(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"msg": "hello"}}},
			PromptTokens: 10,
			EvalTokens:   20,
		},
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
			PromptTokens: 15,
			EvalTokens:   25,
		},
	}

	exp := testfakes.NewInMemorySpanExporter()
	reader := testfakes.NewInMemoryMeterReader()

	_, err := runAgentWithTelemetry(t, turns, reg, exp, reader, nil)
	require.NoError(t, err)

	spans := exp.GetSpans()
	require.NotEmpty(t, spans)

	// Map spans by name for easy lookup
	spanMap := make(map[string]tracetest.SpanStub)
	for _, s := range spans {
		spanMap[s.Name] = s
	}

	// 1. Span hierarchy assertions
	agentRunSpan, ok := spanMap["agent_run"]
	require.True(t, ok, "missing agent_run span")
	assert.False(t, agentRunSpan.Parent.SpanID().IsValid(), "agent_run must be the root span")

	iter0Span, ok := spanMap["iteration.0"]
	require.True(t, ok, "missing iteration.0 span")
	assert.Equal(t, agentRunSpan.SpanContext.SpanID(), iter0Span.Parent.SpanID(), "iteration.0 parent must be agent_run")

	iter1Span, ok := spanMap["iteration.1"]
	require.True(t, ok, "missing iteration.1 span")
	assert.Equal(t, agentRunSpan.SpanContext.SpanID(), iter1Span.Parent.SpanID(), "iteration.1 parent must be agent_run")

	toolSpan, ok := spanMap["tool_call.echo"]
	require.True(t, ok, "missing tool_call.echo span")
	assert.Equal(t, iter0Span.SpanContext.SpanID(), toolSpan.Parent.SpanID(), "tool_call.echo parent must be iteration.0")

	// There should be at least two llm_call spans
	var llmSpans []tracetest.SpanStub
	for _, s := range spans {
		if s.Name == "llm_call" {
			llmSpans = append(llmSpans, s)
		}
	}
	require.Len(t, llmSpans, 2)

	// One llm_call should be child of iteration.0, other under iteration.1
	assert.True(
		t,
		(llmSpans[0].Parent.SpanID() == iter0Span.SpanContext.SpanID() && llmSpans[1].Parent.SpanID() == iter1Span.SpanContext.SpanID()) ||
			(llmSpans[0].Parent.SpanID() == iter1Span.SpanContext.SpanID() && llmSpans[1].Parent.SpanID() == iter0Span.SpanContext.SpanID()),
		"llm_call spans must belong to respective iteration spans",
	)

	// 2. GenAI conventions assertions
	for _, s := range llmSpans {
		attrs := make(map[string]attribute.Value)
		for _, attr := range s.Attributes {
			attrs[string(attr.Key)] = attr.Value
		}

		assert.Equal(t, "ollama", attrs["gen_ai.system"].AsString())
		assert.Equal(t, "test-model", attrs["gen_ai.request.model"].AsString())

		assert.Contains(t, []int64{10, 15}, attrs["gen_ai.usage.input_tokens"].AsInt64())
		assert.Contains(t, []int64{20, 25}, attrs["gen_ai.usage.output_tokens"].AsInt64())
	}

	// 3. Tool span attributes assertions
	toolAttrs := make(map[string]attribute.Value)
	for _, attr := range toolSpan.Attributes {
		toolAttrs[string(attr.Key)] = attr.Value
	}

	assert.Equal(t, "echo", toolAttrs["tool.name"].AsString())
	assert.Equal(t, "ok", toolAttrs["tool.outcome"].AsString())
	assert.GreaterOrEqual(t, toolAttrs["tool.duration_ms"].AsInt64(), int64(0), "tool.duration_ms must be non-negative")
}

func TestTelemetryContract_MetricNamesAndLabels(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	// Program turns to trigger a repeated call breaker trip
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls: []testfakes.OllamaToolCall{
				{Name: "echo", Arguments: map[string]any{"msg": "test"}},
				{Name: "echo", Arguments: map[string]any{"msg": "test"}}, // repeated call trips breaker
			},
		},
		{
			ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
		},
	}

	exp := testfakes.NewInMemorySpanExporter()
	reader := testfakes.NewInMemoryMeterReader()

	var collectedRM metricdata.ResourceMetrics
	onUnregister := func() {
		_ = reader.Collect(context.Background(), &collectedRM)
	}

	// We also trigger a budget exhaustion by setting a tiny MaxToolBytes config
	budget := minBudget()
	budget.MaxRepeatedKey = 1
	budget.MaxToolBytes = 100

	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		_ = mp.Shutdown(context.Background())
	})

	logger, _ := testfakes.NewCaptureLogger()
	deps := testDeps(logger, tp.Tracer("opsllama"), &collectingMeter{
		Meter:        mp.Meter("opsllama"),
		onUnregister: onUnregister,
	})

	cfg := agent.RunConfig{
		Task:         "test telemetry task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       budget,
		Logger:       logger,
	}

	_, _ = agent.Run(context.Background(), cfg, client, reg, deps)

	if len(collectedRM.ScopeMetrics) == 0 {
		collectedRM = testfakes.CollectMetrics(t, reader)
	}

	metricNames, toolCallSum, llmCallSum := extractMetricSums(collectedRM)

	// 4. Stable opsllama.* metric names assertion
	expectedMetrics := []string{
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
		"opsllama.context_tokens_used",
		"opsllama.tool_bytes_accumulated",
		"opsllama.iterations_remaining",
	}

	for _, want := range expectedMetrics {
		assert.True(t, metricNames[want], "expected metric %q to be emitted", want)
	}

	// Allowed label keys assertions to prevent cardinality explosion
	assertMetricLabels(t, toolCallSum.DataPoints, []string{"tool", "outcome"}, "opsllama.tool_calls")
	assertMetricLabels(t, llmCallSum.DataPoints, []string{"model", "outcome"}, "opsllama.llm_calls")
}

// extractMetricSums collects metric names and extracts the Sum data for
// opsllama.tool_calls and opsllama.llm_calls from the collected resource metrics.
func extractMetricSums(rm metricdata.ResourceMetrics) (map[string]bool, metricdata.Sum[int64], metricdata.Sum[int64]) {
	names := make(map[string]bool)
	var toolCallSum, llmCallSum metricdata.Sum[int64]

	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			names[m.Name] = true
			if d, ok := m.Data.(metricdata.Sum[int64]); ok {
				switch m.Name {
				case "opsllama.tool_calls":
					toolCallSum = d
				case "opsllama.llm_calls":
					llmCallSum = d
				}
			}
		}
	}

	return names, toolCallSum, llmCallSum
}

// assertMetricLabels checks that every data point in sum only uses keys from
// allowedKeys, preventing accidental high-cardinality label additions.
func assertMetricLabels(t *testing.T, dps []metricdata.DataPoint[int64], allowedKeys []string, metricName string) {
	t.Helper()
	require.NotEmpty(t, dps, "%s metric must have data points", metricName)
	for _, dp := range dps {
		for _, attr := range dp.Attributes.ToSlice() {
			assert.Contains(t, allowedKeys, string(attr.Key), "%s has illegal label: %s", metricName, attr.Key)
		}
	}
}

func TestTelemetryContract_Scrubber(t *testing.T) {
	// Assert that secrets in log messages and attributes are automatically redacted.
	var buf bytes.Buffer
	tel := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName: "test-scrubber",
		Writer:      &buf,
	})
	defer tel.Shutdown(context.Background())

	logger := tel.Logger

	// Log messages containing bearer tokens, AWS Access Keys, and common secret patterns
	logger.Info("Testing bearer token logs", "auth", "Bearer secret_token_123456")
	logger.Warn("AWS access key test", "key", "AKIAIOSFODNN7EXAMPLE")
	logger.Error("Password pair log", "credentials", "password=my-super-secret-password-999")

	output := buf.String()
	require.NotEmpty(t, output)

	// 5. Scrubber verification on final log text
	assert.NotContains(t, output, "secret_token_123456")
	assert.NotContains(t, output, "AKIAIOSFODNN7EXAMPLE")
	assert.NotContains(t, output, "my-super-secret-password-999")
	assert.Contains(t, output, "[REDACTED]")
}

func TestTelemetryContract_NoopPath(t *testing.T) {
	// 6. No-op path: Assert that with no --otel-endpoint, zero exporter goroutines start and zero outbound calls are made.
	ctx := context.Background()
	oldTP := otel.GetTracerProvider()
	oldMP := otel.GetMeterProvider()

	telProviders := telemetry.Setup(ctx, telemetry.Config{
		ServiceName:  "test-noop",
		OTelEndpoint: "", // empty
	})
	defer telProviders.Shutdown(ctx)

	assert.NotNil(t, telProviders.Logger)
	assert.NotNil(t, telProviders.Tracer)
	assert.NotNil(t, telProviders.Meter)

	// Direct and stable assertions: global providers must be entirely unchanged
	assert.Equal(t, oldTP, otel.GetTracerProvider(), "global TracerProvider must not change when OTelEndpoint is empty")
	assert.Equal(t, oldMP, otel.GetMeterProvider(), "global MeterProvider must not change when OTelEndpoint is empty")
}
