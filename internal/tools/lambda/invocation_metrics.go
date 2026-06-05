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

// GetInvocationMetricsArgs holds the arguments for lambda_get_invocation_metrics.
type GetInvocationMetricsArgs struct {
	FunctionName string `json:"function_name"`
	StartTime    string `json:"start_time,omitempty"`
	EndTime      string `json:"end_time,omitempty"`
	Period       int32  `json:"period,omitempty"`
}

// GetInvocationMetricsTool implements lambda_get_invocation_metrics.
type GetInvocationMetricsTool struct{}

// Name returns the tool identifier.
func (GetInvocationMetricsTool) Name() string { return "lambda_get_invocation_metrics" }

// Description returns a short summary for the model.
func (GetInvocationMetricsTool) Description() string {
	return "Retrieve CloudWatch invocation, error, throttle, duration (p50/p95/p99/avg), and concurrent execution metrics for a Lambda function. Read-only. Requires --enable-lambda."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetInvocationMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"function_name":{"type":"string","description":"The name of the Lambda function, version ARN, or alias ARN (e.g. 'my-function' or 'arn:aws:lambda:us-east-1:123456789012:function:my-function:prod')","minLength":1,"maxLength":140},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"period":{"type":"integer","description":"Aggregation period in seconds; a multiple of 60 between 60 and 86400 (0 or omitted uses the default of 60)","minimum":0,"maximum":86400}
		},
		"required":["function_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetInvocationMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetInvocationMetricsArgs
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
	if a.Period != 0 && (a.Period < 60 || a.Period > 86400 || a.Period%60 != 0) {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds (0 uses the default of 60)"}
	}
	if a.Period == 0 {
		a.Period = defaultMetricPeriod
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetInvocationMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "lambda_get_invocation_metrics requires AWS access; start opsllama with --enable-lambda and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}

	a := args.(GetInvocationMetricsArgs)
	start, end, wenv := cwtools.ResolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	shortName := functionNameFromARN(a.FunctionName)

	dims := []cwtools.Dimension{{Name: "FunctionName", Value: shortName}}

	cwSpecs := []cwtools.MetricSpec{
		{ID: "invocations", MetricName: "Invocations", Dimensions: dims, Stat: "Sum", Period: a.Period},
		{ID: "errors", MetricName: "Errors", Dimensions: dims, Stat: "Sum", Period: a.Period},
		{ID: "throttles", MetricName: "Throttles", Dimensions: dims, Stat: "Sum", Period: a.Period},
		{ID: "duration_avg", MetricName: "Duration", Dimensions: dims, Stat: "Average", Period: a.Period},
		{ID: "duration_p50", MetricName: "Duration", Dimensions: dims, Stat: "p50", Period: a.Period},
		{ID: "duration_p95", MetricName: "Duration", Dimensions: dims, Stat: "p95", Period: a.Period},
		{ID: "duration_p99", MetricName: "Duration", Dimensions: dims, Stat: "p99", Period: a.Period},
		{ID: "concur_max", MetricName: "ConcurrentExecutions", Dimensions: dims, Stat: "Maximum", Period: a.Period},
	}

	series, total, env, err := cwtools.FetchMetrics(ctx, deps, "AWS/Lambda", cwSpecs, start, end)
	if env != nil {
		return *env, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, "lambda_get_invocation_metrics failed")
	}

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("lambda_get_invocation_metrics: %d datapoint(s) across %d metric(s) over %s for %q",
		total, len(series), end.Sub(start).String(), tools.ScrubRedact(shortName))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"lambda_get_function", "lambda_describe_event_source_mappings", "lambda_query_error_logs"},
	}, nil
}
