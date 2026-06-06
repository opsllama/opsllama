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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/guard"
	ollama "github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/prompt"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
)

type collectingMeter struct {
	metric.Meter
	onUnregister func()
}

func (m *collectingMeter) RegisterCallback(f metric.Callback, instruments ...metric.Observable) (metric.Registration, error) {
	reg, err := m.Meter.RegisterCallback(f, instruments...)
	if err != nil {
		return nil, err
	}
	return &collectingRegistration{
		Registration: reg,
		onUnregister: m.onUnregister,
	}, nil
}

type collectingRegistration struct {
	metric.Registration
	onUnregister func()
}

func (r *collectingRegistration) Unregister() error {
	if r.onUnregister != nil {
		r.onUnregister()
	}
	return r.Registration.Unregister()
}

// runLoopWithMeter runs the agent loop backed by reader and budget, returning
// the final report and a collected metric snapshot.
func runLoopWithMeter(
	t *testing.T,
	turns []testfakes.OllamaTurn,
	reg *tools.Registry,
	reader *sdkmetric.ManualReader,
	budget guard.BudgetConfig,
) (agent.FinalReport, metricdata.ResourceMetrics) {
	t.Helper()

	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	deps := buildDeps()

	var collectedRM metricdata.ResourceMetrics
	deps.Meter = &collectingMeter{
		Meter: mp.Meter("opsllama"),
		onUnregister: func() {
			_ = reader.Collect(context.Background(), &collectedRM)
		},
	}

	logger, _ := testfakes.NewCaptureLogger()
	cfg := agent.RunConfig{
		Task:         "test task",
		SystemPrompt: prompt.SystemPrompt,
		Budget:       budget,
		Logger:       logger,
	}

	report, runErr := agent.Run(context.Background(), cfg, client, reg, deps)
	require.NoError(t, runErr)

	// If the callback wasn't unregistered or we didn't collect for any reason,
	// fallback to collecting metrics now.
	if len(collectedRM.ScopeMetrics) == 0 {
		collectedRM = testfakes.CollectMetrics(t, reader)
	}
	return report, collectedRM
}

// attributeValuesFromSum returns the string values for attribute key across
// all data points of a Sum[int64] metric.
func attributeValuesFromSum(d metricdata.Sum[int64], key string) []string {
	var vals []string
	for _, dp := range d.DataPoints {
		for _, attr := range dp.Attributes.ToSlice() {
			if string(attr.Key) == key {
				vals = append(vals, attr.Value.AsString())
			}
		}
	}
	return vals
}

// attributeValues returns the string values of attribute key across all
// data points of an Int64 sum metric named metricName within rm.
func attributeValues(rm metricdata.ResourceMetrics, metricName, key string) []string {
	var vals []string
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != metricName {
				continue
			}
			if d, ok := m.Data.(metricdata.Sum[int64]); ok {
				vals = append(vals, attributeValuesFromSum(d, key)...)
			}
		}
	}
	return vals
}

// ─── metric name coverage relocated to loop_internal_test.go ──────────────────

// ─── cardinality guard ───────────────────────────────────────────────────────

func TestMetrics_HallucinatedToolNameSanitised(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	_, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "hallucinated_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), minBudget())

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

	_, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "my_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), minBudget())

	toolNames := attributeValues(rm, "opsllama.tool_calls", "tool")
	outcomes := attributeValues(rm, "opsllama.tool_calls", "outcome")
	assert.Contains(t, toolNames, "my_tool")
	assert.NotEmpty(t, outcomes, "opsllama.tool_calls must carry an outcome label")
}

func TestMetrics_LLMCallsHaveModelAndOutcomeLabels(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	_, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), minBudget())

	assert.NotEmpty(t, attributeValues(rm, "opsllama.llm_calls", "model"),
		"opsllama.llm_calls must carry a model label")
	assert.NotEmpty(t, attributeValues(rm, "opsllama.llm_calls", "outcome"),
		"opsllama.llm_calls must carry an outcome label")
}

// ─── breaker_trips counter ────────────────────────────────────────────────────

func TestMetrics_BreakerTrip_RepeatedCall(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	// MaxRepeatedKey=1: the breaker opens on the 2nd identical call.
	budget := guard.BudgetConfig{
		MaxIterations: 20, MaxToolCalls: 40, MaxRepeatedKey: 1, MaxContextTokens: 180_000,
	}
	_, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "my_tool", Arguments: map[string]any{}},
			{Name: "my_tool", Arguments: map[string]any{}}, // triggers breaker
		}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), budget)

	breakers := attributeValues(rm, "opsllama.breaker_trips", "breaker")
	assert.NotEmpty(t, breakers, "expected opsllama.breaker_trips to be emitted")
	assert.Contains(t, breakers, "repeated-call")
	for _, v := range breakers {
		assert.Contains(t, []string{"repeated-call", "dependency"}, v,
			"breaker label must be one of the allowed low-cardinality values")
	}
}

