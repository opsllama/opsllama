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

package datadog_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/datadog"
)

func TestQueryMetricsTool_Metadata(t *testing.T) {
	tool := datadog.QueryMetricsTool{}
	assert.Equal(t, "datadog_query_metrics", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestQueryMetricsTool_Validate(t *testing.T) {
	tool := datadog.QueryMetricsTool{}

	// Valid args
	raw := json.RawMessage(`{"query":"avg:system.cpu.user{*}","from":"2026-05-26T22:00:00Z","to":"2026-05-26T23:00:00Z"}`)
	args, env := tool.Validate(raw)
	assert.Nil(t, env)
	assert.NotNil(t, args)

	// Missing query
	rawInvalid := json.RawMessage(`{"from":"2026-05-26T22:00:00Z","to":"2026-05-26T23:00:00Z"}`)
	_, env = tool.Validate(rawInvalid)
	assert.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	// Invalid from time format
	rawBadFrom := json.RawMessage(`{"query":"avg:system.cpu.user{*}","from":"not-rfc3339","to":"2026-05-26T23:00:00Z"}`)
	_, env = tool.Validate(rawBadFrom)
	assert.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	// to before from
	rawBadRange := json.RawMessage(`{"query":"avg:system.cpu.user{*}","from":"2026-05-26T22:00:00Z","to":"2026-05-26T21:00:00Z"}`)
	_, env = tool.Validate(rawBadRange)
	assert.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	// query too long
	longQuery := "avg:system.cpu.user{" + strings.Repeat("a", 2000) + "}"
	rawTooLong := json.RawMessage(fmt.Sprintf(`{"query":%q,"from":"2026-05-26T22:00:00Z","to":"2026-05-26T23:00:00Z"}`, longQuery))
	_, env = tool.Validate(rawTooLong)
	assert.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "exceeds maximum length")
}

func TestQueryMetricsTool_Execute_NotConfigured(t *testing.T) {
	tool := datadog.QueryMetricsTool{}
	deps := tools.Deps{}

	raw := json.RawMessage(`{"query":"avg:system.cpu.user{*}","from":"2026-05-26T22:00:00Z","to":"2026-05-26T23:00:00Z"}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "Datadog not configured")
}

func TestQueryMetricsTool_Execute_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET", r.Method)
		assert.Equal(t, "/api/v1/query", r.URL.Path)
		assert.Equal(t, "my-api-key", r.Header.Get("DD-API-KEY"))
		assert.Equal(t, "my-app-key", r.Header.Get("DD-APPLICATION-KEY"))
		assert.Equal(t, "1779832800", r.URL.Query().Get("from")) // 2026-05-26T22:00:00Z
		assert.Equal(t, "1779836400", r.URL.Query().Get("to"))   // 2026-05-26T23:00:00Z

		response := map[string]any{
			"series": []map[string]any{
				{
					"metric": "system.cpu.user",
					"scope":  "host:foo",
					"tag_set": []string{
						"host:foo",
						"env:prod",
					},
					"pointlist": [][]float64{
						{1779832800000.0, 15.5},
						{1779836400000.0, 22.3},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	tool := datadog.QueryMetricsTool{}
	deps := tools.Deps{
		DatadogURL: ts.URL,
		DatadogHeaders: map[string]string{
			"DD-API-KEY":         "my-api-key",
			"DD-APPLICATION-KEY": "my-app-key",
		},
		Limits: tools.Limits{
			MaxToolBytes: 1024 * 1024,
		},
		Breakers: guard.NewBreakers(),
	}

	raw := json.RawMessage(`{"query":"avg:system.cpu.user{*}","from":"2026-05-26T22:00:00Z","to":"2026-05-26T23:00:00Z"}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "Query returned 1 metrics series")

	var data []map[string]any
	err = json.Unmarshal(resEnv.Data, &data)
	require.NoError(t, err)
	require.Len(t, data, 1)
	assert.Equal(t, "system.cpu.user", data[0]["metric"])
	assert.Equal(t, "host:foo", data[0]["scope"])
	assert.Equal(t, []any{"host:foo", "env:prod"}, data[0]["tags"])

	points := data[0]["points"].([]any)
	require.Len(t, points, 2)

	p1 := points[0].(map[string]any)
	assert.Equal(t, "2026-05-26T22:00:00Z", p1["time"])
	assert.Equal(t, "15.5", p1["value"])

	p2 := points[1].(map[string]any)
	assert.Equal(t, "2026-05-26T23:00:00Z", p2["time"])
	assert.Equal(t, "22.3", p2["value"])
}

func TestQueryMetricsTool_Execute_AuthError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errors":["Invalid API key"]}`))
	}))
	defer ts.Close()

	tool := datadog.QueryMetricsTool{}
	deps := tools.Deps{
		DatadogURL: ts.URL,
		DatadogHeaders: map[string]string{
			"DD-API-KEY": "invalid-key",
		},
		Breakers: guard.NewBreakers(),
	}

	raw := json.RawMessage(`{"query":"avg:system.cpu.user{*}","from":"2026-05-26T22:00:00Z","to":"2026-05-26T23:00:00Z"}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "access denied")
}

func TestListMonitorsTool_Metadata(t *testing.T) {
	tool := datadog.ListMonitorsTool{}
	assert.Equal(t, "datadog_list_monitors", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestListMonitorsTool_Execute_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET", r.Method)
		assert.Equal(t, "/api/v1/monitor", r.URL.Path)
		assert.Equal(t, "team:sre", r.URL.Query().Get("monitor_tags"))

		response := []map[string]any{
			{
				"id":            int64(111),
				"name":          "High Memory Usage",
				"type":          "metric alert",
				"query":         "avg(last_5m):avg:system.mem.used{env:prod} > 95",
				"overall_state": "Alert",
				"tags":          []string{"env:prod", "team:sre"},
			},
			{
				"id":            int64(222),
				"name":          "Low Disk Space",
				"type":          "query alert",
				"query":         "avg(last_5m):avg:system.disk.in_use{env:dev} > 90",
				"overall_state": "Warn",
				"tags":          []string{"env:dev", "team:sre"},
			},
			{
				"id":            int64(333),
				"name":          "Healthy Monitor",
				"type":          "metric alert",
				"query":         "avg(last_5m):avg:system.cpu.user{env:prod} > 80",
				"overall_state": "OK",
				"tags":          []string{"env:prod", "team:sre"},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	tool := datadog.ListMonitorsTool{}
	deps := tools.Deps{
		DatadogURL: ts.URL,
		DatadogHeaders: map[string]string{
			"DD-API-KEY": "my-key",
		},
		Limits: tools.Limits{
			MaxToolBytes: 1024 * 1024,
		},
		Breakers: guard.NewBreakers(),
	}

	// Case 1: Fetch all triggered with tag team:sre
	raw := json.RawMessage(`{"tags":"team:sre"}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "Found 2 triggered monitor(s)")

	var monitors []map[string]any
	err = json.Unmarshal(resEnv.Data, &monitors)
	require.NoError(t, err)
	require.Len(t, monitors, 2) // Alert and Warn are kept; OK is ignored.

	assert.InDelta(t, float64(111), monitors[0]["id"], 0.0001)
	assert.Equal(t, "High Memory Usage", monitors[0]["name"])
	assert.Equal(t, "Alert", monitors[0]["overall_state"])

	assert.InDelta(t, float64(222), monitors[1]["id"], 0.0001)
	assert.Equal(t, "Low Disk Space", monitors[1]["name"])
	assert.Equal(t, "Warn", monitors[1]["overall_state"])

	// Case 2: Filter by scope env:prod
	rawFilter := json.RawMessage(`{"tags":"team:sre","scope":"env:prod"}`)
	argsFilter, env := tool.Validate(rawFilter)
	require.Nil(t, env)

	resEnvFilter, err := tool.Execute(context.Background(), argsFilter, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, resEnvFilter.Outcome)
	assert.Contains(t, resEnvFilter.Summary, "Found 1 triggered monitor(s)")

	var monitorsFilter []map[string]any
	err = json.Unmarshal(resEnvFilter.Data, &monitorsFilter)
	require.NoError(t, err)
	require.Len(t, monitorsFilter, 1)
	assert.InDelta(t, float64(111), monitorsFilter[0]["id"], 0.0001)
}

