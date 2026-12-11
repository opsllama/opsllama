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

package cloudwatch_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/tools"
	cwtools "github.com/opsllama/opsllama/internal/tools/cloudwatch"
)

// ─── fakes ────────────────────────────────────────────────────────────────────

type fakeCW struct {
	getOut     *cloudwatch.GetMetricDataOutput
	getErr     error
	alarmsOut  *cloudwatch.DescribeAlarmsOutput
	alarmsErr  error
	lastGetIn  *cloudwatch.GetMetricDataInput
	lastAlarms *cloudwatch.DescribeAlarmsInput
}

func (f *fakeCW) GetMetricData(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	f.lastGetIn = in
	return f.getOut, f.getErr
}

func (f *fakeCW) DescribeAlarms(_ context.Context, in *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	f.lastAlarms = in
	return f.alarmsOut, f.alarmsErr
}

type fakeCWL struct {
	startOut    *cloudwatchlogs.StartQueryOutput
	startErr    error
	resultsSeq  []*cloudwatchlogs.GetQueryResultsOutput
	resultsErr  error
	resultsCall int
	stopCalled  bool
}

func (f *fakeCWL) StartQuery(_ context.Context, _ *cloudwatchlogs.StartQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error) {
	return f.startOut, f.startErr
}

func (f *fakeCWL) GetQueryResults(_ context.Context, _ *cloudwatchlogs.GetQueryResultsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error) {
	if f.resultsErr != nil {
		return nil, f.resultsErr
	}
	i := f.resultsCall
	if i >= len(f.resultsSeq) {
		i = len(f.resultsSeq) - 1
	}
	f.resultsCall++
	return f.resultsSeq[i], nil
}

func (f *fakeCWL) StopQuery(_ context.Context, _ *cloudwatchlogs.StopQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StopQueryOutput, error) {
	f.stopCalled = true
	return &cloudwatchlogs.StopQueryOutput{}, nil
}

func depsWithCW(cw clients.CloudWatchAPI, cwl clients.CloudWatchLogsAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw, CloudWatchLogs: cwl},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

// ─── cloudwatch_get_metric ──────────────────────────────────────────────────

func TestGetMetric_Metadata(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	require.Equal(t, "cloudwatch_get_metric", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
	require.Equal(t, tools.OutputHintCategoryTruncated, tool.MaxOutputHint())
}

func TestGetMetric_Validate(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"namespace":"AWS/RDS","metric_name":"CPUUtilization","dimensions":[{"name":"DBInstanceIdentifier","value":"db1"}],"statistic":"Average","period":300}`, true},
		{"percentile", `{"namespace":"AWS/RDS","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"p99","period":60}`, true},
		{"bad json", `nope`, false},
		{"missing namespace", `{"metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`, false},
		{"no dimensions", `{"namespace":"n","metric_name":"x","dimensions":[],"statistic":"Average","period":60}`, false},
		{"empty dimension value", `{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":""}],"statistic":"Average","period":60}`, false},
		{"bad statistic", `{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Mean","period":60}`, false},
		{"bad period not multiple", `{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":61}`, false},
		{"period too small", `{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":30}`, false},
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

func TestGetMetric_Execute_NoClient(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestGetMetric_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:         aws.String("m1"),
			Label:      aws.String("CPUUtilization"),
			StatusCode: cwtypes.StatusCodeComplete,
			Timestamps: []time.Time{ts, ts.Add(time.Minute)},
			Values:     []float64{12.5, 13.0},
		}},
	}}
	tool := cwtools.GetMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"AWS/RDS","metric_name":"CPUUtilization","dimensions":[{"name":"DBInstanceIdentifier","value":"db1"}],"statistic":"Average","period":60}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 datapoint")
	require.Equal(t, []string{"cloudwatch_describe_alarms", "cloudwatch_logs_query"}, env.NextTools)
	// MetricStat carries the resolved dimension and statistic.
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 1)
	require.Equal(t, "Average", aws.ToString(cw.lastGetIn.MetricDataQueries[0].MetricStat.Stat))
}

func TestGetMetric_Execute_TooManyDatapoints(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	// 24h window at period 60 = 1440 datapoints (cap), so 36h at 60 = 2160 > cap.
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60,"start_time":"2026-05-30T00:00:00Z","end_time":"2026-05-31T12:00:00Z"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithCW(&fakeCW{}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "datapoints")
}

func TestGetMetric_Execute_WindowTooLarge(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	// 8-day span exceeds the 7-day hard cap (period large enough to stay under
	// the datapoint cap so the window check is what trips).
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":3600,"start_time":"2026-05-01T00:00:00Z","end_time":"2026-05-09T00:00:00Z"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithCW(&fakeCW{}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "maximum")
}

