package newrelic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestNotConfigured(t *testing.T) {
	env, err := notConfigured()
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "NewRelic not configured")
}

func TestWithNewRelicBreaker_Nil(t *testing.T) {
	var called bool
	_, err := withNewRelicBreaker(tools.Deps{}, func() (any, error) {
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
		NewRelicURL: "",
	}
	_, _, err := doRequest(ctx, deps, "query")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "context canceled")
}

func TestDoRequest_InvalidURL(t *testing.T) {
	deps := tools.Deps{
		NewRelicURL: ":",
	}
	_, _, err := doRequest(context.Background(), deps, "query")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid newrelic url")
}

func TestDoRequest_InvalidPayload(t *testing.T) {
	// A channel cannot be marshaled to JSON.
	deps := tools.Deps{
		NewRelicURL: "https://api.newrelic.com/graphql",
	}
	_, _, err := doRequest(context.Background(), deps, make(chan int))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to marshal request payload")
}

func TestDoRequest_NilContext(t *testing.T) {
	deps := tools.Deps{
		NewRelicURL: "https://api.newrelic.com/graphql",
	}
	// Passing a nil context causes http.NewRequestWithContext to fail and return an error
	_, _, err := doRequest(nil, deps, "query") //nolint:staticcheck // SA1012 testing nil context
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nil Context")
}

func TestNRQLQueryTool_Validate_InvalidJSON(t *testing.T) {
	tool := NRQLQueryTool{}
	_, env := tool.Validate([]byte("invalid-json"))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestParseAndScrubResults_InvalidJSON(t *testing.T) {
	env, err := parseAndScrubResults([]byte("invalid-json"), 1000)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "Failed to parse NewRelic data payload")
}

func TestParseAndScrubResults_Truncation(t *testing.T) {
	data := []byte(`{
		"actor": {
			"account": {
				"nrql": {
					"results": [
						{"key": "value"}
					]
				}
			}
		}
	}`)
	env, err := parseAndScrubResults(data, 5) // maxToolBytes=5 is extremely small
	require.NoError(t, err)
	assert.True(t, env.Truncated)
	assert.Contains(t, env.Summary, "output truncated")
}

func TestParseAndScrubResults_CompositeScrubbing(t *testing.T) {
	data := []byte(`{
		"actor": {
			"account": {
				"nrql": {
					"results": [
						{
							"safe_key": "safe_value",
							"sensitive_secret_key": {
								"nested_key": "some-secret-token-12345",
								"another_nested": 123
							},
							"some_slice": [
								"regular_string",
								"password=secret123"
							],
							"null_key": null
						}
					]
				}
			}
		}
	}`)
	env, err := parseAndScrubResults(data, 1000)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

	// Verify that composite fields were scrubbed correctly
	var scrubbed []map[string]any
	err = json.Unmarshal(env.Data, &scrubbed)
	require.NoError(t, err)
	require.Len(t, scrubbed, 1)

	row := scrubbed[0]
	assert.Equal(t, "safe_value", row["safe_key"])
	assert.Nil(t, row["null_key"])

	nested := row["sensitive_secret_key"].(map[string]any)
	assert.Equal(t, "[REDACTED]", nested["nested_key"])
	assert.Equal(t, "[REDACTED]", nested["another_nested"])

	slice := row["some_slice"].([]any)
	assert.Equal(t, "regular_string", slice[0])
	assert.Equal(t, "password=[REDACTED]", slice[1])
}

func TestExecuteNRQLRequest_500Error(t *testing.T) {
	ctx := context.Background()
	server := http.NewServeMux()
	server.HandleFunc("/graphql", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal server error"))
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	deps := tools.Deps{
		NewRelicURL: ts.URL + "/graphql",
	}
	_, err := executeNRQLRequest(ctx, deps, 12345, "SELECT * FROM Transaction")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "newrelic server error")
}

func TestExecuteNRQLRequest_BadJSON(t *testing.T) {
	ctx := context.Background()
	server := http.NewServeMux()
	server.HandleFunc("/graphql", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("invalid-json"))
	})
	ts := httptest.NewServer(server)
	defer ts.Close()

	deps := tools.Deps{
		NewRelicURL: ts.URL + "/graphql",
	}
	_, err := executeNRQLRequest(ctx, deps, 12345, "SELECT * FROM Transaction")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to unmarshal GraphQL response")
}
