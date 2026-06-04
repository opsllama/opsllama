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

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbv2Types "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// DescribeTargetGroupHealthArgs holds the arguments for elbv2_describe_target_group_health.
type DescribeTargetGroupHealthArgs struct {
	TargetGroupArn string `json:"target_group_arn"`
}

// DescribeTargetGroupHealthTool implements tools.Tool.
type DescribeTargetGroupHealthTool struct{}

// Name returns the tool identifier.
func (DescribeTargetGroupHealthTool) Name() string { return "elbv2_describe_target_group_health" }

// Description returns a short summary for the model.
func (DescribeTargetGroupHealthTool) Description() string {
	return "Describe target group health details including target states and reasons for unhealthy targets."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeTargetGroupHealthTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"target_group_arn":{"type":"string","description":"ELBv2 target group ARN","minLength":1,"maxLength":2048}
		},
		"required":["target_group_arn"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeTargetGroupHealthTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeTargetGroupHealthArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.TargetGroupArn = strings.TrimSpace(a.TargetGroupArn)
	if a.TargetGroupArn == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "target_group_arn is required"}
	}
	if len(a.TargetGroupArn) > 2048 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "target_group_arn must be ≤2048 characters"}
	}
	return a, nil
}

// TargetHealthSummary represents a simplified target health description.
type TargetHealthSummary struct {
	TargetID         string `json:"target_id"`
	Port             int32  `json:"port,omitempty"`
	AvailabilityZone string `json:"availability_zone,omitempty"`
	State            string `json:"state"`
	Reason           string `json:"reason,omitempty"`
	Description      string `json:"description,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeTargetGroupHealthTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireELBv2(deps, "elbv2_describe_target_group_health")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeTargetGroupHealthArgs)

	input := &elasticloadbalancingv2.DescribeTargetHealthInput{
		TargetGroupArn: aws.String(a.TargetGroupArn),
	}

	res, err := withELBv2Breaker(deps, func() (any, error) {
		return client.DescribeTargetHealth(ctx, input)
	})
	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		return tools.MapExecutionError(err, "ELBv2 DescribeTargetHealth failed")
	}

	out := res.(*elasticloadbalancingv2.DescribeTargetHealthOutput)

	summaries := make([]TargetHealthSummary, 0, len(out.TargetHealthDescriptions))
	unhealthyCount := 0
	for _, desc := range out.TargetHealthDescriptions {
		summary, isUnhealthy := summarizeTarget(desc)
		if isUnhealthy {
			unhealthyCount++
		}
		summaries = append(summaries, summary)
	}

	data, truncated := tools.TruncateForModel(summaries, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Described health for %d targets (%d unhealthy)", len(summaries), unhealthyCount)
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"elbv2_get_5xx_metric", "elbv2_get_latency_metric", "elbv2_get_connection_metrics", "ec2_get_instance_status"},
	}, nil
}

// summarizeTarget extracts health information for a single target and returns if it is unhealthy.
func summarizeTarget(desc elbv2Types.TargetHealthDescription) (TargetHealthSummary, bool) {
	var state, reason, description string
	var targetID, az string
	var port int32
	isUnhealthy := false

	if desc.Target != nil {
		targetID = aws.ToString(desc.Target.Id)
		az = aws.ToString(desc.Target.AvailabilityZone)
		if desc.Target.Port != nil {
			port = *desc.Target.Port
		}
	}

	if desc.TargetHealth != nil {
		state = string(desc.TargetHealth.State)
		reason = string(desc.TargetHealth.Reason)
		description = aws.ToString(desc.TargetHealth.Description)
		if desc.TargetHealth.State == elbv2Types.TargetHealthStateEnumUnhealthy {
			isUnhealthy = true
		}
	}

	return TargetHealthSummary{
		TargetID:         targetID,
		Port:             port,
		AvailabilityZone: az,
		State:            state,
		Reason:           reason,
		Description:      description,
	}, isUnhealthy
}
