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

	"github.com/aws/aws-sdk-go-v2/aws"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// DescribeSpotInterruptionsArgs holds the arguments for
// ec2_describe_spot_interruptions.
type DescribeSpotInterruptionsArgs struct {
	InstanceID string `json:"instance_id"`
}

// DescribeSpotInterruptionsTool implements ec2_describe_spot_interruptions.
type DescribeSpotInterruptionsTool struct{}

// Name returns the tool identifier.
func (DescribeSpotInterruptionsTool) Name() string { return "ec2_describe_spot_interruptions" }

// Description returns a short summary for the model.
func (DescribeSpotInterruptionsTool) Description() string {
	return "Inspect the spot instance request behind an EC2 instance for interruption / rebalance-recommendation signals (status code, fault, interruption behavior). Returns not_found when the instance is not a spot instance. Read-only. Requires --enable-ec2."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeSpotInterruptionsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"instance_id":{"type":"string","description":"EC2 instance ID, e.g. 'i-0123456789abcdef0'","minLength":1,"maxLength":64,"pattern":"^i-[0-9a-f]{8}([0-9a-f]{9})?$"}
		},
		"required":["instance_id"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeSpotInterruptionsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeSpotInterruptionsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	id, env := validateInstanceID(a.InstanceID)
	if env != nil {
		return nil, env
	}
	a.InstanceID = id
	return a, nil
}

type spotRequestInfo struct {
	SpotInstanceRequestID    string `json:"spot_instance_request_id,omitempty"`
	InstanceID               string `json:"instance_id,omitempty"`
	Type                     string `json:"type,omitempty"`
	State                    string `json:"state,omitempty"`
	StatusCode               string `json:"status_code,omitempty"`
	StatusMessage            string `json:"status_message,omitempty"`
	StatusUpdateTime         string `json:"status_update_time,omitempty"`
	FaultCode                string `json:"fault_code,omitempty"`
	FaultMessage             string `json:"fault_message,omitempty"`
	InterruptionBehavior     string `json:"interruption_behavior,omitempty"`
	LaunchedAvailabilityZone string `json:"launched_availability_zone,omitempty"`
	CreateTime               string `json:"create_time,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeSpotInterruptionsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cl, env := requireEC2(deps, "ec2_describe_spot_interruptions")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeSpotInterruptionsArgs)

	res, err := withEC2Breaker(deps, func() (any, error) {
		return cl.DescribeSpotInstanceRequests(ctx, &awsec2.DescribeSpotInstanceRequestsInput{
			Filters: []ec2types.Filter{{
				Name:   aws.String("instance-id"),
				Values: []string{a.InstanceID},
			}},
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "EC2 DescribeSpotInstanceRequests failed")
	}
	out := res.(*awsec2.DescribeSpotInstanceRequestsOutput)

	if len(out.SpotInstanceRequests) == 0 {
		return tools.Envelope{
			Outcome:   tools.OutcomeNotFound,
			Summary:   fmt.Sprintf("no spot instance request found for %q; the instance is likely on-demand, not spot", tools.ScrubRedact(a.InstanceID)),
			NextTools: []string{"ec2_describe_instance", "ec2_get_instance_status"},
		}, nil
	}

	requests := make([]spotRequestInfo, 0, len(out.SpotInstanceRequests))
	for _, r := range out.SpotInstanceRequests {
		requests = append(requests, toSpotRequestInfo(r))
	}

	data, truncated := tools.TruncateForModel(requests, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Spot request for %q: state=%s status=%s",
		tools.ScrubRedact(a.InstanceID), requests[0].State, statusOrNone(requests[0].StatusCode))
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"ec2_get_instance_status", "ec2_describe_instance", "ec2_get_metrics"},
	}, nil
}

func statusOrNone(code string) string {
	if code == "" {
		return "none"
	}
	return code
}

func toSpotRequestInfo(r ec2types.SpotInstanceRequest) spotRequestInfo {
	info := spotRequestInfo{
		SpotInstanceRequestID:    tools.ScrubRedact(aws.ToString(r.SpotInstanceRequestId)),
		InstanceID:               tools.ScrubRedact(aws.ToString(r.InstanceId)),
		Type:                     string(r.Type),
		State:                    string(r.State),
		InterruptionBehavior:     string(r.InstanceInterruptionBehavior),
		LaunchedAvailabilityZone: tools.ScrubRedact(aws.ToString(r.LaunchedAvailabilityZone)),
	}
	if r.Status != nil {
		info.StatusCode = aws.ToString(r.Status.Code)
		info.StatusMessage = tools.ScrubRedact(aws.ToString(r.Status.Message))
		if r.Status.UpdateTime != nil {
			info.StatusUpdateTime = r.Status.UpdateTime.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
	}
	if r.Fault != nil {
		info.FaultCode = aws.ToString(r.Fault.Code)
		info.FaultMessage = tools.ScrubRedact(aws.ToString(r.Fault.Message))
	}
	if r.CreateTime != nil {
		info.CreateTime = r.CreateTime.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	return info
}
