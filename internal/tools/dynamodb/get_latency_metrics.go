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

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

var commonOperations = []string{"GetItem", "PutItem", "Query", "Scan", "UpdateItem", "DeleteItem"}

// GetLatencyMetricsTool implements dynamodb_get_latency_metrics.
type GetLatencyMetricsTool struct{}

// Name returns the tool identifier.
func (GetLatencyMetricsTool) Name() string { return "dynamodb_get_latency_metrics" }

// Description returns a short summary for the model.
func (GetLatencyMetricsTool) Description() string {
	return "Retrieve DynamoDB timeseries latency metrics (SuccessfulRequestLatency p50/p95/p99) grouped by operation. Requires --enable-cloudwatch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetLatencyMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"table_name":{"type":"string","description":"The name of the DynamoDB table","minLength":1,"maxLength":255},
			"operation":{"type":"string","description":"Optional specific DynamoDB operation, e.g. GetItem, PutItem, Query, Scan, UpdateItem, DeleteItem","maxLength":1024},
			"period":{"type":"integer","description":"Aggregation period in seconds; multiple of 60 between 60 and 86400","minimum":60,"maximum":86400},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
		},
		"required":["table_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetLatencyMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	args, errEnv := ValidateLatencyArgs(raw)
	if errEnv != nil {
		return nil, errEnv
	}
	return *args, nil
}

type operationLatency struct {
	Operation string          `json:"operation"`
	P50       json.RawMessage `json:"p50,omitempty"`
	P95       json.RawMessage `json:"p95,omitempty"`
	P99       json.RawMessage `json:"p99,omitempty"`
}

type latencyMetrics struct {
	TableName  string             `json:"table_name"`
	Operations []operationLatency `json:"operations"`
}

// Execute runs the tool and returns an envelope.
func (GetLatencyMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if _, env := requireCloudWatch(deps, "dynamodb_get_latency_metrics"); env != nil {
		return *env, nil
	}
	a := args.(GetLatencyMetricsArgs)

	cwTool := cloudwatch.GetMetricTool{}

	var ops []string
	if a.Operation != "" {
		ops = []string{a.Operation}
	} else {
		ops = commonOperations
	}

	metrics := latencyMetrics{
		TableName: a.TableName,
	}

	var anySubTruncated bool
	for _, op := range ops {
		opLat, trunc, errEnv, err := queryOperationLatency(ctx, cwTool, deps, a, op)
		if err != nil {
			return tools.Envelope{}, err
		}
		if errEnv != nil {
			return *errEnv, nil
		}
		if trunc {
			anySubTruncated = true
		}
		metrics.Operations = append(metrics.Operations, opLat)
	}

	var scrubbedOps []string
	for _, op := range ops {
		scrubbedOps = append(scrubbedOps, tools.ScrubRedact(op))
	}

	data, truncated := tools.TruncateForModel(metrics, deps.Limits.MaxToolBytes)
	truncated = truncated || anySubTruncated
	summary := fmt.Sprintf("Latency metrics for table %s operations: %s", tools.ScrubRedact(a.TableName), strings.Join(scrubbedOps, ", "))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_capacity_metrics"},
	}, nil
}

func queryOperationLatency(ctx context.Context, cwTool cloudwatch.GetMetricTool, deps tools.Deps, a GetLatencyMetricsArgs, op string) (operationLatency, bool, *tools.Envelope, error) {
	opLat := operationLatency{
		Operation: op,
	}
	var errEnv *tools.Envelope
	var err error
	var t50, t95, t99 bool

	opLat.P50, t50, errEnv, err = queryLatencyStat(ctx, cwTool, deps, a, op, "p50")
	if err != nil || errEnv != nil {
		return opLat, false, errEnv, err
	}

	opLat.P95, t95, errEnv, err = queryLatencyStat(ctx, cwTool, deps, a, op, "p95")
	if err != nil || errEnv != nil {
		return opLat, false, errEnv, err
	}

	opLat.P99, t99, errEnv, err = queryLatencyStat(ctx, cwTool, deps, a, op, "p99")
	if err != nil || errEnv != nil {
		return opLat, false, errEnv, err
	}

	return opLat, t50 || t95 || t99, nil, nil
}

func queryLatencyStat(ctx context.Context, cwTool cloudwatch.GetMetricTool, deps tools.Deps, a GetLatencyMetricsArgs, op string, stat string) (json.RawMessage, bool, *tools.Envelope, error) {
	metricArgs := cloudwatch.GetMetricArgs{
		Namespace:  DynamoDBNamespace,
		MetricName: "SuccessfulRequestLatency",
		Dimensions: []cloudwatch.DimensionArg{
			{Name: "TableName", Value: a.TableName},
			{Name: "Operation", Value: op},
		},
		Statistic: stat,
		Period:    a.Period,
		StartTime: a.StartTime,
		EndTime:   a.EndTime,
	}
	env, err := cwTool.Execute(ctx, metricArgs, deps)
	if err != nil {
		return nil, false, nil, err
	}
	if env.Outcome != tools.OutcomeOK {
		env.Summary = fmt.Sprintf("Failed to retrieve %s metric (%s) for table %s: %s", "SuccessfulRequestLatency", stat, tools.ScrubRedact(a.TableName), env.Summary)
		env.NextTools = []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_capacity_metrics"}
		return nil, false, &env, nil
	}
	return env.Data, env.Truncated, nil, nil
}
