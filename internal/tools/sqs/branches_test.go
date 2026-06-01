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
	"strings"
	"testing"

	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
	sqstools "github.com/devops-thiago/opsllama/internal/tools/sqs"
)

// depsTiny wires real clients with a 1-byte output cap to force the truncation
// branch in every tool's Execute, and with no breakers to exercise the direct
// (no-breaker) fallback in withSQSBreaker / withCloudWatchBreaker.
func depsTiny(sqs clients.SQSAPI, cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS:    &clients.AWSClients{SQS: sqs, CloudWatch: cw},
		Limits: tools.Limits{MaxToolBytes: 1},
	}
}

func TestGetQueueDepth_Truncated_NoBreaker(t *testing.T) {
	sqs := &fakeSQS{attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{
		"ApproximateNumberOfMessages": "5",
	}}}
	tool := sqstools.GetQueueDepthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, depsTiny(sqs, nil))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, got.Outcome)
	assert.True(t, got.Truncated)
	assert.Contains(t, got.Summary, "truncated")
}

func TestGetAgeOfOldest_Truncated_NoBreaker(t *testing.T) {
	cw := &fakeCW{getOut: metricOut("age", 10, 20)}
	tool := sqstools.GetAgeOfOldestMessageTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, depsTiny(&fakeSQS{}, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, got.Outcome)
	assert.True(t, got.Truncated)
}

func TestGetThroughput_Truncated_NoBreaker(t *testing.T) {
	cw := &fakeCW{getOut: metricOut("sent", 1, 2)}
	tool := sqstools.GetThroughputMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, depsTiny(&fakeSQS{}, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, got.Outcome)
	assert.True(t, got.Truncated)
}

func TestDescribeDLQ_Truncated_NoBreaker(t *testing.T) {
	sqs := &fakeSQS{
		attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{"ApproximateNumberOfMessages": "0"}},
		dlqOut:   &awssqs.ListDeadLetterSourceQueuesOutput{},
	}
	tool := sqstools.DescribeDLQTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, depsTiny(sqs, nil))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, got.Outcome)
	assert.True(t, got.Truncated)
	assert.Contains(t, got.Summary, "truncated")
}

// DLQ source queue whose RedrivePolicy omits maxReceiveCount exercises the
// maxReceiveLabel default branch and the policy-without-count parse path.
func TestDescribeDLQ_RedrivePolicyNoMaxReceive(t *testing.T) {
	rp := `{"deadLetterTargetArn":"arn:aws:sqs:us-east-1:123456789012:orders-dlq"}`
	sqs := &fakeSQS{
		attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{
			"ApproximateNumberOfMessages": "1",
			"RedrivePolicy":               rp,
		}},
		dlqOut: &awssqs.ListDeadLetterSourceQueuesOutput{},
	}
	tool := sqstools.DescribeDLQTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, got.Outcome)
	assert.Contains(t, got.Summary, "the configured number of")
}

// Non-numeric SQS attributes exercise the attrInt parse-failure branch.
func TestGetQueueDepth_NonNumericAttrs(t *testing.T) {
	sqs := &fakeSQS{attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{
		"ApproximateNumberOfMessages": "not-a-number",
	}}}
	tool := sqstools.GetQueueDepthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, got.Outcome)

	var d struct {
		Visible int64 `json:"visible"`
	}
	require.NoError(t, json.Unmarshal(got.Data, &d))
	assert.Equal(t, int64(0), d.Visible)
}

// Age with only unparseable datapoints exercises maxValue's continue + not-found
// branches (max_age_seconds stays "0").
func TestGetAgeOfOldest_AllUnparseable(t *testing.T) {
	cw := &fakeCW{getOut: metricOut("age")} // no datapoints
	tool := sqstools.GetAgeOfOldestMessageTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, deps(&fakeSQS{}, cw))
	require.NoError(t, err)
	var r struct {
		MaxAgeSeconds string `json:"max_age_seconds"`
	}
	require.NoError(t, json.Unmarshal(got.Data, &r))
	assert.Equal(t, "0", r.MaxAgeSeconds)
	assert.Contains(t, got.Summary, "0s")
}

func TestGetQueueDepth_InvalidJSON(t *testing.T) {
	tool := sqstools.GetQueueDepthTool{}
	_, env := tool.Validate(json.RawMessage(`{bad`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// Over-length queue identifiers exercise validateQueueArgs's length guard.
func TestValidateQueueArgs_TooLong(t *testing.T) {
	long := strings.Repeat("x", 1100)
	tool := sqstools.GetQueueDepthTool{}
	raw, err := json.Marshal(map[string]string{"queue_name": long})
	require.NoError(t, err)
	_, env := tool.Validate(raw)
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}
