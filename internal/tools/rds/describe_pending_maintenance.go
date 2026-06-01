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

package rds

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// maxMaintenanceRecords bounds a single page of pending-maintenance resources.
const maxMaintenanceRecords = 100

// DescribePendingMaintenanceArgs holds the arguments for
// rds_describe_pending_maintenance.
type DescribePendingMaintenanceArgs struct {
	ResourceIdentifier string `json:"resource_identifier,omitempty"`
}

// DescribePendingMaintenanceTool implements rds_describe_pending_maintenance.
type DescribePendingMaintenanceTool struct{}

// Name returns the tool identifier.
func (DescribePendingMaintenanceTool) Name() string { return "rds_describe_pending_maintenance" }

// Description returns a short summary for the model.
func (DescribePendingMaintenanceTool) Description() string {
	return "List pending RDS maintenance actions (e.g. engine upgrades, OS patches) with their auto-apply and forced-apply dates and opt-in status. Optionally scope to a single resource ARN. Read-only. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribePendingMaintenanceTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"resource_identifier":{"type":"string","description":"Optional DB instance or cluster ARN to scope the results to a single resource","maxLength":255}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribePendingMaintenanceTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribePendingMaintenanceArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
		}
	}
	a.ResourceIdentifier = strings.TrimSpace(a.ResourceIdentifier)
	if len(a.ResourceIdentifier) > maxIdentifierLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("resource_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	return a, nil
}

type pendingAction struct {
	Action               string `json:"action,omitempty"`
	Description          string `json:"description,omitempty"`
	AutoAppliedAfterDate string `json:"auto_applied_after_date,omitempty"`
	CurrentApplyDate     string `json:"current_apply_date,omitempty"`
	ForcedApplyDate      string `json:"forced_apply_date,omitempty"`
	OptInStatus          string `json:"opt_in_status,omitempty"`
}

type resourcePending struct {
	ResourceIdentifier string          `json:"resource_identifier,omitempty"`
	Actions            []pendingAction `json:"actions,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribePendingMaintenanceTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cl, env := requireRDS(deps, "rds_describe_pending_maintenance")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribePendingMaintenanceArgs)

	input := &awsrds.DescribePendingMaintenanceActionsInput{
		MaxRecords: aws.Int32(maxMaintenanceRecords),
	}
	if a.ResourceIdentifier != "" {
		input.ResourceIdentifier = aws.String(a.ResourceIdentifier)
	}

	res, err := withRDSBreaker(deps, func() (any, error) {
		return cl.DescribePendingMaintenanceActions(ctx, input)
	})
	if err != nil {
		return tools.MapExecutionError(err, "RDS DescribePendingMaintenanceActions failed")
	}
	out := res.(*awsrds.DescribePendingMaintenanceActionsOutput)

	resources := make([]resourcePending, 0, len(out.PendingMaintenanceActions))
	totalActions := 0
	for _, r := range out.PendingMaintenanceActions {
		rp := resourcePending{ResourceIdentifier: tools.ScrubRedact(aws.ToString(r.ResourceIdentifier))}
		for _, d := range r.PendingMaintenanceActionDetails {
			rp.Actions = append(rp.Actions, toPendingAction(d))
		}
		totalActions += len(rp.Actions)
		resources = append(resources, rp)
	}

	data, byteTruncated := tools.TruncateForModel(resources, deps.Limits.MaxToolBytes)
	morePages := out.Marker != nil
	truncated := byteTruncated || morePages

	summary := fmt.Sprintf("%d pending maintenance action(s) across %d resource(s)", totalActions, len(resources))
	if byteTruncated {
		summary += " (output truncated to byte limit)"
	}
	if morePages {
		summary += " (more resources exist beyond the page cap; scope with resource_identifier)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"rds_describe_instance", "rds_describe_events"},
	}, nil
}

func toPendingAction(d rdstypes.PendingMaintenanceAction) pendingAction {
	pa := pendingAction{
		Action:      aws.ToString(d.Action),
		Description: tools.ScrubRedact(aws.ToString(d.Description)),
		OptInStatus: aws.ToString(d.OptInStatus),
	}
	if d.AutoAppliedAfterDate != nil {
		pa.AutoAppliedAfterDate = d.AutoAppliedAfterDate.UTC().Format(dateFormat)
	}
	if d.CurrentApplyDate != nil {
		pa.CurrentApplyDate = d.CurrentApplyDate.UTC().Format(dateFormat)
	}
	if d.ForcedApplyDate != nil {
		pa.ForcedApplyDate = d.ForcedApplyDate.UTC().Format(dateFormat)
	}
	return pa
}
