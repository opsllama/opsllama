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

// throughput metric names: counts of messages sent, received, and deleted.
const (
	sentMetric     = "NumberOfMessagesSent"
	receivedMetric = "NumberOfMessagesReceived"
	deletedMetric  = "NumberOfMessagesDeleted"
)

// GetThroughputMetricsArgs holds the arguments for sqs_get_throughput_metrics.
type GetThroughputMetricsArgs struct {
	QueueURL  string `json:"queue_url,omitempty"`
	QueueName string `json:"queue_name,omitempty"`
	Period    int32  `json:"period,omitempty"`
	StartTime string `json:"start_time,omitempty"`
	EndTime   string `json:"end_time,omitempty"`
}

// GetThroughputMetricsTool implements sqs_get_throughput_metrics.
type GetThroughputMetricsTool struct{}

// Name returns the tool identifier.
func (GetThroughputMetricsTool) Name() string { return "sqs_get_throughput_metrics" }

// Description returns a short summary for the model.
func (GetThroughputMetricsTool) Description() string {
	return "Read CloudWatch throughput metrics (Sum) for an SQS queue: NumberOfMessagesSent, NumberOfMessagesReceived, and NumberOfMessagesDeleted per period. Identify the queue by queue_url or queue_name. Time range defaults to the last 1h, hard-capped at 7d. Read-only. Requires --enable-sqs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetThroughputMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(metricSelectorSchema)
}

// Validate parses and validates raw JSON arguments.
func (GetThroughputMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetThroughputMetricsArgs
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
	return GetThroughputMetricsArgs{QueueURL: url, QueueName: name, Period: period, StartTime: a.StartTime, EndTime: a.EndTime}, nil
}

type throughputResult struct {
	Queue         string        `json:"queue"`
	QueueURL      string        `json:"queue_url"`
	PeriodSeconds int32         `json:"period_seconds"`
	Sent          []metricPoint `json:"sent"`
	Received      []metricPoint `json:"received"`
	Deleted       []metricPoint `json:"deleted"`
	TotalSent     string        `json:"total_sent"`
	TotalReceived string        `json:"total_received"`
	TotalDeleted  string        `json:"total_deleted"`
}

// Execute runs the tool and returns an envelope.
func (GetThroughputMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireSQS(deps, "sqs_get_throughput_metrics")
	if env != nil {
		return *env, nil
	}
	cw, cenv := requireCloudWatch(deps, "sqs_get_throughput_metrics")
	if cenv != nil {
		return *cenv, nil
	}
	a := args.(GetThroughputMetricsArgs)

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

	series := []metricSeries{
		{id: "sent", metric: sentMetric, stat: "Sum"},
		{id: "received", metric: receivedMetric, stat: "Sum"},
		{id: "deleted", metric: deletedMetric, stat: "Sum"},
	}
	byID, err := fetchQueueMetrics(ctx, deps, cw, ref.Name, series, a.Period, start, end)
	if err != nil {
		return tools.MapExecutionError(err, "CloudWatch GetMetricData failed")
	}

	result := throughputResult{
		Queue:         tools.ScrubRedact(ref.Name),
		QueueURL:      tools.ScrubRedact(ref.URL),
		PeriodSeconds: a.Period,
		Sent:          byID["sent"],
		Received:      byID["received"],
		Deleted:       byID["deleted"],
		TotalSent:     sumValues(byID["sent"]),
		TotalReceived: sumValues(byID["received"]),
		TotalDeleted:  sumValues(byID["deleted"]),
	}

	data, truncated := tools.TruncateForModel(result, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Queue %q over %s: sent %s, received %s, deleted %s",
		ref.Name, end.Sub(start).String(), result.TotalSent, result.TotalReceived, result.TotalDeleted)
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"sqs_get_queue_depth", "sqs_get_age_of_oldest_message", "sqs_describe_dlq"},
	}, nil
}

// sumValues totals the datapoint values, returning the result as a string.
func sumValues(pts []metricPoint) string {
	total := 0.0
	for _, p := range pts {
		v, err := strconv.ParseFloat(p.Value, 64)
		if err != nil {
			continue
		}
		total += v
	}
	return strconv.FormatFloat(total, 'f', -1, 64)
}
