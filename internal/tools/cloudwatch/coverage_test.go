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
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// ─── resolveWindow edge branches (via get_metric.Execute) ───────────────────

func TestGetMetric_Execute_InvalidStartTime(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60,"start_time":"not-a-time"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithCW(&fakeCW{}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "start_time")
}

func TestGetMetric_Execute_InvalidEndTime(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60,"end_time":"not-a-time"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithCW(&fakeCW{}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "end_time")
}

func TestGetMetric_Execute_EndBeforeStart(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60,"start_time":"2026-05-31T12:00:00Z","end_time":"2026-05-31T11:00:00Z"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithCW(&fakeCW{}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "after")
}

// TestGetMetric_Execute_WithClock exercises the deps.Clock branch of
// resolveWindow and the value/timestamp length-mismatch break.
func TestGetMetric_Execute_WithClock_MismatchedValues(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:         aws.String("m1"),
			Timestamps: []time.Time{ts, ts.Add(time.Minute)}, // 2 timestamps
			Values:     []float64{1.0},                       // only 1 value → break path
		}},
	}}
	deps := depsWithCW(cw, nil)
	deps.Clock = tools.RealClocker{}
	tool := cwtools.GetMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	var results []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &results))
	pts := results[0]["points"].([]any)
	require.Len(t, pts, 1)
}

func TestGetMetric_Execute_Truncated(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	many := make([]time.Time, 100)
	vals := make([]float64, 100)
	for i := range many {
		many[i] = ts.Add(time.Duration(i) * time.Minute)
		vals[i] = float64(i)
	}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{Id: aws.String("m1"), Timestamps: many, Values: vals}},
	}}
	deps := depsWithCW(cw, nil)
	deps.Limits.MaxToolBytes = 200 // force truncation
	tool := cwtools.GetMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60,"start_time":"2026-05-31T00:00:00Z","end_time":"2026-05-31T02:00:00Z"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestGetMetric_Validate_EmptyDimensionName(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"  ","value":"b"}],"statistic":"Average","period":60}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestGetMetric_Validate_MissingMetricName(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"n","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`))
	require.NotNil(t, failEnv)
	require.Contains(t, failEnv.Summary, "metric_name")
}

// TestGetMetric_Validate_Bounds enforces the limits the runtime does NOT derive
// from the JSON Schema (which is advisory only).
func TestGetMetric_Validate_Bounds(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	long := strings.Repeat("x", 300)
	longVal := strings.Repeat("v", 1100)
	manyDims := make([]map[string]string, 31)
	for i := range manyDims {
		manyDims[i] = map[string]string{"name": "n", "value": "v"}
	}
	manyDimsRaw, _ := json.Marshal(manyDims)
	cases := map[string]string{
		"namespace too long":   `{"namespace":"` + long + `","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`,
		"metric_name too long": `{"namespace":"n","metric_name":"` + long + `","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`,
		"too many dimensions":  `{"namespace":"n","metric_name":"x","dimensions":` + string(manyDimsRaw) + `,"statistic":"Average","period":60}`,
		"dim name too long":    `{"namespace":"n","metric_name":"x","dimensions":[{"name":"` + long + `","value":"b"}],"statistic":"Average","period":60}`,
		"dim value too long":   `{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"` + longVal + `"}],"statistic":"Average","period":60}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(raw))
			require.NotNil(t, failEnv)
			require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
		})
	}
}

// withCloudWatchBreaker fallback path: Breakers nil → fn() called directly.
func TestGetMetric_Execute_NoBreakers(t *testing.T) {
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	deps := tools.Deps{
		AWS:    &clients.AWSClients{CloudWatch: cw},
		Limits: tools.Limits{MaxToolBytes: 1024},
	}
	tool := cwtools.GetMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

// Context errors propagate as a returned error (not a retryable envelope) so
// the agent loop can stop promptly.
func TestGetMetric_Execute_ContextErrorPropagates(t *testing.T) {
	tool := cwtools.GetMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"n","metric_name":"x","dimensions":[{"name":"a","value":"b"}],"statistic":"Average","period":60}`))
	_, err := tool.Execute(context.Background(), args, depsWithCW(&fakeCW{getErr: context.DeadlineExceeded}, nil))
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// ─── describe_alarms branches ───────────────────────────────────────────────

