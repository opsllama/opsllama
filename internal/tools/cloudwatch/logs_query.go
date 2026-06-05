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

package cloudwatch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	maxLogGroups      = 20
	maxLogGroupNameL  = 512
	maxQueryStringLen = 4096
	defaultLogLimit   = 100
	maxLogLimit       = 1000
)

// Poll cadence for Logs Insights query completion. Package variables so tests
// can shrink them; production values keep polling cheap and bounded.
var (
	logPollInterval = 500 * time.Millisecond
	logPollTimeout  = 30 * time.Second
)

// LogsQueryArgs holds the arguments for cloudwatch_logs_query.
type LogsQueryArgs struct {
	LogGroupNames []string `json:"log_group_names"`
	QueryString   string   `json:"query_string"`
	StartTime     string   `json:"start_time,omitempty"`
	EndTime       string   `json:"end_time,omitempty"`
	Limit         int32    `json:"limit,omitempty"`
}

// LogsQueryTool implements cloudwatch_logs_query.
type LogsQueryTool struct{}

// Name returns the tool identifier.
func (LogsQueryTool) Name() string { return "cloudwatch_logs_query" }

// Description returns a short summary for the model.
func (LogsQueryTool) Description() string {
	return "Run a bounded CloudWatch Logs Insights query over one or more log groups and return scrubbed results. Time range defaults to the last 1h and is hard-capped at 7d; results are capped (default 100, max 1000 rows). Read-only. Requires --enable-cloudwatch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (LogsQueryTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"log_group_names":{
				"type":"array",
				"description":"Log group names to query, e.g. ['/aws/lambda/my-fn']",
				"minItems":1,
				"maxItems":20,
				"items":{"type":"string","minLength":1,"maxLength":512}
			},
			"query_string":{"type":"string","description":"Logs Insights query, e.g. 'fields @timestamp, @message | sort @timestamp desc'","minLength":1,"maxLength":4096},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"limit":{"type":"integer","description":"Maximum rows to return (default 100, max 1000)","minimum":1,"maximum":1000}
		},
		"required":["log_group_names","query_string"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (LogsQueryTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a LogsQueryArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	groups := make([]string, 0, len(a.LogGroupNames))
	for _, g := range a.LogGroupNames {
		s := strings.TrimSpace(g)
		if s == "" {
			continue
		}
		if len(s) > maxLogGroupNameL {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("log group name must be ≤%d characters", maxLogGroupNameL)}
		}
		groups = append(groups, s)
	}
	if len(groups) == 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "at least one log group name is required"}
	}
	if len(groups) > maxLogGroups {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("at most %d log groups may be queried", maxLogGroups)}
	}
	a.LogGroupNames = groups

	a.QueryString = strings.TrimSpace(a.QueryString)
	if a.QueryString == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "query_string is required"}
	}
	if len(a.QueryString) > maxQueryStringLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("query_string exceeds the maximum length of %d characters", maxQueryStringLen)}
	}
	if a.Limit < 0 || a.Limit > maxLogLimit {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("limit must be between 1 and %d", maxLogLimit)}
	}
	if a.Limit == 0 {
		a.Limit = defaultLogLimit
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (LogsQueryTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cwl, env := requireCloudWatchLogs(deps, "cloudwatch_logs_query")
	if env != nil {
		return *env, nil
	}
	a := args.(LogsQueryArgs)

	start, end, wenv := resolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	rows, qenv, err := RunInsightsQuery(ctx, deps, cwl, InsightsQueryInput{
		QueryString:   a.QueryString,
		LogGroupNames: a.LogGroupNames,
		Start:         start,
		End:           end,
		Limit:         a.Limit,
	})
	if err != nil {
		return tools.MapExecutionError(err, "CloudWatch Logs query failed")
	}
	if qenv != nil {
		return *qenv, nil
	}

	data, truncated := tools.TruncateForModel(rows, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Logs Insights query returned %d row(s) from %d log group(s)", len(rows), len(a.LogGroupNames))
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"cloudwatch_get_metric", "cloudwatch_describe_alarms"},
	}, nil
}

// InsightsQueryInput groups the per-call parameters of RunInsightsQuery (the
// query text, target log groups, and bounded time range plus row limit). It
// keeps the function below the parameter-count limit while leaving ctx and deps
// as separate idiomatic arguments.
type InsightsQueryInput struct {
	QueryString   string
	LogGroupNames []string
	Start         time.Time
	End           time.Time
	Limit         int32
}

