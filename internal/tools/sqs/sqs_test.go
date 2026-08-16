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
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	sqstools "github.com/devops-thiago/opsllama/internal/tools/sqs"
)

// ─── fakes ────────────────────────────────────────────────────────────────────

type fakeSQS struct {
	attrsOut  *awssqs.GetQueueAttributesOutput
	attrsErr  error
	urlOut    *awssqs.GetQueueUrlOutput
	urlErr    error
	dlqOut    *awssqs.ListDeadLetterSourceQueuesOutput
	dlqErr    error
	lastAttrs *awssqs.GetQueueAttributesInput
	lastURL   *awssqs.GetQueueUrlInput
	urlCalls  int
}

func (f *fakeSQS) GetQueueAttributes(_ context.Context, in *awssqs.GetQueueAttributesInput, _ ...func(*awssqs.Options)) (*awssqs.GetQueueAttributesOutput, error) {
	f.lastAttrs = in
	return f.attrsOut, f.attrsErr
}

//nolint:revive // method name must match the AWS SDK's GetQueueUrl to satisfy clients.SQSAPI
func (f *fakeSQS) GetQueueUrl(_ context.Context, in *awssqs.GetQueueUrlInput, _ ...func(*awssqs.Options)) (*awssqs.GetQueueUrlOutput, error) {
	f.lastURL = in
	f.urlCalls++
	return f.urlOut, f.urlErr
}

func (f *fakeSQS) ListDeadLetterSourceQueues(_ context.Context, _ *awssqs.ListDeadLetterSourceQueuesInput, _ ...func(*awssqs.Options)) (*awssqs.ListDeadLetterSourceQueuesOutput, error) {
	return f.dlqOut, f.dlqErr
}

type fakeCW struct {
	getOut    *cloudwatch.GetMetricDataOutput
	getErr    error
	lastGetIn *cloudwatch.GetMetricDataInput
}

func (f *fakeCW) GetMetricData(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	f.lastGetIn = in
	return f.getOut, f.getErr
}

func (f *fakeCW) DescribeAlarms(_ context.Context, _ *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return &cloudwatch.DescribeAlarmsOutput{}, nil
}

func deps(sqs clients.SQSAPI, cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{SQS: sqs, CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

const testQueueURL = "https://sqs.us-east-1.amazonaws.com/123456789012/orders"

// ─── get_queue_depth ────────────────────────────────────────────────────────

func TestGetQueueDepth_Validate(t *testing.T) {
	tool := sqstools.GetQueueDepthTool{}

	_, env := tool.Validate(json.RawMessage(`{}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	_, env = tool.Validate(json.RawMessage(`{"queue_url":"u","queue_name":"n"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	_, env = tool.Validate(json.RawMessage(`{"queue_name":"orders"}`))
	require.Nil(t, env)
}

func TestGetQueueDepth_ByURL_OK(t *testing.T) {
	sqs := &fakeSQS{attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{
		"ApproximateNumberOfMessages":           "42",
		"ApproximateNumberOfMessagesNotVisible": "3",
		"ApproximateNumberOfMessagesDelayed":    "1",
	}}}
	tool := sqstools.GetQueueDepthTool{}
	args, env := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	require.Nil(t, env)

	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, got.Outcome)
	require.Equal(t, 0, sqs.urlCalls, "queue_url path must not call GetQueueUrl")

	var d struct {
		Queue      string `json:"queue"`
		Visible    int64  `json:"visible"`
		InFlight   int64  `json:"in_flight"`
		Delayed    int64  `json:"delayed"`
		TotalDepth int64  `json:"total_depth"`
	}
	require.NoError(t, json.Unmarshal(got.Data, &d))
	require.Equal(t, "orders", d.Queue)
	require.Equal(t, int64(42), d.Visible)
	require.Equal(t, int64(3), d.InFlight)
	require.Equal(t, int64(1), d.Delayed)
	require.Equal(t, int64(46), d.TotalDepth)
}

func TestGetQueueDepth_ByName_ResolvesURL(t *testing.T) {
	sqs := &fakeSQS{
		urlOut:   &awssqs.GetQueueUrlOutput{QueueUrl: aws.String(testQueueURL)},
		attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{"ApproximateNumberOfMessages": "5"}},
	}
	tool := sqstools.GetQueueDepthTool{}
	args, env := tool.Validate(json.RawMessage(`{"queue_name":"orders"}`))
	require.Nil(t, env)

	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, got.Outcome)
	require.Equal(t, 1, sqs.urlCalls)
	require.NotNil(t, sqs.lastURL)
	require.Equal(t, "orders", aws.ToString(sqs.lastURL.QueueName))
	require.Equal(t, testQueueURL, aws.ToString(sqs.lastAttrs.QueueUrl))
}

func TestGetQueueDepth_NoClient(t *testing.T) {
	tool := sqstools.GetQueueDepthTool{}
	args, env := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	require.Nil(t, env)
	got, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, got.Outcome)
}

