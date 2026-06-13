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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	promapi "github.com/prometheus/client_golang/api"
	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/registry"
	"github.com/devops-thiago/opsllama/internal/testfakes"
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
	d := testfakes.MinimalDeps(t)
	d.Prometheus = api
	return d
}

// runTool validates rawArgs and executes tool against deps.
// The test fails immediately if Validate returns an error envelope or Execute
// returns a Go error. Use this to replace the repeated validate+execute scaffold.
func runTool(t *testing.T, tool tools.Tool, rawArgs map[string]any, deps tools.Deps) tools.Envelope {
	t.Helper()
	raw, _ := json.Marshal(rawArgs)
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	return result
}

// runVectorQuery creates a test Prometheus server returning a single vector
// sample with the given metric labels, runs prometheus_query with "up", and
// returns the envelope. It fails the test immediately if the outcome is not OK.
func runVectorQuery(t *testing.T, metric map[string]string) tools.Envelope {
	t.Helper()
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": successJSON(map[string]any{
			"resultType": "vector",
			"result": []map[string]any{
				{
					"metric": metric,
					"value":  []any{1716372000, "1"},
				},
			},
		}),
	})
	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "up"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	return result
}

// assertTruncated validates that tool returns OutcomeOK with Truncated=true when
// MaxToolBytes is set to a tiny value (10), exercising the truncation path.
func assertTruncated(t *testing.T, tool tools.Tool, api prometheusv1.API) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)
	deps := depsWithPrometheus(t, api)
	deps.Limits.MaxToolBytes = 10 // tiny → TruncateForModel truncates
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.True(t, result.Truncated)
	require.Contains(t, result.Summary, "output truncated")
}

// rulesFixtureAPI returns an API backed by a server that serves one alerting
// rule ("Alert1") and one recording rule ("rec1") inside a single rule group.
// Both TestListRules_FilterByType and TestListRules_RecordingTypeFilter use
// this same fixture.
func rulesFixtureAPI(t *testing.T) prometheusv1.API {
	t.Helper()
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
	return api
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

	result := runTool(t, prometheustools.ListMetricsTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "2 metric(s)")
	require.Contains(t, string(result.Data), "http_requests_total")
	require.Contains(t, string(result.Data), "process_cpu_seconds_total")
}

func TestListMetrics_FilteredBySubstring(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/metadata": successJSON(map[string]any{
			"http_requests_total":   []map[string]string{{"type": "counter", "help": "HTTP", "unit": ""}},
			"http_response_seconds": []map[string]string{{"type": "histogram", "help": "latency", "unit": ""}},
			"process_cpu_total":     []map[string]string{{"type": "counter", "help": "CPU", "unit": ""}},
		}),
	})

	result := runTool(t, prometheustools.ListMetricsTool{}, map[string]any{"filter": "http"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "2 metric(s)")
	require.NotContains(t, string(result.Data), "process_cpu_total")
}

func TestListMetrics_NotConfigured(t *testing.T) {
	tool := prometheustools.ListMetricsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	d := testfakes.MinimalDeps(t) // no Prometheus field set
	result, err := tool.Execute(context.Background(), args, d)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Summary, "--enable-prometheus")
}

// ─── prometheus_get_label_names ──────────────────────────────────────────────

func TestGetLabelNames_AllMetrics(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/labels": successJSON([]string{"job", "namespace", "pod", "__name__"}),
	})

	result := runTool(t, prometheustools.GetLabelNamesTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	// __name__ is an internal label and must be filtered out
	require.NotContains(t, string(result.Data), "__name__")
	require.Contains(t, string(result.Data), "namespace")
	require.Contains(t, result.Summary, "3 label name(s)")
}

func TestGetLabelNames_ScopedToMetric(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		// When a metric filter is applied the client POSTs to /api/v1/labels
		// with a match[] parameter. Our test server ignores the parameter and
		// just returns the canned body.
		"/api/v1/labels": successJSON([]string{"namespace", "handler", "method", "status_code"}),
	})

	result := runTool(t, prometheustools.GetLabelNamesTool{}, map[string]any{"metric": "http_requests_total"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, `metric "http_requests_total"`)
}

