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

package newrelic_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/newrelic"
)

func TestNRQLQueryTool_Metadata(t *testing.T) {
	tool := newrelic.NRQLQueryTool{}
	assert.Equal(t, "newrelic_nrql_query", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestNRQLQueryTool_Validate(t *testing.T) {
	tool := newrelic.NRQLQueryTool{}

	// Valid args
	raw := json.RawMessage(`{"query":"SELECT * FROM SystemSample","account_id":12345}`)
	args, env := tool.Validate(raw)
	assert.Nil(t, env)
	assert.NotNil(t, args)

	// Missing query
	rawInvalid := json.RawMessage(`{"account_id":12345}`)
	_, env = tool.Validate(rawInvalid)
	assert.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	// Invalid account_id
	rawBadAcc := json.RawMessage(`{"query":"SELECT * FROM SystemSample","account_id":-1}`)
	_, env = tool.Validate(rawBadAcc)
	assert.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	// query too long
	longQuery := "SELECT * FROM SystemSample WHERE " + strings.Repeat("a", 2000)
	rawTooLong := json.RawMessage(fmt.Sprintf(`{"query":%q,"account_id":12345}`, longQuery))
	_, env = tool.Validate(rawTooLong)
	assert.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "exceeds maximum length")
}

func TestNRQLQueryTool_Execute_NotConfigured(t *testing.T) {
	tool := newrelic.NRQLQueryTool{}
	deps := tools.Deps{}

	raw := json.RawMessage(`{"query":"SELECT * FROM SystemSample","account_id":12345}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "NewRelic not configured")
}

// newNRQLDeps builds a Deps wired to a test server with the given API key.
func newNRQLDeps(serverURL, apiKey string) tools.Deps {
	return tools.Deps{
		NewRelicURL: serverURL,
		NewRelicHeaders: map[string]string{
			"API-Key": apiKey,
		},
		Limits:   tools.Limits{MaxToolBytes: 1024 * 1024},
		Breakers: guard.NewBreakers(),
	}
}

// runNRQL validates and executes a standard NRQL query against the given deps.
func runNRQL(t *testing.T, deps tools.Deps) tools.Envelope {
	t.Helper()
	tool := newrelic.NRQLQueryTool{}
	raw := json.RawMessage(`{"query":"SELECT * FROM SystemSample","account_id":12345}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)
	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	return resEnv
}

// mustValidateNRQL validates the standard test NRQL args and returns the parsed args.
func mustValidateNRQL(t *testing.T, tool newrelic.NRQLQueryTool) any {
	t.Helper()
	raw := json.RawMessage(`{"query":"SELECT * FROM SystemSample","account_id":12345}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)
	return args
}

func TestNRQLQueryTool_Execute_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "my-user-key", r.Header.Get("API-Key"))

		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}

		var payload map[string]any
		if err := json.Unmarshal(body, &payload); !assert.NoError(t, err) {
			return
		}

		assert.Contains(t, payload["query"], "nrql(query: $nrql)")

		vars := payload["variables"].(map[string]any)
		assert.InDelta(t, float64(12345), vars["accountId"], 0.0001)
		assert.Equal(t, "SELECT * FROM SystemSample", vars["nrql"])

		response := map[string]any{
			"data": map[string]any{
				"actor": map[string]any{
					"account": map[string]any{
						"nrql": map[string]any{
							"results": []map[string]any{
								{
									"timestamp":          1779832800000.0,
									"average.cpuPercent": 18.3,
								},
							},
						},
					},
				},
			},
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	tool := newrelic.NRQLQueryTool{}
	deps := newNRQLDeps(ts.URL, "my-user-key")

	resEnv, err := tool.Execute(context.Background(), mustValidateNRQL(t, tool), deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "NRQL query returned 1 row(s)")

	var data []map[string]any
	err = json.Unmarshal(resEnv.Data, &data)
	require.NoError(t, err)
	require.Len(t, data, 1)
	assert.InDelta(t, 18.3, data[0]["average.cpuPercent"], 0.0001)
}

func TestNRQLQueryTool_Execute_GraphQLErrors(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		response := map[string]any{
			"errors": []map[string]any{
				{"message": "Your query is syntactically invalid"},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	resEnv := runNRQL(t, newNRQLDeps(ts.URL, "my-user-key"))
	assert.Equal(t, tools.OutcomeError, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "NewRelic GraphQL error")
	assert.Contains(t, resEnv.Error, "Your query is syntactically invalid")
}

func TestNRQLQueryTool_Execute_AuthError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("Access Denied"))
	}))
	defer ts.Close()

	resEnv := runNRQL(t, newNRQLDeps(ts.URL, "invalid"))
	assert.Equal(t, tools.OutcomeBlocked, resEnv.Outcome)
	assert.Contains(t, resEnv.Summary, "access denied")
}

func TestNRQLQueryTool_Execute_ContextCanceled(t *testing.T) {
	tool := newrelic.NRQLQueryTool{}
	deps := tools.Deps{
		NewRelicURL: "http://localhost",
		NewRelicHeaders: map[string]string{
			"API-Key": "my-key",
		},
		Breakers: guard.NewBreakers(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	raw := json.RawMessage(`{"query":"SELECT * FROM SystemSample","account_id":12345}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	_, err := tool.Execute(ctx, args, deps)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

// TestNRQLQueryTool_Execute_SensitiveKeyRedaction verifies that NRQL result
// fields whose key name is inherently sensitive (e.g. "apiKey", "db_password")
// are always redacted unconditionally, not just when the value matches a
// pattern like a bearer token.
func TestNRQLQueryTool_Execute_SensitiveKeyRedaction(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		response := map[string]any{
			"data": map[string]any{
				"actor": map[string]any{
					"account": map[string]any{
						"nrql": map[string]any{
							"results": []map[string]any{
								{
									// "apiKey" has a plain-text value that does NOT
									// look like a bearer token or key=value secret,
									// so it would NOT be caught by ScrubRedact alone.
									"apiKey":      "plainvalue",
									"db_password": "hunter2",
									"host":        "web-01",
								},
							},
						},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	tool := newrelic.NRQLQueryTool{}
	deps := tools.Deps{
		NewRelicURL: ts.URL,
		NewRelicHeaders: map[string]string{
			"API-Key": "my-user-key",
		},
		Limits:   tools.Limits{MaxToolBytes: 1024 * 1024},
		Breakers: guard.NewBreakers(),
	}

	raw := json.RawMessage(`{"query":"SELECT * FROM Secrets","account_id":12345}`)
	args, env := tool.Validate(raw)
	require.Nil(t, env)

	resEnv, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, resEnv.Outcome)

	var data []map[string]any
	require.NoError(t, json.Unmarshal(resEnv.Data, &data))
	require.Len(t, data, 1)

	// Sensitive fields must be [REDACTED] regardless of value format.
	assert.Equal(t, "[REDACTED]", data[0]["apiKey"], "apiKey should be key-redacted")
	assert.Equal(t, "[REDACTED]", data[0]["db_password"], "db_password should be key-redacted")
	// Non-sensitive field must pass through unchanged.
	assert.Equal(t, "web-01", data[0]["host"])
}
