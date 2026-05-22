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

package prometheus_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	promapi "github.com/prometheus/client_golang/api"
	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/registry"
	"github.com/devops-thiago/opsllama/internal/testutil"
	"github.com/devops-thiago/opsllama/internal/tools"
	prometheustools "github.com/devops-thiago/opsllama/internal/tools/prometheus"
)

// ─── fake server helpers ─────────────────────────────────────────────────────

// promResponse is the Prometheus HTTP API envelope.
type promResponse struct {
	Status string          `json:"status"`
	Data   json.RawMessage `json:"data,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// successJSON wraps data in a {"status":"success","data":...} envelope.
func successJSON(data any) []byte {
	raw, _ := json.Marshal(data)
	resp := promResponse{Status: "success", Data: json.RawMessage(raw)}
	b, _ := json.Marshal(resp)
	return b
}

// errorJSON returns a {"status":"error","errorType":"bad_data","error":msg} response.
func errorJSON(errType, msg string) []byte {
	b, _ := json.Marshal(map[string]string{
		"status":    "error",
		"errorType": errType,
		"error":     msg,
	})
	return b
}

// newPromServer returns an httptest.Server serving Prometheus-formatted responses
// via the provided handler map (path → response bytes). Unregistered paths return 404.
func newPromServer(t *testing.T, routes map[string][]byte) (*httptest.Server, prometheusv1.API) {
	t.Helper()
	mux := http.NewServeMux()
	for path, body := range routes {
		body := body // capture loop variable
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	pc, err := promapi.NewClient(promapi.Config{Address: srv.URL})
	require.NoError(t, err)
	return srv, prometheusv1.NewAPI(pc)
}

// depsWithPrometheus returns a MinimalDeps with the given Prometheus API client.
func depsWithPrometheus(t *testing.T, api prometheusv1.API) tools.Deps {
	t.Helper()
	d := testutil.MinimalDeps(t)
	d.Prometheus = api
	return d
}

// ─── prometheus_list_metrics ─────────────────────────────────────────────────

func TestListMetrics_All(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/metadata": successJSON(map[string]any{
			"http_requests_total": []map[string]string{
				{"type": "counter", "help": "Total HTTP requests", "unit": ""},
			},
			"process_cpu_seconds_total": []map[string]string{
				{"type": "counter", "help": "CPU seconds", "unit": ""},
			},
		}),
	})

	tool := prometheustools.ListMetricsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2 metric(s)")
	assert.Contains(t, string(result.Data), "http_requests_total")
	assert.Contains(t, string(result.Data), "process_cpu_seconds_total")
}

func TestListMetrics_FilteredBySubstring(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/metadata": successJSON(map[string]any{
			"http_requests_total":   []map[string]string{{"type": "counter", "help": "HTTP", "unit": ""}},
			"http_response_seconds": []map[string]string{{"type": "histogram", "help": "latency", "unit": ""}},
			"process_cpu_total":     []map[string]string{{"type": "counter", "help": "CPU", "unit": ""}},
		}),
	})

	tool := prometheustools.ListMetricsTool{}
	raw, _ := json.Marshal(map[string]any{"filter": "http"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2 metric(s)")
	assert.NotContains(t, string(result.Data), "process_cpu_total")
}

func TestListMetrics_NotConfigured(t *testing.T) {
	tool := prometheustools.ListMetricsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	d := testutil.MinimalDeps(t) // no Prometheus field set
	result, err := tool.Execute(context.Background(), args, d)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.Contains(t, result.Summary, "--enable-prometheus")
}

// ─── prometheus_get_label_names ──────────────────────────────────────────────

func TestGetLabelNames_AllMetrics(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/labels": successJSON([]string{"job", "namespace", "pod", "__name__"}),
	})

	tool := prometheustools.GetLabelNamesTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	// __name__ is an internal label and must be filtered out
	assert.NotContains(t, string(result.Data), "__name__")
	assert.Contains(t, string(result.Data), "namespace")
	assert.Contains(t, result.Summary, "3 label name(s)")
}

func TestGetLabelNames_ScopedToMetric(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		// When a metric filter is applied the client POSTs to /api/v1/labels
		// with a match[] parameter. Our test server ignores the parameter and
		// just returns the canned body.
		"/api/v1/labels": successJSON([]string{"namespace", "handler", "method", "status_code"}),
	})

	tool := prometheustools.GetLabelNamesTool{}
	raw, _ := json.Marshal(map[string]any{"metric": "http_requests_total"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, `metric "http_requests_total"`)
}

// ─── prometheus_get_label_values ─────────────────────────────────────────────

func TestGetLabelValues_Success(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/namespace/values": successJSON([]string{"default", "kube-system", "monitoring"}),
	})

	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "namespace"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, string(result.Data), "monitoring")
	assert.Contains(t, result.Summary, `label "namespace"`)
}

func TestGetLabelValues_RejectsInternalLabel(t *testing.T) {
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "__name__"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "reserved")
}

func TestGetLabelValues_LabelRequired(t *testing.T) {
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ─── prometheus_list_alerts ──────────────────────────────────────────────────

func TestListAlerts_NoAlerts(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{"alerts": []any{}}),
	})

	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "0 active alert(s)")
}

func TestListAlerts_FiringAlerts(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{
			"alerts": []map[string]any{
				{
					"labels":      map[string]string{"alertname": "HighErrorRate", "severity": "critical", "namespace": "production"},
					"annotations": map[string]string{"summary": "Error rate is too high"},
					"state":       "firing",
					"activeAt":    "2026-05-22T10:00:00Z",
					"value":       "0.05",
				},
				{
					"labels":      map[string]string{"alertname": "PodCrashLooping", "severity": "warning"},
					"annotations": map[string]string{"summary": "Pod is crash looping"},
					"state":       "firing",
					"activeAt":    "2026-05-22T09:00:00Z",
					"value":       "3",
				},
			},
		}),
	})

	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2 active alert(s)")
	assert.Contains(t, string(result.Data), "HighErrorRate")
	assert.Contains(t, string(result.Data), "PodCrashLooping")
}

func TestListAlerts_SeverityFilter(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{
			"alerts": []map[string]any{
				{
					"labels": map[string]string{"alertname": "CritAlert", "severity": "critical"},
					"state":  "firing",
				},
				{
					"labels": map[string]string{"alertname": "WarnAlert", "severity": "warning"},
					"state":  "firing",
				},
			},
		}),
	})

	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{"severity": "critical"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "1 active alert(s)")
	assert.Contains(t, string(result.Data), "CritAlert")
	assert.NotContains(t, string(result.Data), "WarnAlert")
}

func TestListAlerts_InvalidState(t *testing.T) {
	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{"state": "invalid"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ─── prometheus_list_rules ───────────────────────────────────────────────────

func TestListRules_AllTypes(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/rules": successJSON(map[string]any{
			"groups": []map[string]any{
				{
					"name":     "slo-rules",
					"file":     "slo.yml",
					"interval": 60,
					"rules": []map[string]any{
						{
							"type":           "alerting",
							"name":           "HighLatency",
							"query":          "histogram_quantile(0.99, rate(http_request_duration_seconds_bucket[5m])) > 1",
							"duration":       300,
							"labels":         map[string]string{},
							"annotations":    map[string]string{"summary": "p99 latency > 1s"},
							"alerts":         []any{},
							"health":         "ok",
							"evaluationTime": 0.001,
							"lastEvaluation": "2026-05-22T10:00:00Z",
							"state":          "inactive",
						},
						{
							"type":           "recording",
							"name":           "job:http_requests_total:rate5m",
							"query":          "rate(http_requests_total[5m])",
							"labels":         map[string]string{},
							"health":         "ok",
							"evaluationTime": 0.0005,
							"lastEvaluation": "2026-05-22T10:00:00Z",
						},
					},
				},
			},
		}),
	})

	tool := prometheustools.ListRulesTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2 rule(s)")
	assert.Contains(t, string(result.Data), "HighLatency")
	assert.Contains(t, string(result.Data), "job:http_requests_total:rate5m")
}

func TestListRules_FilterByType(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/rules": successJSON(map[string]any{
			"groups": []map[string]any{
				{
					"name":     "g",
					"interval": 60,
					"rules": []map[string]any{
						{"type": "alerting", "name": "Alert1", "query": "up == 0", "duration": 60, "labels": map[string]string{}, "annotations": map[string]string{}, "alerts": []any{}, "health": "ok", "evaluationTime": 0.001, "lastEvaluation": "2026-05-22T10:00:00Z", "state": "inactive"},
						{"type": "recording", "name": "rec1", "query": "rate(x[5m])", "labels": map[string]string{}, "health": "ok", "evaluationTime": 0.001, "lastEvaluation": "2026-05-22T10:00:00Z"},
					},
				},
			},
		}),
	})

	tool := prometheustools.ListRulesTool{}
	raw, _ := json.Marshal(map[string]any{"type": "alerting"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Contains(t, result.Summary, "1 rule(s)")
	assert.Contains(t, string(result.Data), "Alert1")
	assert.NotContains(t, string(result.Data), "rec1")
}

// ─── prometheus_query ────────────────────────────────────────────────────────

func TestQuery_VectorResult(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": successJSON(map[string]any{
			"resultType": "vector",
			"result": []map[string]any{
				{
					"metric": map[string]string{"job": "prometheus", "namespace": "monitoring"},
					"value":  []any{1716372000, "1"},
				},
			},
		}),
	})

	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "vector")
	assert.Contains(t, string(result.Data), "monitoring")
}

func TestQuery_EmptyQuery(t *testing.T) {
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": ""})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQuery_TooLong(t *testing.T) {
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": strings.Repeat("x", 2001)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQuery_TimeoutTooLong(t *testing.T) {
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "timeout": "5m"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQuery_ServerError(t *testing.T) {
	// Simulate Prometheus returning a bad_data error (e.g. invalid PromQL).
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": errorJSON("bad_data", "parse error at char 1: unexpected end of expression"),
	})

	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "{"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env) // Validate accepts the string; server catches the syntax error

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err) // context error not propagated
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.Contains(t, result.Summary, "invalid query")
}

// ─── prometheus_query_range ──────────────────────────────────────────────────

func TestQueryRange_Success(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query_range": successJSON(map[string]any{
			"resultType": "matrix",
			"result": []map[string]any{
				{
					"metric": map[string]string{"job": "api"},
					"values": []any{
						[]any{1716372000, "0.05"},
						[]any{1716372060, "0.07"},
					},
				},
			},
		}),
	})

	now := time.Now().UTC()
	start := now.Add(-5 * time.Minute).Format(time.RFC3339)
	end := now.Format(time.RFC3339)

	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{
		"query": "rate(http_requests_total[1m])",
		"start": start,
		"end":   end,
		"step":  "1m",
	})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "matrix")
}

func TestQueryRange_RangeExceedsOneHour(t *testing.T) {
	now := time.Now().UTC()
	start := now.Add(-2 * time.Hour).Format(time.RFC3339)
	end := now.Format(time.RFC3339)

	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{
		"query": "up",
		"start": start,
		"end":   end,
	})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "range exceeds maximum")
}

func TestQueryRange_StepTooShort(t *testing.T) {
	now := time.Now().UTC()
	start := now.Add(-5 * time.Minute).Format(time.RFC3339)
	end := now.Format(time.RFC3339)

	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{
		"query": "up",
		"start": start,
		"end":   end,
		"step":  "10s", // below 30s minimum
	})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "step must be >=")
}

func TestQueryRange_EndBeforeStart(t *testing.T) {
	now := time.Now().UTC()
	start := now.Format(time.RFC3339)
	end := now.Add(-5 * time.Minute).Format(time.RFC3339)

	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "start": start, "end": end})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ─── tool interface contracts (Name / Description / Schema) ──────────────────

func TestAllTools_InterfaceContracts(t *testing.T) {
	allTools := []tools.Tool{
		prometheustools.ListMetricsTool{},
		prometheustools.GetLabelNamesTool{},
		prometheustools.GetLabelValuesTool{},
		prometheustools.ListAlertsTool{},
		prometheustools.ListRulesTool{},
		prometheustools.QueryTool{},
		prometheustools.QueryRangeTool{},
	}
	for _, tool := range allTools {
		t.Run(tool.Name(), func(t *testing.T) {
			assert.NotEmpty(t, tool.Name())
			assert.NotEmpty(t, tool.Description())
			schema := tool.Schema()
			require.NotEmpty(t, schema)
			var obj map[string]any
			require.NoError(t, json.Unmarshal(schema, &obj), "schema must be valid JSON")
		})
	}
}

// ─── notConfigured — all Execute paths ───────────────────────────────────────

func TestAllTools_NotConfiguredReturnsError(t *testing.T) {
	d := testutil.MinimalDeps(t) // Prometheus field is nil

	now := time.Now().UTC()
	start := now.Add(-5 * time.Minute).Format(time.RFC3339)
	end := now.Format(time.RFC3339)

	cases := []struct {
		tool tools.Tool
		args any
	}{
		{prometheustools.GetLabelNamesTool{}, prometheustools.GetLabelNamesArgs{}},
		{prometheustools.GetLabelValuesTool{}, prometheustools.GetLabelValuesArgs{Label: "namespace"}},
		{prometheustools.ListAlertsTool{}, prometheustools.ListAlertsArgs{}},
		{prometheustools.ListRulesTool{}, prometheustools.ListRulesArgs{}},
		{prometheustools.QueryTool{}, prometheustools.QueryArgs{Query: "up"}},
		{prometheustools.QueryRangeTool{}, prometheustools.QueryRangeArgs{Query: "up", Start: start, End: end}},
	}
	for _, tc := range cases {
		t.Run(tc.tool.Name(), func(t *testing.T) {
			result, err := tc.tool.Execute(context.Background(), tc.args, d)
			require.NoError(t, err)
			assert.Equal(t, tools.OutcomeError, result.Outcome)
			assert.Contains(t, result.Summary, "--enable-prometheus")
		})
	}
}

// ─── error mapping — mapPrometheusError branches ─────────────────────────────

// newFixedPromServer returns an httptest.Server that always writes the given
// HTTP status code and body for /api/v1/query, plus a real prometheusv1.API.
func newFixedPromServer(t *testing.T, expectedPath string, statusCode int, body []byte) prometheusv1.API {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, expectedPath, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	pc, err := promapi.NewClient(promapi.Config{Address: srv.URL})
	require.NoError(t, err)
	return prometheusv1.NewAPI(pc)
}

func TestQuery_ErrServer(t *testing.T) {
	// HTTP 500 → the client wraps it as ErrServer.
	api := newFixedPromServer(t, "/api/v1/query", http.StatusInternalServerError, []byte("internal error"))
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.True(t, result.Retryable)
	assert.Contains(t, result.Summary, "server error")
}

func TestQuery_ErrClientAuth(t *testing.T) {
	// HTTP 401 → ErrClient with "401" in message → OutcomeBlocked.
	api := newFixedPromServer(t, "/api/v1/query", http.StatusUnauthorized, []byte("unauthorized"))
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, result.Outcome)
}

func TestQuery_ErrClientNonAuth(t *testing.T) {
	// HTTP 404 → ErrClient without auth code → OutcomeError, not retryable.
	api := newFixedPromServer(t, "/api/v1/query", http.StatusNotFound, []byte("not found"))
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.False(t, result.Retryable)
}

func TestQuery_ErrTimeout(t *testing.T) {
	// HTTP 422 + errorType=timeout → ErrTimeout → OutcomeError, retryable.
	body := errorJSON("timeout", "query timed out after 30s")
	api := newFixedPromServer(t, "/api/v1/query", http.StatusUnprocessableEntity, body)
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.True(t, result.Retryable)
	assert.Contains(t, result.Summary, "timed out")
}

func TestQuery_ErrExecution(t *testing.T) {
	// HTTP 422 + errorType=execution → default case → OutcomeError.
	body := errorJSON("execution", "vector cannot contain metrics with the same labelset")
	api := newFixedPromServer(t, "/api/v1/query", http.StatusUnprocessableEntity, body)
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
}

func TestQuery_NetworkError(t *testing.T) {
	// Closed server → raw net error (not *prometheusv1.Error) → generic Prometheus error envelope.
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
	srv.Close() // close immediately so the client gets a connection refused

	pc, err := promapi.NewClient(promapi.Config{Address: srv.URL})
	require.NoError(t, err)
	api := prometheusv1.NewAPI(pc)

	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err) // network errors are wrapped as Envelopes
	assert.Equal(t, tools.OutcomeError, result.Outcome)
}

// ─── validate edge cases for helpers ─────────────────────────────────────────

func TestValidate_MalformedJSON(t *testing.T) {
	// Exercises unmarshalArgs error branch.
	tool := prometheustools.ListAlertsTool{}
	_, env := tool.Validate(json.RawMessage(`{not valid json`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestListMetrics_LimitAboveCap(t *testing.T) {
	// limit > 500 → clamped to 500 (exercises clampLimit cap branch).
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/metadata": successJSON(map[string]any{}),
	})
	tool := prometheustools.ListMetricsTool{}
	raw, _ := json.Marshal(map[string]any{"limit": 9999})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestGetLabelNames_MetricTooLong(t *testing.T) {
	// metric name > 256 chars → OutcomeInvalidArgs.
	tool := prometheustools.GetLabelNamesTool{}
	raw, _ := json.Marshal(map[string]any{"metric": strings.Repeat("x", 257)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetLabelValues_MetricTooLong(t *testing.T) {
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "namespace", "metric": strings.Repeat("x", 257)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetLabelValues_LabelTooLong(t *testing.T) {
	// label > maxLabelLen → validateLabelName returns error.
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": strings.Repeat("a", 257)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQueryRange_InvalidStartTimestamp(t *testing.T) {
	// parseRFC3339 error path.
	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "start": "not-a-date", "end": time.Now().UTC().Format(time.RFC3339)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "start")
}

func TestQueryRange_InvalidEndTimestamp(t *testing.T) {
	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "start": time.Now().UTC().Format(time.RFC3339), "end": "not-a-date"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "end")
}

func TestQueryRange_InvalidStepDuration(t *testing.T) {
	// parseDuration error path.
	now := time.Now().UTC()
	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{
		"query": "up",
		"start": now.Add(-5 * time.Minute).Format(time.RFC3339),
		"end":   now.Format(time.RFC3339),
		"step":  "not-a-duration",
	})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "step")
}

func TestListRules_RecordingTypeFilter(t *testing.T) {
	// Exercises the "recording" branch in Validate + Execute.
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/rules": successJSON(map[string]any{
			"groups": []map[string]any{
				{
					"name":     "g",
					"interval": 60,
					"rules": []map[string]any{
						{"type": "alerting", "name": "Alert1", "query": "up == 0", "duration": 60, "labels": map[string]string{}, "annotations": map[string]string{}, "alerts": []any{}, "health": "ok", "evaluationTime": 0.001, "lastEvaluation": "2026-05-22T10:00:00Z", "state": "inactive"},
						{"type": "recording", "name": "rec1", "query": "rate(x[5m])", "labels": map[string]string{}, "health": "ok", "evaluationTime": 0.001, "lastEvaluation": "2026-05-22T10:00:00Z"},
					},
				},
			},
		}),
	})

	tool := prometheustools.ListRulesTool{}
	raw, _ := json.Marshal(map[string]any{"type": "recording"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Contains(t, result.Summary, "1 rule(s)")
	assert.NotContains(t, string(result.Data), "Alert1")
	assert.Contains(t, string(result.Data), "rec1")
}

func TestListRules_InvalidType(t *testing.T) {
	tool := prometheustools.ListRulesTool{}
	raw, _ := json.Marshal(map[string]any{"type": "invalid"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestListAlerts_ZeroActiveAt(t *testing.T) {
	// Alert with no activeAt — covers the al.ActiveAt.IsZero() branch.
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{
			"alerts": []map[string]any{
				{
					"labels": map[string]string{"alertname": "NoTime", "severity": "warning"},
					"state":  "pending",
					// no "activeAt" field → zero time
				},
			},
		}),
	})

	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, string(result.Data), "NoTime")
}

// ─── formatValue — Scalar and String branches ─────────────────────────────────

func TestQuery_ScalarResult(t *testing.T) {
	// Prometheus scalar: resultType=scalar, result=[timestamp, "value"].
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": successJSON(map[string]any{
			"resultType": "scalar",
			"result":     []any{1716372000, "42"},
		}),
	})

	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "scalar(up)"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "scalar")
	assert.Contains(t, string(result.Data), "42")
}

func TestQuery_StringResult(t *testing.T) {
	api := &mockPrometheusAPI{
		queryVal: &model.String{
			Value:     "hello world",
			Timestamp: model.TimeFromUnix(1716372000),
		},
	}

	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "some_string_query"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, string(result.Data), "hello world")
}

func TestQuery_VectorWithInternalLabels(t *testing.T) {
	// A metric with only __ labels → labelSetToMap returns nil (all filtered out).
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": successJSON(map[string]any{
			"resultType": "vector",
			"result": []map[string]any{
				{
					"metric": map[string]string{"__name__": "up", "__scheme__": "http"},
					"value":  []any{1716372000, "1"},
				},
			},
		}),
	})

	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	// The metric map in the result should be null (all internal labels stripped)
	assert.NotContains(t, string(result.Data), "__name__")
}

// ─── registry gate ────────────────────────────────────────────────────────────

func TestPrometheusToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnablePrometheus: false})

	prometheusToolNames := []string{
		"prometheus_list_metrics",
		"prometheus_get_label_names",
		"prometheus_get_label_values",
		"prometheus_list_alerts",
		"prometheus_list_rules",
		"prometheus_query",
		"prometheus_query_range",
	}
	for _, name := range prometheusToolNames {
		_, ok := reg.Lookup(name)
		assert.False(t, ok, "tool %q should be absent when EnablePrometheus=false", name)
	}
}

func TestPrometheusToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnablePrometheus: true})

	wantTools := []string{
		"prometheus_list_metrics",
		"prometheus_get_label_names",
		"prometheus_get_label_values",
		"prometheus_list_alerts",
		"prometheus_list_rules",
		"prometheus_query",
		"prometheus_query_range",
	}
	for _, want := range wantTools {
		_, ok := reg.Lookup(want)
		assert.True(t, ok, "expected prometheus tool %q to be registered", want)
	}
}

// ─── custom mock API implementation for testing edge case errors ───────────────

type mockPrometheusAPI struct {
	prometheusv1.API
	queryVal      model.Value
	queryErr      error
	queryRangeErr error
	alertsErr     error
	rulesErr      error
}

func (m *mockPrometheusAPI) Query(ctx context.Context, query string, ts time.Time, opts ...prometheusv1.Option) (model.Value, prometheusv1.Warnings, error) {
	if m.queryErr != nil {
		return nil, nil, m.queryErr
	}
	if m.queryVal != nil {
		return m.queryVal, nil, nil
	}
	return m.API.Query(ctx, query, ts, opts...)
}

func (m *mockPrometheusAPI) QueryRange(ctx context.Context, query string, r prometheusv1.Range, opts ...prometheusv1.Option) (model.Value, prometheusv1.Warnings, error) {
	if m.queryRangeErr != nil {
		return nil, nil, m.queryRangeErr
	}
	return m.API.QueryRange(ctx, query, r, opts...)
}

func (m *mockPrometheusAPI) Alerts(ctx context.Context) (prometheusv1.AlertsResult, error) {
	if m.alertsErr != nil {
		return prometheusv1.AlertsResult{}, m.alertsErr
	}
	return m.API.Alerts(ctx)
}

func (m *mockPrometheusAPI) Rules(ctx context.Context) (prometheusv1.RulesResult, error) {
	if m.rulesErr != nil {
		return prometheusv1.RulesResult{}, m.rulesErr
	}
	return m.API.Rules(ctx)
}

func TestQuery_ContextDeadlineExceeded(t *testing.T) {
	api := &mockPrometheusAPI{
		queryErr: context.DeadlineExceeded,
	}
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.True(t, result.Retryable)
	assert.Contains(t, result.Summary, "timed out")
}

func TestQuery_ContextCanceled(t *testing.T) {
	api := &mockPrometheusAPI{
		queryErr: context.Canceled,
	}
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.True(t, result.Retryable)
	assert.Contains(t, result.Summary, "canceled")
}

func TestQueryRange_ContextDeadlineExceeded(t *testing.T) {
	api := &mockPrometheusAPI{
		queryRangeErr: context.DeadlineExceeded,
	}
	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{
		"query": "up",
		"start": "2026-05-22T10:00:00Z",
		"end":   "2026-05-22T10:05:00Z",
	})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.True(t, result.Retryable)
	assert.Contains(t, result.Summary, "timed out")
}

func TestQueryRange_ContextCanceled(t *testing.T) {
	api := &mockPrometheusAPI{
		queryRangeErr: context.Canceled,
	}
	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{
		"query": "up",
		"start": "2026-05-22T10:00:00Z",
		"end":   "2026-05-22T10:05:00Z",
	})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.True(t, result.Retryable)
	assert.Contains(t, result.Summary, "canceled")
}

func TestGetLabelNames_InvalidMetric(t *testing.T) {
	tool := prometheustools.GetLabelNamesTool{}
	raw, _ := json.Marshal(map[string]any{"metric": "invalid-metric-name!"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "valid Prometheus metric name")
}

func TestListAlerts_StateFilterAndTruncate(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{
			"alerts": []map[string]any{
				{
					"labels":      map[string]string{"alertname": "FiringAlert", "severity": "critical"},
					"annotations": map[string]string{"summary": "test"},
					"state":       "firing",
					"activeAt":    "2026-05-22T10:00:00Z",
				},
				{
					"labels": map[string]string{"alertname": "PendingAlert", "severity": "warning"},
					"state":  "pending",
				},
			},
		}),
	})

	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{
		"state":    "firing",
		"severity": "critical",
	})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	// Test with a very low limit to trigger truncation
	deps := depsWithPrometheus(t, api)
	deps.Limits.MaxToolBytes = 10

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
	assert.Contains(t, result.Summary, "firing")
	assert.Contains(t, result.Summary, "critical")
	assert.Contains(t, result.Summary, "output truncated")
}

func TestListAlerts_APIError(t *testing.T) {
	api := &mockPrometheusAPI{
		alertsErr: fmt.Errorf("alerts call failed"),
	}
	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.Contains(t, result.Error, "alerts call failed")
}

func TestListRules_NameFilterAndAPIError(t *testing.T) {
	// 1. Test API Error
	apiErr := &mockPrometheusAPI{
		rulesErr: fmt.Errorf("rules call failed"),
	}
	tool := prometheustools.ListRulesTool{}
	rawErr, _ := json.Marshal(map[string]any{})
	argsErr, envErr := tool.Validate(json.RawMessage(rawErr))
	require.Nil(t, envErr)

	resultErr, err := tool.Execute(context.Background(), argsErr, depsWithPrometheus(t, apiErr))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, resultErr.Outcome)
	assert.Contains(t, resultErr.Error, "rules call failed")

	// 2. Test Name Filtering and type filtering
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/rules": successJSON(map[string]any{
			"groups": []map[string]any{
				{
					"name": "slo-rules",
					"rules": []map[string]any{
						{
							"name":   "slo:request_duration_seconds:99quantile",
							"query":  "histogram_quantile(0.99, ...)",
							"health": "ok",
							"type":   "recording",
						},
						{
							"name":      "SLORequestLatencyTooHigh",
							"query":     "slo:request_duration_seconds:99quantile > 0.5",
							"health":    "ok",
							"type":      "alerting",
							"state":     "firing",
							"lastError": "no error",
						},
					},
				},
			},
		}),
	})

	// Filter by type=recording and name=slo
	raw, _ := json.Marshal(map[string]any{
		"type":        "recording",
		"name_filter": "slo",
	})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "recording")
	assert.Contains(t, string(result.Data), "slo:request_duration_seconds:99quantile")
	assert.NotContains(t, string(result.Data), "SLORequestLatencyTooHigh")
}

func TestGetLabelValues_InvalidLabelNameGrammar(t *testing.T) {
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "invalid label name!"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQueryRange_ExecuteTimeParsingErrors(t *testing.T) {
	tool := prometheustools.QueryRangeTool{}

	args := prometheustools.QueryRangeArgs{
		Query: "up",
		Start: "bad-start-date",
		End:   time.Now().Format(time.RFC3339),
		Step:  "1m",
	}
	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, &mockPrometheusAPI{}))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, result.Outcome)
	assert.Contains(t, result.Summary, "start time")

	argsEnd := prometheustools.QueryRangeArgs{
		Query: "up",
		Start: time.Now().Format(time.RFC3339),
		End:   "bad-end-date",
		Step:  "1m",
	}
	resultEnd, err := tool.Execute(context.Background(), argsEnd, depsWithPrometheus(t, &mockPrometheusAPI{}))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, resultEnd.Outcome)
	assert.Contains(t, resultEnd.Summary, "end time")

	argsStep := prometheustools.QueryRangeArgs{
		Query: "up",
		Start: time.Now().Format(time.RFC3339),
		End:   time.Now().Add(5 * time.Minute).Format(time.RFC3339),
		Step:  "bad-step",
	}
	resultStep, err := tool.Execute(context.Background(), argsStep, depsWithPrometheus(t, &mockPrometheusAPI{}))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, resultStep.Outcome)
}

func TestGetLabelValues_ScrubAndDrop(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/my_label/values": successJSON([]string{
			"normal_value",
			"contains_secret_password=foo",
			strings.Repeat("a", 1025),
		}),
	})

	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "my_label"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, string(result.Data), "normal_value")
	assert.Contains(t, string(result.Data), "contains_secret_password=[REDACTED]")
	assert.NotContains(t, string(result.Data), strings.Repeat("a", 1025))
}

func TestListAlerts_ScrubAndRedact(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{
			"alerts": []map[string]any{
				{
					"labels": map[string]any{
						"alertname": "MyAlert",
						"severity":  "critical",
						"secret":    "my-token-1234",
					},
					"state": "firing",
					"annotations": map[string]any{
						"summary":     "Alert summary with api_key=abcd",
						"description": "Alert description",
					},
					"value": "some-value",
				},
			},
		}),
	})

	tool := prometheustools.ListAlertsTool{}
	args, env := tool.Validate(json.RawMessage([]byte("{}")))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, string(result.Data), "MyAlert")
	assert.Contains(t, string(result.Data), "secret")
	assert.Contains(t, string(result.Data), "my-token-1234")
	assert.Contains(t, string(result.Data), "api_key=[REDACTED]")
}

func TestListRules_ScrubAndRedact(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/rules": successJSON(map[string]any{
			"groups": []map[string]any{
				{
					"name": "my-group-with-token-1234",
					"rules": []map[string]any{
						{
							"name":   "my-rule",
							"query":  "up{token=\"abcd-efgh\"}",
							"health": "ok",
							"type":   "recording",
						},
					},
				},
			},
		}),
	})

	tool := prometheustools.ListRulesTool{}
	args, env := tool.Validate(json.RawMessage([]byte("{}")))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, string(result.Data), "my-group-with-token-1234")
	assert.Contains(t, string(result.Data), "token=[REDACTED]")
}
