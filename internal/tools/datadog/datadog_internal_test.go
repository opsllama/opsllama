package datadog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestNotConfigured(t *testing.T) {
	env, err := notConfigured()
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "Datadog not configured")
}

func TestWithDatadogBreaker_Nil(t *testing.T) {
	var called bool
	_, err := withDatadogBreaker(tools.Deps{}, func() (any, error) {
		called = true
		return nil, nil
	})
	require.NoError(t, err)
	assert.True(t, called)
}

func TestDoRequest_DefaultURL(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel early to prevent actual network attempt

	deps := tools.Deps{
		DatadogURL: "",
	}
	_, _, err := doRequest(ctx, deps, "GET", "/test", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "context canceled")
}

func TestDoRequest_InvalidURL(t *testing.T) {
	deps := tools.Deps{
		DatadogURL: ":",
	}
	_, _, err := doRequest(context.Background(), deps, "GET", "/test", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid datadog url")
}

func TestDoRequest_InvalidMethod(t *testing.T) {
	deps := tools.Deps{
		DatadogURL: "https://api.datadoghq.com",
	}
	_, _, err := doRequest(context.Background(), deps, "GE T", "/test", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create request")
}

func TestDoRequest_WithBody(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel early

	deps := tools.Deps{
		DatadogURL: "https://api.datadoghq.com",
	}
	body := strings.NewReader(`{"test":true}`)
	_, _, err := doRequest(ctx, deps, "POST", "/test", nil, body)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "context canceled")
}

func TestQueryMetricsTool_Validate_InvalidJSON(t *testing.T) {
	tool := QueryMetricsTool{}
	_, env := tool.Validate([]byte("invalid-json"))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestQueryMetricsTool_Validate_EmptyQuery(t *testing.T) {
	tool := QueryMetricsTool{}
	args := QueryMetricsArgs{
		Query: "",
		From:  "2026-05-28T00:00:00Z",
		To:    "2026-05-28T01:00:00Z",
	}
	raw, err := json.Marshal(args)
	require.NoError(t, err)

	_, env := tool.Validate(raw)
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "query is required")
}

func TestListMonitorsTool_Validate_InvalidJSON(t *testing.T) {
	tool := ListMonitorsTool{}
	_, env := tool.Validate([]byte("invalid-json"))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestListMonitorsTool_Execute_NotConfigured(t *testing.T) {
	tool := ListMonitorsTool{}
	env, err := tool.Execute(context.Background(), ListMonitorsArgs{}, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "Datadog not configured")
}

func TestMonitorMatchesScope_Tags(t *testing.T) {
	m := ddMonitor{
		Name:  "Test Monitor",
		Query: "avg(last_5m):avg:system.cpu.user{*} > 90",
		Tags:  []string{"env:prod", "service:web"},
	}
	assert.True(t, monitorMatchesScope(m, "service:web"))
	assert.False(t, monitorMatchesScope(m, "service:db"))
}

func TestFilterAndScrubMonitors_Truncation(t *testing.T) {
	monitors := []ddMonitor{
		{
			ID:           123,
			Name:         "High CPU usage on web",
			Type:         "query alert",
			Query:        "avg(last_5m):avg:system.cpu.user{env:prod} > 90",
			OverallState: "Alert",
			Tags:         []string{"env:prod"},
		},
	}
	env, err := filterAndScrubMonitors(monitors, "", 5) // maxToolBytes=5 is extremely small
	require.NoError(t, err)
	assert.True(t, env.Truncated)
	assert.Contains(t, env.Summary, "output truncated")
}

func TestParseAndScrubQueryResponse_Truncation(t *testing.T) {
	p0 := 1716912000.0
	p1 := 42.0
	resp := ddQueryResponse{
		Series: []ddQuerySeries{
			{
				Metric: "system.cpu.user",
				Scope:  "host:web01",
				TagSet: []string{"env:prod"},
				Pointlist: []ddPoint{
					{&p0, &p1},
				},
			},
		},
	}
	env, err := parseAndScrubQueryResponse(resp, 5) // maxToolBytes=5 is extremely small
	require.NoError(t, err)
	assert.True(t, env.Truncated)
	assert.Contains(t, env.Summary, "output truncated")
}

func TestExecuteDatadogQueryRequest_MapError(t *testing.T) {
	ctx := context.Background()
	deps := tools.Deps{
		DatadogURL: "https://invalid-url.com",
	}
	server := http.NewServeMux()
	server.HandleFunc("/api/v1/query", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal server error"))
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	deps.DatadogURL = ts.URL
	_, err := executeDatadogQueryRequest(ctx, deps, url.Values{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "datadog server error")
}

func TestExecuteDatadogListMonitorsRequest_MapError(t *testing.T) {
	ctx := context.Background()
	server := http.NewServeMux()
	server.HandleFunc("/api/v1/monitor", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal server error"))
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	deps := tools.Deps{
		DatadogURL: ts.URL,
	}
	_, err := executeDatadogListMonitorsRequest(ctx, deps, url.Values{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "datadog server error")
}

func TestExecuteDatadogQueryRequest_BadJSON(t *testing.T) {
	ctx := context.Background()
	server := http.NewServeMux()
	server.HandleFunc("/api/v1/query", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("invalid-json"))
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	deps := tools.Deps{
		DatadogURL: ts.URL,
	}
	_, err := executeDatadogQueryRequest(ctx, deps, url.Values{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to unmarshal JSON")
}

func TestExecuteDatadogListMonitorsRequest_BadJSON(t *testing.T) {
	ctx := context.Background()
	server := http.NewServeMux()
	server.HandleFunc("/api/v1/monitor", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("invalid-json"))
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	deps := tools.Deps{
		DatadogURL: ts.URL,
	}
	_, err := executeDatadogListMonitorsRequest(ctx, deps, url.Values{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to unmarshal monitors")
}

func TestQueryMetricsTool_Validate_InvalidToFormat(t *testing.T) {
	tool := QueryMetricsTool{}
	args := QueryMetricsArgs{
		Query: "avg:system.cpu.user{*}",
		From:  "2026-05-28T00:00:00Z",
		To:    "invalid-date",
	}
	raw, err := json.Marshal(args)
	require.NoError(t, err)

	_, env := tool.Validate(raw)
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "to must be RFC3339 format")
}

func TestListMonitorsTool_Execute_400Error(t *testing.T) {
	ctx := context.Background()
	server := http.NewServeMux()
	server.HandleFunc("/api/v1/monitor", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad request info"))
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	deps := tools.Deps{
		DatadogURL: ts.URL,
		DatadogHeaders: map[string]string{
			"API-Key": "some-key",
		},
	}
	tool := ListMonitorsTool{}
	env, err := tool.Execute(ctx, ListMonitorsArgs{}, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Error, "bad request info")
}
