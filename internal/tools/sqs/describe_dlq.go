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

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// maxSourceQueues caps the number of redrive source queue URLs returned.
const maxSourceQueues = 100

// DescribeDLQArgs holds the arguments for sqs_describe_dlq.
type DescribeDLQArgs struct {
	QueueURL  string `json:"queue_url,omitempty"`
	QueueName string `json:"queue_name,omitempty"`
}

// DescribeDLQTool implements sqs_describe_dlq.
type DescribeDLQTool struct{}

// Name returns the tool identifier.
func (DescribeDLQTool) Name() string { return "sqs_describe_dlq" }

// Description returns a short summary for the model.
func (DescribeDLQTool) Description() string {
	return "Describe the dead-letter configuration of an SQS queue: its own RedrivePolicy (configured DLQ + maxReceiveCount), its current message depth, and — when the queue is itself a DLQ — the source queues that redrive into it (ListDeadLetterSourceQueues). Flags messages accumulating in a DLQ. Identify the queue by queue_url or queue_name. Read-only. Requires --enable-sqs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeDLQTool) Schema() json.RawMessage {
	return json.RawMessage(queueSelectorSchema)
}

// Validate parses and validates raw JSON arguments.
func (DescribeDLQTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeDLQArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
		}
	}
	url, name, env := validateQueueArgs(a.QueueURL, a.QueueName)
	if env != nil {
		return nil, env
	}
	return DescribeDLQArgs{QueueURL: url, QueueName: name}, nil
}

type configuredDLQ struct {
	TargetArn       string `json:"target_arn"`
	MaxReceiveCount string `json:"max_receive_count,omitempty"`
}

type dlqReport struct {
	Queue               string         `json:"queue"`
	QueueURL            string         `json:"queue_url"`
	QueueArn            string         `json:"queue_arn,omitempty"`
	MessageCount        int64          `json:"message_count"`
	IsDeadLetterQueue   bool           `json:"is_dead_letter_queue"`
	DLQAccumulating     bool           `json:"dlq_accumulating"`
	ConfiguredDLQ       *configuredDLQ `json:"configured_dlq,omitempty"`
	RedriveSourceQueues []string       `json:"redrive_source_queues,omitempty"`
	SourceQueuesTrunc   bool           `json:"source_queues_truncated,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeDLQTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireSQS(deps, "sqs_describe_dlq")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeDLQArgs)

	ref, qenv, err := resolveQueue(ctx, deps, client, a.QueueURL, a.QueueName)
	if qenv != nil {
		return *qenv, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, "SQS GetQueueUrl failed")
	}

	// 1. Read the queue's depth, ARN, and RedrivePolicy.
	attrRes, err := withSQSBreaker(deps, func() (any, error) {
		return client.GetQueueAttributes(ctx, &awssqs.GetQueueAttributesInput{
			QueueUrl: aws.String(ref.URL),
			AttributeNames: []sqstypes.QueueAttributeName{
				sqstypes.QueueAttributeNameApproximateNumberOfMessages,
				sqstypes.QueueAttributeNameQueueArn,
				sqstypes.QueueAttributeNameRedrivePolicy,
			},
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "SQS GetQueueAttributes failed")
	}
	attrs := attrRes.(*awssqs.GetQueueAttributesOutput).Attributes

	// 2. Find source queues that redrive INTO this queue (i.e. this queue is a DLQ).
	srcRes, err := withSQSBreaker(deps, func() (any, error) {
		return client.ListDeadLetterSourceQueues(ctx, &awssqs.ListDeadLetterSourceQueuesInput{
			QueueUrl:   aws.String(ref.URL),
			MaxResults: aws.Int32(maxSourceQueues),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "SQS ListDeadLetterSourceQueues failed")
	}
	srcOut := srcRes.(*awssqs.ListDeadLetterSourceQueuesOutput)

	depth := attrInt(attrs, string(sqstypes.QueueAttributeNameApproximateNumberOfMessages))
	sources := make([]string, 0, len(srcOut.QueueUrls))
	for _, u := range srcOut.QueueUrls {
		sources = append(sources, tools.ScrubRedact(u))
	}
	isDLQ := len(sources) > 0

	report := dlqReport{
		Queue:               tools.ScrubRedact(ref.Name),
		QueueURL:            tools.ScrubRedact(ref.URL),
		QueueArn:            tools.ScrubRedact(attrs[string(sqstypes.QueueAttributeNameQueueArn)]),
		MessageCount:        depth,
		IsDeadLetterQueue:   isDLQ,
		DLQAccumulating:     isDLQ && depth > 0,
		ConfiguredDLQ:       parseRedrivePolicy(attrs[string(sqstypes.QueueAttributeNameRedrivePolicy)]),
		RedriveSourceQueues: sources,
		SourceQueuesTrunc:   srcOut.NextToken != nil,
	}

	data, byteTruncated := tools.TruncateForModel(report, deps.Limits.MaxToolBytes)
	truncated := byteTruncated || report.SourceQueuesTrunc

	var summary string
	switch {
	case report.DLQAccumulating:
		summary = fmt.Sprintf("DLQ %q is accumulating: %d message(s) from %d source queue(s)", ref.Name, depth, len(sources))
	case isDLQ:
		summary = fmt.Sprintf("DLQ %q is empty; %d source queue(s) redrive into it", ref.Name, len(sources))
	case report.ConfiguredDLQ != nil:
		summary = fmt.Sprintf("Queue %q redrives to a DLQ after %s receive(s); %d message(s) in queue", ref.Name, maxReceiveLabel(report.ConfiguredDLQ), depth)
	default:
		summary = fmt.Sprintf("Queue %q has no dead-letter configuration and is not a DLQ", ref.Name)
	}
	if byteTruncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"sqs_get_queue_depth", "sqs_get_age_of_oldest_message", "sqs_get_throughput_metrics"},
	}, nil
}

// parseRedrivePolicy parses an SQS RedrivePolicy attribute JSON document. It
// returns nil when the attribute is empty or malformed (the queue has no DLQ
// configured). maxReceiveCount may appear as a number or string in the document.
func parseRedrivePolicy(raw string) *configuredDLQ {
	if raw == "" {
		return nil
	}
	var rp struct {
		DeadLetterTargetArn string `json:"deadLetterTargetArn"`
		MaxReceiveCount     any    `json:"maxReceiveCount"`
	}
	if err := json.Unmarshal([]byte(raw), &rp); err != nil || rp.DeadLetterTargetArn == "" {
		return nil
	}
	c := &configuredDLQ{TargetArn: tools.ScrubRedact(rp.DeadLetterTargetArn)}
	if rp.MaxReceiveCount != nil {
		c.MaxReceiveCount = fmt.Sprintf("%v", rp.MaxReceiveCount)
	}
	return c
}

// maxReceiveLabel renders the configured maxReceiveCount for a summary line.
func maxReceiveLabel(c *configuredDLQ) string {
	if c == nil || c.MaxReceiveCount == "" {
		return "the configured number of"
	}
	return c.MaxReceiveCount
}
