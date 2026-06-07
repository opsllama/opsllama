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

package dynamodb

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

const (
	// DynamoDBNamespace is the shared namespace used for DynamoDB CloudWatch metrics.
	DynamoDBNamespace = "AWS/DynamoDB"
	invalidJSONArgs   = "invalid JSON arguments"
)

// DescribeTableArgs holds the arguments for dynamodb_describe_table.
type DescribeTableArgs struct {
	TableName string `json:"table_name"`
}

// MetricArgs holds the arguments for DynamoDB metric tools.
type MetricArgs struct {
	TableName string `json:"table_name"`
	Period    int32  `json:"period,omitempty"`
	StartTime string `json:"start_time,omitempty"`
	EndTime   string `json:"end_time,omitempty"`
}

// GetLatencyMetricsArgs holds the arguments for dynamodb_get_latency_metrics.
type GetLatencyMetricsArgs struct {
	MetricArgs
	Operation string `json:"operation,omitempty"`
}

// withDynamoDBBreaker routes fn through the single shared DynamoDB circuit
// breaker when one is configured, falling back to a direct call otherwise.
func withDynamoDBBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.DynamoDB != nil {
		return guard.Execute(deps.Breakers.DynamoDB, fn)
	}
	return fn()
}

// awsAccessEnvelope is the shared "no AWS client configured" error envelope used
// by the require* guards.
func awsAccessEnvelope(tool string) *tools.Envelope {
	return &tools.Envelope{
		Outcome:   tools.OutcomeError,
		Summary:   tool + " requires AWS access; start opsllama with --enable-cloudwatch and --region (plus AWS credentials)",
		Retryable: false,
	}
}

// requireDynamoDB returns an error envelope when no DynamoDB client is
// configured for the run, and the client otherwise.
func requireDynamoDB(deps tools.Deps, tool string) (clients.DynamoDBAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.DynamoDB == nil {
		return nil, awsAccessEnvelope(tool)
	}
	return deps.AWS.DynamoDB, nil
}

// requireCloudWatch returns an error envelope when no CloudWatch client is
// configured for the run, and the client otherwise.
func requireCloudWatch(deps tools.Deps, tool string) (clients.CloudWatchAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return nil, awsAccessEnvelope(tool)
	}
	return deps.AWS.CloudWatch, nil
}

// metricRequest describes a DynamoDB metric tool's single batched CloudWatch
// read: the table/window args, the specs to fetch, the summary and NextTools for
// the OK envelope, and a build callback that maps the returned series (in spec
// order) into the tool's response payload plus a per-series truncation flag.
type metricRequest struct {
	args      MetricArgs
	specs     []cloudwatch.MetricSpec
	summary   string
	nextTools []string
	build     func(series []cloudwatch.MetricSeries) (payload any, subTruncated bool)
}

// runMetrics resolves the window and runs a single batched GetMetricData for
// req.specs through the shared CloudWatch path, so every DynamoDB metric tool
// issues exactly one GetMetricData call and trips the shared CloudWatch breaker
// at most once. It returns a populated error envelope (and nil error) for
// window/spec validation, breaker-open, and general AWS failures, and a non-nil
// error only for context cancellation/deadline so the agent loop can stop
// promptly. On success it builds the response payload via req.build and returns
// an OK envelope, folding per-series truncation into the byte-cap result.
func runMetrics(ctx context.Context, deps tools.Deps, toolName string, req metricRequest) (tools.Envelope, error) {
	if _, env := requireCloudWatch(deps, toolName); env != nil {
		return *env, nil
	}

	start, end, wenv := cloudwatch.ResolveWindow(deps, req.args.StartTime, req.args.EndTime)
	if wenv != nil {
		wenv.NextTools = req.nextTools
		return *wenv, nil
	}

	series, _, env, err := cloudwatch.FetchMetrics(ctx, deps, DynamoDBNamespace, req.specs, start, end)
	if env != nil {
		env.NextTools = req.nextTools
		return *env, nil
	}
	if err != nil {
		shortName := strings.TrimPrefix(toolName, "dynamodb_get_")
		shortName = strings.TrimSuffix(shortName, "_metrics")
		summaryCtx := fmt.Sprintf("Failed to retrieve %s metrics for table %s", shortName, tools.ScrubRedact(req.args.TableName))
		mapped, mErr := tools.MapExecutionError(err, summaryCtx)
		if mErr != nil {
			return tools.Envelope{}, mErr
		}
		// MapExecutionError sets the breaker-open summary to the raw breaker error;
		// prepend the table context so it stays as actionable as the general-error
		// case (which already uses summaryCtx as its summary).
		if mapped.Outcome == tools.OutcomeBreakerOpen {
			mapped.Summary = summaryCtx + ": " + mapped.Summary
		}
		mapped.NextTools = req.nextTools
		return mapped, nil
	}

	payload, subTruncated := req.build(series)
	data, truncated := tools.TruncateForModel(payload, deps.Limits.MaxToolBytes)
	truncated = truncated || subTruncated
	summary := req.summary
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: req.nextTools,
	}, nil
}