// ─── prometheus_get_label_values ─────────────────────────────────────────────

func TestGetLabelValues_Success(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/namespace/values": successJSON([]string{"default", "kube-system", "monitoring"}),
	})

	result := runTool(t, prometheustools.GetLabelValuesTool{}, map[string]any{"label": "namespace"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, string(result.Data), "monitoring")
	require.Contains(t, result.Summary, `label "namespace"`)
}

func TestGetLabelValues_RejectsInternalLabel(t *testing.T) {
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "__name__"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "reserved")
}

func TestGetLabelValues_LabelRequired(t *testing.T) {
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ─── prometheus_list_alerts ──────────────────────────────────────────────────

func TestListAlerts_NoAlerts(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{"alerts": []any{}}),
	})

	result := runTool(t, prometheustools.ListAlertsTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "0 active alert(s)")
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

	result := runTool(t, prometheustools.ListAlertsTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "2 active alert(s)")
	require.Contains(t, string(result.Data), "HighErrorRate")
	require.Contains(t, string(result.Data), "PodCrashLooping")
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

	result := runTool(t, prometheustools.ListAlertsTool{}, map[string]any{"severity": "critical"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "1 active alert(s)")
	require.Contains(t, string(result.Data), "CritAlert")
	require.NotContains(t, string(result.Data), "WarnAlert")
}

func TestListAlerts_InvalidState(t *testing.T) {
	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{"state": "invalid"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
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

	result := runTool(t, prometheustools.ListRulesTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "2 rule(s)")
	require.Contains(t, string(result.Data), "HighLatency")
	require.Contains(t, string(result.Data), "job:http_requests_total:rate5m")
}

func TestListRules_TypeFilters(t *testing.T) {
	api := rulesFixtureAPI(t)
	tests := []struct {
		name    string
		filter  string
		want    string
		wantNot string
	}{
		{"alerting filter", "alerting", "Alert1", "rec1"},
		{"recording filter", "recording", "rec1", "Alert1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := runTool(t, prometheustools.ListRulesTool{}, map[string]any{"type": tc.filter}, depsWithPrometheus(t, api))
			require.Contains(t, result.Summary, "1 rule(s)")
			require.Contains(t, string(result.Data), tc.want)
			require.NotContains(t, string(result.Data), tc.wantNot)
		})
	}
}

// ─── prometheus_query ────────────────────────────────────────────────────────

func TestQuery_VectorResult(t *testing.T) {
	result := runVectorQuery(t, map[string]string{"job": "prometheus", "namespace": "monitoring"})
	require.Contains(t, result.Summary, "vector")
	require.Contains(t, string(result.Data), "monitoring")
}

func TestQuery_EmptyQuery(t *testing.T) {
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": ""})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQuery_TooLong(t *testing.T) {
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": strings.Repeat("x", 2001)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQuery_TimeoutTooLong(t *testing.T) {
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "timeout": "5m"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQuery_ServerError(t *testing.T) {
	// Simulate Prometheus returning a bad_data error (e.g. invalid PromQL).
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": errorJSON("bad_data", "parse error at char 1: unexpected end of expression"),
	})

	// Validate accepts "{"; the server catches the PromQL syntax error.
	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "{"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Summary, "invalid query")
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

	result := runTool(t, prometheustools.QueryRangeTool{}, map[string]any{
		"query": "rate(http_requests_total[1m])",
		"start": start,
		"end":   end,
		"step":  "1m",
	}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "matrix")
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
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "range exceeds maximum")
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
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "step must be >=")
}

func TestQueryRange_EndBeforeStart(t *testing.T) {
	now := time.Now().UTC()
	start := now.Format(time.RFC3339)
	end := now.Add(-5 * time.Minute).Format(time.RFC3339)

	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "start": start, "end": end})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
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
			require.NotEmpty(t, tool.Name())
			require.NotEmpty(t, tool.Description())
			schema := tool.Schema()
			require.NotEmpty(t, schema)
			var obj map[string]any
			require.NoError(t, json.Unmarshal(schema, &obj), "schema must be valid JSON")
		})
	}
}

