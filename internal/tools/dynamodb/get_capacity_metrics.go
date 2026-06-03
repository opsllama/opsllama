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

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// GetCapacityMetricsTool implements dynamodb_get_capacity_metrics.
type GetCapacityMetricsTool struct{}

// Name returns the tool identifier.
func (GetCapacityMetricsTool) Name() string { return "dynamodb_get_capacity_metrics" }

// Description returns a short summary for the model.
func (GetCapacityMetricsTool) Description() string {
	return "Retrieve DynamoDB timeseries capacity metrics (Consumed/Provisioned capacity units, SystemErrors) for a table. Requires --enable-cloudwatch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetCapacityMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"table_name":{"type":"string","description":"The name of the DynamoDB table","minLength":1,"maxLength":255},
			"period":{"type":"integer","description":"Aggregation period in seconds; multiple of 60 between 60 and 86400","minimum":60,"maximum":86400},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
		},
		"required":["table_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetCapacityMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	args, errEnv := ValidateMetricArgs(raw)
	if errEnv != nil {
		return nil, errEnv
	}
	return *args, nil
}

type capacityMetrics struct {
	TableName                     string          `json:"table_name"`
	ConsumedReadCapacityUnits     json.RawMessage `json:"consumed_read_capacity_units,omitempty"`
	ConsumedWriteCapacityUnits    json.RawMessage `json:"consumed_write_capacity_units,omitempty"`
	ProvisionedReadCapacityUnits  json.RawMessage `json:"provisioned_read_capacity_units,omitempty"`
	ProvisionedWriteCapacityUnits json.RawMessage `json:"provisioned_write_capacity_units,omitempty"`
	SystemErrors                  json.RawMessage `json:"system_errors,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (GetCapacityMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if _, env := requireCloudWatch(deps, "dynamodb_get_capacity_metrics"); env != nil {
		return *env, nil
	}
	a := args.(MetricArgs)

	cwTool := cloudwatch.GetMetricTool{}

	// ConsumedReadCapacityUnits
	consumedReadArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "ConsumedReadCapacityUnits",
		Dimensions: []cloudwatch.DimensionArg{{Name: "TableName", Value: a.TableName}},
		Statistic:  "Sum",
		Period:     a.Period,
		StartTime:  a.StartTime,
		EndTime:    a.EndTime,
	}
	consumedReadEnv, err := cwTool.Execute(ctx, consumedReadArgs, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if consumedReadEnv.Outcome != tools.OutcomeOK {
		consumedReadEnv.Summary = fmt.Sprintf("Failed to retrieve ConsumedReadCapacityUnits metrics for table %s: %s", tools.ScrubRedact(a.TableName), consumedReadEnv.Summary)
		consumedReadEnv.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_latency_metrics"}
		return consumedReadEnv, nil
	}

	// ConsumedWriteCapacityUnits
	consumedWriteArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "ConsumedWriteCapacityUnits",
		Dimensions: []cloudwatch.DimensionArg{{Name: "TableName", Value: a.TableName}},
		Statistic:  "Sum",
		Period:     a.Period,
		StartTime:  a.StartTime,
		EndTime:    a.EndTime,
	}
	consumedWriteEnv, err := cwTool.Execute(ctx, consumedWriteArgs, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if consumedWriteEnv.Outcome != tools.OutcomeOK {
		consumedWriteEnv.Summary = fmt.Sprintf("Failed to retrieve ConsumedWriteCapacityUnits metrics for table %s: %s", tools.ScrubRedact(a.TableName), consumedWriteEnv.Summary)
		consumedWriteEnv.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_latency_metrics"}
		return consumedWriteEnv, nil
	}

	// ProvisionedReadCapacityUnits
	provisionedReadArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "ProvisionedReadCapacityUnits",
		Dimensions: []cloudwatch.DimensionArg{{Name: "TableName", Value: a.TableName}},
		Statistic:  "Average",
		Period:     a.Period,
		StartTime:  a.StartTime,
		EndTime:    a.EndTime,
	}
	provisionedReadEnv, err := cwTool.Execute(ctx, provisionedReadArgs, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if provisionedReadEnv.Outcome != tools.OutcomeOK {
		provisionedReadEnv.Summary = fmt.Sprintf("Failed to retrieve ProvisionedReadCapacityUnits metrics for table %s: %s", tools.ScrubRedact(a.TableName), provisionedReadEnv.Summary)
		provisionedReadEnv.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_latency_metrics"}
		return provisionedReadEnv, nil
	}

	// ProvisionedWriteCapacityUnits
	provisionedWriteArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "ProvisionedWriteCapacityUnits",
		Dimensions: []cloudwatch.DimensionArg{{Name: "TableName", Value: a.TableName}},
		Statistic:  "Average",
		Period:     a.Period,
		StartTime:  a.StartTime,
		EndTime:    a.EndTime,
	}
	provisionedWriteEnv, err := cwTool.Execute(ctx, provisionedWriteArgs, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if provisionedWriteEnv.Outcome != tools.OutcomeOK {
		provisionedWriteEnv.Summary = fmt.Sprintf("Failed to retrieve ProvisionedWriteCapacityUnits metrics for table %s: %s", tools.ScrubRedact(a.TableName), provisionedWriteEnv.Summary)
		provisionedWriteEnv.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_latency_metrics"}
		return provisionedWriteEnv, nil
	}

	// SystemErrors
	sysErrorsArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "SystemErrors",
		Dimensions: []cloudwatch.DimensionArg{{Name: "TableName", Value: a.TableName}},
		Statistic:  "Sum",
		Period:     a.Period,
		StartTime:  a.StartTime,
		EndTime:    a.EndTime,
	}
	sysErrorsEnv, err := cwTool.Execute(ctx, sysErrorsArgs, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if sysErrorsEnv.Outcome != tools.OutcomeOK {
		sysErrorsEnv.Summary = fmt.Sprintf("Failed to retrieve SystemErrors metrics for table %s: %s", tools.ScrubRedact(a.TableName), sysErrorsEnv.Summary)
		sysErrorsEnv.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_latency_metrics"}
		return sysErrorsEnv, nil
	}

	metrics := capacityMetrics{
		TableName:                     a.TableName,
		ConsumedReadCapacityUnits:     consumedReadEnv.Data,
		ConsumedWriteCapacityUnits:    consumedWriteEnv.Data,
		ProvisionedReadCapacityUnits:  provisionedReadEnv.Data,
		ProvisionedWriteCapacityUnits: provisionedWriteEnv.Data,
		SystemErrors:                  sysErrorsEnv.Data,
	}

	data, truncated := tools.TruncateForModel(metrics, deps.Limits.MaxToolBytes)
	anySubTruncated := consumedReadEnv.Truncated || consumedWriteEnv.Truncated || provisionedReadEnv.Truncated || provisionedWriteEnv.Truncated || sysErrorsEnv.Truncated
	truncated = truncated || anySubTruncated
	summary := fmt.Sprintf("Capacity metrics retrieved for table %s (Consumed/Provisioned capacity units, SystemErrors)", tools.ScrubRedact(a.TableName))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_latency_metrics"},
	}, nil
}
