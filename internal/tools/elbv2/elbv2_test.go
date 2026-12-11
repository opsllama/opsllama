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
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbv2Types "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
	cloudwatchtools "github.com/opsllama/opsllama/internal/tools/cloudwatch"
	"github.com/opsllama/opsllama/internal/tools/elbv2"
)

// ─── fakes ────────────────────────────────────────────────────────────────────

type fakeELBv2 struct {
	describeOut *elasticloadbalancingv2.DescribeTargetHealthOutput
	describeErr error
	lastIn      *elasticloadbalancingv2.DescribeTargetHealthInput
}

func (f *fakeELBv2) DescribeTargetHealth(ctx context.Context, in *elasticloadbalancingv2.DescribeTargetHealthInput, _ ...func(*elasticloadbalancingv2.Options)) (*elasticloadbalancingv2.DescribeTargetHealthOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.lastIn = in
	return f.describeOut, f.describeErr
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
	require.Equal(t, "elbv2_describe_target_group_health", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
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
				require.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
				require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
			}
		})
	}
}

func TestDescribeTargetGroupHealth_Execute_NoClient(t *testing.T) {
	tool := elbv2.DescribeTargetGroupHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"target_group_arn":"arn:my-tg"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 targets (1 unhealthy)")

	var res []elbv2.TargetHealthSummary
	require.NoError(t, json.Unmarshal(env.Data, &res))
	require.Len(t, res, 2)
	require.Equal(t, "i-1234567890abcdef0", res[0].TargetID)
	require.Equal(t, "healthy", res[0].State)
	require.Equal(t, "unhealthy", res[1].State)
	require.Equal(t, "Target.FailedHealthChecks", res[1].Reason)
}

func TestDescribeTargetGroupHealth_Execute_APIError(t *testing.T) {
	fake := &fakeELBv2{describeErr: errors.New("access denied")}
	tool := elbv2.DescribeTargetGroupHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"target_group_arn":"arn:my-tg"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// ─── elbv2_get_5xx_metric ──────────────────────────────────────────

func TestGet5xxMetric_Metadata(t *testing.T) {
	tool := elbv2.Get5xxMetricTool{}
	require.Equal(t, "elbv2_get_5xx_metric", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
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
				require.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
				require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
			}
		})
	}
}

func TestGet5xxMetric_Execute_OK(t *testing.T) {
	ts := time.Now().UTC().Truncate(time.Second)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("target_5xx"),
					Label:      aws.String("HTTPCode_Target_5XX_Count"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{5},
				},
				{
					Id:         aws.String("elb_5xx"),
					Label:      aws.String("HTTPCode_ELB_5XX_Count"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{2},
				},
			},
		},
	}

	tool := elbv2.Get5xxMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"load_balancer":"app/my-alb/123"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Retrieved 5xx metrics")

	var res []cloudwatchtools.MetricSeries
	require.NoError(t, json.Unmarshal(env.Data, &res))
	require.Len(t, res, 2) // expects 2 results since we merge target 5xx and ELB 5xx
	require.Equal(t, "target_5xx", res[0].ID)
	require.Equal(t, "elb_5xx", res[1].ID)
}

// ─── elbv2_get_latency_metric ──────────────────────────────────────