// ─── notConfigured — all Execute paths ───────────────────────────────────────

func TestAllTools_NotConfiguredReturnsError(t *testing.T) {
	d := testfakes.MinimalDeps(t) // Prometheus field is nil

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
			require.Equal(t, tools.OutcomeError, result.Outcome)
			require.Contains(t, result.Summary, "--enable-prometheus")
		})
	}
}

// ─── error mapping — mapPrometheusError branches ─────────────────────────────

// newFixedPromServer returns an httptest.Server that always writes the given
// HTTP status code and body for /api/v1/query, plus a real prometheusv1.API.
func newFixedPromServer(t *testing.T, expectedPath string, statusCode int, body []byte) prometheusv1.API {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != expectedPath {
			t.Errorf("Path: got %s, want %s", r.URL.Path, expectedPath)
		}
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
	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "up"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.True(t, result.Retryable)
	require.Contains(t, result.Summary, "server error")
}

func TestQuery_ErrClientAuth(t *testing.T) {
	// HTTP 401 → ErrClient with "401" in message → OutcomeBlocked.
	api := newFixedPromServer(t, "/api/v1/query", http.StatusUnauthorized, []byte("unauthorized"))
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, result.Outcome)
}

func TestQuery_ErrClientNonAuth(t *testing.T) {
	// HTTP 404 → ErrClient without auth code → OutcomeError, not retryable.
	api := newFixedPromServer(t, "/api/v1/query", http.StatusNotFound, []byte("not found"))
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.False(t, result.Retryable)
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
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.True(t, result.Retryable)
	require.Contains(t, result.Summary, "timed out")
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
	require.Equal(t, tools.OutcomeError, result.Outcome)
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
	require.Equal(t, tools.OutcomeError, result.Outcome)
}

// ─── validate edge cases for helpers ─────────────────────────────────────────

func TestValidate_MalformedJSON(t *testing.T) {
	// Exercises unmarshalArgs error branch.
	tool := prometheustools.ListAlertsTool{}
	_, env := tool.Validate(json.RawMessage(`{not valid json`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestListMetrics_LimitAboveCap(t *testing.T) {
	// limit > 500 → clamped to 500 (exercises clampLimit cap branch).
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/metadata": successJSON(map[string]any{}),
	})
	result := runTool(t, prometheustools.ListMetricsTool{}, map[string]any{"limit": 9999}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestGetLabelNames_MetricTooLong(t *testing.T) {
	// metric name > 256 chars → OutcomeInvalidArgs.
	tool := prometheustools.GetLabelNamesTool{}
	raw, _ := json.Marshal(map[string]any{"metric": strings.Repeat("x", 257)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetLabelValues_MetricTooLong(t *testing.T) {
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "namespace", "metric": strings.Repeat("x", 257)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetLabelValues_LabelTooLong(t *testing.T) {
	// label > maxLabelLen → validateLabelName returns error.
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": strings.Repeat("a", 257)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQueryRange_InvalidStartTimestamp(t *testing.T) {
	// parseRFC3339 error path.
	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "start": "not-a-date", "end": time.Now().UTC().Format(time.RFC3339)})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "start")
}

func TestQueryRange_InvalidEndTimestamp(t *testing.T) {
	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "start": time.Now().UTC().Format(time.RFC3339), "end": "not-a-date"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "end")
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
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "step")
}

func TestListRules_InvalidType(t *testing.T) {
	tool := prometheustools.ListRulesTool{}
	raw, _ := json.Marshal(map[string]any{"type": "invalid"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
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

	result := runTool(t, prometheustools.ListAlertsTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, string(result.Data), "NoTime")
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

	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "scalar(up)"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "scalar")
	require.Contains(t, string(result.Data), "42")
}

func TestQuery_StringResult(t *testing.T) {
	api := &mockPrometheusAPI{
		queryVal: &model.String{
			Value:     "hello world",
			Timestamp: model.TimeFromUnix(1716372000),
		},
	}

	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "some_string_query"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, string(result.Data), "hello world")
}

func TestQuery_VectorWithInternalLabels(t *testing.T) {
	// A metric with only __ labels → labelSetToMap returns nil (all filtered out).
	result := runVectorQuery(t, map[string]string{"__name__": "up", "__scheme__": "http"})
	// The metric map in the result should be null (all internal labels stripped)
	require.NotContains(t, string(result.Data), "__name__")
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
		require.False(t, ok, "tool %q should be absent when EnablePrometheus=false", name)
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
		require.True(t, ok, "expected prometheus tool %q to be registered", want)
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
	rulesResult   *prometheusv1.RulesResult // inject a custom result to cover mapRuleToRow branches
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
	if m.rulesResult != nil {
		return *m.rulesResult, nil
	}
	return m.API.Rules(ctx)
}

func TestQuery_ContextErrors(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantSummary string
	}{
		{"deadline exceeded", context.DeadlineExceeded, "timed out"},
		{"canceled", context.Canceled, "canceled"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api := &mockPrometheusAPI{queryErr: tc.err}
			result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "up"}, depsWithPrometheus(t, api))
			require.Equal(t, tools.OutcomeError, result.Outcome)
			require.True(t, result.Retryable)
			require.Contains(t, result.Summary, tc.wantSummary)
		})
	}
}

