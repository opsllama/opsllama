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

// GetThrottleMetricsTool implements dynamodb_get_throttle_metrics.
type GetThrottleMetricsTool struct{}

// Name returns the tool identifier.
func (GetThrottleMetricsTool) Name() string { return "dynamodb_get_throttle_metrics" }

// Description returns a short summary for the model.
func (GetThrottleMetricsTool) Description() string {
	return "Retrieve DynamoDB timeseries throttle metrics (ReadThrottleEvents, WriteThrottleEvents, ThrottledRequests) for a table. Requires --enable-cloudwatch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetThrottleMetricsTool) Schema() json.RawMessage {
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
func (GetThrottleMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	args, errEnv := ValidateMetricArgs(raw)
	if errEnv != nil {
		return nil, errEnv
	}
	return *args, nil
}

type throttleMetrics struct {
	TableName           string          `json:"table_name"`
	ReadThrottleEvents  json.RawMessage `json:"read_throttle_events,omitempty"`
	WriteThrottleEvents json.RawMessage `json:"write_throttle_events,omitempty"`
	ThrottledRequests   json.RawMessage `json:"throttled_requests,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (GetThrottleMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if _, env := requireCloudWatch(deps, "dynamodb_get_throttle_metrics"); env != nil {
		return *env, nil
	}
	a := args.(MetricArgs)

	cwTool := cloudwatch.GetMetricTool{}

	// Query ReadThrottleEvents
	readArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "ReadThrottleEvents",
		Dimensions: []cloudwatch.DimensionArg{
			{Name: "TableName", Value: a.TableName},
		},
		Statistic: "Sum",
		Period:    a.Period,
		StartTime: a.StartTime,
		EndTime:   a.EndTime,
	}
	readEnv, err := cwTool.Execute(ctx, readArgs, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if readEnv.Outcome != tools.OutcomeOK {
		readEnv.Summary = fmt.Sprintf("Failed to retrieve ReadThrottleEvents metrics for table %s: %s", tools.ScrubRedact(a.TableName), readEnv.Summary)
		readEnv.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_capacity_metrics", "dynamodb_get_latency_metrics"}
		return readEnv, nil
	}

	// Query WriteThrottleEvents
	writeArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "WriteThrottleEvents",
		Dimensions: []cloudwatch.DimensionArg{
			{Name: "TableName", Value: a.TableName},
		},
		Statistic: "Sum",
		Period:    a.Period,
		StartTime: a.StartTime,
		EndTime:   a.EndTime,
	}
	writeEnv, err := cwTool.Execute(ctx, writeArgs, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if writeEnv.Outcome != tools.OutcomeOK {
		writeEnv.Summary = fmt.Sprintf("Failed to retrieve WriteThrottleEvents metrics for table %s: %s", tools.ScrubRedact(a.TableName), writeEnv.Summary)
		writeEnv.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_capacity_metrics", "dynamodb_get_latency_metrics"}
		return writeEnv, nil
	}

	// Query ThrottledRequests
	reqArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "ThrottledRequests",
		Dimensions: []cloudwatch.DimensionArg{
			{Name: "TableName", Value: a.TableName},
		},
		Statistic: "Sum",
		Period:    a.Period,
		StartTime: a.StartTime,
		EndTime:   a.EndTime,
	}
	reqEnv, err := cwTool.Execute(ctx, reqArgs, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if reqEnv.Outcome != tools.OutcomeOK {
		reqEnv.Summary = fmt.Sprintf("Failed to retrieve ThrottledRequests metrics for table %s: %s", tools.ScrubRedact(a.TableName), reqEnv.Summary)
		reqEnv.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_capacity_metrics", "dynamodb_get_latency_metrics"}
		return reqEnv, nil
	}

	metrics := throttleMetrics{
		TableName:           a.TableName,
		ReadThrottleEvents:  readEnv.Data,
		WriteThrottleEvents: writeEnv.Data,
		ThrottledRequests:   reqEnv.Data,
	}

	data, truncated := tools.TruncateForModel(metrics, deps.Limits.MaxToolBytes)
	anySubTruncated := readEnv.Truncated || writeEnv.Truncated || reqEnv.Truncated
	truncated = truncated || anySubTruncated
	summary := fmt.Sprintf("Throttle metrics retrieved for table %s (ReadThrottleEvents, WriteThrottleEvents, ThrottledRequests)", tools.ScrubRedact(a.TableName))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"dynamodb_describe_table", "dynamodb_get_capacity_metrics", "dynamodb_get_latency_metrics"},
	}, nil
}
