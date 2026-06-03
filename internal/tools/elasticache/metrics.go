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
	"fmt"
	"strings"

	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// metricArgs is the shared argument shape for ElastiCache metric tools: a
// CacheClusterId dimension, an optional bounded time window, and an optional
// aggregation period.
type metricArgs struct {
	CacheClusterID string `json:"cache_cluster_id"`
	StartTime      string `json:"start_time,omitempty"`
	EndTime        string `json:"end_time,omitempty"`
	Period         int32  `json:"period,omitempty"`
}

// metricSchema returns the shared JSON Schema for ElastiCache metric tools.
func metricSchema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cache_cluster_id":{"type":"string","description":"ElastiCache cache cluster ID (node-level, e.g. 'prod-redis-001')","minLength":1,"maxLength":256},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"period":{"type":"integer","description":"Aggregation period in seconds; a multiple of 60 between 60 and 86400 (0 or omitted uses the default of 60)","minimum":0,"maximum":86400}
		},
		"required":["cache_cluster_id"]
	}`)
}

// validateMetricArgs parses and validates the shared metric argument shape.
func validateMetricArgs(raw json.RawMessage) (metricArgs, *tools.Envelope) {
	var a metricArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.CacheClusterID = strings.TrimSpace(a.CacheClusterID)
	if a.CacheClusterID == "" {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "cache_cluster_id is required"}
	}
	if len(a.CacheClusterID) > maxClusterIDLen {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("cache_cluster_id must be ≤%d characters", maxClusterIDLen)}
	}
	if a.Period != 0 && (a.Period < 60 || a.Period > 86400 || a.Period%60 != 0) {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds (0 uses the default of 60)"}
	}
	if a.Period == 0 {
		a.Period = defaultMetricPeriod
	}
	return a, nil
}

// metricSpec describes a single ElastiCache CloudWatch metric to fetch.
type metricSpec struct {
	name string // CloudWatch metric name, e.g. "Evictions"
	stat string // statistic, e.g. "Average" / "Maximum" / "Sum"
}

// runMetrics fetches the given ElastiCache metrics for a cluster over a bounded
// window via the shared CloudWatch metric path (one batched GetMetricData call
// through the shared CloudWatch circuit breaker). ElastiCache metrics are
// published to CloudWatch, so a CloudWatch client is required; the capability is
// enabled through --enable-elasticache. It returns an OK envelope on success and
// an error envelope (nil error) for breaker-open or general AWS failures. A
// non-nil error is returned only for context cancellation/deadline, so the agent
// loop can stop promptly.
func runMetrics(ctx context.Context, deps tools.Deps, tool string, a metricArgs, specs []metricSpec, nextTools []string) (tools.Envelope, error) {
	// ElastiCache metric tools read from CloudWatch but are gated behind
	// --enable-elasticache, so surface that flag (not --enable-cloudwatch) when
	// the AWS/CloudWatch client is missing.
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-elasticache and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}

	start, end, wenv := cwtools.ResolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	cwSpecs := make([]cwtools.MetricSpec, 0, len(specs))
	for i, s := range specs {
		cwSpecs = append(cwSpecs, cwtools.MetricSpec{
			ID:         fmt.Sprintf("m%d", i),
			MetricName: s.name,
			Dimensions: []cwtools.Dimension{{Name: "CacheClusterId", Value: a.CacheClusterID}},
			Stat:       s.stat,
			Period:     a.Period,
		})
	}

	series, total, env, err := cwtools.FetchMetrics(ctx, deps, namespace, cwSpecs, start, end)
	if env != nil {
		return *env, nil
	}
	if err != nil {
		// MapExecutionError returns a non-nil error for context
		// cancellation/deadline; propagate it so the loop stops promptly.
		return tools.MapExecutionError(err, tool+" failed")
	}

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("%s: %d datapoint(s) across %d metric(s) over %s for %q",
		tool, total, len(series), end.Sub(start).String(), tools.ScrubRedact(a.CacheClusterID))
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