func TestQueryRange_ContextErrors(t *testing.T) {
	rangeArgs := map[string]any{
		"query": "up",
		"start": "2026-05-22T10:00:00Z",
		"end":   "2026-05-22T10:05:00Z",
	}
	tests := []struct {
		name        string
		err         error
		wantSummary string
	}{
		{"deadline exceeded", context.DeadlineExceeded, "timed out"},
		{"canceled", context.Canceled, "canceled"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api := &mockPrometheusAPI{queryRangeErr: tc.err}
			result := runTool(t, prometheustools.QueryRangeTool{}, rangeArgs, depsWithPrometheus(t, api))
			require.Equal(t, tools.OutcomeError, result.Outcome)
			require.True(t, result.Retryable)
			require.Contains(t, result.Summary, tc.wantSummary)
		})
	}
}

func TestGetLabelNames_InvalidMetric(t *testing.T) {
	tool := prometheustools.GetLabelNamesTool{}
	raw, _ := json.Marshal(map[string]any{"metric": "invalid-metric-name!"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "valid Prometheus metric name")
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
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.True(t, result.Truncated)
	require.Contains(t, result.Summary, "firing")
	require.Contains(t, result.Summary, "critical")
	require.Contains(t, result.Summary, "output truncated")
}

func TestListAlerts_APIError(t *testing.T) {
	api := &mockPrometheusAPI{
		alertsErr: errors.New("alerts call failed"),
	}
	tool := prometheustools.ListAlertsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "alerts call failed")
}

func TestListRules_NameFilterAndAPIError(t *testing.T) {
	// 1. Test API Error
	apiErr := &mockPrometheusAPI{
		rulesErr: errors.New("rules call failed"),
	}
	tool := prometheustools.ListRulesTool{}
	rawErr, _ := json.Marshal(map[string]any{})
	argsErr, envErr := tool.Validate(json.RawMessage(rawErr))
	require.Nil(t, envErr)

	resultErr, err := tool.Execute(context.Background(), argsErr, depsWithPrometheus(t, apiErr))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, resultErr.Outcome)
	require.Contains(t, resultErr.Error, "rules call failed")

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
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "recording")
	require.Contains(t, string(result.Data), "slo:request_duration_seconds:99quantile")
	require.NotContains(t, string(result.Data), "SLORequestLatencyTooHigh")
}

