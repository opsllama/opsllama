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

package ec2

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// metricArgs is the argument shape for ec2_get_metrics: an instance ID
// dimension, an optional bounded time window, and an optional aggregation
// period.
type metricArgs struct {
	InstanceID string `json:"instance_id"`
	StartTime  string `json:"start_time,omitempty"`
	EndTime    string `json:"end_time,omitempty"`
	Period     int32  `json:"period,omitempty"`
}

// metricSchema returns the JSON Schema for ec2_get_metrics.
func metricSchema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"instance_id":{"type":"string","description":"EC2 instance ID, e.g. 'i-0123456789abcdef0'","minLength":1,"maxLength":64,"pattern":"^i-[0-9a-f]{8}([0-9a-f]{9})?$"},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"period":{"type":"integer","description":"Aggregation period in seconds; a multiple of 60 between 60 and 86400 (0 or omitted uses the default of 300)","minimum":0,"maximum":86400}
		},
		"required":["instance_id"]
	}`)
}

// validateMetricArgs parses and validates the metric argument shape.
func validateMetricArgs(raw json.RawMessage) (metricArgs, *tools.Envelope) {
	var a metricArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	id, env := validateInstanceID(a.InstanceID)
	if env != nil {
		return a, env
	}
	a.InstanceID = id
	if a.Period != 0 && (a.Period < 60 || a.Period > 86400 || a.Period%60 != 0) {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds (0 uses the default of 300)"}
	}
	if a.Period == 0 {
		a.Period = defaultMetricPeriod
	}
	return a, nil
}

// metricSpec describes a single EC2 CloudWatch metric to fetch.
type metricSpec struct {
	name string // CloudWatch metric name, e.g. "CPUUtilization"
	stat string // statistic, e.g. "Average" / "Sum" / "Maximum"
}

// runMetrics fetches the given EC2 metrics for an instance over a bounded window
// via the shared CloudWatch metric path (one batched GetMetricData call through
// the shared CloudWatch circuit breaker). EC2 metrics are published to
// CloudWatch, so a CloudWatch client is required; the capability is enabled
// through --enable-ec2. It returns an OK envelope on success and an error
// envelope (nil error) for breaker-open or general AWS failures. A non-nil error
// is returned only for context cancellation/deadline, so the agent loop can stop
// promptly.
func runMetrics(ctx context.Context, deps tools.Deps, tool string, a metricArgs, specs []metricSpec, nextTools []string) (tools.Envelope, error) {
	// EC2 metric tools read from CloudWatch but are gated behind --enable-ec2, so
	// surface that flag (not --enable-cloudwatch) when the AWS/CloudWatch client is
	// missing.
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-ec2 and --region (plus AWS credentials)",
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
			Dimensions: []cwtools.Dimension{{Name: "InstanceId", Value: a.InstanceID}},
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
		tool, total, len(series), end.Sub(start).String(), tools.ScrubRedact(a.InstanceID))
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
