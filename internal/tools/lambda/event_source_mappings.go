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

package lambda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// DescribeEventSourceMappingsArgs holds the arguments for lambda_describe_event_source_mappings.
type DescribeEventSourceMappingsArgs struct {
	FunctionName string `json:"function_name"`
}

// DescribeEventSourceMappingsTool implements lambda_describe_event_source_mappings.
type DescribeEventSourceMappingsTool struct{}

// Name returns the tool identifier.
func (DescribeEventSourceMappingsTool) Name() string { return "lambda_describe_event_source_mappings" }

// Description returns a short summary for the model.
func (DescribeEventSourceMappingsTool) Description() string {
	return "List and describe the event source mappings (poll-based triggers like SQS, Kinesis, DynamoDB streams) for a Lambda function. Read-only. Requires --enable-lambda."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeEventSourceMappingsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"function_name":{"type":"string","description":"The name of the Lambda function, version ARN, or alias ARN (e.g. 'my-function' or 'arn:aws:lambda:us-east-1:123456789012:function:my-function:prod')","minLength":1,"maxLength":140}
		},
		"required":["function_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeEventSourceMappingsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeEventSourceMappingsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.FunctionName = strings.TrimSpace(a.FunctionName)
	if a.FunctionName == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "function_name is required"}
	}
	if len(a.FunctionName) > maxFunctionNameLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("function_name must be ≤%d characters", maxFunctionNameLen)}
	}
	return a, nil
}

// EventSourceMappingDetails describes a single event source mapping.
type EventSourceMappingDetails struct {
	UUID                 string `json:"uuid,omitempty"`
	State                string `json:"state,omitempty"`
	BatchSize            *int32 `json:"batch_size,omitempty"`
	LastProcessingResult string `json:"last_processing_result,omitempty"`
	EventSourceArn       string `json:"event_source_arn,omitempty"`
	LastModified         string `json:"last_modified,omitempty"`
	FunctionArn          string `json:"function_arn,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeEventSourceMappingsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireLambda(deps, "lambda_describe_event_source_mappings")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeEventSourceMappingsArgs)

	res, err := withLambdaBreaker(deps, func() (any, error) {
		return client.ListEventSourceMappings(ctx, &lambda.ListEventSourceMappingsInput{
			FunctionName: aws.String(a.FunctionName),
		})
	})
	if err != nil {
		var notFound *types.ResourceNotFoundException
		if errors.As(err, &notFound) {
			return *notFoundEnvelope(a.FunctionName), nil
		}
		return tools.MapExecutionError(err, "lambda_describe_event_source_mappings failed")
	}

	out := res.(*lambda.ListEventSourceMappingsOutput)

	mappings := make([]EventSourceMappingDetails, 0, len(out.EventSourceMappings))
	hasSQSSource := false
	hasDynamoSource := false

	for _, m := range out.EventSourceMappings {
		details := EventSourceMappingDetails{
			UUID:                 aws.ToString(m.UUID),
			State:                aws.ToString(m.State),
			BatchSize:            m.BatchSize,
			LastProcessingResult: aws.ToString(m.LastProcessingResult),
			EventSourceArn:       aws.ToString(m.EventSourceArn),
			FunctionArn:          aws.ToString(m.FunctionArn),
		}
		if m.LastModified != nil {
			details.LastModified = m.LastModified.String()
		}
		mappings = append(mappings, details)

		srcArn := strings.ToLower(aws.ToString(m.EventSourceArn))
		if strings.Contains(srcArn, ":sqs:") {
			hasSQSSource = true
		} else if strings.Contains(srcArn, ":dynamodb:") {
			hasDynamoSource = true
		}
	}

	nextTools := []string{"lambda_get_function", "lambda_get_invocation_metrics", "lambda_query_error_logs"}
	if hasSQSSource {
		nextTools = append(nextTools, "sqs_get_queue_depth", "sqs_get_age_of_oldest_message", "sqs_get_throughput_metrics", "sqs_describe_dlq")
	}
	if hasDynamoSource {
		nextTools = append(nextTools, "dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_capacity_metrics", "dynamodb_get_latency_metrics")
	}

	data, truncated := tools.TruncateForModel(mappings, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Described %d event source mapping(s) for Lambda function %q",
		len(mappings), tools.ScrubRedact(a.FunctionName))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: nextTools,
	}, nil
}
