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

package sqs_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/tools"
	sqstools "github.com/opsllama/opsllama/internal/tools/sqs"
)

// metricTools returns the two CloudWatch-backed metric tools for table tests.
func metricTools() []tools.Tool {
	return []tools.Tool{
		sqstools.GetAgeOfOldestMessageTool{},
		sqstools.GetThroughputMetricsTool{},
	}
}

func TestMetricTools_InvalidJSON(t *testing.T) {
	for _, tool := range metricTools() {
		_, env := tool.Validate(json.RawMessage(`{`))
		require.NotNil(t, env, tool.Name())
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome, tool.Name())
	}
}

func TestMetricTools_BadPeriod(t *testing.T) {
	for _, tool := range metricTools() {
		_, env := tool.Validate(json.RawMessage(`{"queue_name":"orders","period":17}`))
		require.NotNil(t, env, tool.Name())
	}
}

func TestMetricTools_WindowValidation(t *testing.T) {
	cw := &fakeCW{getOut: metricOut("age")}
	tool := sqstools.GetAgeOfOldestMessageTool{}

	cases := []string{
		`{"queue_url":"` + testQueueURL + `","end_time":"nope"}`,
		`{"queue_url":"` + testQueueURL + `","start_time":"nope"}`,
		`{"queue_url":"` + testQueueURL + `","start_time":"2026-05-31T13:00:00Z","end_time":"2026-05-31T12:00:00Z"}`,
		`{"queue_url":"` + testQueueURL + `","start_time":"2026-01-01T00:00:00Z","end_time":"2026-03-01T00:00:00Z"}`,
	}
	for _, raw := range cases {
		args, env := tool.Validate(json.RawMessage(raw))
		require.Nil(t, env, raw)
		got, err := tool.Execute(context.Background(), args, deps(&fakeSQS{}, cw))
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeInvalidArgs, got.Outcome, raw)
	}
}

func TestMetricTools_DatapointCap(t *testing.T) {
	// 7d window at 60s period => 10080 datapoints, exceeding the 1440 cap.
	raw := `{"queue_url":"` + testQueueURL + `","period":60,"start_time":"2026-05-01T00:00:00Z","end_time":"2026-05-08T00:00:00Z"}`
	tool := sqstools.GetThroughputMetricsTool{}
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)
	got, err := tool.Execute(context.Background(), args, deps(&fakeSQS{}, &fakeCW{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, got.Outcome)
}

func TestMetricTools_GetQueueUrlError(t *testing.T) {
	sqs := &fakeSQS{urlErr: errors.New("queue not found")}
	for _, tool := range metricTools() {
		args, env := tool.Validate(json.RawMessage(`{"queue_name":"missing"}`))
		require.Nil(t, env)
		got, err := tool.Execute(context.Background(), args, deps(sqs, &fakeCW{}))
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, got.Outcome, tool.Name())
		require.True(t, got.Retryable, tool.Name())
	}
}

func TestMetricTools_GetMetricDataError(t *testing.T) {
	sqs := &fakeSQS{}
	cw := &fakeCW{getErr: errors.New("throttled")}
	for _, tool := range metricTools() {
		args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
		got, err := tool.Execute(context.Background(), args, deps(sqs, cw))
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, got.Outcome, tool.Name())
		require.True(t, got.Retryable, tool.Name())
	}
}

func TestMetricTools_NoSQSClient(t *testing.T) {
	for _, tool := range metricTools() {
		args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
		got, err := tool.Execute(context.Background(), args, tools.Deps{})
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, got.Outcome, tool.Name())
	}
}

func TestQueueURLWithoutName_Invalid(t *testing.T) {
	// queue_url with no path segment is rejected at resolve time.
	tool := sqstools.GetQueueDepthTool{}
	args, env := tool.Validate(json.RawMessage(`{"queue_url":"malformed-no-slash"}`))
	require.Nil(t, env)
	got, err := tool.Execute(context.Background(), args, deps(&fakeSQS{}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, got.Outcome)
}

func TestDescribeDLQ_InvalidJSON(t *testing.T) {
	tool := sqstools.DescribeDLQTool{}
	_, env := tool.Validate(json.RawMessage(`{bad`))
	require.NotNil(t, env)
}

func TestDescribeDLQ_GetQueueUrlError(t *testing.T) {
	sqs := &fakeSQS{urlErr: errors.New("nope")}
	tool := sqstools.DescribeDLQTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_name":"missing"}`))
	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, got.Outcome)
	require.True(t, got.Retryable)
}

func TestDescribeDLQ_AttributesError(t *testing.T) {
	sqs := &fakeSQS{attrsErr: errors.New("boom")}
	tool := sqstools.DescribeDLQTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, got.Outcome)
	require.True(t, got.Retryable)
}

func TestDescribeDLQ_ListSourcesError(t *testing.T) {
	sqs := &fakeSQS{
		attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{"ApproximateNumberOfMessages": "0"}},
		dlqErr:   errors.New("denied"),
	}
	tool := sqstools.DescribeDLQTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, got.Outcome)
	require.True(t, got.Retryable)
}

func TestDescribeDLQ_EmptyDLQ(t *testing.T) {
	sqs := &fakeSQS{
		attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{"ApproximateNumberOfMessages": "0"}},
		dlqOut: &awssqs.ListDeadLetterSourceQueuesOutput{
			QueueUrls: []string{"https://sqs.us-east-1.amazonaws.com/123456789012/orders"},
			NextToken: aws.String("more"),
		},
	}
	tool := sqstools.DescribeDLQTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"https://sqs.us-east-1.amazonaws.com/123456789012/orders-dlq"}`))
	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, got.Outcome)
	require.True(t, got.Truncated, "NextToken should mark truncation")
	require.Contains(t, got.Summary, "empty")
}