func TestGetLabelValues_InvalidLabelNameGrammar(t *testing.T) {
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "invalid label name!"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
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
	require.Equal(t, tools.OutcomeInvalidArgs, result.Outcome)
	require.Contains(t, result.Summary, "start time")

	argsEnd := prometheustools.QueryRangeArgs{
		Query: "up",
		Start: time.Now().Format(time.RFC3339),
		End:   "bad-end-date",
		Step:  "1m",
	}
	resultEnd, err := tool.Execute(context.Background(), argsEnd, depsWithPrometheus(t, &mockPrometheusAPI{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, resultEnd.Outcome)
	require.Contains(t, resultEnd.Summary, "end time")

	argsStep := prometheustools.QueryRangeArgs{
		Query: "up",
		Start: time.Now().Format(time.RFC3339),
		End:   time.Now().Add(5 * time.Minute).Format(time.RFC3339),
		Step:  "bad-step",
	}
	resultStep, err := tool.Execute(context.Background(), argsStep, depsWithPrometheus(t, &mockPrometheusAPI{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, resultStep.Outcome)
}

func TestGetLabelValues_ScrubAndDrop(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/my_label/values": successJSON([]string{
			"normal_value",
			"contains_secret_password=foo", //nolint:gosec // G101: mock credentials for redaction test
			strings.Repeat("a", 1025),
		}),
	})

	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "my_label"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, string(result.Data), "normal_value")
	require.Contains(t, string(result.Data), "contains_secret_password=[REDACTED]")
	require.NotContains(t, string(result.Data), strings.Repeat("a", 1025))
}