func TestMetrics_BreakerTrip_Dependency(t *testing.T) {
	depBreakerTool := stubTool{
		name: "dep_breaker_tool",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: "dependency circuit breaker open"}, nil
		},
	}
	reg := tools.NewRegistry()
	reg.Register(depBreakerTool)
	reg.Register(agent.FinalReportTool{})

	_, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "dep_breaker_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), minBudget())

	assert.Contains(t, attributeValues(rm, "opsllama.breaker_trips", "breaker"), "dependency",
		"tools returning OutcomeBreakerOpen should set breaker=dependency")
}

// ─── budget_exhausted counter ─────────────────────────────────────────────────

func TestMetrics_BudgetExhausted_Iterations(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	budget := guard.BudgetConfig{MaxIterations: 1, MaxToolCalls: 100, MaxContextTokens: 180_000}
	report, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "my_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), budget)

	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
	assert.NotEmpty(t, attributeValues(rm, "opsllama.budget_exhausted", "budget"),
		"expected opsllama.budget_exhausted to be emitted")
}

func TestMetrics_BudgetExhausted_ToolCalls(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	// MaxToolCalls=1: the second call in the same turn hits the limit.
	budget := guard.BudgetConfig{MaxIterations: 10, MaxToolCalls: 1, MaxContextTokens: 180_000}
	report, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "my_tool", Arguments: map[string]any{}},
			{Name: "my_tool", Arguments: map[string]any{}},
		}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), budget)

	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
	assert.Contains(t, attributeValues(rm, "opsllama.budget_exhausted", "budget"), "tool_calls")
}

func TestMetrics_BudgetExhausted_ToolBytes(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("my_tool"))
	reg.Register(agent.FinalReportTool{})

	// MaxToolBytes=1: any tool result exceeds the limit immediately.
	budget := guard.BudgetConfig{MaxIterations: 10, MaxToolCalls: 100, MaxToolBytes: 1, MaxContextTokens: 180_000}
	report, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "my_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, testfakes.NewInMemoryMeterReader(), budget)

	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
	assert.Contains(t, attributeValues(rm, "opsllama.budget_exhausted", "budget"), "tool_bytes")
}

func TestMetrics_BudgetExhausted_WallClock(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	budget := guard.BudgetConfig{
		MaxIterations:    10,
		MaxToolCalls:     100,
		MaxContextTokens: 180_000,
		MaxWallClock:     time.Second,
		StartTime:        time.Now().Add(-2 * time.Second),
	}
	report, rm := runLoopWithMeter(t, nil, reg, testfakes.NewInMemoryMeterReader(), budget)

	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
	assert.Contains(t, attributeValues(rm, "opsllama.budget_exhausted", "budget"), "wall_clock")
}

func TestMetrics_BudgetExhausted_ContextTokens(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	// MaxContextTokens=1: any non-zero token response exceeds the limit.
	budget := guard.BudgetConfig{MaxIterations: 10, MaxToolCalls: 100, MaxContextTokens: 1}
	report, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{Content: "", PromptTokens: 1, EvalTokens: 1}, // 2 total > MaxContextTokens=1
	}, reg, testfakes.NewInMemoryMeterReader(), budget)

	assert.Equal(t, agent.StatusBudgetExhausted, report.Status)
	assert.Contains(t, attributeValues(rm, "opsllama.budget_exhausted", "budget"), "context_tokens")
}

func TestMetrics_ContextTokensUsed(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	budget := guard.BudgetConfig{MaxIterations: 10, MaxToolCalls: 100, MaxContextTokens: 1000}
	_, rm := runLoopWithMeter(t, []testfakes.OllamaTurn{
		{
			ToolCalls:    []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}},
			PromptTokens: 200,
			EvalTokens:   100,
		},
	}, reg, testfakes.NewInMemoryMeterReader(), budget)

	var found bool
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "opsllama.context_tokens_used" {
				found = true
				if d, ok := m.Data.(metricdata.Gauge[int64]); ok {
					assert.NotEmpty(t, d.DataPoints)
					assert.Equal(t, int64(300), d.DataPoints[0].Value)
				} else {
					t.Errorf("expected opsllama.context_tokens_used to be an Int64 Gauge")
				}
			}
		}
	}
	assert.True(t, found, "expected metric opsllama.context_tokens_used to be emitted")
}