// RunInsightsQuery starts a CloudWatch Logs Insights query, polls it to
// completion through the shared CloudWatch breaker, and returns the scrubbed
// result rows. It is reused by both cloudwatch_logs_query and the RDS
// log-backed tools (slow-log / enhanced OS metrics).
//
// Exactly one of (rows, env) is meaningful on a nil error: when env is non-nil
// the query reached a terminal state (which may itself be retryable, e.g.
// FAILED/TIMEOUT set Retryable: true) and the caller should return it as-is;
// otherwise rows holds the scrubbed results. A non-nil error is a
// transient/breaker/context failure the caller should map via
// tools.MapExecutionError (or propagate, for context errors).
func RunInsightsQuery(ctx context.Context, deps tools.Deps, cwl clients.CloudWatchLogsAPI, in InsightsQueryInput) ([]map[string]string, *tools.Envelope, error) {
	startRes, err := withCloudWatchBreaker(deps, func() (any, error) {
		return cwl.StartQuery(ctx, &cloudwatchlogs.StartQueryInput{
			LogGroupNames: in.LogGroupNames,
			QueryString:   aws.String(in.QueryString),
			StartTime:     aws.Int64(in.Start.Unix()),
			EndTime:       aws.Int64(in.End.Unix()),
			Limit:         aws.Int32(in.Limit),
		})
	})
	if err != nil {
		return nil, nil, fmt.Errorf("start query: %w", err)
	}
	queryID := aws.ToString(startRes.(*cloudwatchlogs.StartQueryOutput).QueryId)

	out, perr := pollQueryResults(ctx, deps, cwl, queryID)
	if perr != nil {
		return nil, nil, fmt.Errorf("poll query results: %w", perr)
	}
	if penv, ok := out.(tools.Envelope); ok {
		return nil, &penv, nil
	}
	results := out.(*cloudwatchlogs.GetQueryResultsOutput)

	rows := make([]map[string]string, 0, len(results.Results))
	for _, fields := range results.Results {
		row := make(map[string]string, len(fields))
		for _, f := range fields {
			// Scrub both key and value: custom/parsed fields can carry sensitive
			// text in either position.
			row[tools.ScrubRedact(aws.ToString(f.Field))] = tools.ScrubRedact(aws.ToString(f.Value))
		}
		rows = append(rows, row)
	}
	return rows, nil, nil
}

// pollQueryResults polls GetQueryResults until the query reaches a terminal
// state or the poll timeout elapses. It returns either a
// *cloudwatchlogs.GetQueryResultsOutput (on Complete), a tools.Envelope (on any
// other terminal state — which may itself be retryable, e.g. FAILED/TIMEOUT set
// Retryable: true), or an error (transient/breaker/context).
func pollQueryResults(ctx context.Context, deps tools.Deps, cwl clients.CloudWatchLogsAPI, queryID string) (any, error) {
	deadline := time.Now().Add(logPollTimeout)
	// Reuse a single timer across iterations. Calling time.After inside the loop
	// would allocate a fresh timer each poll that is not garbage collected until
	// it fires, leaking up to logPollTimeout/logPollInterval timers per query.
	// The timer is Reset after each poll completes (below) so the full
	// logPollInterval is spent waiting and never overlaps the GetQueryResults
	// call, preserving the original time.After cadence.
	timer := time.NewTimer(logPollInterval)
	defer timer.Stop()
	for {
		res, err := withCloudWatchBreaker(deps, func() (any, error) {
			return cwl.GetQueryResults(ctx, &cloudwatchlogs.GetQueryResultsInput{QueryId: aws.String(queryID)})
		})
		if err != nil {
			return nil, err
		}
		out := res.(*cloudwatchlogs.GetQueryResultsOutput)

		switch out.Status {
		case cwltypes.QueryStatusComplete:
			return out, nil
		case cwltypes.QueryStatusFailed, cwltypes.QueryStatusTimeout, cwltypes.QueryStatusUnknown:
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   fmt.Sprintf("Logs Insights query did not complete (status %q)", string(out.Status)),
				Retryable: true,
			}, nil
		case cwltypes.QueryStatusCancelled:
			return tools.Envelope{
				Outcome: tools.OutcomeError,
				Summary: "Logs Insights query was cancelled",
			}, nil
		}

		if time.Now().After(deadline) {
			stopQuery(deps, cwl, queryID)
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   fmt.Sprintf("Logs Insights query timed out after %s; narrow the time range or simplify the query", logPollTimeout),
				Retryable: true,
			}, nil
		}

		// Wait logPollInterval after this poll before the next one. Resetting
		// here (rather than after the timer fires) keeps the wait from
		// overlapping the poll. As of Go 1.23, Reset guarantees no stale tick is
		// delivered on timer.C afterward, so no manual drain is required; the
		// deferred Stop handles cleanup on every return path.
		timer.Reset(logPollInterval)
		select {
		case <-ctx.Done():
			stopQuery(deps, cwl, queryID)
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// stopQuery makes a best-effort attempt to cancel a still-running query so it
// does not keep consuming Logs Insights concurrency after we stop polling. It
// routes through the shared CloudWatch breaker so failures and open-circuit
// state are handled consistently with StartQuery/GetQueryResults.
func stopQuery(deps tools.Deps, cwl clients.CloudWatchLogsAPI, queryID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = withCloudWatchBreaker(deps, func() (any, error) {
		return cwl.StopQuery(ctx, &cloudwatchlogs.StopQueryInput{QueryId: aws.String(queryID)})
	})
}