func TestDescribeAlarms_Validate_InvalidJSON(t *testing.T) {
	tool := cwtools.DescribeAlarmsTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{bad`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestDescribeAlarms_Execute_PrefixAndTruncate(t *testing.T) {
	alarms := make([]cwtypes.MetricAlarm, 30)
	for i := range alarms {
		alarms[i] = cwtypes.MetricAlarm{
			AlarmName:  aws.String("alarm-with-a-fairly-long-name-number"),
			StateValue: cwtypes.StateValueOk,
			Namespace:  aws.String("AWS/RDS"),
			MetricName: aws.String("CPUUtilization"),
		}
	}
	cw := &fakeCW{alarmsOut: &cloudwatch.DescribeAlarmsOutput{MetricAlarms: alarms}}
	deps := depsWithCW(cw, nil)
	deps.Limits.MaxToolBytes = 150 // force truncation
	tool := cwtools.DescribeAlarmsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"alarm_name_prefix":"alarm-"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Equal(t, "alarm-", aws.ToString(cw.lastAlarms.AlarmNamePrefix))
}

func TestDescribeAlarms_Validate_PrefixTooLong(t *testing.T) {
	tool := cwtools.DescribeAlarmsTool{}
	raw, _ := json.Marshal(map[string]any{"alarm_name_prefix": strings.Repeat("p", 300)})
	_, failEnv := tool.Validate(raw)
	require.NotNil(t, failEnv)
	require.Contains(t, failEnv.Summary, "alarm_name_prefix")
}

func TestDescribeAlarms_Execute_MorePages(t *testing.T) {
	cw := &fakeCW{alarmsOut: &cloudwatch.DescribeAlarmsOutput{
		NextToken:    aws.String("more"),
		MetricAlarms: []cwtypes.MetricAlarm{{AlarmName: aws.String("a"), StateValue: cwtypes.StateValueOk}},
	}}
	tool := cwtools.DescribeAlarmsTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "more alarms exist")
}

func TestDescribeAlarms_Execute_APIError(t *testing.T) {
	tool := cwtools.DescribeAlarmsTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(&fakeCW{alarmsErr: errors.New("throttled")}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// ─── logs_query validation branches ─────────────────────────────────────────

func TestLogsQuery_Validate_InvalidJSON(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{nope`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestLogsQuery_Validate_TooManyGroups(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	groups := make([]string, 25)
	for i := range groups {
		groups[i] = "g"
	}
	raw, _ := json.Marshal(map[string]any{"log_group_names": groups, "query_string": "x"})
	_, failEnv := tool.Validate(raw)
	require.NotNil(t, failEnv)
	require.Contains(t, failEnv.Summary, "at most")
}

func TestLogsQuery_Validate_SkipsBlankGroups(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"log_group_names":["  ","/aws/lambda/fn"],"query_string":"x"}`))
	require.Nil(t, failEnv)
	a := args.(cwtools.LogsQueryArgs)
	require.Equal(t, []string{"/aws/lambda/fn"}, a.LogGroupNames)
}

func TestLogsQuery_Validate_GroupNameTooLong(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	raw, _ := json.Marshal(map[string]any{"log_group_names": []string{strings.Repeat("g", 600)}, "query_string": "x"})
	_, failEnv := tool.Validate(raw)
	require.NotNil(t, failEnv)
	require.Contains(t, failEnv.Summary, "log group name")
}

func TestLogsQuery_Validate_QueryTooLong(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	raw, _ := json.Marshal(map[string]any{"log_group_names": []string{"g"}, "query_string": strings.Repeat("a", 5000)})
	_, failEnv := tool.Validate(raw)
	require.NotNil(t, failEnv)
	require.Contains(t, failEnv.Summary, "maximum length")
}

// ─── logs_query execution branches ──────────────────────────────────────────

func TestLogsQuery_Execute_InvalidWindow(t *testing.T) {
	tool := cwtools.LogsQueryTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x","start_time":"not-a-time"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithCW(nil, &fakeCWL{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "start_time")
}

func TestLogsQuery_Execute_Truncated(t *testing.T) {
	defer cwtools.SetPollTimingForTest(time.Millisecond, 5*time.Second)()
	rows := make([][]cwltypes.ResultField, 50)
	for i := range rows {
		rows[i] = []cwltypes.ResultField{{Field: aws.String("@message"), Value: aws.String("a fairly long log line value here")}}
	}
	cwl := &fakeCWL{
		startOut:   &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{Status: cwltypes.QueryStatusComplete, Results: rows}},
	}
	deps := depsWithCW(nil, cwl)
	deps.Limits.MaxToolBytes = 200 // force truncation
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestLogsQuery_Execute_StartQueryError(t *testing.T) {
	cwl := &fakeCWL{startErr: errors.New("denied")}
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(nil, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestLogsQuery_Execute_GetResultsError(t *testing.T) {
	cwl := &fakeCWL{
		startOut:   &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsErr: errors.New("boom"),
	}
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(nil, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestLogsQuery_Execute_Cancelled(t *testing.T) {
	cwl := &fakeCWL{
		startOut:   &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{Status: cwltypes.QueryStatusCancelled}},
	}
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(nil, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "cancelled")
}

func TestLogsQuery_Execute_Timeout(t *testing.T) {
	defer cwtools.SetPollTimingForTest(time.Millisecond, time.Millisecond)()
	cwl := &fakeCWL{
		startOut:   &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{Status: cwltypes.QueryStatusRunning}},
	}
	tool := cwtools.LogsQueryTool{}
	args, _ := tool.Validate(json.RawMessage(`{"log_group_names":["g"],"query_string":"x"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(nil, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "timed out")
	require.True(t, cwl.stopCalled)
}
