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

// Package newrelic provides tools for interacting with NewRelic GraphQL APIs.
package newrelic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	defaultTimeout = 30 * time.Second
	maxQueryLen    = 2000
)

// sensitiveNRKeySubstrings lists field-name substrings that signal the
// associated value should be fully redacted regardless of its format.
// Mirrors the same list used in internal/tools/prometheus/helpers.go.
var sensitiveNRKeySubstrings = []string{
	"secret", "password", "passwd", "credential",
	"token", "apikey", "api_key",
}

// isSensitiveKey checks whether a column or map key name contains any of the
// sensitive substrings (e.g. "apiKey", "db_password").
func isSensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	for _, s := range sensitiveNRKeySubstrings {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

// scrubNRStringValue redacts a string NRQL result value.
// It first checks whether the column key name is inherently sensitive
// and if so returns "[REDACTED]" unconditionally.
// Otherwise it delegates to tools.ScrubRedact for pattern-based detection.
func scrubNRStringValue(key, value string) string {
	if isSensitiveKey(key) {
		return "[REDACTED]"
	}
	return tools.ScrubRedact(value)
}

// scrubNRValue recursively scrubs any data type returned in NewRelic results.
// It applies key-aware redaction (propagated down to nested objects) and pattern redaction.
func scrubNRValue(key string, val any) any {
	if val == nil {
		return nil
	}
	switch v := val.(type) {
	case string:
		return scrubNRStringValue(key, v)
	case map[string]any:
		scrubbedMap := make(map[string]any, len(v))
		for k, valItem := range v {
			scrubbedK := tools.ScrubRedact(k)
			childKey := k
			if isSensitiveKey(key) {
				childKey = "secret_" + k
			}
			scrubbedMap[scrubbedK] = scrubNRValue(childKey, valItem)
		}
		return scrubbedMap
	case []any:
		scrubbedSlice := make([]any, len(v))
		for i, valItem := range v {
			scrubbedSlice[i] = scrubNRValue(key, valItem)
		}
		return scrubbedSlice
	default:
		if isSensitiveKey(key) {
			return "[REDACTED]"
		}
		return v
	}
}

// ─── Shared Helpers ──────────────────────────────────────────────────────────

func notConfigured() (tools.Envelope, error) {
	return tools.Envelope{
		Outcome: tools.OutcomeError,
		Summary: "NewRelic not configured; start opsllama with --enable-newrelic --newrelic-headers <headers>",
	}, nil
}

func withNewRelicBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.NewRelic != nil {
		return guard.Execute(deps.Breakers.NewRelic, fn)
	}
	return fn()
}

func doRequest(ctx context.Context, deps tools.Deps, payload any) ([]byte, int, error) {
	baseURL := deps.NewRelicURL
	if baseURL == "" {
		baseURL = "https://api.newrelic.com/graphql"
	}

	_, err := url.Parse(baseURL)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid newrelic url: %w", err)
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to marshal request payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create request: %w", err)
	}

	// Set user-configured headers
	for k, v := range deps.NewRelicHeaders {
		req.Header.Set(k, v)
	}

	// Standard GraphQL API headers
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	return tools.DoHTTPWithLimit(req, deps.Limits.MaxToolBytes, defaultTimeout)
}

func mapResponseError(statusCode int, body []byte) (tools.Envelope, error) {
	return tools.MapAPIResponseError("NewRelic", statusCode, body)
}

// ─── newrelic_nrql_query ─────────────────────────────────────────────────────

// NRQLQueryArgs holds the arguments for the newrelic_nrql_query tool.
type NRQLQueryArgs struct {
	Query     string `json:"query"`
	AccountID int    `json:"account_id"`
}

// NRQLQueryTool implements the newrelic_nrql_query tool.
type NRQLQueryTool struct{}

// Name returns the tool identifier used by the LLM.
func (NRQLQueryTool) Name() string { return "newrelic_nrql_query" }

// Description returns a human-readable description of the tool.
func (NRQLQueryTool) Description() string {
	return "Execute a read-only NRQL query against the NewRelic GraphQL API. Start and end times can be specified using standard NRQL SINCE/UNTIL clauses. Requires --enable-newrelic."
}