func TestListAlerts_ScrubAndRedact(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{
			"alerts": []map[string]any{
				{
					"labels": map[string]any{
						"alertname": "MyAlert",
						"severity":  "critical",
						"secret":    "my-token-1234", //nolint:gosec // G101: mock credentials for redaction test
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
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, string(result.Data), "MyAlert")
	// "secret" key is retained; its value is redacted because the key name signals sensitivity.
	require.Contains(t, string(result.Data), "secret")
	require.NotContains(t, string(result.Data), "my-token-1234")
	require.Contains(t, string(result.Data), "[REDACTED]")
	// Pattern-based redaction (api_key=value in free text) still applies.
	require.Contains(t, string(result.Data), "api_key=[REDACTED]")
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
							"query":  "up{token=\"abcd-efgh\"}", //nolint:gosec // G101: mock credentials for redaction test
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
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, string(result.Data), "my-group-with-token-1234")
	require.Contains(t, string(result.Data), "token=[REDACTED]")
}

// ─── successJSONWithWarnings — response helper including a warnings field ─────

// successJSONWithWarnings wraps data and warnings in a Prometheus success envelope.
func successJSONWithWarnings(data any, warnings []string) []byte {
	raw, _ := json.Marshal(data)
	resp := struct {
		Status   string          `json:"status"`
		Data     json.RawMessage `json:"data,omitempty"`
		Warnings []string        `json:"warnings,omitempty"`
	}{Status: "success", Data: json.RawMessage(raw), Warnings: warnings}
	b, _ := json.Marshal(resp)
	return b
}

// ─── unmarshalArgs error branches (Validate invalid JSON) ────────────────────

func TestListMetrics_ValidateInvalidJSON(t *testing.T) {
	// Covers discovery.go: unmarshalArgs error branch in ListMetrics.Validate.
	tool := prometheustools.ListMetricsTool{}
	_, env := tool.Validate(json.RawMessage(`{not valid json`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetLabelNames_ValidateInvalidJSON(t *testing.T) {
	// Covers discovery.go: unmarshalArgs error branch in GetLabelNames.Validate.
	tool := prometheustools.GetLabelNamesTool{}
	_, env := tool.Validate(json.RawMessage(`{not valid json`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetLabelValues_ValidateInvalidJSON(t *testing.T) {
	// Covers discovery.go: unmarshalArgs error branch in GetLabelValues.Validate.
	tool := prometheustools.GetLabelValuesTool{}
	_, env := tool.Validate(json.RawMessage(`{not valid json`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestListRules_ValidateInvalidJSON(t *testing.T) {
	// Covers alerts.go: unmarshalArgs error branch in ListRules.Validate.
	tool := prometheustools.ListRulesTool{}
	_, env := tool.Validate(json.RawMessage(`{not valid json`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQuery_ValidateInvalidJSON(t *testing.T) {
	// Covers query.go: unmarshalArgs error branch in QueryTool.Validate.
	tool := prometheustools.QueryTool{}
	_, env := tool.Validate(json.RawMessage(`{not valid json`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQuery_TimeoutParseError(t *testing.T) {
	// Covers query.go: parseDuration error in QueryTool.Validate.
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "timeout": "not-a-duration"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "timeout")
}

func TestQueryRange_ValidateInvalidJSON(t *testing.T) {
	// Covers query.go: unmarshalArgs error branch in QueryRange.Validate.
	tool := prometheustools.QueryRangeTool{}
	_, env := tool.Validate(json.RawMessage(`{not valid json`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQueryRange_EmptyQuery(t *testing.T) {
	// Covers query.go: validateQueryString error branch in QueryRange.Validate.
	now := time.Now().UTC()
	tool := prometheustools.QueryRangeTool{}
	raw, _ := json.Marshal(map[string]any{
		"query": "",
		"start": now.Add(-5 * time.Minute).Format(time.RFC3339),
		"end":   now.Format(time.RFC3339),
	})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ─── Execute error paths ──────────────────────────────────────────────────────

func TestListMetrics_ServerError(t *testing.T) {
	// Covers discovery.go: error path in ListMetrics.Execute (mapPrometheusError).
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/metadata": errorJSON("bad_data", "unexpected metadata error"),
	})
	tool := prometheustools.ListMetricsTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)
	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
}

func TestGetLabelNames_ServerError(t *testing.T) {
	// Covers discovery.go: error path in GetLabelNames.Execute (mapPrometheusError).
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/labels": errorJSON("bad_data", "label names error"),
	})
	tool := prometheustools.GetLabelNamesTool{}
	raw, _ := json.Marshal(map[string]any{})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)
	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
}

func TestGetLabelValues_ServerError(t *testing.T) {
	// Covers discovery.go: error path in GetLabelValues.Execute (mapPrometheusError).
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/namespace/values": errorJSON("bad_data", "label values error"),
	})
	tool := prometheustools.GetLabelValuesTool{}
	raw, _ := json.Marshal(map[string]any{"label": "namespace"})
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)
	result, err := tool.Execute(context.Background(), args, depsWithPrometheus(t, api))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
}

// ─── truncation coverage ──────────────────────────────────────────────────────

// TestListMetrics_EmptyEntries covers the len(entries)==0 branch in ListMetrics.Execute
// where a metric exists in metadata but has no type/help entries.
func TestListMetrics_EmptyEntries(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/metadata": successJSON(map[string]any{
			"bare_metric": []map[string]string{}, // present but no entries
		}),
	})
	result := runTool(t, prometheustools.ListMetricsTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, string(result.Data), "bare_metric")
}

// TestListMetrics_TruncatedByLimit covers the limit-based truncation path in
// ListMetrics.Execute and the helpers.go clampLimit "return limit" branch
// (limit=2 is positive and within the 500 cap).
func TestListMetrics_TruncatedByLimit(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/metadata": successJSON(map[string]any{
			"metric_a": []map[string]string{{"type": "counter", "help": "A", "unit": ""}},
			"metric_b": []map[string]string{{"type": "counter", "help": "B", "unit": ""}},
			"metric_c": []map[string]string{{"type": "counter", "help": "C", "unit": ""}},
		}),
	})
	result := runTool(t, prometheustools.ListMetricsTool{}, map[string]any{"limit": 2}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.True(t, result.Truncated)
	require.Contains(t, result.Summary, "limited to 2")
}

func TestGetLabelNames_Truncated(t *testing.T) {
	// Covers discovery.go: truncated path in GetLabelNames.Execute.
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/labels": successJSON([]string{"job", "namespace", "pod"}),
	})
	assertTruncated(t, prometheustools.GetLabelNamesTool{}, api)
}

// TestGetLabelValues_TruncatedByLimit covers the limit-based truncation path in
// GetLabelValues.Execute (also hits clampLimit "return limit" branch for limit=2).
func TestGetLabelValues_TruncatedByLimit(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/namespace/values": successJSON([]string{"default", "kube-system", "monitoring"}),
	})
	result := runTool(t, prometheustools.GetLabelValuesTool{}, map[string]any{"label": "namespace", "limit": 2}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.True(t, result.Truncated)
	require.Contains(t, result.Summary, "output truncated")
}

func TestListRules_Truncated(t *testing.T) {
	// Covers alerts.go: truncated path in ListRules.Execute.
	assertTruncated(t, prometheustools.ListRulesTool{}, rulesFixtureAPI(t))
}

func TestQuery_TruncatedResult(t *testing.T) {
	// Covers query.go: truncated path in buildQueryEnvelope.
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": successJSON(map[string]any{
			"resultType": "vector",
			"result": []map[string]any{
				{"metric": map[string]string{"job": "api"}, "value": []any{1716372000, "1"}},
			},
		}),
	})
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))
	deps := depsWithPrometheus(t, api)
	deps.Limits.MaxToolBytes = 5 // tiny → forces truncation
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.True(t, result.Truncated)
	require.Contains(t, result.Summary, "output truncated")
}

