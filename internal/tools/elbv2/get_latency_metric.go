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
	"strings"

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
	return "Retrieve TargetResponseTime latency percentiles (p50, p95, p99) for an ELBv2 load balancer."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetLatencyMetricTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"load_balancer":{"type":"string","description":"ELBv2 load balancer dimension value, e.g. 'app/my-alb/123'","minLength":1,"maxLength":255},
			"target_group":{"type":"string","description":"ELBv2 target group dimension value, e.g. 'targetgroup/my-tg/456'","minLength":1,"maxLength":255},
			"period":{"type":"integer","description":"Aggregation period in seconds; multiple of 60 between 60 and 86400","minimum":60,"maximum":86400},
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
	a.LoadBalancer = strings.TrimSpace(a.LoadBalancer)
	a.TargetGroup = strings.TrimSpace(a.TargetGroup)
	if a.LoadBalancer == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "load_balancer is required"}
	}
	if len(a.LoadBalancer) > 255 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "load_balancer must be ≤255 characters"}
	}
	if len(a.TargetGroup) > 255 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "target_group must be ≤255 characters"}
	}
	if a.Period != 0 && (a.Period < 60 || a.Period > 86400 || a.Period%60 != 0) {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds"}
	}
	if a.Period == 0 {
		a.Period = 60
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetLatencyMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	_, env := requireCloudWatch(deps, "elbv2_get_latency_metric")
	if env != nil {
		return *env, nil
	}
	a := args.(GetLatencyMetricArgs)

	dims := []cloudwatchtools.DimensionArg{
		{Name: "LoadBalancer", Value: a.LoadBalancer},
	}
	if a.TargetGroup != "" {
		dims = append(dims, cloudwatchtools.DimensionArg{Name: "TargetGroup", Value: a.TargetGroup})
	}

	cwTool := cloudwatchtools.GetMetricTool{}
	percentiles := []string{"p50", "p95", "p99"}
	var results []MetricResult

	for _, p := range percentiles {
		pArgs := cloudwatchtools.GetMetricArgs{
			Namespace:  "AWS/ApplicationELB",
			MetricName: "TargetResponseTime",
			Dimensions: dims,
			Statistic:  p,
			Period:     a.Period,
			StartTime:  a.StartTime,
			EndTime:    a.EndTime,
		}

		pEnv, err := cwTool.Execute(ctx, pArgs, deps)
		if err != nil {
			return pEnv, err
		}
		if pEnv.Outcome != tools.OutcomeOK {
			return pEnv, nil
		}

		var pResults []MetricResult
		if len(pEnv.Data) > 0 {
			if err := json.Unmarshal(pEnv.Data, &pResults); err != nil {
				return tools.Envelope{Outcome: tools.OutcomeError, Summary: "failed to parse latency metrics", Error: err.Error()}, nil
			}
			results = append(results, pResults...)
		}
	}

	data, truncated := tools.TruncateForModel(results, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Retrieved latency metrics (p50, p95, p99) for load balancer %s", a.LoadBalancer)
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
