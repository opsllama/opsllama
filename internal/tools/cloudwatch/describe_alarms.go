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

package cloudwatch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	defaultAlarmRecords = 50
	maxAlarmRecords     = 100
	maxAlarmPrefixLen   = 255
)

// validAlarmStates is the set of allowed state_value filters.
var validAlarmStates = map[string]bool{
	"OK": true, "ALARM": true, "INSUFFICIENT_DATA": true,
}

// DescribeAlarmsArgs holds the arguments for cloudwatch_describe_alarms.
type DescribeAlarmsArgs struct {
	AlarmNamePrefix string `json:"alarm_name_prefix,omitempty"`
	StateValue      string `json:"state_value,omitempty"`
	MaxRecords      int32  `json:"max_records,omitempty"`
}

// DescribeAlarmsTool implements cloudwatch_describe_alarms.
type DescribeAlarmsTool struct{}

// Name returns the tool identifier.
func (DescribeAlarmsTool) Name() string { return "cloudwatch_describe_alarms" }

// Description returns a short summary for the model.
func (DescribeAlarmsTool) Description() string {
	return "List current CloudWatch metric alarm states (OK / ALARM / INSUFFICIENT_DATA) with state reason and last state-change time. Optionally filter by alarm name prefix or state. Read-only. Requires --enable-cloudwatch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeAlarmsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"alarm_name_prefix":{"type":"string","description":"Optional alarm name prefix filter","maxLength":255},
			"state_value":{"type":"string","description":"Optional state filter","enum":["OK","ALARM","INSUFFICIENT_DATA"]},
			"max_records":{"type":"integer","description":"Maximum alarms to return (default 50, max 100)","minimum":1,"maximum":100}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeAlarmsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeAlarmsArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
		}
	}
	a.AlarmNamePrefix = strings.TrimSpace(a.AlarmNamePrefix)
	a.StateValue = strings.TrimSpace(a.StateValue)
	if len(a.AlarmNamePrefix) > maxAlarmPrefixLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("alarm_name_prefix must be ≤%d characters", maxAlarmPrefixLen)}
	}
	if a.StateValue != "" && !validAlarmStates[a.StateValue] {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "state_value must be OK, ALARM, or INSUFFICIENT_DATA"}
	}
	if a.MaxRecords < 0 || a.MaxRecords > maxAlarmRecords {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("max_records must be between 1 and %d", maxAlarmRecords)}
	}
	if a.MaxRecords == 0 {
		a.MaxRecords = defaultAlarmRecords
	}
	return a, nil
}

type alarmState struct {
	Name               string `json:"name"`
	State              string `json:"state"`
	Reason             string `json:"reason,omitempty"`
	StateUpdated       string `json:"state_updated,omitempty"`
	Namespace          string `json:"namespace,omitempty"`
	MetricName         string `json:"metric_name,omitempty"`
	ComparisonOperator string `json:"comparison_operator,omitempty"`
	Threshold          string `json:"threshold,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeAlarmsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cw, env := requireCloudWatch(deps, "cloudwatch_describe_alarms")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeAlarmsArgs)

	input := &cloudwatch.DescribeAlarmsInput{
		AlarmTypes: []cwtypes.AlarmType{cwtypes.AlarmTypeMetricAlarm},
		MaxRecords: aws.Int32(a.MaxRecords),
	}
	if a.AlarmNamePrefix != "" {
		input.AlarmNamePrefix = aws.String(a.AlarmNamePrefix)
	}
	if a.StateValue != "" {
		input.StateValue = cwtypes.StateValue(a.StateValue)
	}

	res, err := withCloudWatchBreaker(deps, func() (any, error) {
		return cw.DescribeAlarms(ctx, input)
	})
	if err != nil {
		return tools.MapExecutionError(err, "CloudWatch DescribeAlarms failed")
	}
	out := res.(*cloudwatch.DescribeAlarmsOutput)

	alarms := make([]alarmState, 0, len(out.MetricAlarms))
	for _, m := range out.MetricAlarms {
		s := alarmState{
			Name:               tools.ScrubRedact(aws.ToString(m.AlarmName)),
			State:              string(m.StateValue),
			Reason:             tools.ScrubRedact(aws.ToString(m.StateReason)),
			Namespace:          tools.ScrubRedact(aws.ToString(m.Namespace)),
			MetricName:         tools.ScrubRedact(aws.ToString(m.MetricName)),
			ComparisonOperator: string(m.ComparisonOperator),
		}
		if m.StateUpdatedTimestamp != nil {
			s.StateUpdated = m.StateUpdatedTimestamp.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		if m.Threshold != nil {
			s.Threshold = fmt.Sprintf("%g", *m.Threshold)
		}
		alarms = append(alarms, s)
	}

	var data json.RawMessage
	var byteTruncated bool
	if raw, err := json.Marshal(alarms); err != nil {
		data, byteTruncated = tools.TruncateForModel(alarms, deps.Limits.MaxToolBytes)
	} else {
		data, byteTruncated = tools.TruncateRawForModel(raw, deps.Limits.MaxToolBytes)
	}
	// AWS returns a NextToken when more alarms exist beyond this single page;
	// we intentionally read only one bounded page, so surface that as truncation
	// rather than letting the model treat the result as exhaustive.
	morePages := out.NextToken != nil
	truncated := byteTruncated || morePages

	summary := fmt.Sprintf("Found %d metric alarm(s)", len(alarms))
	if a.StateValue != "" {
		summary += " in state " + a.StateValue
	}
	if byteTruncated {
		summary += " (output truncated to byte limit)"
	}
	if morePages {
		summary += " (more alarms exist beyond the page cap; narrow alarm_name_prefix or state_value)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"cloudwatch_get_metric", "cloudwatch_logs_query"},
	}, nil
}