// ─── warnings coverage ────────────────────────────────────────────────────────

func TestGetLabelNames_Warnings(t *testing.T) {
	// Covers discovery.go: warnings path in GetLabelNames.Execute.
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/labels": successJSONWithWarnings([]string{"namespace", "pod"}, []string{"partial results"}),
	})
	result := runTool(t, prometheustools.GetLabelNamesTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "warnings")
}

func TestGetLabelValues_Warnings(t *testing.T) {
	// Covers discovery.go: warnings path in GetLabelValues.Execute.
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/namespace/values": successJSONWithWarnings([]string{"default"}, []string{"slow query"}),
	})
	result := runTool(t, prometheustools.GetLabelValuesTool{}, map[string]any{"label": "namespace"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "warnings")
}

func TestQuery_WithWarnings(t *testing.T) {
	// Covers query.go: warnings path in buildQueryEnvelope.
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": successJSONWithWarnings(map[string]any{
			"resultType": "vector",
			"result":     []any{},
		}, []string{"query was truncated at limit"}),
	})
	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "up"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "warnings")
}

// ─── scoping / metric-filter coverage ────────────────────────────────────────

// TestGetLabelValues_WithMetric covers the metric match filter branch and the
// "scope with metric" summary branch in GetLabelValues.Execute.
func TestGetLabelValues_WithMetric(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/namespace/values": successJSON([]string{"default", "production"}),
	})
	result := runTool(t, prometheustools.GetLabelValuesTool{}, map[string]any{
		"label":  "namespace",
		"metric": "http_requests_total",
	}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, `metric "http_requests_total"`)
}

// TestListRules_NameFilterNoMatch covers the nameFilter-not-matching branch in
// mapRuleToRow (alerts.go): a rule exists but its name doesn't contain the filter.
func TestListRules_NameFilterNoMatch(t *testing.T) {
	api := rulesFixtureAPI(t) // has Alert1 and rec1
	result := runTool(t, prometheustools.ListRulesTool{}, map[string]any{"name_filter": "xyz_no_match"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "0 rule(s)")
}

// TestListRules_UnknownRuleType covers the default branch of the type switch in
// mapRuleToRow (alerts.go): injects a rule value that is neither AlertingRule nor
// RecordingRule, which is not reachable through the real Prometheus API but ensures
// the defensive branch is exercised.
func TestListRules_UnknownRuleType(t *testing.T) {
	api := &mockPrometheusAPI{
		rulesResult: &prometheusv1.RulesResult{
			Groups: []prometheusv1.RuleGroup{
				{Name: "g", Rules: []interface{}{"not-a-rule-struct"}},
			},
		},
	}
	result := runTool(t, prometheustools.ListRulesTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "0 rule(s)")
}

// ─── query Execute edge cases ─────────────────────────────────────────────────

// TestQuery_WithCustomTimeout covers the custom-timeout branch in QueryTool.Execute.
func TestQuery_WithCustomTimeout(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": successJSON(map[string]any{
			"resultType": "vector",
			"result":     []any{},
		}),
	})
	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "up", "timeout": "5s"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
}

