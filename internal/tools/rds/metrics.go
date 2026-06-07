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

package rds

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

const (
	// defaultMetricPeriod is the aggregation period applied when the caller does
	// not provide one: five minutes, the RDS standard-monitoring resolution.
	defaultMetricPeriod = 300
	// minMetricPeriod / maxMetricPeriod bound the period in seconds; it must be a
	// multiple of 60 within this range, matching cloudwatch_get_metric.
	minMetricPeriod = 60
	maxMetricPeriod = 86400
)

// metricArgs are the arguments shared by every RDS metric tool. The dimension is
// always DBInstanceIdentifier; the time window defaults to the last hour and is
// hard-capped at 7d by the shared CloudWatch fetch path.
type metricArgs struct {
	DBInstanceIdentifier string `json:"db_instance_identifier"`
	Period               int32  `json:"period,omitempty"`
	StartTime            string `json:"start_time,omitempty"`
	EndTime              string `json:"end_time,omitempty"`
}

// metricDef names one CloudWatch metric to fetch and the query id and statistic
// to fetch it with.
type metricDef struct {
	id     string
	metric string
	stat   string
}

// metricSchema returns the shared JSON Schema for the RDS metric tools. The
// description is tool-specific; the property set is identical.
func metricSchema(idDesc string) json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"db_instance_identifier":{"type":"string","description":"` + idDesc + `","minLength":1,"maxLength":255},
			"period":{"type":"integer","description":"Aggregation period in seconds; multiple of 60 between 60 and 86400 (default 300)","minimum":60,"maximum":86400},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
		},
		"required":["db_instance_identifier"]
	}`)
}

// validateMetricArgs parses and validates the arguments shared by all RDS metric
// tools.
func validateMetricArgs(raw json.RawMessage) (metricArgs, *tools.Envelope) {
	var a metricArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.DBInstanceIdentifier = strings.TrimSpace(a.DBInstanceIdentifier)
	if a.DBInstanceIdentifier == "" {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "db_instance_identifier is required"}
	}
	if len(a.DBInstanceIdentifier) > maxIdentifierLen {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("db_instance_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	if a.Period < 0 || a.Period > maxMetricPeriod || (a.Period != 0 && a.Period%60 != 0) || (a.Period != 0 && a.Period < minMetricPeriod) {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds"}
	}
	if a.Period == 0 {
		a.Period = defaultMetricPeriod
	}
	return a, nil
}

// runMetrics fetches the given metrics for one DB instance through the shared
// CloudWatch fetch path and builds the result envelope.
func runMetrics(ctx context.Context, deps tools.Deps, toolName string, a metricArgs, defs []metricDef, nextTools []string) (tools.Envelope, error) {
	// These tools are gated by --enable-rds (which also builds the AWS client),
	// but read through CloudWatch. Precheck the CloudWatch client here so the
	// missing-client message points at --enable-rds rather than FetchMetrics'
	// generic --enable-cloudwatch hint.
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return tools.Envelope{
			Outcome: tools.OutcomeError,
			Summary: toolName + rdsAWSAccessMsg,
		}, nil
	}

	start, end, wenv := cloudwatch.ResolveMetricWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	specs := make([]cloudwatch.MetricSpec, 0, len(defs))
	for _, d := range defs {
		specs = append(specs, cloudwatch.MetricSpec{
			ID:         d.id,
			MetricName: d.metric,
			Stat:       d.stat,
			Period:     a.Period,
			Dimensions: []cloudwatch.Dimension{{Name: "DBInstanceIdentifier", Value: a.DBInstanceIdentifier}},
		})
	}

	groupKey := metricBatchGroupKey(a, start, end)
	series, total, env, err := cloudwatch.FetchForTurn(ctx, deps, cloudwatch.TurnMetricRequest{
		GroupKey:  groupKey,
		Namespace: namespace,
		Specs:     specs,
		Start:     start,
		End:       end,
	})
	if env != nil {
		return *env, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, toolName+" failed")
	}

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("RDS instance %q: %d datapoint(s) across %d metric(s) over %s",
		tools.ScrubRedact(a.DBInstanceIdentifier), total, len(series), end.Sub(start).String())
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: nextTools,
	}, nil
}

// ─── rds_get_connections_metric ─────────────────────────────────────────────

// GetConnectionsMetricTool implements rds_get_connections_metric.
type GetConnectionsMetricTool struct{}

// Name returns the tool identifier.
func (GetConnectionsMetricTool) Name() string { return "rds_get_connections_metric" }

// Description returns a short summary for the model.
func (GetConnectionsMetricTool) Description() string {
	return "Read the DatabaseConnections (average) time series for an RDS DB instance. Time range defaults to the last 1h, hard-capped at 7d. Read-only; reads via CloudWatch. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetConnectionsMetricTool) Schema() json.RawMessage {
	return metricSchema("DB instance identifier whose connection count to read, e.g. 'prod-db'")
}

// Validate parses and validates raw JSON arguments.
func (GetConnectionsMetricTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := validateMetricArgs(raw)
	if env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetConnectionsMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return runMetrics(ctx, deps, "rds_get_connections_metric", args.(metricArgs),
		[]metricDef{{id: "connections", metric: "DatabaseConnections", stat: "Average"}},
		[]string{"rds_get_capacity_metrics", "rds_describe_instance"})
}

// ─── rds_get_io_metrics ─────────────────────────────────────────────────────

// GetIOMetricsTool implements rds_get_io_metrics.
type GetIOMetricsTool struct{}

// Name returns the tool identifier.
func (GetIOMetricsTool) Name() string { return "rds_get_io_metrics" }

// Description returns a short summary for the model.
func (GetIOMetricsTool) Description() string {
	return "Read RDS instance IO metrics (average): ReadIOPS, WriteIOPS, ReadLatency, WriteLatency, and DiskQueueDepth. Time range defaults to the last 1h, hard-capped at 7d. Read-only; reads via CloudWatch. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetIOMetricsTool) Schema() json.RawMessage {
	return metricSchema("DB instance identifier whose IO metrics to read, e.g. 'prod-db'")
}

// Validate parses and validates raw JSON arguments.
func (GetIOMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := validateMetricArgs(raw)
	if env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetIOMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return runMetrics(ctx, deps, "rds_get_io_metrics", args.(metricArgs),
		[]metricDef{
			{id: "read_iops", metric: "ReadIOPS", stat: "Average"},
			{id: "write_iops", metric: "WriteIOPS", stat: "Average"},
			{id: "read_latency", metric: "ReadLatency", stat: "Average"},
			{id: "write_latency", metric: "WriteLatency", stat: "Average"},
			{id: "disk_queue_depth", metric: "DiskQueueDepth", stat: "Average"},
		},
		[]string{"rds_get_capacity_metrics", "rds_describe_events"})
}

// ─── rds_get_capacity_metrics ───────────────────────────────────────────────

// GetCapacityMetricsTool implements rds_get_capacity_metrics.
type GetCapacityMetricsTool struct{}

// Name returns the tool identifier.
func (GetCapacityMetricsTool) Name() string { return "rds_get_capacity_metrics" }

// Description returns a short summary for the model.
func (GetCapacityMetricsTool) Description() string {
	return "Read RDS instance capacity metrics (average): CPUUtilization, FreeableMemory, FreeStorageSpace, and ReplicaLag. Time range defaults to the last 1h, hard-capped at 7d. Read-only; reads via CloudWatch. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetCapacityMetricsTool) Schema() json.RawMessage {
	return metricSchema("DB instance identifier whose capacity metrics to read, e.g. 'prod-db'")
}

// Validate parses and validates raw JSON arguments.
func (GetCapacityMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := validateMetricArgs(raw)
	if env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetCapacityMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	return runMetrics(ctx, deps, "rds_get_capacity_metrics", args.(metricArgs),
		[]metricDef{
			{id: "cpu_utilization", metric: "CPUUtilization", stat: "Average"},
			{id: "freeable_memory", metric: "FreeableMemory", stat: "Average"},
			{id: "free_storage_space", metric: "FreeStorageSpace", stat: "Average"},
			{id: "replica_lag", metric: "ReplicaLag", stat: "Average"},
		},
		[]string{"rds_get_io_metrics", "rds_describe_instance"})
}
