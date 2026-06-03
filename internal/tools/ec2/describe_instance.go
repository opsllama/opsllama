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

// DescribeInstanceArgs holds the arguments for ec2_describe_instance.
type DescribeInstanceArgs struct {
	InstanceID string `json:"instance_id"`
}

// DescribeInstanceTool implements ec2_describe_instance.
type DescribeInstanceTool struct{}

// Name returns the tool identifier.
func (DescribeInstanceTool) Name() string { return "ec2_describe_instance" }

// Description returns a short summary for the model.
func (DescribeInstanceTool) Description() string {
	return "Describe a single EC2 instance: lifecycle state (pending/running/stopping/...), instance type, Availability Zone, launch time, AMI, lifecycle (spot/on-demand), and tags. Read-only. Requires --enable-ec2."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeInstanceTool) Schema() json.RawMessage {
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
func (DescribeInstanceTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeInstanceArgs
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

type tagInfo struct {
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
}

type instanceInfo struct {
	InstanceID            string    `json:"instance_id"`
	State                 string    `json:"state,omitempty"`
	StateReason           string    `json:"state_reason,omitempty"`
	InstanceType          string    `json:"instance_type,omitempty"`
	Lifecycle             string    `json:"lifecycle,omitempty"`
	AvailabilityZone      string    `json:"availability_zone,omitempty"`
	Tenancy               string    `json:"tenancy,omitempty"`
	ImageID               string    `json:"image_id,omitempty"`
	Architecture          string    `json:"architecture,omitempty"`
	Platform              string    `json:"platform,omitempty"`
	LaunchTime            string    `json:"launch_time,omitempty"`
	PrivateIPAddress      string    `json:"private_ip_address,omitempty"`
	VPCID                 string    `json:"vpc_id,omitempty"`
	SubnetID              string    `json:"subnet_id,omitempty"`
	SpotInstanceRequestID string    `json:"spot_instance_request_id,omitempty"`
	Tags                  []tagInfo `json:"tags,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeInstanceTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cl, env := requireEC2(deps, "ec2_describe_instance")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeInstanceArgs)

	res, err := withEC2Breaker(deps, func() (any, error) {
		return cl.DescribeInstances(ctx, &awsec2.DescribeInstancesInput{
			InstanceIds: []string{a.InstanceID},
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "EC2 DescribeInstances failed")
	}
	out := res.(*awsec2.DescribeInstancesOutput)

	inst, found := firstInstance(out)
	if !found {
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("no EC2 instance found with id %q", tools.ScrubRedact(a.InstanceID)),
		}, nil
	}

	info := toInstanceInfo(inst)
	data, truncated := tools.TruncateForModel(info, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("EC2 instance %q: state=%s type=%s az=%s lifecycle=%s",
		info.InstanceID, info.State, info.InstanceType, info.AvailabilityZone, lifecycleOrDefault(info.Lifecycle))
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"ec2_get_instance_status", "ec2_get_metrics", "ec2_get_console_output"},
	}, nil
}

// firstInstance returns the first instance across all reservations, if any.
func firstInstance(out *awsec2.DescribeInstancesOutput) (ec2types.Instance, bool) {
	for _, r := range out.Reservations {
		if len(r.Instances) > 0 {
			return r.Instances[0], true
		}
	}
	return ec2types.Instance{}, false
}

func lifecycleOrDefault(lifecycle string) string {
	if lifecycle == "" {
		return "on-demand"
	}
	return lifecycle
}

func toInstanceInfo(in ec2types.Instance) instanceInfo {
	info := instanceInfo{
		InstanceID:            tools.ScrubRedact(aws.ToString(in.InstanceId)),
		InstanceType:          string(in.InstanceType),
		Lifecycle:             string(in.InstanceLifecycle),
		ImageID:               tools.ScrubRedact(aws.ToString(in.ImageId)),
		Architecture:          string(in.Architecture),
		Platform:              string(in.Platform),
		PrivateIPAddress:      tools.ScrubRedact(aws.ToString(in.PrivateIpAddress)),
		VPCID:                 tools.ScrubRedact(aws.ToString(in.VpcId)),
		SubnetID:              tools.ScrubRedact(aws.ToString(in.SubnetId)),
		SpotInstanceRequestID: tools.ScrubRedact(aws.ToString(in.SpotInstanceRequestId)),
	}
	if in.State != nil {
		info.State = string(in.State.Name)
	}
	if in.StateReason != nil {
		info.StateReason = tools.ScrubRedact(aws.ToString(in.StateReason.Message))
	}
	if in.Placement != nil {
		info.AvailabilityZone = aws.ToString(in.Placement.AvailabilityZone)
		info.Tenancy = string(in.Placement.Tenancy)
	}
	if in.LaunchTime != nil {
		info.LaunchTime = in.LaunchTime.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	for _, t := range in.Tags {
		info.Tags = append(info.Tags, tagInfo{
			Key:   tools.ScrubRedact(aws.ToString(t.Key)),
			Value: tools.ScrubRedact(aws.ToString(t.Value)),
		})
	}
	return info
}
