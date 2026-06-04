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

// latencyStats are the percentile statistics fetched per operation, in response
// field order (p50, p95, p99).
var latencyStats = []string{"p50", "p95", "p99"}

// Execute runs the tool and returns an envelope.
func (GetLatencyMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if _, env := requireCloudWatch(deps, "dynamodb_get_latency_metrics"); env != nil {
		return *env, nil
	}
	a := args.(GetLatencyMetricsArgs)

	next := []string{"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_capacity_metrics"}

	var ops []string
	if a.Operation != "" {
		ops = []string{a.Operation}
	} else {
		ops = commonOperations
	}

	// One spec per (operation, percentile): all collapse into a single batched
	// GetMetricData call so the latency tool trips the CloudWatch breaker once
	// instead of once per stat.
	specs := make([]cloudwatch.MetricSpec, 0, len(ops)*len(latencyStats))
	id := 0
	for _, op := range ops {
		dims := []cloudwatch.Dimension{
			{Name: "TableName", Value: a.TableName},
			{Name: "Operation", Value: op},
		}
		for _, stat := range latencyStats {
			specs = append(specs, cloudwatch.MetricSpec{
				ID:         fmt.Sprintf("m%d", id),
				MetricName: "SuccessfulRequestLatency",
				Dimensions: dims,
				Stat:       stat,
				Period:     a.Period,
			})
			id++
		}
	}

	series, env, err := fetchSeries(ctx, deps, a.TableName, a.StartTime, a.EndTime, specs, next)
	if err != nil {
		return tools.Envelope{}, err
	}
	if env != nil {
		return *env, nil
	}

	metrics := latencyMetrics{
		TableName: a.TableName,
	}
	var anySubTruncated bool
	for opIdx, op := range ops {
		base := opIdx * len(latencyStats)
		p50, t50 := seriesField(series[base], deps.Limits.MaxToolBytes)
		p95, t95 := seriesField(series[base+1], deps.Limits.MaxToolBytes)
		p99, t99 := seriesField(series[base+2], deps.Limits.MaxToolBytes)
		if t50 || t95 || t99 {
			anySubTruncated = true
		}
		metrics.Operations = append(metrics.Operations, operationLatency{
			Operation: op,
			P50:       p50,
			P95:       p95,
			P99:       p99,
		})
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
		NextTools: next,
	}, nil
}
