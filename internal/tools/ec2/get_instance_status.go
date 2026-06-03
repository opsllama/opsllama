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

// GetInstanceStatusArgs holds the arguments for ec2_get_instance_status.
type GetInstanceStatusArgs struct {
	InstanceID string `json:"instance_id"`
}

// GetInstanceStatusTool implements ec2_get_instance_status.
type GetInstanceStatusTool struct{}

// Name returns the tool identifier.
func (GetInstanceStatusTool) Name() string { return "ec2_get_instance_status" }

// Description returns a short summary for the model.
func (GetInstanceStatusTool) Description() string {
	return "Get the three EC2 status checks for an instance — System reachability, Instance reachability, and Attached-EBS reachability — plus any scheduled maintenance events (reboot/retirement/stop). Read-only. Requires --enable-ec2."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetInstanceStatusTool) Schema() json.RawMessage {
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
func (GetInstanceStatusTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetInstanceStatusArgs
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

type checkDetail struct {
	Name          string `json:"name,omitempty"`
	Status        string `json:"status,omitempty"`
	ImpairedSince string `json:"impaired_since,omitempty"`
}

type statusCheck struct {
	Status  string        `json:"status,omitempty"`
	Details []checkDetail `json:"details,omitempty"`
}

type scheduledEvent struct {
	Code              string `json:"code,omitempty"`
	Description       string `json:"description,omitempty"`
	NotBefore         string `json:"not_before,omitempty"`
	NotAfter          string `json:"not_after,omitempty"`
	NotBeforeDeadline string `json:"not_before_deadline,omitempty"`
}

type statusInfo struct {
	InstanceID    string           `json:"instance_id"`
	InstanceState string           `json:"instance_state,omitempty"`
	SystemStatus  *statusCheck     `json:"system_status,omitempty"`
	InstanceCheck *statusCheck     `json:"instance_status,omitempty"`
	AttachedEBS   *statusCheck     `json:"attached_ebs_status,omitempty"`
	Events        []scheduledEvent `json:"scheduled_events,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (GetInstanceStatusTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cl, env := requireEC2(deps, "ec2_get_instance_status")
	if env != nil {
		return *env, nil
	}
	a := args.(GetInstanceStatusArgs)

	res, err := withEC2Breaker(deps, func() (any, error) {
		return cl.DescribeInstanceStatus(ctx, &awsec2.DescribeInstanceStatusInput{
			InstanceIds: []string{a.InstanceID},
			// Include non-running instances so a stopped/impaired host still
			// reports state instead of an empty result.
			IncludeAllInstances: aws.Bool(true),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "EC2 DescribeInstanceStatus failed")
	}
	out := res.(*awsec2.DescribeInstanceStatusOutput)

	if len(out.InstanceStatuses) == 0 {
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("no EC2 instance status found for %q", tools.ScrubRedact(a.InstanceID)),
		}, nil
	}

	info := toStatusInfo(out.InstanceStatuses[0])
	data, truncated := tools.TruncateForModel(info, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("EC2 instance %q: state=%s system=%s instance=%s ebs=%s, %d scheduled event(s)",
		info.InstanceID, info.InstanceState,
		checkStatus(info.SystemStatus), checkStatus(info.InstanceCheck), checkStatus(info.AttachedEBS),
		len(info.Events))
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"ec2_get_console_output", "ec2_get_metrics", "ec2_describe_instance"},
	}, nil
}

func checkStatus(c *statusCheck) string {
	if c == nil || c.Status == "" {
		return "n/a"
	}
	return c.Status
}

func toStatusInfo(in ec2types.InstanceStatus) statusInfo {
	info := statusInfo{
		InstanceID:    tools.ScrubRedact(aws.ToString(in.InstanceId)),
		SystemStatus:  toStatusCheck(in.SystemStatus),
		InstanceCheck: toStatusCheck(in.InstanceStatus),
		AttachedEBS:   toEbsStatusCheck(in.AttachedEbsStatus),
	}
	if in.InstanceState != nil {
		info.InstanceState = string(in.InstanceState.Name)
	}
	for _, e := range in.Events {
		se := scheduledEvent{
			Code:        string(e.Code),
			Description: tools.ScrubRedact(aws.ToString(e.Description)),
		}
		if e.NotBefore != nil {
			se.NotBefore = e.NotBefore.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		if e.NotAfter != nil {
			se.NotAfter = e.NotAfter.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		if e.NotBeforeDeadline != nil {
			se.NotBeforeDeadline = e.NotBeforeDeadline.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		info.Events = append(info.Events, se)
	}
	return info
}

func toStatusCheck(s *ec2types.InstanceStatusSummary) *statusCheck {
	if s == nil {
		return nil
	}
	c := &statusCheck{Status: string(s.Status)}
	for _, d := range s.Details {
		cd := checkDetail{Name: string(d.Name), Status: string(d.Status)}
		if d.ImpairedSince != nil {
			cd.ImpairedSince = d.ImpairedSince.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		c.Details = append(c.Details, cd)
	}
	return c
}

func toEbsStatusCheck(s *ec2types.EbsStatusSummary) *statusCheck {
	if s == nil {
		return nil
	}
	c := &statusCheck{Status: string(s.Status)}
	for _, d := range s.Details {
		cd := checkDetail{Name: string(d.Name), Status: string(d.Status)}
		if d.ImpairedSince != nil {
			cd.ImpairedSince = d.ImpairedSince.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		c.Details = append(c.Details, cd)
	}
	return c
}
