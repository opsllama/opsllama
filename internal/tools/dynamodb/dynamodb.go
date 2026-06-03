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
	"encoding/json"
	"strings"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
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
