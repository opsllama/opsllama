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
	"fmt"
	"strings"

	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

func init() {
	registerMetricBatchPlanner("elasticache_get_evictions_metric", "evictions", []metricSpec{
		{name: "Evictions", stat: "Sum"},
	})
	registerMetricBatchPlanner("elasticache_get_replication_lag_metric", "replication_lag", []metricSpec{
		{name: "ReplicationLag", stat: "Maximum"},
	})
	registerMetricBatchPlanner("elasticache_get_capacity_metrics", "capacity", []metricSpec{
		{name: "EngineCPUUtilization", stat: "Average"},
		{name: "DatabaseMemoryUsagePercentage", stat: "Average"},
		{name: "CurrConnections", stat: "Average"},
		{name: "SwapUsage", stat: "Average"},
	})
}

func registerMetricBatchPlanner(toolName, queryPrefix string, specs []metricSpec) {
	cwtools.RegisterBatchPlanner(toolName, func(ctx context.Context, deps tools.Deps, args any) (cwtools.BatchContribution, bool) {
		a := args.(metricArgs)
		start, end, wenv := cwtools.ResolveWindow(deps, a.StartTime, a.EndTime)
		if wenv != nil {
			return cwtools.BatchContribution{}, false
		}
		cwSpecs := metricSpecsFor(queryPrefix, a, specs)
		return cwtools.BatchContribution{
			GroupKey:  metricBatchGroupKey(a),
			Namespace: namespace,
			Specs:     cwSpecs,
			Start:     start,
			End:       end,
		}, true
	})
}

func metricBatchGroupKey(a metricArgs) string {
	return fmt.Sprintf("elasticache:%s:%d:%s:%s",
		a.CacheClusterID, a.Period,
		strings.TrimSpace(a.StartTime), strings.TrimSpace(a.EndTime))
}

func metricSpecsFor(queryPrefix string, a metricArgs, specs []metricSpec) []cwtools.MetricSpec {
	cwSpecs := make([]cwtools.MetricSpec, len(specs))
	for i, s := range specs {
		id := fmt.Sprintf("m%d", i)
		if queryPrefix != "" {
			id = fmt.Sprintf("%s_m%d", queryPrefix, i)
		}
		cwSpecs[i] = cwtools.MetricSpec{
			ID:         id,
			MetricName: s.name,
			Dimensions: []cwtools.Dimension{{Name: "CacheClusterId", Value: a.CacheClusterID}},
			Stat:       s.stat,
			Period:     a.Period,
		}
	}
	return cwSpecs
}

func batchQueryPrefix(deps tools.Deps, queryPrefix string) string {
	if cwtools.TurnBatchActive(deps) {
		return queryPrefix
	}
	return ""
}

func normalizeSeriesIDs(series []cwtools.MetricSeries) {
	for i := range series {
		series[i].ID = fmt.Sprintf("m%d", i)
	}
}
