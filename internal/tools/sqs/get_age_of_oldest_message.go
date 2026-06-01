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

package sqs

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// metric name for the age of the oldest message in the queue (seconds).
const ageOfOldestMetric = "ApproximateAgeOfOldestMessage"

// GetAgeOfOldestMessageArgs holds the arguments for sqs_get_age_of_oldest_message.
type GetAgeOfOldestMessageArgs struct {
	QueueURL  string `json:"queue_url,omitempty"`
	QueueName string `json:"queue_name,omitempty"`
	Period    int32  `json:"period,omitempty"`
	StartTime string `json:"start_time,omitempty"`
	EndTime   string `json:"end_time,omitempty"`
}

// GetAgeOfOldestMessageTool implements sqs_get_age_of_oldest_message.
type GetAgeOfOldestMessageTool struct{}

// Name returns the tool identifier.
func (GetAgeOfOldestMessageTool) Name() string { return "sqs_get_age_of_oldest_message" }

// Description returns a short summary for the model.
func (GetAgeOfOldestMessageTool) Description() string {
	return "Read the CloudWatch ApproximateAgeOfOldestMessage (Maximum, in seconds) timeseries for an SQS queue — a backlog / stuck-consumer signal. Identify the queue by queue_url or queue_name. Time range defaults to the last 1h, hard-capped at 7d. Read-only. Requires --enable-sqs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetAgeOfOldestMessageTool) Schema() json.RawMessage {
	return json.RawMessage(metricSelectorSchema)
}

// Validate parses and validates raw JSON arguments.
func (GetAgeOfOldestMessageTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetAgeOfOldestMessageArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
		}
	}
	url, name, env := validateQueueArgs(a.QueueURL, a.QueueName)
	if env != nil {
		return nil, env
	}
	period, penv := validatePeriod(a.Period)
	if penv != nil {
		return nil, penv
	}
	return GetAgeOfOldestMessageArgs{QueueURL: url, QueueName: name, Period: period, StartTime: a.StartTime, EndTime: a.EndTime}, nil
}

type ageOfOldestResult struct {
	Queue         string        `json:"queue"`
	QueueURL      string        `json:"queue_url"`
	MaxAgeSeconds string        `json:"max_age_seconds"`
	Points        []metricPoint `json:"points"`
}

// Execute runs the tool and returns an envelope.
func (GetAgeOfOldestMessageTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireSQS(deps, "sqs_get_age_of_oldest_message")
	if env != nil {
		return *env, nil
	}
	cw, cenv := requireCloudWatch(deps, "sqs_get_age_of_oldest_message")
	if cenv != nil {
		return *cenv, nil
	}
	a := args.(GetAgeOfOldestMessageArgs)

	start, end, wenv := resolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}
	if denv := capDatapoints(start, end, a.Period); denv != nil {
		return *denv, nil
	}

	ref, qenv, err := resolveQueue(ctx, deps, client, a.QueueURL, a.QueueName)
	if qenv != nil {
		return *qenv, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, "SQS GetQueueUrl failed")
	}

	series := []metricSeries{{id: "age", metric: ageOfOldestMetric, stat: "Maximum"}}
	byID, err := fetchQueueMetrics(ctx, deps, cw, ref.Name, series, a.Period, start, end)
	if err != nil {
		return tools.MapExecutionError(err, "CloudWatch GetMetricData failed")
	}

	pts := byID["age"]
	result := ageOfOldestResult{
		Queue:         tools.ScrubRedact(ref.Name),
		QueueURL:      tools.ScrubRedact(ref.URL),
		MaxAgeSeconds: maxValue(pts),
		Points:        pts,
	}

	data, truncated := tools.TruncateForModel(result, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Queue %q age of oldest message: %s peak over %s across %d datapoint(s)",
		ref.Name, formatSecondsLabel(result.MaxAgeSeconds), end.Sub(start).String(), len(pts))
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"sqs_get_queue_depth", "sqs_get_throughput_metrics", "sqs_describe_dlq"},
	}, nil
}

// maxValue returns the largest datapoint value as a string, or "0" when empty.
func maxValue(pts []metricPoint) string {
	largest := 0.0
	found := false
	for _, p := range pts {
		v, err := strconv.ParseFloat(p.Value, 64)
		if err != nil {
			continue
		}
		if !found || v > largest {
			largest, found = v, true
		}
	}
	if !found {
		return "0"
	}
	return strconv.FormatFloat(largest, 'f', -1, 64)
}

// formatSecondsLabel renders a seconds string for the summary, appending "s".
func formatSecondsLabel(secs string) string {
	if secs == "" {
		return "0s"
	}
	return secs + "s"
}
