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

package elasticache

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"

	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

const (
	defaultEventRecords = 50
	maxEventRecords     = 100
)

// validSourceTypes is the set of ElastiCache event source-type filters this
// tool accepts. Restricting the set keeps the schema closed and the IAM surface
// predictable.
var validSourceTypes = map[string]ectypes.SourceType{
	"cache-cluster":     ectypes.SourceTypeCacheCluster,
	"replication-group": ectypes.SourceTypeReplicationGroup,
}

// DescribeEventsArgs holds the arguments for elasticache_describe_events.
type DescribeEventsArgs struct {
	SourceIdentifier string `json:"source_identifier,omitempty"`
	SourceType       string `json:"source_type,omitempty"`
	StartTime        string `json:"start_time,omitempty"`
	EndTime          string `json:"end_time,omitempty"`
	MaxRecords       int32  `json:"max_records,omitempty"`
}

// DescribeEventsTool implements elasticache_describe_events.
type DescribeEventsTool struct{}

// Name returns the tool identifier.
func (DescribeEventsTool) Name() string { return "elasticache_describe_events" }

// Description returns a short summary for the model.
func (DescribeEventsTool) Description() string {
	return "List recent ElastiCache events (failovers, node replacements, scaling, maintenance) with timestamps. Optionally filter by source identifier/type and time window. Time range defaults to the last 1h and is hard-capped at 7d. Read-only. Requires --enable-elasticache."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeEventsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"source_identifier":{"type":"string","description":"Optional source ID filter, e.g. a cache cluster or replication group ID","maxLength":256},
			"source_type":{"type":"string","description":"Optional source type filter","enum":["cache-cluster","replication-group"]},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"max_records":{"type":"integer","description":"Maximum events to return (0 or omitted uses the default of 50; max 100)","minimum":0,"maximum":100}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeEventsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeEventsArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
		}
	}
	a.SourceIdentifier = strings.TrimSpace(a.SourceIdentifier)
	a.SourceType = strings.TrimSpace(a.SourceType)
	if len(a.SourceIdentifier) > maxClusterIDLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("source_identifier must be ≤%d characters", maxClusterIDLen)}
	}
	if a.SourceType != "" {
		if _, ok := validSourceTypes[a.SourceType]; !ok {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "source_type must be cache-cluster or replication-group"}
		}
	}
	if a.MaxRecords < 0 || a.MaxRecords > maxEventRecords {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("max_records must be between 0 and %d (0 uses the default of %d)", maxEventRecords, defaultEventRecords)}
	}
	if a.MaxRecords == 0 {
		a.MaxRecords = defaultEventRecords
	}
	return a, nil
}

type eventInfo struct {
	Date             string `json:"date,omitempty"`
	Message          string `json:"message,omitempty"`
	SourceIdentifier string `json:"source_identifier,omitempty"`
	SourceType       string `json:"source_type,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeEventsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	ec, env := requireElastiCache(deps, "elasticache_describe_events")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeEventsArgs)

	start, end, wenv := cwtools.ResolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	input := &elasticache.DescribeEventsInput{
		StartTime:  aws.Time(start),
		EndTime:    aws.Time(end),
		MaxRecords: aws.Int32(a.MaxRecords),
	}
	if a.SourceIdentifier != "" {
		input.SourceIdentifier = aws.String(a.SourceIdentifier)
	}
	if a.SourceType != "" {
		input.SourceType = validSourceTypes[a.SourceType]
	}

	res, err := withElastiCacheBreaker(deps, func() (any, error) {
		return ec.DescribeEvents(ctx, input)
	})
	if err != nil {
		return tools.MapExecutionError(err, "ElastiCache DescribeEvents failed")
	}
	out := res.(*elasticache.DescribeEventsOutput)

	events := make([]eventInfo, 0, len(out.Events))
	for _, e := range out.Events {
		ei := eventInfo{
			Message:          tools.ScrubRedact(aws.ToString(e.Message)),
			SourceIdentifier: tools.ScrubRedact(aws.ToString(e.SourceIdentifier)),
			SourceType:       string(e.SourceType),
		}
		if e.Date != nil {
			ei.Date = e.Date.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		events = append(events, ei)
	}

	data, byteTruncated := tools.TruncateForModel(events, deps.Limits.MaxToolBytes)
	morePages := out.Marker != nil
	truncated := byteTruncated || morePages

	summary := fmt.Sprintf("Found %d ElastiCache event(s) over %s", len(events), end.Sub(start).String())
	if byteTruncated {
		summary += " (output truncated to byte limit)"
	}
	if morePages {
		summary += " (more events exist beyond the page cap; narrow the time range or source filters)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"elasticache_describe_cluster", "elasticache_get_capacity_metrics"},
	}, nil
}
