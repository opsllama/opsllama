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

package ec2_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	ec2tools "github.com/devops-thiago/opsllama/internal/tools/ec2"
)

const testInstanceID = "i-0123456789abcdef0"

// ─── fakes ──────────────────────────────────────────────────────────────────

type fakeEC2 struct {
	instancesOut *awsec2.DescribeInstancesOutput
	instancesErr error
	lastInstance *awsec2.DescribeInstancesInput

	statusOut  *awsec2.DescribeInstanceStatusOutput
	statusErr  error
	lastStatus *awsec2.DescribeInstanceStatusInput

	consoleOut  *awsec2.GetConsoleOutputOutput
	consoleErr  error
	lastConsole *awsec2.GetConsoleOutputInput

	spotOut  *awsec2.DescribeSpotInstanceRequestsOutput
	spotErr  error
	lastSpot *awsec2.DescribeSpotInstanceRequestsInput
}

func (f *fakeEC2) DescribeInstances(_ context.Context, in *awsec2.DescribeInstancesInput, _ ...func(*awsec2.Options)) (*awsec2.DescribeInstancesOutput, error) {
	f.lastInstance = in
	return f.instancesOut, f.instancesErr
}

func (f *fakeEC2) DescribeInstanceStatus(_ context.Context, in *awsec2.DescribeInstanceStatusInput, _ ...func(*awsec2.Options)) (*awsec2.DescribeInstanceStatusOutput, error) {
	f.lastStatus = in
	return f.statusOut, f.statusErr
}

func (f *fakeEC2) GetConsoleOutput(_ context.Context, in *awsec2.GetConsoleOutputInput, _ ...func(*awsec2.Options)) (*awsec2.GetConsoleOutputOutput, error) {
	f.lastConsole = in
	return f.consoleOut, f.consoleErr
}

