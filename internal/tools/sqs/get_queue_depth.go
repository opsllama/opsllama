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

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// GetQueueDepthArgs holds the arguments for sqs_get_queue_depth.
type GetQueueDepthArgs struct {
	QueueURL  string `json:"queue_url,omitempty"`
	QueueName string `json:"queue_name,omitempty"`
}

// GetQueueDepthTool implements sqs_get_queue_depth.
type GetQueueDepthTool struct{}

// Name returns the tool identifier.
func (GetQueueDepthTool) Name() string { return "sqs_get_queue_depth" }

// Description returns a short summary for the model.
func (GetQueueDepthTool) Description() string {
	return "Read the current depth of an SQS queue via GetQueueAttributes: visible messages (ApproximateNumberOfMessages), in-flight messages (NotVisible), and delayed messages (Delayed). Identify the queue by queue_url or queue_name. Read-only; never receives or deletes messages. Requires --enable-sqs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetQueueDepthTool) Schema() json.RawMessage {
	return json.RawMessage(queueSelectorSchema)
}

// Validate parses and validates raw JSON arguments.
func (GetQueueDepthTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetQueueDepthArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
		}
	}
	url, name, env := validateQueueArgs(a.QueueURL, a.QueueName)
	if env != nil {
		return nil, env
	}
	return GetQueueDepthArgs{QueueURL: url, QueueName: name}, nil
}

type queueDepth struct {
	Queue      string `json:"queue"`
	QueueURL   string `json:"queue_url"`
	Visible    int64  `json:"visible"`
	InFlight   int64  `json:"in_flight"`
	Delayed    int64  `json:"delayed"`
	TotalDepth int64  `json:"total_depth"`
}

// Execute runs the tool and returns an envelope.
func (GetQueueDepthTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireSQS(deps, "sqs_get_queue_depth")
	if env != nil {
		return *env, nil
	}
	a := args.(GetQueueDepthArgs)

	ref, qenv, err := resolveQueue(ctx, deps, client, a.QueueURL, a.QueueName)
	if qenv != nil {
		return *qenv, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, "SQS GetQueueUrl failed")
	}

	res, err := withSQSBreaker(deps, func() (any, error) {
		return client.GetQueueAttributes(ctx, &awssqs.GetQueueAttributesInput{
			QueueUrl: aws.String(ref.URL),
			AttributeNames: []sqstypes.QueueAttributeName{
				sqstypes.QueueAttributeNameApproximateNumberOfMessages,
				sqstypes.QueueAttributeNameApproximateNumberOfMessagesNotVisible,
				sqstypes.QueueAttributeNameApproximateNumberOfMessagesDelayed,
			},
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "SQS GetQueueAttributes failed")
	}
	out := res.(*awssqs.GetQueueAttributesOutput)

	visible := attrInt(out.Attributes, string(sqstypes.QueueAttributeNameApproximateNumberOfMessages))
	inFlight := attrInt(out.Attributes, string(sqstypes.QueueAttributeNameApproximateNumberOfMessagesNotVisible))
	delayed := attrInt(out.Attributes, string(sqstypes.QueueAttributeNameApproximateNumberOfMessagesDelayed))

	depth := queueDepth{
		Queue:      tools.ScrubRedact(ref.Name),
		QueueURL:   tools.ScrubRedact(ref.URL),
		Visible:    visible,
		InFlight:   inFlight,
		Delayed:    delayed,
		TotalDepth: visible + inFlight + delayed,
	}

	data, truncated := tools.TruncateForModel(depth, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Queue %q: %d visible, %d in-flight, %d delayed", ref.Name, visible, inFlight, delayed)
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"sqs_get_age_of_oldest_message", "sqs_get_throughput_metrics", "sqs_describe_dlq"},
	}, nil
}

// attrInt parses a numeric SQS attribute, returning 0 when absent or unparseable.
func attrInt(attrs map[string]string, key string) int64 {
	v, ok := attrs[key]
	if !ok {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