type simpleMetricReq struct {
	toolName    string
	args        MetricArgs
	metricNames []string
	stats       []string
	summary     string
	nextTools   []string
	build       func([]json.RawMessage) any
}

// executeSimpleMetricTool deduplicates the boilerplate of building CloudWatch specs.
func executeSimpleMetricTool(ctx context.Context, deps tools.Deps, req simpleMetricReq) (tools.Envelope, error) {
	if len(req.metricNames) != len(req.stats) {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: "internal tool bug: metricNames and stats slices must have the same length"}, nil
	}
	dims := []cloudwatch.Dimension{{Name: "TableName", Value: req.args.TableName}}
	specs := make([]cloudwatch.MetricSpec, len(req.metricNames))
	for i, name := range req.metricNames {
		specs[i] = cloudwatch.MetricSpec{
			ID:         fmt.Sprintf("m%d", i),
			MetricName: name,
			Dimensions: dims,
			Stat:       req.stats[i],
			Period:     req.args.Period,
		}
	}
	return runMetrics(ctx, deps, req.toolName, metricRequest{
		args:      req.args,
		specs:     specs,
		summary:   req.summary,
		nextTools: req.nextTools,
		build: func(series []cloudwatch.MetricSeries) (any, bool) {
			var truncated bool
			results := make([]json.RawMessage, len(series))
			for i, s := range series {
				data, t := seriesField(s, deps.Limits.MaxToolBytes)
				results[i] = data
				truncated = truncated || t
			}
			return req.build(results), truncated
		},
	})
}

// seriesField marshals a single metric series into the per-stat response field
// shape (a one-element array, matching the legacy per-stat cloudwatch_get_metric
// output) and reports whether the byte cap truncated it. The batched query ID
// (m0/m1/…) is normalized back to "m1" so the model-facing payload is identical
// to the pre-batching output, which always came from cloudwatch_get_metric's
// single "m1" query (see internal/tools/cloudwatch/get_metric.go).
func seriesField(s cloudwatch.MetricSeries, maxBytes int) (json.RawMessage, bool) {
	s.ID = "m1"
	return tools.TruncateForModel([]cloudwatch.MetricSeries{s}, maxBytes)
}

// ValidateTableName checks if the table name is valid and returns a trimmed version.
func ValidateTableName(tableName string) (string, *tools.Envelope) {
	name := strings.TrimSpace(tableName)
	if name == "" {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "table_name is required"}
	}
	if len(name) > 255 {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "table_name must be ≤255 characters"}
	}
	return name, nil
}

// ValidatePeriod checks if the period is valid and returns the resolved period.
func ValidatePeriod(period int32) (int32, *tools.Envelope) {
	if period == 0 {
		return 300, nil
	}
	if period < 60 || period > 86400 || period%60 != 0 {
		return 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds"}
	}
	return period, nil
}

// ValidateDescribeTableArgs unmarshals and validates table name arguments.
func ValidateDescribeTableArgs(raw json.RawMessage) (*DescribeTableArgs, *tools.Envelope) {
	var a DescribeTableArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONArgs, Error: err.Error()}
	}
	name, errEnv := ValidateTableName(a.TableName)
	if errEnv != nil {
		return nil, errEnv
	}
	return &DescribeTableArgs{TableName: name}, nil
}

// ValidateMetricArgs unmarshals and validates common metric query arguments.
func ValidateMetricArgs(raw json.RawMessage) (any, *tools.Envelope) {
	var a MetricArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONArgs, Error: err.Error()}
	}
	name, errEnv := ValidateTableName(a.TableName)
	if errEnv != nil {
		return nil, errEnv
	}
	a.TableName = name

	period, errEnv := ValidatePeriod(a.Period)
	if errEnv != nil {
		return nil, errEnv
	}
	a.Period = period

	a.StartTime = strings.TrimSpace(a.StartTime)
	a.EndTime = strings.TrimSpace(a.EndTime)

	return a, nil
}

// ValidateLatencyArgs unmarshals and validates latency query arguments, reusing ValidateMetricArgs.
func ValidateLatencyArgs(raw json.RawMessage) (*GetLatencyMetricsArgs, *tools.Envelope) {
	mArgsAny, errEnv := ValidateMetricArgs(raw)
	if errEnv != nil {
		return nil, errEnv
	}
	mArgs := mArgsAny.(MetricArgs)

	var a GetLatencyMetricsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONArgs, Error: err.Error()}
	}

	opName := strings.TrimSpace(a.Operation)
	if len(opName) > 1024 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "operation must be ≤1024 characters"}
	}
	return &GetLatencyMetricsArgs{
		MetricArgs: mArgs,
		Operation:  opName,
	}, nil
}
