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

// DynamoDBNamespace is the shared namespace used for DynamoDB CloudWatch metrics.
const DynamoDBNamespace = "AWS/DynamoDB"

const invalidJSONArgs = "invalid JSON arguments"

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

// requireDynamoDB returns an error envelope when no DynamoDB client is
// configured for the run, and the client otherwise.
func requireDynamoDB(deps tools.Deps, tool string) (clients.DynamoDBAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.DynamoDB == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-cloudwatch and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.DynamoDB, nil
}

// requireCloudWatch returns an error envelope when no CloudWatch client is
// configured for the run, and the client otherwise.
func requireCloudWatch(deps tools.Deps, tool string) (clients.CloudWatchAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-cloudwatch and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.CloudWatch, nil
}

// fetchSeries resolves the window and runs a single batched GetMetricData for
// specs through the shared CloudWatch path, so every DynamoDB metric tool issues
// exactly one GetMetricData call and trips the shared CloudWatch breaker at most
// once. On success it returns the per-spec series in spec order. It returns a
// populated envelope (and nil error) for window/spec validation, breaker-open,
// and general AWS failures, and a non-nil error only for context
// cancellation/deadline so the agent loop can stop promptly. nextTools is applied
// to any returned envelope.
func fetchSeries(ctx context.Context, deps tools.Deps, tableName, startStr, endStr string, specs []cloudwatch.MetricSpec, nextTools []string) ([]cloudwatch.MetricSeries, *tools.Envelope, error) {
	start, end, wenv := cloudwatch.ResolveWindow(deps, startStr, endStr)
	if wenv != nil {
		wenv.NextTools = nextTools
		return nil, wenv, nil
	}

	series, _, env, err := cloudwatch.FetchMetrics(ctx, deps, DynamoDBNamespace, specs, start, end)
	if env != nil {
		env.NextTools = nextTools
		return nil, env, nil
	}
	if err != nil {
		mapped, mErr := tools.MapExecutionError(err, fmt.Sprintf("Failed to retrieve metrics for table %s", tools.ScrubRedact(tableName)))
		if mErr != nil {
			return nil, nil, mErr
		}
		mapped.NextTools = nextTools
		return nil, &mapped, nil
	}
	return series, nil, nil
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
func ValidateMetricArgs(raw json.RawMessage) (*MetricArgs, *tools.Envelope) {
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

	return &a, nil
}

// ValidateLatencyArgs unmarshals and validates latency query arguments, reusing ValidateMetricArgs.
func ValidateLatencyArgs(raw json.RawMessage) (*GetLatencyMetricsArgs, *tools.Envelope) {
	mArgs, errEnv := ValidateMetricArgs(raw)
	if errEnv != nil {
		return nil, errEnv
	}
	var op struct {
		Operation string `json:"operation,omitempty"`
	}
	if err := json.Unmarshal(raw, &op); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONArgs, Error: err.Error()}
	}
	opName := strings.TrimSpace(op.Operation)
	if len(opName) > 1024 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "operation must be ≤1024 characters"}
	}
	return &GetLatencyMetricsArgs{
		MetricArgs: *mArgs,
		Operation:  opName,
	}, nil
}