func TestGetQueueDepth_APIError(t *testing.T) {
	sqs := &fakeSQS{attrsErr: errors.New("boom")}
	tool := sqstools.GetQueueDepthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.NotEqual(t, tools.OutcomeOK, got.Outcome)
}

// ─── get_age_of_oldest_message ──────────────────────────────────────────────

func baseTime(i int) time.Time {
	return time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Minute)
}

func metricOut(id string, values ...float64) *cloudwatch.GetMetricDataOutput {
	r := cwtypes.MetricDataResult{Id: aws.String(id)}
	for i, v := range values {
		r.Timestamps = append(r.Timestamps, baseTime(i))
		r.Values = append(r.Values, v)
	}
	return &cloudwatch.GetMetricDataOutput{MetricDataResults: []cwtypes.MetricDataResult{r}}
}

func TestGetAgeOfOldest_OK(t *testing.T) {
	sqs := &fakeSQS{}
	cw := &fakeCW{getOut: metricOut("age", 10, 120, 95)}
	tool := sqstools.GetAgeOfOldestMessageTool{}
	args, env := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	require.Nil(t, env)

	got, err := tool.Execute(context.Background(), args, deps(sqs, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, got.Outcome)

	var r struct {
		MaxAgeSeconds string `json:"max_age_seconds"`
		Points        []struct {
			Value string `json:"value"`
		} `json:"points"`
	}
	require.NoError(t, json.Unmarshal(got.Data, &r))
	require.Equal(t, "120", r.MaxAgeSeconds)
	require.Len(t, r.Points, 3)

	// namespace/dimension wiring
	require.NotNil(t, cw.lastGetIn)
	q := cw.lastGetIn.MetricDataQueries[0]
	require.Equal(t, "AWS/SQS", aws.ToString(q.MetricStat.Metric.Namespace))
	require.Equal(t, "ApproximateAgeOfOldestMessage", aws.ToString(q.MetricStat.Metric.MetricName))
	require.Equal(t, "QueueName", aws.ToString(q.MetricStat.Metric.Dimensions[0].Name))
	require.Equal(t, "orders", aws.ToString(q.MetricStat.Metric.Dimensions[0].Value))
	require.Equal(t, int32(1440), aws.ToInt32(cw.lastGetIn.MaxDatapoints))
}

func TestGetAgeOfOldest_BadPeriod(t *testing.T) {
	tool := sqstools.GetAgeOfOldestMessageTool{}
	_, env := tool.Validate(json.RawMessage(`{"queue_name":"orders","period":45}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetAgeOfOldest_NoCloudWatch(t *testing.T) {
	sqs := &fakeSQS{}
	tool := sqstools.GetAgeOfOldestMessageTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, tools.Deps{AWS: &clients.AWSClients{SQS: sqs}, Limits: tools.Limits{MaxToolBytes: 1024}})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, got.Outcome)
}

// ─── get_throughput_metrics ─────────────────────────────────────────────────

func TestGetThroughput_OK(t *testing.T) {
	sqs := &fakeSQS{}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{MetricDataResults: []cwtypes.MetricDataResult{
		{Id: aws.String("sent"), Timestamps: []time.Time{baseTime(0), baseTime(1)}, Values: []float64{5, 7}},
		{Id: aws.String("received"), Timestamps: []time.Time{baseTime(0)}, Values: []float64{4}},
		{Id: aws.String("deleted"), Timestamps: []time.Time{baseTime(0)}, Values: []float64{3}},
	}}}
	tool := sqstools.GetThroughputMetricsTool{}
	args, env := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	require.Nil(t, env)

	got, err := tool.Execute(context.Background(), args, deps(sqs, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, got.Outcome)

	var r struct {
		TotalSent     string `json:"total_sent"`
		TotalReceived string `json:"total_received"`
		TotalDeleted  string `json:"total_deleted"`
		PeriodSeconds int32  `json:"period_seconds"`
	}
	require.NoError(t, json.Unmarshal(got.Data, &r))
	require.Equal(t, "12", r.TotalSent)
	require.Equal(t, "4", r.TotalReceived)
	require.Equal(t, "3", r.TotalDeleted)
	require.Equal(t, int32(300), r.PeriodSeconds)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 3)
	// MaxDatapoints is scaled by the query count (3 series * 1440) so no series
	// is silently truncated by the per-request cap.
	require.Equal(t, int32(3*1440), aws.ToInt32(cw.lastGetIn.MaxDatapoints))
}

// ─── describe_dlq ───────────────────────────────────────────────────────────

func TestDescribeDLQ_AccumulatingDLQ(t *testing.T) {
	sqs := &fakeSQS{
		attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{
			"ApproximateNumberOfMessages": "9",
			"QueueArn":                    "arn:aws:sqs:us-east-1:123456789012:orders-dlq",
		}},
		dlqOut: &awssqs.ListDeadLetterSourceQueuesOutput{QueueUrls: []string{
			"https://sqs.us-east-1.amazonaws.com/123456789012/orders",
		}},
	}
	tool := sqstools.DescribeDLQTool{}
	args, env := tool.Validate(json.RawMessage(`{"queue_name":"orders-dlq"}`))
	require.Nil(t, env)
	sqs.urlOut = &awssqs.GetQueueUrlOutput{QueueUrl: aws.String("https://sqs.us-east-1.amazonaws.com/123456789012/orders-dlq")}

	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, got.Outcome)

	var r struct {
		IsDeadLetterQueue   bool     `json:"is_dead_letter_queue"`
		DLQAccumulating     bool     `json:"dlq_accumulating"`
		MessageCount        int64    `json:"message_count"`
		RedriveSourceQueues []string `json:"redrive_source_queues"`
	}
	require.NoError(t, json.Unmarshal(got.Data, &r))
	require.True(t, r.IsDeadLetterQueue)
	require.True(t, r.DLQAccumulating)
	require.Equal(t, int64(9), r.MessageCount)
	require.Len(t, r.RedriveSourceQueues, 1)
	require.Contains(t, got.Summary, "accumulating")
}

func TestDescribeDLQ_SourceQueueWithRedrivePolicy(t *testing.T) {
	rp := `{"deadLetterTargetArn":"arn:aws:sqs:us-east-1:123456789012:orders-dlq","maxReceiveCount":5}`
	sqs := &fakeSQS{
		attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{
			"ApproximateNumberOfMessages": "2",
			"QueueArn":                    "arn:aws:sqs:us-east-1:123456789012:orders",
			"RedrivePolicy":               rp,
		}},
		dlqOut: &awssqs.ListDeadLetterSourceQueuesOutput{},
	}
	tool := sqstools.DescribeDLQTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))

	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, got.Outcome)

	var r struct {
		IsDeadLetterQueue bool `json:"is_dead_letter_queue"`
		ConfiguredDLQ     *struct {
			TargetArn       string `json:"target_arn"`
			MaxReceiveCount string `json:"max_receive_count"`
		} `json:"configured_dlq"`
	}
	require.NoError(t, json.Unmarshal(got.Data, &r))
	require.False(t, r.IsDeadLetterQueue)
	require.NotNil(t, r.ConfiguredDLQ)
	require.Equal(t, "5", r.ConfiguredDLQ.MaxReceiveCount)
	require.Contains(t, r.ConfiguredDLQ.TargetArn, "orders-dlq")
}

func TestDescribeDLQ_PlainQueue(t *testing.T) {
	sqs := &fakeSQS{
		attrsOut: &awssqs.GetQueueAttributesOutput{Attributes: map[string]string{"ApproximateNumberOfMessages": "0"}},
		dlqOut:   &awssqs.ListDeadLetterSourceQueuesOutput{},
	}
	tool := sqstools.DescribeDLQTool{}
	args, _ := tool.Validate(json.RawMessage(`{"queue_url":"` + testQueueURL + `"}`))
	got, err := tool.Execute(context.Background(), args, deps(sqs, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, got.Outcome)
	require.Contains(t, got.Summary, "no dead-letter configuration")
}

// ─── shared metadata ────────────────────────────────────────────────────────

func TestToolMetadata(t *testing.T) {
	all := []tools.Tool{
		sqstools.GetQueueDepthTool{},
		sqstools.GetAgeOfOldestMessageTool{},
		sqstools.GetThroughputMetricsTool{},
		sqstools.DescribeDLQTool{},
	}
	for _, tool := range all {
		require.NotEmpty(t, tool.Name())
		require.NotEmpty(t, tool.Description())
		var schema map[string]any
		require.NoError(t, json.Unmarshal(tool.Schema(), &schema), tool.Name())
		require.Equal(t, false, schema["additionalProperties"], tool.Name())
	}
}
