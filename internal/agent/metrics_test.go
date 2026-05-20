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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/guard"
	ollama "github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/prompt"
	"github.com/devops-thiago/opsllama/internal/testutil"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// runLoopWithMeter runs the agent loop with a real MeterProvider backed by the
// given ManualReader, returning the collected metrics after the run.
func runLoopWithMeter(
	t *testing.T,
	turns []testutil.OllamaTurn,
	reg *tools.Registry,
	reader *sdkmetric.ManualReader,
) (agent.FinalReport, metricdata.ResourceMetrics) {
	t.Helper()

	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	srv := testutil.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	deps := buildDeps()
	deps.Meter = mp.Meter("opsllama")

	logger, _ := testutil.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       minBudget(),
		Logger:       logger,
	}

	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)

	rm := testutil.CollectMetrics(t, reader)
	return report, rm
}

// metricNames returns the names of all metrics present in rm.
func metricNames(rm metricdata.ResourceMetrics) []string {
	var names []string
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			names = append(names, m.Name)
		}
	}
	return names
}

// attributeValues returns the set of string values for attribute key across all
// data points of an Int64 sum metric named metricName within rm.
func attributeValues(rm metricdata.ResourceMetrics, metricName, key string) []string {
	var vals []string
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != metricName {
				continue
			}
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range d.DataPoints {
					for _, attr := range dp.Attributes.ToSlice() {
						if string(attr.Key) == key {
							vals = append(vals, attr.Value.AsString())
						}
					}
				}
			}
		}
	}
	return vals
}

// ─── metric name coverage ────────────────────────────────────────────────────

func TestMetrics_ExpectedInstrumentNames(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("k8s_get_pod"))
	reg.Register(agent.FinalReportTool{})

	reader := testutil.NewInMemoryMeterReader()
	_, rm := runLoopWithMeter(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "k8s_get_pod", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, reader)

	names := metricNames(rm)

	wantNames := []string{
		"opsllama.iterations",
		"opsllama.tool_calls",
		"opsllama.llm_calls",
		"opsllama.llm_call_duration",
		"opsllama.llm_eval_count",
		"opsllama.tool_call_duration",
		"opsllama.tool_output_bytes",
		"opsllama.context_tokens_remaining",
		"opsllama.tool_bytes_accumulated",
		"opsllama.iterations_remaining",
	}
	for _, want := range wantNames {
		assert.Contains(t, names, want, "expected metric %q to be emitted", want)
	}
}

// ─── cardinality guard ───────────────────────────────────────────────────────

func TestMetrics_HallucinatedToolNameSanitised(t *testing.T) {
	reg := tools.NewRegistry()
	// "hallucinated_tool" is NOT registered — only final_report is.
	reg.Register(agent.FinalReportTool{})

	reader := testutil.NewInMemoryMeterReader()
	_, rm := runLoopWithMeter(t, []testutil.OllamaTurn{
		// The model calls a tool that doesn't exist, then falls back to final_report.
		{ToolCalls: []testutil.OllamaToolCall{{Name: "hallucinated_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, reader)

	toolAttrs := attributeValues(rm, "opsllama.tool_calls", "tool")
	for _, v := range toolAttrs {
		assert.NotEqual(t, "hallucinated_tool", v,
			"raw LLM-generated tool name must never appear as a metric label")
	}
	assert.Contains(t, toolAttrs, "__unknown__",
		"hallucinated names should be mapped to the __unknown__ sentinel")
}

// ─── label correctness ───────────────────────────────────────────────────────

func TestMetrics_ToolCallsHaveToolAndOutcomeLabels(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	reader := testutil.NewInMemoryMeterReader()
	_, rm := runLoopWithMeter(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "my_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, reader)

	toolNames := attributeValues(rm, "opsllama.tool_calls", "tool")
	outcomes := attributeValues(rm, "opsllama.tool_calls", "outcome")

	assert.Contains(t, toolNames, "my_tool")
	assert.NotEmpty(t, outcomes, "opsllama.tool_calls must carry an outcome label")
}

func TestMetrics_LLMCallsHaveModelAndOutcomeLabels(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	reader := testutil.NewInMemoryMeterReader()
	_, rm := runLoopWithMeter(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, reader)

	models := attributeValues(rm, "opsllama.llm_calls", "model")
	outcomes := attributeValues(rm, "opsllama.llm_calls", "outcome")

	assert.NotEmpty(t, models, "opsllama.llm_calls must carry a model label")
	assert.NotEmpty(t, outcomes, "opsllama.llm_calls must carry an outcome label")
}

// ─── breaker_trips counter ────────────────────────────────────────────────────

func TestMetrics_BreakerTrip_RepeatedCall(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	// MaxRepeatedKey=1 means the breaker opens on the 2nd identical call.
	tinyBudget := guard.BudgetConfig{
		MaxIterations:    20,
		MaxToolCalls:     40,
		MaxRepeatedKey:   1,
		MaxContextTokens: 180_000,
	}

	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(testutil.NewInMemoryMeterReader()))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	reader := testutil.NewInMemoryMeterReader()
	mp2 := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp2.Shutdown(context.Background()) })

	srv := testutil.NewFakeOllamaServer(t, []testutil.OllamaTurn{
		// Same tool twice in one turn → second call triggers repeated-call breaker.
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "my_tool", Arguments: map[string]any{}},
			{Name: "my_tool", Arguments: map[string]any{}},
		}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	})
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	deps := buildDeps()
	deps.Meter = mp2.Meter("opsllama")
	logger, _ := testutil.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       tinyBudget,
		Logger:       logger,
	}

	_, _ = agent.Run(context.Background(), cfg, client, reg, deps)

	rm := testutil.CollectMetrics(t, reader)
	breakers := attributeValues(rm, "opsllama.breaker_trips", "breaker")
	assert.NotEmpty(t, breakers, "expected opsllama.breaker_trips to be emitted")
	assert.Contains(t, breakers, "repeated-call",
		"repeated identical tool calls should set breaker=repeated-call")
	// Only low-cardinality values are allowed.
	for _, v := range breakers {
		assert.Contains(t, []string{"repeated-call", "dependency"}, v,
			"breaker label must be one of the allowed low-cardinality values")
	}
}

