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

// Get5xxMetricArgs holds the arguments for elbv2_get_5xx_metric.
type Get5xxMetricArgs struct {
	LoadBalancer string `json:"load_balancer"`
	TargetGroup  string `json:"target_group,omitempty"`
	Period       int32  `json:"period,omitempty"`
	StartTime    string `json:"start_time,omitempty"`
	EndTime      string `json:"end_time,omitempty"`
}

// Get5xxMetricTool implements tools.Tool.
type Get5xxMetricTool struct{}

// Name returns the tool identifier.
func (Get5xxMetricTool) Name() string { return "elbv2_get_5xx_metric" }

// Description returns a short summary for the model.
func (Get5xxMetricTool) Description() string {
	return "Retrieve CloudWatch 5xx count metrics (target and load balancer level) for an Application Load Balancer (ALB)."
}

// Schema returns the JSON Schema for the tool's arguments.
func (Get5xxMetricTool) Schema() json.RawMessage {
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
func (Get5xxMetricTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a Get5xxMetricArgs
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
func (Get5xxMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	_, env := requireCloudWatch(deps, "elbv2_get_5xx_metric")
	if env != nil {
		return *env, nil
	}
	a := args.(Get5xxMetricArgs)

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

	cwSpecs := []cloudwatchtools.MetricSpec{
		{
			ID:         "target_5xx",
			MetricName: "HTTPCode_Target_5XX_Count",
			Dimensions: dims,
			Stat:       "Sum",
			Period:     a.Period,
		},
		{
			ID:         "elb_5xx",
			MetricName: "HTTPCode_ELB_5XX_Count",
			Dimensions: []cloudwatchtools.Dimension{{Name: "LoadBalancer", Value: a.LoadBalancer}},
			Stat:       "Sum",
			Period:     a.Period,
		},
	}

	series, total, fenv, err := cloudwatchtools.FetchMetrics(ctx, deps, "AWS/ApplicationELB", cwSpecs, start, end)
	if fenv != nil {
		return *fenv, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, "elbv2_get_5xx_metric failed")
	}

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Retrieved 5xx metrics for load balancer %s: %d datapoint(s) across %d metric(s)",
		tools.ScrubRedact(a.LoadBalancer), total, len(series))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"elbv2_describe_target_group_health", "elbv2_get_latency_metric"},
	}, nil
}
