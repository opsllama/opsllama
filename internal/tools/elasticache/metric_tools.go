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

package elasticache

import (
	"context"
	"encoding/json"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// --- elasticache_get_evictions_metric -------------------------------------

// GetEvictionsMetricTool implements elasticache_get_evictions_metric.
type GetEvictionsMetricTool struct{}

// Name returns the tool identifier.
func (GetEvictionsMetricTool) Name() string { return "elasticache_get_evictions_metric" }

// Description returns a short summary for the model.
func (GetEvictionsMetricTool) Description() string {
	return "Read the ElastiCache Evictions timeseries (keys evicted due to memory pressure) for a cache cluster. Time range defaults to the last 1h and is hard-capped at 7d. Read-only. Requires --enable-elasticache."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetEvictionsMetricTool) Schema() json.RawMessage { return metricSchema() }

// Validate parses and validates raw JSON arguments.
func (GetEvictionsMetricTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := validateMetricArgs(raw)
	if env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetEvictionsMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(metricArgs)
	return runMetrics(ctx, deps, "elasticache_get_evictions_metric", "evictions", a,
		[]metricSpec{{name: "Evictions", stat: "Sum"}},
		[]string{"elasticache_get_capacity_metrics", "elasticache_describe_cluster"})
}

// --- elasticache_get_replication_lag_metric -------------------------------

// GetReplicationLagMetricTool implements elasticache_get_replication_lag_metric.
type GetReplicationLagMetricTool struct{}

// Name returns the tool identifier.
func (GetReplicationLagMetricTool) Name() string { return "elasticache_get_replication_lag_metric" }

// Description returns a short summary for the model.
func (GetReplicationLagMetricTool) Description() string {
	return "Read the ElastiCache (Redis) ReplicationLag timeseries (seconds a replica trails its primary) for a cache cluster. Time range defaults to the last 1h and is hard-capped at 7d. Read-only. Requires --enable-elasticache."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetReplicationLagMetricTool) Schema() json.RawMessage { return metricSchema() }

// Validate parses and validates raw JSON arguments.
func (GetReplicationLagMetricTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := validateMetricArgs(raw)
	if env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetReplicationLagMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(metricArgs)
	return runMetrics(ctx, deps, "elasticache_get_replication_lag_metric", "replication_lag", a,
		[]metricSpec{{name: "ReplicationLag", stat: "Maximum"}},
		[]string{"elasticache_describe_cluster", "elasticache_describe_events"})
}

// --- elasticache_get_capacity_metrics -------------------------------------

// GetCapacityMetricsTool implements elasticache_get_capacity_metrics.
type GetCapacityMetricsTool struct{}

// Name returns the tool identifier.
func (GetCapacityMetricsTool) Name() string { return "elasticache_get_capacity_metrics" }

// Description returns a short summary for the model.
func (GetCapacityMetricsTool) Description() string {
	return "Read ElastiCache capacity metrics for a cache cluster: EngineCPUUtilization, DatabaseMemoryUsagePercentage, CurrConnections, and SwapUsage. Time range defaults to the last 1h and is hard-capped at 7d. Read-only. Requires --enable-elasticache."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetCapacityMetricsTool) Schema() json.RawMessage { return metricSchema() }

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
	a := args.(metricArgs)
	return runMetrics(ctx, deps, "elasticache_get_capacity_metrics", "capacity", a,
		[]metricSpec{
			{name: "EngineCPUUtilization", stat: "Average"},
			{name: "DatabaseMemoryUsagePercentage", stat: "Average"},
			{name: "CurrConnections", stat: "Average"},
			{name: "SwapUsage", stat: "Average"},
		},
		[]string{"elasticache_get_evictions_metric", "elasticache_describe_cluster"})
}
