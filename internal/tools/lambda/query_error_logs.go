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

package lambda

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

const (
	defaultLogLimit = 100
	maxLogLimit     = 1000
)

// QueryErrorLogsArgs holds the arguments for lambda_query_error_logs.
type QueryErrorLogsArgs struct {
	FunctionName string `json:"function_name"`
	QueryString  string `json:"query_string,omitempty"`
	StartTime    string `json:"start_time,omitempty"`
	EndTime      string `json:"end_time,omitempty"`
	Limit        int32  `json:"limit,omitempty"`
}

// QueryErrorLogsTool implements lambda_query_error_logs.
type QueryErrorLogsTool struct{}

// Name returns the tool identifier.
func (QueryErrorLogsTool) Name() string { return "lambda_query_error_logs" }

// Description returns a short summary for the model.
func (QueryErrorLogsTool) Description() string {
	return "Query the CloudWatch log group for a Lambda function using Logs Insights to find recent error or timeout lines. A default query pattern is used if query_string is omitted. Read-only. Requires --enable-lambda."
}

// Schema returns the JSON Schema for the tool's arguments.
func (QueryErrorLogsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"function_name":{"type":"string","description":"The name of the Lambda function, version ARN, or alias ARN (e.g. 'my-function' or 'arn:aws:lambda:us-east-1:123456789012:function:my-function:prod')","minLength":1,"maxLength":140},
			"query_string":{"type":"string","description":"Optional Logs Insights query override; if omitted, defaults to a pattern searching for error/timeout lines","maxLength":4096},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"limit":{"type":"integer","description":"Maximum rows to return (default 100, max 1000, 0 uses default)","minimum":0,"maximum":1000}
		},
		"required":["function_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (QueryErrorLogsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a QueryErrorLogsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.FunctionName = strings.TrimSpace(a.FunctionName)
	if a.FunctionName == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "function_name is required"}
	}
	if len(a.FunctionName) > maxFunctionNameLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("function_name must be ≤%d characters", maxFunctionNameLen)}
	}
	a.QueryString = strings.TrimSpace(a.QueryString)
	if a.Limit < 0 || a.Limit > maxLogLimit {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("limit must be between 0 and %d", maxLogLimit)}
	}
	if a.Limit == 0 {
		a.Limit = defaultLogLimit
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (QueryErrorLogsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil || deps.AWS.CloudWatchLogs == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "lambda_query_error_logs requires AWS access; start opsllama with --enable-lambda and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}

	a := args.(QueryErrorLogsArgs)

	start, end, wenv := cwtools.ResolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	shortName := functionNameFromARN(a.FunctionName)
	logGroup := "/aws/lambda/" + shortName

	queryStr := a.QueryString
	if queryStr == "" {
		queryStr = "fields @timestamp, @message, @logStream | filter @message like /error/ or @message like /Error/ or @message like /timeout/ or @message like /Timeout/ or @message like /fail/ or @message like /Fail/ or @message like /exception/ or @message like /Exception/ | sort @timestamp desc"
	}

	rows, qenv, err := cwtools.RunInsightsQuery(ctx, deps, deps.AWS.CloudWatchLogs, cwtools.InsightsQueryInput{
		QueryString:   queryStr,
		LogGroupNames: []string{logGroup},
		Start:         start,
		End:           end,
		Limit:         a.Limit,
	})
	if err != nil {
		return tools.MapExecutionError(err, "lambda_query_error_logs failed")
	}
	if qenv != nil {
		return *qenv, nil
	}

	data, truncated := tools.TruncateForModel(rows, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Logs Insights query returned %d row(s) from log group %q", len(rows), tools.ScrubRedact(logGroup))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"lambda_get_function", "lambda_get_invocation_metrics", "lambda_describe_event_source_mappings"},
	}, nil
}