func TestGetLatencyMetric_Metadata(t *testing.T) {
	tool := elbv2.GetLatencyMetricTool{}
	require.Equal(t, "elbv2_get_latency_metric", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetLatencyMetric_Execute_OK(t *testing.T) {
	ts := time.Now().UTC().Truncate(time.Second)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("p50"),
					Label:      aws.String("TargetResponseTime p50"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{0.05},
				},
				{
					Id:         aws.String("p95"),
					Label:      aws.String("TargetResponseTime p95"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{0.12},
				},
				{
					Id:         aws.String("p99"),
					Label:      aws.String("TargetResponseTime p99"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{0.20},
				},
			},
		},
	}

	tool := elbv2.GetLatencyMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"load_balancer":"app/my-alb/123","target_group":"targetgroup/my-tg/456"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Retrieved latency metrics")

	var res []cloudwatchtools.MetricSeries
	require.NoError(t, json.Unmarshal(env.Data, &res))
	require.Len(t, res, 3)
	require.Equal(t, "[p50] TargetResponseTime p50", res[0].Label)
	require.Equal(t, "p50", res[0].ID)
	require.Equal(t, "[p95] TargetResponseTime p95", res[1].Label)
	require.Equal(t, "p95", res[1].ID)
	require.Equal(t, "[p99] TargetResponseTime p99", res[2].Label)
	require.Equal(t, "p99", res[2].ID)

	require.Len(t, cw.AllIns, 1)
	queries := cw.AllIns[0].MetricDataQueries
	require.Len(t, queries, 3)
	wantStats := []string{"p50", "p95", "p99"}
	for i, wantStat := range wantStats {
		require.Equal(t, wantStat, aws.ToString(queries[i].Id))
		require.Equal(t, "TargetResponseTime", aws.ToString(queries[i].MetricStat.Metric.MetricName))
		require.Equal(t, "AWS/ApplicationELB", aws.ToString(queries[i].MetricStat.Metric.Namespace))
		require.Equal(t, wantStat, aws.ToString(queries[i].MetricStat.Stat))
		dims := queries[i].MetricStat.Metric.Dimensions
		require.Len(t, dims, 2)
		require.Equal(t, "LoadBalancer", aws.ToString(dims[0].Name))
		require.Equal(t, "app/my-alb/123", aws.ToString(dims[0].Value))
		require.Equal(t, "TargetGroup", aws.ToString(dims[1].Name))
		require.Equal(t, "targetgroup/my-tg/456", aws.ToString(dims[1].Value))
	}
}

// ─── elbv2_get_connection_metrics ──────────────────────────────────

func TestGetConnectionMetrics_Metadata(t *testing.T) {
	tool := elbv2.GetConnectionMetricsTool{}
	require.Equal(t, "elbv2_get_connection_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetConnectionMetrics_Execute_OK(t *testing.T) {
	ts := time.Now().UTC().Truncate(time.Second)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("activeConnectionCount"),
					Label:      aws.String("activeConnectionCount"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{100},
				},
				{
					Id:         aws.String("rejectedConnectionCount"),
					Label:      aws.String("rejectedConnectionCount"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{2},
				},
				{
					Id:         aws.String("targetConnectionErrorCount"),
					Label:      aws.String("targetConnectionErrorCount"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{1},
				},
			},
		},
	}

	tool := elbv2.GetConnectionMetricsTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"load_balancer":"app/my-alb/123"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Retrieved connection metrics")

	var res []cloudwatchtools.MetricSeries
	require.NoError(t, json.Unmarshal(env.Data, &res))
	require.Len(t, res, 3)
	require.Equal(t, "activeConnectionCount", res[0].ID)
	require.Equal(t, "rejectedConnectionCount", res[1].ID)
	require.Equal(t, "targetConnectionErrorCount", res[2].ID)

	require.Len(t, cw.AllIns, 1)
	require.Equal(t, "ActiveConnectionCount", *cw.AllIns[0].MetricDataQueries[0].MetricStat.Metric.MetricName)
	require.Equal(t, "Average", *cw.AllIns[0].MetricDataQueries[0].MetricStat.Stat)
	require.Equal(t, "RejectedConnectionCount", *cw.AllIns[0].MetricDataQueries[1].MetricStat.Metric.MetricName)
	require.Equal(t, "Sum", *cw.AllIns[0].MetricDataQueries[1].MetricStat.Stat)
	require.Equal(t, "TargetConnectionErrorCount", *cw.AllIns[0].MetricDataQueries[2].MetricStat.Metric.MetricName)
	require.Equal(t, "Sum", *cw.AllIns[0].MetricDataQueries[2].MetricStat.Stat)
}

// ─── Extra Coverage Tests ─────────────────────────────────────────

func TestDescribeTargetGroupHealth_EdgeCases(t *testing.T) {
	tool := elbv2.DescribeTargetGroupHealthTool{}

	// 1. target_group_arn > 2048
	longArn := "arn:aws:elasticloadbalancing:us-west-2:123456789012:targetgroup/" + strings.Repeat("a", 2000)
	_, failEnv := tool.Validate(json.RawMessage(`{"target_group_arn":"` + longArn + `"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)

	// 2. Breaker open
	fake := &fakeELBv2{describeErr: errors.New("some error")}
	deps := depsWithClients(fake, nil)
	// Trip the breaker (consecutive failures)
	for i := 0; i < 10; i++ {
		_, _ = tool.Execute(context.Background(), elbv2.DescribeTargetGroupHealthArgs{TargetGroupArn: "arn:tg"}, deps)
	}
	env, err := tool.Execute(context.Background(), elbv2.DescribeTargetGroupHealthArgs{TargetGroupArn: "arn:tg"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)

	// 3. Truncation
	fakeOK := &fakeELBv2{
		describeOut: &elasticloadbalancingv2.DescribeTargetHealthOutput{
			TargetHealthDescriptions: []elbv2Types.TargetHealthDescription{
				{
					Target: &elbv2Types.TargetDescription{
						Id:   aws.String("i-1234567890abcdef0"),
						Port: nil, // covers Port == nil
					},
				},
			},
		},
	}
	depsTrunc := depsWithClients(fakeOK, nil)
	depsTrunc.Limits.MaxToolBytes = 5 // tiny limit to force truncation
	envTrunc, err := tool.Execute(context.Background(), elbv2.DescribeTargetGroupHealthArgs{TargetGroupArn: "arn:tg"}, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)
	require.Contains(t, envTrunc.Summary, "truncated")
}

func TestElbv2_HelperEdgeCases(t *testing.T) {
	// 1. requireCloudWatch when AWS is nil for all three tools
	envNoAWS5xx, err := elbv2.Get5xxMetricTool{}.Execute(context.Background(), elbv2.Get5xxMetricArgs{LoadBalancer: "app/lb"}, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, envNoAWS5xx.Outcome)

	envNoAWSCons, err := elbv2.GetConnectionMetricsTool{}.Execute(context.Background(), elbv2.GetConnectionMetricsArgs{LoadBalancer: "app/lb"}, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, envNoAWSCons.Outcome)

	envNoAWSLat, err := elbv2.GetLatencyMetricTool{}.Execute(context.Background(), elbv2.GetLatencyMetricArgs{LoadBalancer: "app/lb"}, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, envNoAWSLat.Outcome)

	// 2. Validate errors (env != nil) for all three tools
	_, failVal5xx := elbv2.Get5xxMetricTool{}.Validate(json.RawMessage(`{"load_balancer":"lb","period":45}`))
	require.NotNil(t, failVal5xx)

	_, failValCons := elbv2.GetConnectionMetricsTool{}.Validate(json.RawMessage(`{"load_balancer":"lb","period":45}`))
	require.NotNil(t, failValCons)

	_, failValLat := elbv2.GetLatencyMetricTool{}.Validate(json.RawMessage(`{"load_balancer":"lb","period":45}`))
	require.NotNil(t, failValLat)

	// 3. validateMetricParams when loadBalancer is too long
	_, failEnv1 := elbv2.Get5xxMetricTool{}.Validate(json.RawMessage(`{"load_balancer":"` + strings.Repeat("a", 300) + `"}`))
	require.NotNil(t, failEnv1)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv1.Outcome)

	// 4. validateMetricParams when targetGroup is too long
	_, failEnv2 := elbv2.Get5xxMetricTool{}.Validate(json.RawMessage(`{"load_balancer":"lb","target_group":"` + strings.Repeat("a", 300) + `"}`))
	require.NotNil(t, failEnv2)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv2.Outcome)
}

func TestGet5xxMetric_EdgeCases(t *testing.T) {
	tool := elbv2.Get5xxMetricTool{}

	// 1. JSON parse error on Validate
	_, failEnv := tool.Validate(json.RawMessage(`{invalid`))
	require.NotNil(t, failEnv)

	// 2. execute with TargetGroup present
	ts := time.Now().UTC().Truncate(time.Second)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("target_5xx"),
					Timestamps: []time.Time{ts},
					Values:     []float64{10},
				},
			},
		},
	}
	args := elbv2.Get5xxMetricArgs{LoadBalancer: "app/lb", TargetGroup: "targetgroup/tg", Period: 60}
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	require.Len(t, cw.AllIns, 1)
	// Query 1: Target level (HTTPCode_Target_5XX_Count) includes TargetGroup
	q1Dims := cw.AllIns[0].MetricDataQueries[0].MetricStat.Metric.Dimensions
	require.Len(t, q1Dims, 2)
	require.Equal(t, "LoadBalancer", *q1Dims[0].Name)
	require.Equal(t, "TargetGroup", *q1Dims[1].Name)

	// Query 2: ELB level (HTTPCode_ELB_5XX_Count) excludes TargetGroup
	q2Dims := cw.AllIns[0].MetricDataQueries[1].MetricStat.Metric.Dimensions
	require.Len(t, q2Dims, 1)
	require.Equal(t, "LoadBalancer", *q2Dims[0].Name)

	// 3. CloudWatch returns error outcome
	cwQueryFail := &testfakes.FakeCloudWatch{
		GetErr: errors.New("AWS API failure"),
	}
	env2, err2 := tool.Execute(context.Background(), args, depsWithClients(nil, cwQueryFail))
	require.NoError(t, err2)
	require.Equal(t, tools.OutcomeError, env2.Outcome)

	// 4. Truncated output
	depsTrunc := depsWithClients(nil, cw)
	depsTrunc.Limits.MaxToolBytes = 115
	envTrunc, err := tool.Execute(context.Background(), args, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)

	// 4. Go context canceled error path
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, errCancel := tool.Execute(ctx, args, depsWithClients(nil, cw))
	require.Error(t, errCancel)
}

func TestGetConnectionMetrics_EdgeCases(t *testing.T) {
	tool := elbv2.GetConnectionMetricsTool{}

	// 1. JSON parse error
	_, failEnv := tool.Validate(json.RawMessage(`{invalid`))
	require.NotNil(t, failEnv)

	// 2. Query fails
	cwQueryFail := &testfakes.FakeCloudWatch{
		GetErr: errors.New("AWS API failure"),
	}
	env, err := tool.Execute(context.Background(), elbv2.GetConnectionMetricsArgs{LoadBalancer: "app/lb", Period: 60}, depsWithClients(nil, cwQueryFail))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)

	// 3. Truncated output
	ts := time.Now().UTC().Truncate(time.Second)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("activeConnectionCount"),
					Timestamps: []time.Time{ts},
					Values:     []float64{10},
				},
			},
		},
	}
	depsTrunc := depsWithClients(nil, cw)
	depsTrunc.Limits.MaxToolBytes = 180
	envTrunc, err := tool.Execute(context.Background(), elbv2.GetConnectionMetricsArgs{LoadBalancer: "app/lb", Period: 60}, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)

	// 4. Go context canceled error path
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, errCancel := tool.Execute(ctx, elbv2.GetConnectionMetricsArgs{LoadBalancer: "app/lb", Period: 60}, depsWithClients(nil, cw))
	require.Error(t, errCancel)
}

func TestGetLatencyMetric_EdgeCases(t *testing.T) {
	tool := elbv2.GetLatencyMetricTool{}

	// 1. JSON parse error
	_, failEnv := tool.Validate(json.RawMessage(`{invalid`))
	require.NotNil(t, failEnv)

	// 2. Query fails
	cwQueryFail := &testfakes.FakeCloudWatch{
		GetErr: errors.New("AWS API failure"),
	}
	env, err := tool.Execute(context.Background(), elbv2.GetLatencyMetricArgs{LoadBalancer: "app/lb", Period: 60}, depsWithClients(nil, cwQueryFail))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)

	// 3. Truncated output
	ts := time.Now().UTC().Truncate(time.Second)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("p50"),
					Timestamps: []time.Time{ts},
					Values:     []float64{10},
				},
			},
		},
	}
	depsTrunc := depsWithClients(nil, cw)
	depsTrunc.Limits.MaxToolBytes = 180
	envTrunc, err := tool.Execute(context.Background(), elbv2.GetLatencyMetricArgs{LoadBalancer: "app/lb", Period: 60}, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)

	// 4. Go context canceled error path
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, errCancel := tool.Execute(ctx, elbv2.GetLatencyMetricArgs{LoadBalancer: "app/lb", Period: 60}, depsWithClients(nil, cw))
	require.Error(t, errCancel)
}

func TestWithELBv2Breaker_NilBreakers(t *testing.T) {
	tool := elbv2.DescribeTargetGroupHealthTool{}
	fake := &fakeELBv2{
		describeOut: &elasticloadbalancingv2.DescribeTargetHealthOutput{},
	}
	deps := tools.Deps{
		AWS:    &clients.AWSClients{ELBv2: fake},
		Limits: tools.Limits{MaxToolBytes: 64 * 1024},
	}
	_, err := tool.Execute(context.Background(), elbv2.DescribeTargetGroupHealthArgs{TargetGroupArn: "arn:tg"}, deps)
	require.NoError(t, err)
}

func TestGet5xxMetric_ResolveWindowError(t *testing.T) {
	tool := elbv2.Get5xxMetricTool{}
	args := elbv2.Get5xxMetricArgs{LoadBalancer: "app/lb", StartTime: "invalid"}
	deps := depsWithClients(nil, &testfakes.FakeCloudWatch{})
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "start_time")
}

func TestGetConnectionMetrics_ResolveWindowError(t *testing.T) {
	tool := elbv2.GetConnectionMetricsTool{}
	args := elbv2.GetConnectionMetricsArgs{LoadBalancer: "app/lb", StartTime: "invalid"}
	deps := depsWithClients(nil, &testfakes.FakeCloudWatch{})
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetLatencyMetric_ResolveWindowError(t *testing.T) {
	tool := elbv2.GetLatencyMetricTool{}
	args := elbv2.GetLatencyMetricArgs{LoadBalancer: "app/lb", StartTime: "invalid"}
	deps := depsWithClients(nil, &testfakes.FakeCloudWatch{})
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGet5xxMetric_FetchMetricsEnvelope(t *testing.T) {
	// Instead of triggering invalid args, trigger truncation to hit an envelope path
	// actually produced by the fetch.
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("elb_5xx"),
					Label:      aws.String("elb_5xx"),
					StatusCode: cwtypes.StatusCodeComplete,
					Values:     []float64{1.0, 2.0, 3.0, 4.0},
					Timestamps: []time.Time{time.Now(), time.Now(), time.Now(), time.Now()},
				},
			},
		},
	}
	tool := elbv2.Get5xxMetricTool{}
	args := elbv2.Get5xxMetricArgs{LoadBalancer: "app/lb", Period: 60}
	deps := depsWithClients(nil, cw)
	deps.Limits.MaxToolBytes = 10 // force truncation

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "(output truncated to byte limit)")
}