// TestQuery_ParentContextCanceled covers helpers.go 74-76: when the parent context
// is already done, mapPrometheusError propagates it as a Go error (not wrapped in an
// Envelope) so the agent loop can handle the cancellation.
func TestQuery_ParentContextCanceled(t *testing.T) {
	api := &mockPrometheusAPI{queryErr: context.DeadlineExceeded}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before Execute is called

	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up"})
	args, _ := tool.Validate(json.RawMessage(raw))

	_, err := tool.Execute(ctx, args, depsWithPrometheus(t, api))
	require.Error(t, err, "canceled parent ctx must propagate as a Go error, not an Envelope")
	require.ErrorIs(t, err, context.Canceled)
}

// TestQuery_EmptyMetricLabelSet covers query.go 306-308: labelSetToMap returns nil
// when the sample's metric map is completely empty (no labels at all).
func TestQuery_EmptyMetricLabelSet(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/query": successJSON(map[string]any{
			"resultType": "vector",
			"result": []map[string]any{
				{"metric": map[string]string{}, "value": []any{1716372000, "1"}},
			},
		}),
	})
	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "up"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
}

// unknownModelValue implements model.Value to exercise the default branch of
// formatValue in query.go — this type is not returned by the real Prometheus API.
type unknownModelValue struct{}

func (unknownModelValue) Type() model.ValueType { return model.ValNone }
func (unknownModelValue) String() string        { return "" }

// TestQuery_UnknownResultType covers the default branch in formatValue (query.go)
// by injecting a model.Value whose concrete type is not one of the four known types.
func TestQuery_UnknownResultType(t *testing.T) {
	api := &mockPrometheusAPI{queryVal: unknownModelValue{}}
	result := runTool(t, prometheustools.QueryTool{}, map[string]any{"query": "up"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
}

// ─── security: key-based label redaction (review thread fixes) ───────────────

// TestListAlerts_SensitiveLabelKeyRedacted verifies that a label whose KEY signals
// sensitivity (secret/token/password/…) has its VALUE redacted even if the raw
// value does not match a key=value pattern that ScrubRedact would catch.
func TestListAlerts_SensitiveLabelKeyRedacted(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/alerts": successJSON(map[string]any{
			"alerts": []map[string]any{
				{
					"labels": map[string]string{
						"alertname":   "Alert1",
						"db_password": "hunter2",    //nolint:gosec // G101: mock credentials for redaction test
						"auth_token":  "eyABC.123",  //nolint:gosec // G101: mock credentials for redaction test
						"environment": "production", // non-sensitive
					},
					"state": "firing",
				},
			},
		}),
	})
	result := runTool(t, prometheustools.ListAlertsTool{}, map[string]any{}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.NotContains(t, string(result.Data), "hunter2")
	require.NotContains(t, string(result.Data), "eyABC.123")
	require.Contains(t, string(result.Data), "production") // non-sensitive passed through
}

// TestGetLabelValues_SensitiveLabelRedacted verifies that when the requested label
// name is itself sensitive (e.g. "token"), all returned values are redacted.
func TestGetLabelValues_SensitiveLabelRedacted(t *testing.T) {
	_, api := newPromServer(t, map[string][]byte{
		"/api/v1/label/token/values": successJSON([]string{"plaintext-secret", "another-secret"}),
	})
	result := runTool(t, prometheustools.GetLabelValuesTool{}, map[string]any{"label": "token"}, depsWithPrometheus(t, api))
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.NotContains(t, string(result.Data), "plaintext-secret")
	require.NotContains(t, string(result.Data), "another-secret")
	require.Contains(t, string(result.Data), "[REDACTED]")
}

// ─── security: timeout must be positive ─────────────────────────────────────

func TestQuery_ZeroTimeout(t *testing.T) {
	// timeout="0s" must be rejected — it creates an immediately-expired context.
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "timeout": "0s"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "positive")
}

func TestQuery_NegativeTimeout(t *testing.T) {
	// timeout="-1s" must be rejected — negative timeouts behave like 0.
	tool := prometheustools.QueryTool{}
	raw, _ := json.Marshal(map[string]any{"query": "up", "timeout": "-1s"})
	_, env := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "positive")
}