// Schema returns the JSON schema for the tool arguments.
func (NRQLQueryTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"query": {
				"type": "string",
				"description": "The NRQL query string (e.g. 'SELECT average(cpuPercent) FROM SystemSample SINCE 30 minutes ago')",
				"minLength": 1,
				"maxLength": 2000
			},
			"account_id": {
				"type": "integer",
				"description": "The NewRelic account ID to run the query against"
			}
		},
		"required": ["query", "account_id"]
	}`)
}

// Validate parses and validates the raw JSON arguments.
func (NRQLQueryTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var args NRQLQueryArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid NewRelic query arguments", Error: err.Error()}
	}
	args.Query = strings.TrimSpace(args.Query)
	if args.Query == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "NRQL query is required"}
	}
	if len(args.Query) > maxQueryLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("NRQL query exceeds maximum length of %d characters", maxQueryLen)}
	}
	if args.AccountID <= 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "account_id must be a positive integer"}
	}
	return args, nil
}

type gqlQueryPayload struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

type gqlError struct {
	Message string `json:"message"`
}

type gqlResponse struct {
	Errors []gqlError      `json:"errors,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

func executeNRQLRequest(ctx context.Context, deps tools.Deps, accountID int, query string) (any, error) {
	payload := gqlQueryPayload{
		Query: `query($accountId: Int!, $nrql: String!) {
			actor {
				account(id: $accountId) {
					nrql(query: $nrql) {
						results
					}
				}
			}
		}`,
		Variables: map[string]any{
			"accountId": accountID,
			"nrql":      query,
		},
	}

	return withNewRelicBreaker(deps, func() (any, error) {
		body, code, rErr := doRequest(ctx, deps, payload)
		if rErr != nil {
			return nil, rErr
		}
		if code != http.StatusOK {
			env, mapErr := mapResponseError(code, body)
			if mapErr != nil {
				return nil, mapErr
			}
			return env, nil
		}

		var resp gqlResponse
		if uErr := json.Unmarshal(body, &resp); uErr != nil {
			return nil, fmt.Errorf("failed to unmarshal GraphQL response: %w", uErr)
		}
		return resp, nil
	})
}

// Execute runs the newrelic_nrql_query tool.
func (NRQLQueryTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if len(deps.NewRelicHeaders) == 0 {
		return notConfigured()
	}

	a := args.(NRQLQueryArgs)

	res, err := executeNRQLRequest(ctx, deps, a.AccountID, a.Query)

	if err != nil {
		return tools.MapExecutionError(err, "NewRelic NRQL query failed")
	}

	if env, ok := res.(tools.Envelope); ok {
		return env, nil
	}

	resp := res.(gqlResponse)

	// If there are top-level GraphQL errors, report them
	if len(resp.Errors) > 0 {
		errMsgs := make([]string, len(resp.Errors))
		for i, ge := range resp.Errors {
			errMsgs[i] = tools.ScrubRedact(ge.Message)
		}
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "NewRelic GraphQL error",
			Error:     strings.Join(errMsgs, "; "),
			Retryable: false,
		}, nil
	}

	return parseAndScrubResults(resp.Data, deps.Limits.MaxToolBytes)
}

func parseAndScrubResults(data json.RawMessage, maxToolBytes int) (tools.Envelope, error) {
	// Traverse response: data -> actor -> account -> nrql -> results
	type nrqlResults struct {
		Results []map[string]any `json:"results"`
	}
	type accountData struct {
		NRQL nrqlResults `json:"nrql"`
	}
	type actorData struct {
		Account accountData `json:"account"`
	}
	type dataRoot struct {
		Actor actorData `json:"actor"`
	}

	var d dataRoot
	if err := json.Unmarshal(data, &d); err != nil {
		return tools.Envelope{
			Outcome: tools.OutcomeError,
			Summary: "Failed to parse NewRelic data payload",
			Error:   tools.ScrubRedact(err.Error()),
		}, nil
	}

	results := d.Actor.Account.NRQL.Results
	scrubbed := make([]map[string]any, len(results))
	for i, r := range results {
		scrubbedRow := make(map[string]any, len(r))
		for k, v := range r {
			scrubbedK := tools.ScrubRedact(k)
			scrubbedRow[scrubbedK] = scrubNRValue(k, v)
		}
		scrubbed[i] = scrubbedRow
	}

	resData, truncated := tools.TruncateForModel(scrubbed, maxToolBytes)
	sumText := fmt.Sprintf("NRQL query returned %d row(s)", len(scrubbed))
	if truncated {
		sumText += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      resData,
		Truncated: truncated,
	}, nil
}
