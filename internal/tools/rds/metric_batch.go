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
	"fmt"
	"strings"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

func init() {
	registerMetricBatchPlanner("rds_get_connections_metric", []metricDef{
		{id: "connections", metric: "DatabaseConnections", stat: "Average"},
	})
	registerMetricBatchPlanner("rds_get_io_metrics", []metricDef{
		{id: "read_iops", metric: "ReadIOPS", stat: "Average"},
		{id: "write_iops", metric: "WriteIOPS", stat: "Average"},
		{id: "read_latency", metric: "ReadLatency", stat: "Average"},
		{id: "write_latency", metric: "WriteLatency", stat: "Average"},
		{id: "disk_queue_depth", metric: "DiskQueueDepth", stat: "Average"},
	})
	registerMetricBatchPlanner("rds_get_capacity_metrics", []metricDef{
		{id: "cpu_utilization", metric: "CPUUtilization", stat: "Average"},
		{id: "freeable_memory", metric: "FreeableMemory", stat: "Average"},
		{id: "free_storage_space", metric: "FreeStorageSpace", stat: "Average"},
		{id: "replica_lag", metric: "ReplicaLag", stat: "Average"},
	})
}

func registerMetricBatchPlanner(toolName string, defs []metricDef) {
	cloudwatch.RegisterBatchPlanner(toolName, func(ctx context.Context, deps tools.Deps, args any) (cloudwatch.BatchContribution, bool) {
		a := args.(metricArgs)
		start, end, wenv := cloudwatch.ResolveWindow(deps, a.StartTime, a.EndTime)
		if wenv != nil {
			return cloudwatch.BatchContribution{}, false
		}
		specs := metricSpecsFor(a, defs)
		return cloudwatch.BatchContribution{
			GroupKey:  metricBatchGroupKey(a),
			Namespace: namespace,
			Specs:     specs,
			Start:     start,
			End:       end,
		}, true
	})
}

func metricBatchGroupKey(a metricArgs) string {
	return fmt.Sprintf("rds:%s:%d:%s:%s",
		a.DBInstanceIdentifier, a.Period,
		strings.TrimSpace(a.StartTime), strings.TrimSpace(a.EndTime))
}

func metricSpecsFor(a metricArgs, defs []metricDef) []cloudwatch.MetricSpec {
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
	return specs
}
