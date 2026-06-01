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

// GetConnectionMetricsArgs holds the arguments for elbv2_get_connection_metrics.
type GetConnectionMetricsArgs struct {
	LoadBalancer string `json:"load_balancer"`
	Period       int32  `json:"period,omitempty"`
	StartTime    string `json:"start_time,omitempty"`
	EndTime      string `json:"end_time,omitempty"`
}

// GetConnectionMetricsTool implements tools.Tool.
type GetConnectionMetricsTool struct{}

// Name returns the tool identifier.
func (GetConnectionMetricsTool) Name() string { return "elbv2_get_connection_metrics" }

// Description returns a short summary for the model.
func (GetConnectionMetricsTool) Description() string {
	return "Retrieve CloudWatch connection metrics (ActiveConnectionCount, RejectedConnectionCount, TargetConnectionErrorCount) for an ELBv2 load balancer."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetConnectionMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"load_balancer":{"type":"string","description":"ELBv2 load balancer dimension value, e.g. 'app/my-alb/123'","minLength":1,"maxLength":255},
			"period":{"type":"integer","description":"Aggregation period in seconds; multiple of 60 between 60 and 86400","minimum":60,"maximum":86400},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
		},
		"required":["load_balancer"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetConnectionMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetConnectionMetricsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.LoadBalancer = strings.TrimSpace(a.LoadBalancer)
	if a.LoadBalancer == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "load_balancer is required"}
	}
	if len(a.LoadBalancer) > 255 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "load_balancer must be ≤255 characters"}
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
func (GetConnectionMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	_, env := requireCloudWatch(deps, "elbv2_get_connection_metrics")
	if env != nil {
		return *env, nil
	}
	a := args.(GetConnectionMetricsArgs)

	dims := []cloudwatchtools.DimensionArg{
		{Name: "LoadBalancer", Value: a.LoadBalancer},
	}

	cwTool := cloudwatchtools.GetMetricTool{}
	metricNames := []string{"ActiveConnectionCount", "RejectedConnectionCount", "TargetConnectionErrorCount"}
	var results []MetricResult

	for _, m := range metricNames {
		stat := "Sum"
		mArgs := cloudwatchtools.GetMetricArgs{
			Namespace:  "AWS/ApplicationELB",
			MetricName: m,
			Dimensions: dims,
			Statistic:  stat,
			Period:     a.Period,
			StartTime:  a.StartTime,
			EndTime:    a.EndTime,
		}

		mEnv, err := cwTool.Execute(ctx, mArgs, deps)
		if err != nil {
			return mEnv, err
		}
		if mEnv.Outcome != tools.OutcomeOK {
			return mEnv, nil
		}

		var mResults []MetricResult
		if len(mEnv.Data) > 0 {
			if err := json.Unmarshal(mEnv.Data, &mResults); err != nil {
				return tools.Envelope{Outcome: tools.OutcomeError, Summary: "failed to parse connection metrics", Error: err.Error()}, nil
			}
			results = append(results, mResults...)
		}
	}

	data, truncated := tools.TruncateForModel(results, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Retrieved connection metrics for load balancer %s", a.LoadBalancer)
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
