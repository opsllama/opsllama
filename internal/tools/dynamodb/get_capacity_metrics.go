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

	next := []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_latency_metrics"}
	dims := []cloudwatch.Dimension{{Name: "TableName", Value: a.TableName}}
	specs := []cloudwatch.MetricSpec{
		{ID: "m0", MetricName: "ConsumedReadCapacityUnits", Dimensions: dims, Stat: "Sum", Period: a.Period},
		{ID: "m1", MetricName: "ConsumedWriteCapacityUnits", Dimensions: dims, Stat: "Sum", Period: a.Period},
		{ID: "m2", MetricName: "ProvisionedReadCapacityUnits", Dimensions: dims, Stat: "Average", Period: a.Period},
		{ID: "m3", MetricName: "ProvisionedWriteCapacityUnits", Dimensions: dims, Stat: "Average", Period: a.Period},
		{ID: "m4", MetricName: "SystemErrors", Dimensions: dims, Stat: "Sum", Period: a.Period},
	}

	series, env, err := fetchSeries(ctx, deps, a.TableName, a.StartTime, a.EndTime, specs, next)
	if err != nil {
		return tools.Envelope{}, err
	}
	if env != nil {
		return *env, nil
	}

	consumedReadData, t0 := seriesField(series[0], deps.Limits.MaxToolBytes)
	consumedWriteData, t1 := seriesField(series[1], deps.Limits.MaxToolBytes)
	provisionedReadData, t2 := seriesField(series[2], deps.Limits.MaxToolBytes)
	provisionedWriteData, t3 := seriesField(series[3], deps.Limits.MaxToolBytes)
	sysErrorsData, t4 := seriesField(series[4], deps.Limits.MaxToolBytes)

	metrics := capacityMetrics{
		TableName:                     a.TableName,
		ConsumedReadCapacityUnits:     consumedReadData,
		ConsumedWriteCapacityUnits:    consumedWriteData,
		ProvisionedReadCapacityUnits:  provisionedReadData,
		ProvisionedWriteCapacityUnits: provisionedWriteData,
		SystemErrors:                  sysErrorsData,
	}

	data, truncated := tools.TruncateForModel(metrics, deps.Limits.MaxToolBytes)
	truncated = truncated || t0 || t1 || t2 || t3 || t4
	summary := fmt.Sprintf("Capacity metrics retrieved for table %s (Consumed/Provisioned capacity units, SystemErrors)", tools.ScrubRedact(a.TableName))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: next,
	}, nil
}
