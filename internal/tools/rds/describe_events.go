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

const (
	// defaultEventMinutes is the look-back applied when duration_minutes is
	// omitted: the last 24 hours.
	defaultEventMinutes = 1440
	// maxEventMinutes caps the look-back at 14 days, the RDS event retention
	// limit.
	maxEventMinutes = 14 * 24 * 60
	// maxEventRecords bounds a single page of events.
	maxEventRecords = 100
)

// validSourceTypes maps the accepted source_type values to the SDK enum. Only
// instance and cluster sources are exposed; the tool is scoped to RDS core
// diagnostics.
var validSourceTypes = map[string]rdstypes.SourceType{
	"db-instance": rdstypes.SourceTypeDbInstance,
	"db-cluster":  rdstypes.SourceTypeDbCluster,
}

// DescribeEventsArgs holds the arguments for rds_describe_events.
type DescribeEventsArgs struct {
	SourceIdentifier string `json:"source_identifier"`
	SourceType       string `json:"source_type,omitempty"`
	// DurationMinutes is a pointer so an omitted value (nil) can be distinguished
	// from an explicit value: omitted defaults to defaultEventMinutes, while any
	// provided value must fall in [1, maxEventMinutes].
	DurationMinutes *int32 `json:"duration_minutes,omitempty"`
}

// DescribeEventsTool implements rds_describe_events.
type DescribeEventsTool struct{}

// Name returns the tool identifier.
func (DescribeEventsTool) Name() string { return "rds_describe_events" }

// Description returns a short summary for the model.
func (DescribeEventsTool) Description() string {
	return "List recent RDS events for a DB instance or cluster (default last 24h, max 14d): failovers, restarts, storage autoscaling, configuration and maintenance changes. Read-only. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeEventsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"source_identifier":{"type":"string","description":"DB instance or cluster identifier the events belong to, e.g. 'prod-db'","minLength":1,"maxLength":255},
			"source_type":{"type":"string","description":"Source kind: db-instance (default) or db-cluster","enum":["db-instance","db-cluster"]},
			"duration_minutes":{"type":"integer","description":"Look-back window in minutes (default 1440 = 24h, max 20160 = 14d)","minimum":1,"maximum":20160}
		},
		"required":["source_identifier"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeEventsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeEventsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.SourceIdentifier = strings.TrimSpace(a.SourceIdentifier)
	a.SourceType = strings.TrimSpace(a.SourceType)
	if a.SourceIdentifier == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "source_identifier is required"}
	}
	if len(a.SourceIdentifier) > maxIdentifierLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("source_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	if a.SourceType == "" {
		a.SourceType = "db-instance"
	}
	if _, ok := validSourceTypes[a.SourceType]; !ok {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "source_type must be db-instance or db-cluster"}
	}
	if a.DurationMinutes == nil {
		a.DurationMinutes = aws.Int32(defaultEventMinutes)
	} else if *a.DurationMinutes < 1 || *a.DurationMinutes > maxEventMinutes {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("duration_minutes must be between 1 and %d", maxEventMinutes)}
	}
	return a, nil
}

type eventInfo struct {
	Date       string   `json:"date,omitempty"`
	Message    string   `json:"message,omitempty"`
	Categories []string `json:"categories,omitempty"`
	SourceType string   `json:"source_type,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeEventsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cl, env := requireRDS(deps, "rds_describe_events")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeEventsArgs)
	durationMinutes := aws.ToInt32(a.DurationMinutes)

	res, err := withRDSBreaker(deps, func() (any, error) {
		return cl.DescribeEvents(ctx, &awsrds.DescribeEventsInput{
			SourceIdentifier: aws.String(a.SourceIdentifier),
			SourceType:       validSourceTypes[a.SourceType],
			Duration:         aws.Int32(durationMinutes),
			MaxRecords:       aws.Int32(maxEventRecords),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "RDS DescribeEvents failed")
	}
	out := res.(*awsrds.DescribeEventsOutput)

	events := make([]eventInfo, 0, len(out.Events))
	for _, e := range out.Events {
		ev := eventInfo{
			Message:    tools.ScrubRedact(aws.ToString(e.Message)),
			Categories: e.EventCategories,
			SourceType: string(e.SourceType),
		}
		if e.Date != nil {
			ev.Date = e.Date.UTC().Format(dateFormat)
		}
		events = append(events, ev)
	}

	data, byteTruncated := tools.TruncateForModel(events, deps.Limits.MaxToolBytes)
	// A returned Marker means more events exist beyond this single bounded page;
	// surface that so the model does not treat the result as exhaustive.
	morePages := out.Marker != nil
	truncated := byteTruncated || morePages

	summary := fmt.Sprintf("RDS %s %q: %d event(s) in the last %d minute(s)",
		a.SourceType, tools.ScrubRedact(a.SourceIdentifier), len(events), durationMinutes)
	if byteTruncated {
		summary += " (output truncated to byte limit)"
	}
	if morePages {
		summary += " (more events exist beyond the page cap; narrow duration_minutes)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"rds_describe_instance", "rds_describe_pending_maintenance"},
	}, nil
}