func TestGetMetric_Execute_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _ = breakers.CloudWatch.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: &fakeCW{}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	tool := cwtools.GetMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestGetMetric_Execute_APIError(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(&fakeCW{getErr: errors.New("access denied")}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestFetchMetrics_InvalidPeriod(t *testing.T) {
	start := time.Date(2026, 5, 31, 11, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	for _, period := range []int32{0, 30, 61} {
		_, _, env, err := cwtools.FetchMetrics(context.Background(), depsWithCW(&fakeCW{}, nil), "AWS/RDS",
			[]cwtools.MetricSpec{{
				ID:         "m1",
				MetricName: "CPUUtilization",
				Stat:       "Average",
				Period:     period,
				Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}},
			}}, start, end)
		require.NoError(t, err)
		require.NotNil(t, env, "period %d", period)
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
		require.Contains(t, env.Summary, "period")
	}
}

func TestFetchMetrics_NoClient(t *testing.T) {
	start := time.Date(2026, 5, 31, 11, 0, 0, 0, time.UTC)
	_, _, env, err := cwtools.FetchMetrics(context.Background(), tools.Deps{}, "AWS/RDS",
		[]cwtools.MetricSpec{{ID: "m1", MetricName: "CPUUtilization", Stat: "Average", Period: 60}},
		start, start.Add(time.Hour))
	require.NoError(t, err)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

// ─── cloudwatch_describe_alarms ─────────────────────────────────────────────

func TestDescribeAlarms_Metadata(t *testing.T) {
	tool := cwtools.DescribeAlarmsTool{}
	require.Equal(t, "cloudwatch_describe_alarms", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeAlarms_Validate(t *testing.T) {
	tool := cwtools.DescribeAlarmsTool{}
	t.Run("empty ok", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{}`))
		require.Nil(t, failEnv)
	})
	t.Run("null ok", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`null`))
		require.Nil(t, failEnv)
	})
	t.Run("bad state", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"state_value":"WARN"}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})
	t.Run("max records too high", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"max_records":500}`))
		require.NotNil(t, failEnv)
	})
}

func TestDescribeAlarms_Execute_OK(t *testing.T) {
	upd := time.Date(2026, 5, 31, 10, 0, 0, 0, time.UTC)
	cw := &fakeCW{alarmsOut: &cloudwatch.DescribeAlarmsOutput{
		MetricAlarms: []cwtypes.MetricAlarm{{
			AlarmName:             aws.String("rds-cpu-high"),
			StateValue:            cwtypes.StateValueAlarm,
			StateReason:           aws.String("Threshold crossed"),
			StateUpdatedTimestamp: &upd,
			Namespace:             aws.String("AWS/RDS"),
			MetricName:            aws.String("CPUUtilization"),
			ComparisonOperator:    cwtypes.ComparisonOperatorGreaterThanThreshold,
			Threshold:             aws.Float64(80),
		}},
	}}
	tool := cwtools.DescribeAlarmsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"state_value":"ALARM"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 metric alarm")
	require.Contains(t, env.Summary, "ALARM")
	require.Equal(t, cwtypes.StateValue("ALARM"), cw.lastAlarms.StateValue)
	var got []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Len(t, got, 1)
	require.Equal(t, "ALARM", got[0]["state"])
	require.Equal(t, "80", got[0]["threshold"])
}

func TestDescribeAlarms_Execute_NoClient(t *testing.T) {
	tool := cwtools.DescribeAlarmsTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

// ─── cloudwatch_logs_query ──────────────────────────────────────────────────

func TestLogsQuery_Metadata(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	require.Equal(t, "cloudwatch_logs_query", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestLogsQuery_Validate(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	t.Run("valid", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"log_group_names":["/aws/lambda/fn"],"query_string":"fields @message"}`))
		require.Nil(t, failEnv)
		a := args.(cwtools.LogsQueryArgs)
		require.Equal(t, int32(100), a.Limit)
	})
	t.Run("no groups", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"log_group_names":[],"query_string":"x"}`))
		require.NotNil(t, failEnv)
	})
	t.Run("empty query", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"  "}`))
		require.NotNil(t, failEnv)
	})
	t.Run("limit too high", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x","limit":5000}`))
		require.NotNil(t, failEnv)
	})
}

func TestLogsQuery_Execute_OK(t *testing.T) {
	defer cwtools.SetPollTimingForTest(time.Millisecond, 5*time.Second)()
	cwl := &fakeCWL{
		startOut: &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{
			{Status: cwltypes.QueryStatusRunning},
			{
				Status: cwltypes.QueryStatusComplete,
				Results: [][]cwltypes.ResultField{{
					{Field: aws.String("@timestamp"), Value: aws.String("2026-05-31 12:00:00")},
					{Field: aws.String("@message"), Value: aws.String("hello")},
				}},
			},
		},
	}
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["/aws/lambda/fn"],"query_string":"fields @timestamp, @message"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(nil, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 row")
	var rows []map[string]string
	require.NoError(t, json.Unmarshal(env.Data, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "hello", rows[0]["@message"])
}

func TestLogsQuery_Execute_Failed(t *testing.T) {
	cwl := &fakeCWL{
		startOut:   &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{Status: cwltypes.QueryStatusFailed}},
	}
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(nil, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestLogsQuery_Execute_NoClient(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestLogsQuery_Execute_ContextCancelled(t *testing.T) {
	cwl := &fakeCWL{
		startOut:   &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{Status: cwltypes.QueryStatusRunning}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x"}`))
	_, err := tool.Execute(ctx, args, depsWithCW(nil, cwl))
	// A cancelled context propagates as a returned error (so the agent loop stops
	// promptly) rather than a retryable CloudWatch envelope; StopQuery fired.
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, cwl.stopCalled)
}

func TestLogsQuery_Execute_ScrubsSecrets(t *testing.T) {
	defer cwtools.SetPollTimingForTest(time.Millisecond, 5*time.Second)()
	cwl := &fakeCWL{
		startOut: &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-scrub")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{
			Status: cwltypes.QueryStatusComplete,
			Results: [][]cwltypes.ResultField{{
				{Field: aws.String("field password=hunter2"), Value: aws.String("key=AKIAIOSFODNN7EXAMPLE password=hunter2")},
			}},
		}},
	}
	tool := cwtools.LogsQueryTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"log_group_names":["/aws/lambda/fn"],"query_string":"fields @message"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithCW(nil, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotContains(t, string(env.Data), "hunter2")
	require.NotContains(t, string(env.Data), "AKIAIOSFODNN7EXAMPLE")
	require.Contains(t, string(env.Data), "[REDACTED]")

	var rows []map[string]string
	require.NoError(t, json.Unmarshal(env.Data, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "key=[REDACTED] password=[REDACTED]", rows[0]["field password=[REDACTED]"])
}