func (f *fakeEC2) DescribeSpotInstanceRequests(_ context.Context, in *awsec2.DescribeSpotInstanceRequestsInput, _ ...func(*awsec2.Options)) (*awsec2.DescribeSpotInstanceRequestsOutput, error) {
	f.lastSpot = in
	return f.spotOut, f.spotErr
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

func deps(ec clients.EC2API, cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{EC2: ec, CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

// ─── ec2_describe_instance ──────────────────────────────────────────────────

func TestDescribeInstance_Metadata(t *testing.T) {
	tool := ec2tools.DescribeInstanceTool{}
	require.Equal(t, "ec2_describe_instance", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeInstance_Validate(t *testing.T) {
	tool := ec2tools.DescribeInstanceTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"instance_id":"i-0123456789abcdef0"}`, true},
		{"valid legacy", `{"instance_id":"i-12345678"}`, true},
		{"bad json", `nope`, false},
		{"missing id", `{}`, false},
		{"empty id", `{"instance_id":"   "}`, false},
		{"bad shape", `{"instance_id":"my-instance"}`, false},
		{"uppercase hex", `{"instance_id":"i-0123456789ABCDEF0"}`, false},
		{"too long", `{"instance_id":"i-` + strings.Repeat("a", 80) + `"}`, false},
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

func TestDescribeInstance_Execute_NoClient(t *testing.T) {
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
	require.Contains(t, env.Summary, "--enable-ec2")
}

func TestDescribeInstance_Execute_OK(t *testing.T) {
	lt := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	ec := &fakeEC2{instancesOut: &awsec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{
			Instances: []ec2types.Instance{{
				InstanceId:        aws.String(testInstanceID),
				InstanceType:      ec2types.InstanceTypeM5Large,
				InstanceLifecycle: ec2types.InstanceLifecycleTypeSpot,
				ImageId:           aws.String("ami-0abc"),
				LaunchTime:        &lt,
				State:             &ec2types.InstanceState{Name: ec2types.InstanceStateNameRunning},
				Placement:         &ec2types.Placement{AvailabilityZone: aws.String("us-east-1a")},
				Tags:              []ec2types.Tag{{Key: aws.String("Name"), Value: aws.String("web-1")}},
			}},
		}},
	}}
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "running")
	require.Contains(t, env.Summary, "spot")
	require.NotNil(t, ec.lastInstance)
	require.Len(t, ec.lastInstance.InstanceIds, 1)
	require.Equal(t, testInstanceID, ec.lastInstance.InstanceIds[0])
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "running", got["state"])
	require.Equal(t, "us-east-1a", got["availability_zone"])
}

func TestDescribeInstance_Execute_OnDemandDefault(t *testing.T) {
	ec := &fakeEC2{instancesOut: &awsec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{
			Instances: []ec2types.Instance{{
				InstanceId: aws.String(testInstanceID),
				State:      &ec2types.InstanceState{Name: ec2types.InstanceStateNameStopped},
			}},
		}},
	}}
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "lifecycle=on-demand")
}

func TestDescribeInstance_Execute_NotFound(t *testing.T) {
	ec := &fakeEC2{instancesOut: &awsec2.DescribeInstancesOutput{}}
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Contains(t, env.Summary, "no EC2 instance found")
}

func TestDescribeInstance_Execute_APIError(t *testing.T) {
	ec := &fakeEC2{instancesErr: errors.New("access denied")}
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestDescribeInstance_Execute_ByteTruncated(t *testing.T) {
	tags := make([]ec2types.Tag, 0, 200)
	for i := 0; i < 200; i++ {
		tags = append(tags, ec2types.Tag{Key: aws.String(strings.Repeat("k", 40)), Value: aws.String(strings.Repeat("v", 40))})
	}
	ec := &fakeEC2{instancesOut: &awsec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{
			Instances: []ec2types.Instance{{
				InstanceId: aws.String(testInstanceID),
				State:      &ec2types.InstanceState{Name: ec2types.InstanceStateNameRunning},
				Tags:       tags,
			}},
		}},
	}}
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	d := deps(ec, nil)
	d.Limits.MaxToolBytes = 256
	env, err := tool.Execute(context.Background(), args, d)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated to byte limit")
}

// ─── ec2_get_instance_status ────────────────────────────────────────────────

func TestGetInstanceStatus_Metadata(t *testing.T) {
	tool := ec2tools.GetInstanceStatusTool{}
	require.Equal(t, "ec2_get_instance_status", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetInstanceStatus_Execute_OK(t *testing.T) {
	impaired := time.Date(2026, 5, 31, 8, 0, 0, 0, time.UTC)
	nb := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
	ec := &fakeEC2{statusOut: &awsec2.DescribeInstanceStatusOutput{
		InstanceStatuses: []ec2types.InstanceStatus{{
			InstanceId:    aws.String(testInstanceID),
			InstanceState: &ec2types.InstanceState{Name: ec2types.InstanceStateNameRunning},
			SystemStatus: &ec2types.InstanceStatusSummary{
				Status:  ec2types.SummaryStatusOk,
				Details: []ec2types.InstanceStatusDetails{{Name: ec2types.StatusNameReachability, Status: ec2types.StatusTypePassed}},
			},
			InstanceStatus: &ec2types.InstanceStatusSummary{
				Status:  ec2types.SummaryStatusImpaired,
				Details: []ec2types.InstanceStatusDetails{{Name: ec2types.StatusNameReachability, Status: ec2types.StatusTypeFailed, ImpairedSince: &impaired}},
			},
			AttachedEbsStatus: &ec2types.EbsStatusSummary{
				Status:  ec2types.SummaryStatusImpaired,
				Details: []ec2types.EbsStatusDetails{{Name: ec2types.StatusNameReachability, Status: ec2types.StatusTypeFailed, ImpairedSince: &impaired}},
			},
			Events: []ec2types.InstanceStatusEvent{{
				Code:        ec2types.EventCodeInstanceReboot,
				Description: aws.String("scheduled reboot"),
				NotBefore:   &nb,
			}},
		}},
	}}
	tool := ec2tools.GetInstanceStatusTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "instance=impaired")
	require.Contains(t, env.Summary, "1 scheduled event")
	// IncludeAllInstances must be requested so non-running hosts report status.
	require.NotNil(t, ec.lastStatus)
	require.True(t, aws.ToBool(ec.lastStatus.IncludeAllInstances))
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.NotNil(t, got["system_status"])
	require.NotNil(t, got["attached_ebs_status"])
}

func TestGetInstanceStatus_Execute_NotFound(t *testing.T) {
	ec := &fakeEC2{statusOut: &awsec2.DescribeInstanceStatusOutput{}}
	tool := ec2tools.GetInstanceStatusTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestGetInstanceStatus_Execute_APIError(t *testing.T) {
	ec := &fakeEC2{statusErr: errors.New("boom")}
	tool := ec2tools.GetInstanceStatusTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestGetInstanceStatus_Execute_NoClient(t *testing.T) {
	tool := ec2tools.GetInstanceStatusTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "--enable-ec2")
}

// ─── ec2_get_console_output ─────────────────────────────────────────────────

func TestGetConsoleOutput_Metadata(t *testing.T) {
	tool := ec2tools.GetConsoleOutputTool{}
	require.Equal(t, "ec2_get_console_output", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetConsoleOutput_Execute_OK_DecodesAndScrubs(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	body := "boot ok\npassword=hunter2 should be redacted\nAKIAIOSFODNN7EXAMPLE\n"
	ec := &fakeEC2{consoleOut: &awsec2.GetConsoleOutputOutput{
		InstanceId: aws.String(testInstanceID),
		Timestamp:  &ts,
		Output:     aws.String(base64.StdEncoding.EncodeToString([]byte(body))),
	}}
	tool := ec2tools.GetConsoleOutputTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotNil(t, ec.lastConsole)
	require.True(t, aws.ToBool(ec.lastConsole.Latest))
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	out := got["output"].(string)
	require.Contains(t, out, "boot ok")
	require.Contains(t, out, "[REDACTED]")
	require.NotContains(t, out, "hunter2")
	require.NotContains(t, out, "AKIAIOSFODNN7EXAMPLE")
}

func TestGetConsoleOutput_Execute_HardCap(t *testing.T) {
	// 40KB of plain text exceeds the 16KB cap.
	body := strings.Repeat("line of console output\n", 2000)
	ec := &fakeEC2{consoleOut: &awsec2.GetConsoleOutputOutput{
		InstanceId: aws.String(testInstanceID),
		Output:     aws.String(base64.StdEncoding.EncodeToString([]byte(body))),
	}}
	tool := ec2tools.GetConsoleOutputTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "hard-capped")
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, true, got["capped"])
	out := got["output"].(string)
	// The banner is counted against the cap, so the total stays within 16KB.
	require.LessOrEqual(t, len(out), 16*1024)
	require.Contains(t, out, "earlier output truncated")
}

func TestGetConsoleOutput_Execute_Empty(t *testing.T) {
	ec := &fakeEC2{consoleOut: &awsec2.GetConsoleOutputOutput{InstanceId: aws.String(testInstanceID)}}
	tool := ec2tools.GetConsoleOutputTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "No console output")
}

func TestGetConsoleOutput_Execute_NonBase64Fallback(t *testing.T) {
	// Already-decoded text that is not valid base64 must be returned as-is.
	ec := &fakeEC2{consoleOut: &awsec2.GetConsoleOutputOutput{
		InstanceId: aws.String(testInstanceID),
		Output:     aws.String("kernel panic - not syncing"),
	}}
	tool := ec2tools.GetConsoleOutputTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Contains(t, got["output"].(string), "kernel panic")
}

func TestGetConsoleOutput_Execute_APIError(t *testing.T) {
	ec := &fakeEC2{consoleErr: errors.New("boom")}
	tool := ec2tools.GetConsoleOutputTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestGetConsoleOutput_Execute_NoClient(t *testing.T) {
	tool := ec2tools.GetConsoleOutputTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "--enable-ec2")
}

// ─── ec2_get_metrics ────────────────────────────────────────────────────────

func TestGetMetrics_Metadata(t *testing.T) {
	tool := ec2tools.GetMetricsTool{}
	require.Equal(t, "ec2_get_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	var m map[string]any
	require.NoError(t, json.Unmarshal(tool.Schema(), &m))
}

func TestGetMetrics_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	results := make([]cwtypes.MetricDataResult, 0, 5)
	for i := 0; i < 5; i++ {
		results = append(results, cwtypes.MetricDataResult{
			Id:         aws.String("m" + string(rune('0'+i))),
			StatusCode: cwtypes.StatusCodeComplete,
			Timestamps: []time.Time{ts},
			Values:     []float64{float64(i)},
		})
	}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{MetricDataResults: results}}
	tool := ec2tools.GetMetricsTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 5)
	names := map[string]bool{}
	for _, q := range cw.lastGetIn.MetricDataQueries {
		names[aws.ToString(q.MetricStat.Metric.MetricName)] = true
		require.Equal(t, "AWS/EC2", aws.ToString(q.MetricStat.Metric.Namespace))
		require.Len(t, q.MetricStat.Metric.Dimensions, 1)
		require.Equal(t, "InstanceId", aws.ToString(q.MetricStat.Metric.Dimensions[0].Name))
		require.Equal(t, testInstanceID, aws.ToString(q.MetricStat.Metric.Dimensions[0].Value))
	}
	for _, want := range []string{"CPUUtilization", "NetworkIn", "NetworkOut", "StatusCheckFailed_System", "StatusCheckFailed_Instance"} {
		require.True(t, names[want], "expected metric %q", want)
	}
}

func TestGetMetrics_Validate_Table(t *testing.T) {
	tool := ec2tools.GetMetricsTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid default period", `{"instance_id":"i-0123456789abcdef0"}`, true},
		{"valid explicit period", `{"instance_id":"i-0123456789abcdef0","period":300}`, true},
		{"zero period uses default", `{"instance_id":"i-0123456789abcdef0","period":0}`, true},
		{"bad json", `nope`, false},
		{"bad id shape", `{"instance_id":"nope"}`, false},
		{"period not multiple", `{"instance_id":"i-0123456789abcdef0","period":90}`, false},
		{"period too large", `{"instance_id":"i-0123456789abcdef0","period":90000}`, false},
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

func TestGetMetrics_Execute_NoClient(t *testing.T) {
	tool := ec2tools.GetMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "--enable-ec2")
}

func TestGetMetrics_Execute_WindowTooLarge(t *testing.T) {
	tool := ec2tools.GetMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0","start_time":"2026-05-01T00:00:00Z","end_time":"2026-05-10T00:00:00Z"}`))
	env, err := tool.Execute(context.Background(), args, deps(nil, &fakeCW{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "maximum")
}

func TestGetMetrics_Execute_APIError(t *testing.T) {
	tool := ec2tools.GetMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(nil, &fakeCW{getErr: errors.New("boom")}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestGetMetrics_Execute_ContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tool := ec2tools.GetMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	_, err := tool.Execute(ctx, args, deps(nil, &fakeCW{getErr: context.Canceled}))
	require.ErrorIs(t, err, context.Canceled)
}

// ─── ec2_describe_spot_interruptions ────────────────────────────────────────

func TestDescribeSpot_Metadata(t *testing.T) {
	tool := ec2tools.DescribeSpotInterruptionsTool{}
	require.Equal(t, "ec2_describe_spot_interruptions", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeSpot_Execute_OK(t *testing.T) {
	ut := time.Date(2026, 5, 31, 9, 0, 0, 0, time.UTC)
	ec := &fakeEC2{spotOut: &awsec2.DescribeSpotInstanceRequestsOutput{
		SpotInstanceRequests: []ec2types.SpotInstanceRequest{{
			SpotInstanceRequestId:        aws.String("sir-abc"),
			InstanceId:                   aws.String(testInstanceID),
			Type:                         ec2types.SpotInstanceTypePersistent,
			State:                        ec2types.SpotInstanceStateActive,
			InstanceInterruptionBehavior: ec2types.InstanceInterruptionBehaviorTerminate,
			LaunchedAvailabilityZone:     aws.String("us-east-1a"),
			Status: &ec2types.SpotInstanceStatus{
				Code:       aws.String("marked-for-termination"),
				Message:    aws.String("Spot Instance is marked for termination"),
				UpdateTime: &ut,
			},
		}},
	}}
	tool := ec2tools.DescribeSpotInterruptionsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "marked-for-termination")
	// Must filter by instance-id.
	require.NotNil(t, ec.lastSpot)
	require.Len(t, ec.lastSpot.Filters, 1)
	require.Equal(t, "instance-id", aws.ToString(ec.lastSpot.Filters[0].Name))
	require.Equal(t, testInstanceID, ec.lastSpot.Filters[0].Values[0])
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "marked-for-termination", rows[0]["status_code"])
}

func TestDescribeSpot_Execute_NotFound(t *testing.T) {
	ec := &fakeEC2{spotOut: &awsec2.DescribeSpotInstanceRequestsOutput{}}
	tool := ec2tools.DescribeSpotInterruptionsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Contains(t, env.Summary, "on-demand")
}

func TestDescribeSpot_Execute_APIError(t *testing.T) {
	ec := &fakeEC2{spotErr: errors.New("boom")}
	tool := ec2tools.DescribeSpotInterruptionsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestDescribeSpot_Execute_NoClient(t *testing.T) {
	tool := ec2tools.DescribeSpotInterruptionsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "--enable-ec2")
}

// ─── shared validate coverage ───────────────────────────────────────────────

type validator interface {
	Validate(json.RawMessage) (any, *tools.Envelope)
}

func TestValidate_BadJSON_AllTools(t *testing.T) {
	byName := map[string]validator{
		"ec2_get_instance_status":         ec2tools.GetInstanceStatusTool{},
		"ec2_get_console_output":          ec2tools.GetConsoleOutputTool{},
		"ec2_describe_spot_interruptions": ec2tools.DescribeSpotInterruptionsTool{},
	}
	for name, v := range byName {
		t.Run(name, func(t *testing.T) {
			_, failEnv := v.Validate(json.RawMessage(`nope`))
			require.NotNil(t, failEnv)
			require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
		})
	}
}

func TestValidate_BadShape_AllTools(t *testing.T) {
	byName := map[string]validator{
		"ec2_get_instance_status":         ec2tools.GetInstanceStatusTool{},
		"ec2_get_console_output":          ec2tools.GetConsoleOutputTool{},
		"ec2_describe_spot_interruptions": ec2tools.DescribeSpotInterruptionsTool{},
	}
	for name, v := range byName {
		t.Run(name, func(t *testing.T) {
			_, failEnv := v.Validate(json.RawMessage(`{"instance_id":"not-an-id"}`))
			require.NotNil(t, failEnv)
			require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
		})
	}
}

// ─── schema shape validation ────────────────────────────────────────────────

// Schemer is the minimal interface satisfied by every EC2 tool whose JSON
// Schema the shape tests inspect.
type Schemer interface {
	Schema() json.RawMessage
}

func TestSchemas_IncludeInstanceIDPattern(t *testing.T) {
	const wantPattern = `^i-[0-9a-f]{8}([0-9a-f]{9})?$`
	cases := map[string]Schemer{
		"ec2_describe_instance":           ec2tools.DescribeInstanceTool{},
		"ec2_get_instance_status":         ec2tools.GetInstanceStatusTool{},
		"ec2_get_console_output":          ec2tools.GetConsoleOutputTool{},
		"ec2_describe_spot_interruptions": ec2tools.DescribeSpotInterruptionsTool{},
		"ec2_get_metrics":                 ec2tools.GetMetricsTool{},
	}
	for name, tool := range cases {
		t.Run(name, func(t *testing.T) {
			var m struct {
				Properties struct {
					InstanceID struct {
						Pattern string `json:"pattern"`
					} `json:"instance_id"`
				} `json:"properties"`
			}
			require.NoError(t, json.Unmarshal(tool.Schema(), &m))
			require.Equal(t, wantPattern, m.Properties.InstanceID.Pattern,
				"%s schema must declare the instance_id shape pattern", name)
		})
	}
}

// ─── field-mapping branch coverage ──────────────────────────────────────────

func TestDescribeInstance_Execute_StateReason(t *testing.T) {
	ec := &fakeEC2{instancesOut: &awsec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{
			Instances: []ec2types.Instance{{
				InstanceId:  aws.String(testInstanceID),
				State:       &ec2types.InstanceState{Name: ec2types.InstanceStateNameStopped},
				StateReason: &ec2types.StateReason{Message: aws.String("Client.UserInitiatedShutdown")},
			}},
		}},
	}}
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "Client.UserInitiatedShutdown", got["state_reason"])
}

func TestGetInstanceStatus_Execute_NilChecksAndEventTimes(t *testing.T) {
	na := time.Date(2026, 6, 6, 0, 0, 0, 0, time.UTC)
	dl := time.Date(2026, 6, 7, 0, 0, 0, 0, time.UTC)
	// All three status summaries nil → checkStatus "n/a"; event carries
	// NotAfter and NotBeforeDeadline (NotBefore omitted).
	ec := &fakeEC2{statusOut: &awsec2.DescribeInstanceStatusOutput{
		InstanceStatuses: []ec2types.InstanceStatus{{
			InstanceId: aws.String(testInstanceID),
			Events: []ec2types.InstanceStatusEvent{{
				Code:              ec2types.EventCodeInstanceRetirement,
				Description:       aws.String("retirement"),
				NotAfter:          &na,
				NotBeforeDeadline: &dl,
			}},
		}},
	}}
	tool := ec2tools.GetInstanceStatusTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "system=n/a instance=n/a ebs=n/a")
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Nil(t, got["system_status"])
	events := got["scheduled_events"].([]any)
	require.Len(t, events, 1)
	ev := events[0].(map[string]any)
	require.Equal(t, "2026-06-06T00:00:00Z", ev["not_after"])
	require.Equal(t, "2026-06-07T00:00:00Z", ev["not_before_deadline"])
}

func TestDescribeSpot_Execute_FaultAndCreateTimeAndNilStatus(t *testing.T) {
	ct := time.Date(2026, 5, 30, 0, 0, 0, 0, time.UTC)
	// Status nil → status_code empty → summary "status=none"; Fault and
	// CreateTime populated.
	ec := &fakeEC2{spotOut: &awsec2.DescribeSpotInstanceRequestsOutput{
		SpotInstanceRequests: []ec2types.SpotInstanceRequest{{
			SpotInstanceRequestId: aws.String("sir-abc"),
			InstanceId:            aws.String(testInstanceID),
			State:                 ec2types.SpotInstanceStateClosed,
			CreateTime:            &ct,
			Fault: &ec2types.SpotInstanceStateFault{
				Code:    aws.String("instance-terminated-by-price"),
				Message: aws.String("Spot price exceeded your max"),
			},
		}},
	}}
	tool := ec2tools.DescribeSpotInterruptionsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "status=none")
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "instance-terminated-by-price", rows[0]["fault_code"])
	require.Equal(t, "2026-05-30T00:00:00Z", rows[0]["create_time"])
}

// TestWithEC2Breaker_NilBreakersFallback exercises the direct-call path taken
// when no breaker set is configured on deps.
func TestWithEC2Breaker_NilBreakersFallback(t *testing.T) {
	ec := &fakeEC2{instancesOut: &awsec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{
			Instances: []ec2types.Instance{{
				InstanceId: aws.String(testInstanceID),
				State:      &ec2types.InstanceState{Name: ec2types.InstanceStateNameRunning},
			}},
		}},
	}}
	d := tools.Deps{
		AWS:    &clients.AWSClients{EC2: ec},
		Limits: tools.Limits{MaxToolBytes: 64 * 1024},
		// Breakers intentionally nil.
	}
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, d)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

// ─── breaker integration ────────────────────────────────────────────────────

func TestDescribeInstance_Execute_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 6; i++ {
		_, _ = breakers.EC2.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	d := tools.Deps{
		AWS:      &clients.AWSClients{EC2: &fakeEC2{}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	tool := ec2tools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"instance_id":"i-0123456789abcdef0"}`))
	env, err := tool.Execute(context.Background(), args, d)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}