func TestListMonitorsTool_CircuitBreaker(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal server error"))
	}))
	defer ts.Close()

	tool := datadog.ListMonitorsTool{}
	breakers := guard.NewBreakers()
	deps := tools.Deps{
		DatadogURL: ts.URL,
		DatadogHeaders: map[string]string{
			"DD-API-KEY": "my-key",
		},
		Breakers: breakers,
	}

	raw := json.RawMessage(`{}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	// Execute repeatedly to trip the breaker (3 consecutive failures allowed)
	for i := 0; i < 3; i++ {
		resEnv, err := tool.Execute(context.Background(), args, deps)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeError, resEnv.Outcome)
	}

	// 4th execution should fail with Breaker Open
	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBreakerOpen, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "circuit breaker open")
}

func TestQueryMetricsTool_Execute_ContextCanceled(t *testing.T) {
	tool := datadog.QueryMetricsTool{}
	deps := tools.Deps{
		DatadogURL: "http://localhost",
		DatadogHeaders: map[string]string{
			"DD-API-KEY": "my-key",
		},
		Breakers: guard.NewBreakers(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	raw := json.RawMessage(`{"query":"avg:system.cpu.user{*}","from":"2026-05-26T22:00:00Z","to":"2026-05-26T23:00:00Z"}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	_, err := tool.Execute(ctx, args, deps)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestListMonitorsTool_Execute_ContextCanceled(t *testing.T) {
	tool := datadog.ListMonitorsTool{}
	deps := tools.Deps{
		DatadogURL: "http://localhost",
		DatadogHeaders: map[string]string{
			"DD-API-KEY": "my-key",
		},
		Breakers: guard.NewBreakers(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	raw := json.RawMessage(`{}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	_, err := tool.Execute(ctx, args, deps)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

// TestQueryMetricsTool_Execute_NullPointsSkipped verifies that Datadog
// pointlist entries containing JSON null for the value are silently omitted
// rather than being rendered as "0", which would create phantom measurements.
func TestQueryMetricsTool_Execute_NullPointsSkipped(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Return a pointlist mixing real values and null (missing samples).
		// We write raw JSON to control null precisely.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"series":[{"metric":"cpu","pointlist":[[1000000.0,5.0],[2000000.0,null],[3000000.0,8.0]]}]}`))
	}))
	defer ts.Close()

	tool := datadog.QueryMetricsTool{}
	deps := tools.Deps{
		DatadogURL: ts.URL,
		DatadogHeaders: map[string]string{
			"DD-API-KEY": "my-key",
		},
		Limits:   tools.Limits{MaxToolBytes: 1024 * 1024},
		Breakers: guard.NewBreakers(),
	}

	raw := json.RawMessage(`{"query":"avg:cpu{*}","from":"2026-05-26T22:00:00Z","to":"2026-05-26T23:00:00Z"}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, resEnv.Outcome)

	var data []map[string]any
	require.NoError(t, json.Unmarshal(resEnv.Data, &data))
	require.Len(t, data, 1)

	points := data[0]["points"].([]any)
	// Only 2 real points; the null sample must be dropped entirely.
	assert.Len(t, points, 2, "null sample should be omitted, not rendered as 0")

	p1 := points[0].(map[string]any)
	assert.Equal(t, "5", p1["value"])
	p2 := points[1].(map[string]any)
	assert.Equal(t, "8", p2["value"])
}