func TestMetrics_BreakerTrip_Dependency(t *testing.T) {
	// A tool that always returns OutcomeBreakerOpen simulates a dependency circuit
	// breaker (e.g., gobreaker opened inside the tool itself).
	depBreakerTool := stubTool{
		name: "dep_breaker_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{
				Outcome: tools.OutcomeBreakerOpen,
				Summary: "dependency circuit breaker open",
			}, nil
		},
	}
	reg := tools.NewRegistry()
	reg.Register(depBreakerTool)
	reg.Register(agent.FinalReportTool{})

	reader := testutil.NewInMemoryMeterReader()
	_, rm := runLoopWithMeter(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "dep_breaker_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, reader)

	breakers := attributeValues(rm, "opsllama.breaker_trips", "breaker")
	assert.Contains(t, breakers, "dependency",
		"tools returning OutcomeBreakerOpen should set breaker=dependency")
}

// ─── budget_exhausted counter ─────────────────────────────────────────────────

func TestMetrics_BudgetExhausted_Iterations(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	// Budget of 1 iteration — should exhaust after the first model call.
	tinyBudget := guard.BudgetConfig{
		MaxIterations:    1,
		MaxToolCalls:     100,
		MaxContextTokens: 180_000,
		MaxWallClock:     0,
	}

	reader := testutil.NewInMemoryMeterReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	srv := testutil.NewFakeOllamaServer(t, []testutil.OllamaTurn{
		// First turn: call my_tool (uses iteration 1).
		{ToolCalls: []testutil.OllamaToolCall{{Name: "my_tool", Arguments: map[string]any{}}}},
		// Second turn would need iteration 2, which is over budget.
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	})
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	deps := buildDeps()
	deps.Meter = mp.Meter("opsllama")
	logger, _ := testutil.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       tinyBudget,
		Logger:       logger,
	}

	report, _ := agent.Run(context.Background(), cfg, client, reg, deps)
	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)

	rm := testutil.CollectMetrics(t, reader)
	budgets := attributeValues(rm, "opsllama.budget_exhausted", "budget")
	assert.NotEmpty(t, budgets, "expected opsllama.budget_exhausted to be emitted")
}

func TestMetrics_BudgetExhausted_ToolCalls(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	// MaxToolCalls=1: the second tool call in the same turn exceeds the limit.
	tinyBudget := guard.BudgetConfig{
		MaxIterations:    10,
		MaxToolCalls:     1,
		MaxContextTokens: 180_000,
	}

	reader := testutil.NewInMemoryMeterReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	srv := testutil.NewFakeOllamaServer(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{
			{Name: "my_tool", Arguments: map[string]any{}},
			{Name: "my_tool", Arguments: map[string]any{}}, // hits MaxToolCalls
		}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	})
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	deps := buildDeps()
	deps.Meter = mp.Meter("opsllama")
	logger, _ := testutil.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       tinyBudget,
		Logger:       logger,
	}

	report, _ := agent.Run(context.Background(), cfg, client, reg, deps)
	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)

	rm := testutil.CollectMetrics(t, reader)
	budgets := attributeValues(rm, "opsllama.budget_exhausted", "budget")
	assert.Contains(t, budgets, "tool_calls",
		"opsllama.budget_exhausted should be emitted with budget=tool_calls")
}

func TestMetrics_BudgetExhausted_ToolBytes(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	// MaxToolBytes=1: any tool result (>1 byte) exceeds the limit immediately.
	tinyBudget := guard.BudgetConfig{
		MaxIterations:    10,
		MaxToolCalls:     100,
		MaxToolBytes:     1,
		MaxContextTokens: 180_000,
	}

	reader := testutil.NewInMemoryMeterReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	srv := testutil.NewFakeOllamaServer(t, []testutil.OllamaTurn{
		{ToolCalls: []testutil.OllamaToolCall{{Name: "my_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testutil.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	})
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	deps := buildDeps()
	deps.Meter = mp.Meter("opsllama")
	logger, _ := testutil.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       tinyBudget,
		Logger:       logger,
	}

	report, _ := agent.Run(context.Background(), cfg, client, reg, deps)
	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)

	rm := testutil.CollectMetrics(t, reader)
	budgets := attributeValues(rm, "opsllama.budget_exhausted", "budget")
	assert.Contains(t, budgets, "tool_bytes",
		"opsllama.budget_exhausted should be emitted with budget=tool_bytes")
}
