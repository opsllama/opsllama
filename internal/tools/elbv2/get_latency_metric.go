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

package elbv2

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/devops-thiago/opsllama/internal/tools"
	cloudwatchtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// GetLatencyMetricArgs holds the arguments for elbv2_get_latency_metric.
type GetLatencyMetricArgs struct {
	LoadBalancer string `json:"load_balancer"`
	TargetGroup  string `json:"target_group,omitempty"`
	Period       int32  `json:"period,omitempty"`
	StartTime    string `json:"start_time,omitempty"`
	EndTime      string `json:"end_time,omitempty"`
}

// GetLatencyMetricTool implements tools.Tool.
type GetLatencyMetricTool struct{}

// Name returns the tool identifier.
func (GetLatencyMetricTool) Name() string { return "elbv2_get_latency_metric" }

// Description returns a short summary for the model.
func (GetLatencyMetricTool) Description() string {
	return "Retrieve TargetResponseTime latency percentiles (p50, p95, p99) for an Application Load Balancer (ALB)."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetLatencyMetricTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"load_balancer":{"type":"string","description":"ELBv2 load balancer dimension value, e.g. 'app/my-alb/123'","minLength":1,"maxLength":255},
			"target_group":{"type":"string","description":"ELBv2 target group dimension value, e.g. 'targetgroup/my-tg/456'","maxLength":255},
			"period":{"type":"integer","description":"Aggregation period in seconds; multiple of 60 between 60 and 86400 (or 0 for default 60s)","minimum":0,"maximum":86400},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
		},
		"required":["load_balancer"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetLatencyMetricTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetLatencyMetricArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	lb, tg, p, env := validateMetricParams(a.LoadBalancer, a.TargetGroup, a.Period)
	if env != nil {
		return nil, env
	}
	a.LoadBalancer = lb
	a.TargetGroup = tg
	a.Period = p
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetLatencyMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	_, env := requireCloudWatch(deps, "elbv2_get_latency_metric")
	if env != nil {
		return *env, nil
	}
	a := args.(GetLatencyMetricArgs)

	start, end, wenv := cloudwatchtools.ResolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	dims := []cloudwatchtools.Dimension{
		{Name: "LoadBalancer", Value: a.LoadBalancer},
	}
	if a.TargetGroup != "" {
		dims = append(dims, cloudwatchtools.Dimension{Name: "TargetGroup", Value: a.TargetGroup})
	}

	percentiles := []string{"p50", "p95", "p99"}
	cwSpecs := make([]cloudwatchtools.MetricSpec, 0, len(percentiles))
	for _, stat := range percentiles {
		cwSpecs = append(cwSpecs, cloudwatchtools.MetricSpec{
			ID:         stat,
			MetricName: "TargetResponseTime",
			Dimensions: dims,
			Stat:       stat,
			Period:     a.Period,
		})
	}

	series, total, fenv, err := cloudwatchtools.FetchMetrics(ctx, deps, "AWS/ApplicationELB", cwSpecs, start, end)
	if fenv != nil {
		return *fenv, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, "elbv2_get_latency_metric failed")
	}

	for i := range series {
		p := series[i].ID
		if series[i].Label != "" {
			series[i].Label = fmt.Sprintf("[%s] %s", p, series[i].Label)
		} else {
			series[i].Label = p
		}
	}

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Retrieved latency metrics (p50, p95, p99) for load balancer %s: %d datapoint(s)",
		tools.ScrubRedact(a.LoadBalancer), total)
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"elbv2_describe_target_group_health", "elbv2_get_5xx_metric"},
	}, nil
}
