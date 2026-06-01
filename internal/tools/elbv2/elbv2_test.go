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

package elbv2_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbv2Types "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/elbv2"
)

// ─── fakes ────────────────────────────────────────────────────────────────────

type fakeELBv2 struct {
	describeOut *elasticloadbalancingv2.DescribeTargetHealthOutput
	describeErr error
	lastIn      *elasticloadbalancingv2.DescribeTargetHealthInput
}

func (f *fakeELBv2) DescribeTargetHealth(_ context.Context, in *elasticloadbalancingv2.DescribeTargetHealthInput, _ ...func(*elasticloadbalancingv2.Options)) (*elasticloadbalancingv2.DescribeTargetHealthOutput, error) {
	f.lastIn = in
	return f.describeOut, f.describeErr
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
	return nil, nil
}

func depsWithClients(elb clients.ELBv2Describer, cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{ELBv2: elb, CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

// ─── elbv2_describe_target_group_health ────────────────────────────

func TestDescribeTargetGroupHealth_Metadata(t *testing.T) {
	tool := elbv2.DescribeTargetGroupHealthTool{}
	assert.Equal(t, "elbv2_describe_target_group_health", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestDescribeTargetGroupHealth_Validate(t *testing.T) {
	tool := elbv2.DescribeTargetGroupHealthTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"target_group_arn":"arn:aws:elasticloadbalancing:us-west-2:123456789012:targetgroup/my-tg/123456"}`, true},
		{"bad json", `nope`, false},
		{"missing arn", `{}`, false},
		{"empty arn", `{"target_group_arn":"  "}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
				assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
			}
		})
	}
}

func TestDescribeTargetGroupHealth_Execute_NoClient(t *testing.T) {
	tool := elbv2.DescribeTargetGroupHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"target_group_arn":"arn:my-tg"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeTargetGroupHealth_Execute_OK(t *testing.T) {
	fake := &fakeELBv2{
		describeOut: &elasticloadbalancingv2.DescribeTargetHealthOutput{
			TargetHealthDescriptions: []elbv2Types.TargetHealthDescription{
				{
					Target: &elbv2Types.TargetDescription{
						Id:   aws.String("i-1234567890abcdef0"),
						Port: aws.Int32(80),
					},
					TargetHealth: &elbv2Types.TargetHealth{
						State:       elbv2Types.TargetHealthStateEnumHealthy,
						Reason:      "",
						Description: aws.String("Target is healthy"),
					},
				},
				{
					Target: &elbv2Types.TargetDescription{
						Id:   aws.String("i-0987654321fedcba0"),
						Port: aws.Int32(80),
					},
					TargetHealth: &elbv2Types.TargetHealth{
						State:       elbv2Types.TargetHealthStateEnumUnhealthy,
						Reason:      elbv2Types.TargetHealthReasonEnum("Target.FailedHealthChecks"),
						Description: aws.String("Target failed health checks"),
					},
				},
			},
		},
	}

	tool := elbv2.DescribeTargetGroupHealthTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"target_group_arn":"arn:my-tg"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "2 targets (1 unhealthy)")

	var res []elbv2.TargetHealthSummary
	require.NoError(t, json.Unmarshal(env.Data, &res))
	require.Len(t, res, 2)
	assert.Equal(t, "i-1234567890abcdef0", res[0].TargetID)
	assert.Equal(t, "healthy", res[0].State)
	assert.Equal(t, "unhealthy", res[1].State)
	assert.Equal(t, "Target.FailedHealthChecks", res[1].Reason)
}

func TestDescribeTargetGroupHealth_Execute_APIError(t *testing.T) {
	fake := &fakeELBv2{describeErr: errors.New("access denied")}
	tool := elbv2.DescribeTargetGroupHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"target_group_arn":"arn:my-tg"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.True(t, env.Retryable)
}

// ─── elbv2_get_5xx_metric ──────────────────────────────────────────

func TestGet5xxMetric_Metadata(t *testing.T) {
	tool := elbv2.Get5xxMetricTool{}
	assert.Equal(t, "elbv2_get_5xx_metric", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestGet5xxMetric_Validate(t *testing.T) {
	tool := elbv2.Get5xxMetricTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid LB only", `{"load_balancer":"app/my-alb/123"}`, true},
		{"valid LB + TG", `{"load_balancer":"app/my-alb/123","target_group":"targetgroup/my-tg/456"}`, true},
		{"missing load_balancer", `{"target_group":"targetgroup/my-tg/456"}`, false},
		{"bad period", `{"load_balancer":"app/my-alb/123","period":45}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
				assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
			}
		})
	}
}

func TestGet5xxMetric_Execute_OK(t *testing.T) {
	ts := time.Now().UTC()
	cw := &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("m1"),
					Label:      aws.String("HTTPCode_Target_5XX_Count"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{5},
				},
			},
		},
	}

	tool := elbv2.Get5xxMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"load_balancer":"app/my-alb/123"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "Retrieved 5xx metrics")

	var res []elbv2.MetricResult
	require.NoError(t, json.Unmarshal(env.Data, &res))
	require.Len(t, res, 2) // expects 2 results since we merge target 5xx and ELB 5xx
	assert.Equal(t, "m1", res[0].ID)
}

// ─── elbv2_get_latency_metric ──────────────────────────────────────

func TestGetLatencyMetric_Metadata(t *testing.T) {
	tool := elbv2.GetLatencyMetricTool{}
	assert.Equal(t, "elbv2_get_latency_metric", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestGetLatencyMetric_Execute_OK(t *testing.T) {
	ts := time.Now().UTC()
	cw := &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("m1"),
					Label:      aws.String("TargetResponseTime p95"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{0.12},
				},
			},
		},
	}

	tool := elbv2.GetLatencyMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"load_balancer":"app/my-alb/123"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "Retrieved latency metrics")
}

// ─── elbv2_get_connection_metrics ──────────────────────────────────

func TestGetConnectionMetrics_Metadata(t *testing.T) {
	tool := elbv2.GetConnectionMetricsTool{}
	assert.Equal(t, "elbv2_get_connection_metrics", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestGetConnectionMetrics_Execute_OK(t *testing.T) {
	ts := time.Now().UTC()
	cw := &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("m1"),
					Label:      aws.String("ActiveConnectionCount"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{100},
				},
			},
		},
	}

	tool := elbv2.GetConnectionMetricsTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"load_balancer":"app/my-alb/123"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "Retrieved connection metrics")
}
