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

package rds_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/aws-sdk-go-v2/service/pi"
	pitypes "github.com/aws/aws-sdk-go-v2/service/pi/types"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/tools"
	rdstools "github.com/opsllama/opsllama/internal/tools/rds"
)

// ─── PI / log-backed fakes ──────────────────────────────────────────────────
//
// These complement the fakeRDS/fakeCW fixtures in rds_test.go (which back the
// control-plane Describe and metric tools); the Performance Insights and
// log-backed tools need a PI client and a CloudWatch Logs client instead.

type fakePI struct {
	metricsOut  *pi.GetResourceMetricsOutput
	metricsErr  error
	keysOut     *pi.DescribeDimensionKeysOutput
	keysErr     error
	detailsOut  *pi.GetDimensionKeyDetailsOutput
	detailsErr  error
	lastMetrics *pi.GetResourceMetricsInput
	lastKeys    *pi.DescribeDimensionKeysInput
	lastDetails *pi.GetDimensionKeyDetailsInput
}

func (f *fakePI) GetResourceMetrics(_ context.Context, in *pi.GetResourceMetricsInput, _ ...func(*pi.Options)) (*pi.GetResourceMetricsOutput, error) {
	f.lastMetrics = in
	return f.metricsOut, f.metricsErr
}

func (f *fakePI) DescribeDimensionKeys(_ context.Context, in *pi.DescribeDimensionKeysInput, _ ...func(*pi.Options)) (*pi.DescribeDimensionKeysOutput, error) {
	f.lastKeys = in
	return f.keysOut, f.keysErr
}

func (f *fakePI) GetDimensionKeyDetails(_ context.Context, in *pi.GetDimensionKeyDetailsInput, _ ...func(*pi.Options)) (*pi.GetDimensionKeyDetailsOutput, error) {
	f.lastDetails = in
	return f.detailsOut, f.detailsErr
}

type fakeCWL struct {
	startOut    *cloudwatchlogs.StartQueryOutput
	startErr    error
	resultsSeq  []*cloudwatchlogs.GetQueryResultsOutput
	resultsErr  error
	resultsCall int
}

func (f *fakeCWL) StartQuery(_ context.Context, _ *cloudwatchlogs.StartQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error) {
	return f.startOut, f.startErr
}

func (f *fakeCWL) GetQueryResults(_ context.Context, _ *cloudwatchlogs.GetQueryResultsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error) {
	if f.resultsErr != nil {
		return nil, f.resultsErr
	}
	if len(f.resultsSeq) == 0 {
		return &cloudwatchlogs.GetQueryResultsOutput{Status: cwltypes.QueryStatusComplete}, nil
	}
	i := f.resultsCall
	if i >= len(f.resultsSeq) {
		i = len(f.resultsSeq) - 1
	}
	f.resultsCall++
	return f.resultsSeq[i], nil
}

func (f *fakeCWL) StopQuery(_ context.Context, _ *cloudwatchlogs.StopQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StopQueryOutput, error) {
	return &cloudwatchlogs.StopQueryOutput{}, nil
}

// piEnabledInstance is a DescribeDBInstances response for a PI-enabled instance.
func piEnabledInstance() *awsrds.DescribeDBInstancesOutput {
	return &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:       aws.String("prod-db"),
			DbiResourceId:              aws.String("db-ABCDEFGHIJKLMNOPQRSTU1VW2X"),
			Engine:                     aws.String("postgres"),
			PerformanceInsightsEnabled: aws.Bool(true),
		}},
	}
}

// piInstanceNoResourceID is a PI-enabled instance whose DbiResourceId is empty.
func piInstanceNoResourceID() *awsrds.DescribeDBInstancesOutput {
	return &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:       aws.String("prod-db"),
			PerformanceInsightsEnabled: aws.Bool(true),
		}},
	}
}

// depsWithPI builds Deps with the PI, RDS, and CloudWatch Logs clients the
// Performance Insights and log-backed tools need.
func depsWithPI(piAPI clients.PIAPI, rdsAPI clients.RDSAPI, cwl clients.CloudWatchLogsAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{PI: piAPI, RDS: rdsAPI, CloudWatchLogs: cwl},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

// longID is a DB identifier longer than the 255-char cap.
var longID = strings.Repeat("a", 256)

// ─── rds_pi_db_load ─────────────────────────────────────────────────────────

func TestPIDBLoad_Metadata(t *testing.T) {
	tool := rdstools.PIDBLoadTool{}
	require.Equal(t, "rds_pi_db_load", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestPIDBLoad_Validate(t *testing.T) {
	tool := rdstools.PIDBLoadTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid minimal", `{"db_instance_identifier":"prod-db"}`, true},
		{"valid grouped", `{"db_instance_identifier":"prod-db","group_by":"sql","period":60}`, true},
		{"bad json", `nope`, false},
		{"missing id", `{"group_by":"sql"}`, false},
		{"bad group", `{"db_instance_identifier":"d","group_by":"table"}`, false},
		{"bad period", `{"db_instance_identifier":"d","period":45}`, false},
		{"id too long", `{"db_instance_identifier":"` + longID + `"}`, false},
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

func TestPIDBLoad_Execute_NoClient(t *testing.T) {
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestPIDBLoad_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	piAPI := &fakePI{metricsOut: &pi.GetResourceMetricsOutput{
		MetricList: []pitypes.MetricKeyDataPoints{{
			Key: &pitypes.ResponseResourceMetricKey{
				Metric:     aws.String("db.load.avg"),
				Dimensions: map[string]string{"db.wait_event.name": "CPU"},
			},
			DataPoints: []pitypes.DataPoint{
				{Timestamp: aws.Time(ts), Value: aws.Float64(1.5)},
				{Timestamp: aws.Time(ts.Add(time.Minute)), Value: aws.Float64(2.0)},
			},
		}},
	}}
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	tool := rdstools.PIDBLoadTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","group_by":"wait_event"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "DB load")
	require.Contains(t, env.Summary, "grouped by wait_event")
	require.NotNil(t, piAPI.lastMetrics)
	require.Equal(t, "db-ABCDEFGHIJKLMNOPQRSTU1VW2X", aws.ToString(piAPI.lastMetrics.Identifier))
	require.Len(t, piAPI.lastMetrics.MetricQueries, 1)
	require.Equal(t, "db.load.avg", aws.ToString(piAPI.lastMetrics.MetricQueries[0].Metric))
	require.NotNil(t, piAPI.lastMetrics.MetricQueries[0].GroupBy)
	require.Equal(t, "db.wait_event", aws.ToString(piAPI.lastMetrics.MetricQueries[0].GroupBy.Group))
}

func TestPIDBLoad_Execute_PIDisabled(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:       aws.String("prod-db"),
			DbiResourceId:              aws.String("db-XYZ"),
			PerformanceInsightsEnabled: aws.Bool(false),
		}},
	}}
	piAPI := &fakePI{}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "Performance Insights is not enabled")
	require.Nil(t, piAPI.lastMetrics, "PI must not be called when PI is disabled")
}

func TestPIDBLoad_Execute_InstanceNotFound(t *testing.T) {
	rdsAPI := &fakeRDS{instErr: &rdstypes.DBInstanceNotFoundFault{Message: aws.String("nope")}}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"ghost"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Contains(t, env.Summary, "not found")
}

func TestPIDBLoad_Execute_EmptyList(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{}}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestPIDBLoad_Execute_GenericResolveError(t *testing.T) {
	rdsAPI := &fakeRDS{instErr: errors.New("network blip")}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestPIDBLoad_Execute_NoResourceID(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: piInstanceNoResourceID()}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "resource ID")
}

func TestPIDBLoad_Execute_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _ = breakers.PI.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{PI: &fakePI{}, RDS: &fakeRDS{instOut: piEnabledInstance()}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestPIDBLoad_Execute_APIError(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	piAPI := &fakePI{metricsErr: errors.New("throttled")}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestPIDBLoad_Execute_WindowInvalid(t *testing.T) {
	tool := rdstools.PIDBLoadTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","start_time":"2026-05-31T12:00:00Z","end_time":"2026-05-31T11:00:00Z"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, &fakeRDS{instOut: piEnabledInstance()}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "after start_time")
}

func TestPIDBLoad_Execute_TooManyDatapoints(t *testing.T) {
	tool := rdstools.PIDBLoadTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","period":60,"start_time":"2026-05-25T00:00:00Z","end_time":"2026-06-01T00:00:00Z"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, &fakeRDS{instOut: piEnabledInstance()}, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "datapoints")
}

func TestPIDBLoad_Execute_TruncatedAndNilDatapoint(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	piAPI := &fakePI{metricsOut: &pi.GetResourceMetricsOutput{
		MetricList: []pitypes.MetricKeyDataPoints{{
			Key: &pitypes.ResponseResourceMetricKey{Metric: aws.String("db.load.avg")},
			DataPoints: []pitypes.DataPoint{
				{Timestamp: nil, Value: nil},
				{Timestamp: aws.Time(ts), Value: aws.Float64(9)},
			},
		}},
	}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{PI: piAPI, RDS: &fakeRDS{instOut: piEnabledInstance()}},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 1},
	}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
}

// ─── rds_pi_top_sql ───────────────────────────────────────────────────────────

func TestPITopSQL_Metadata(t *testing.T) {
	tool := rdstools.PITopSQLTool{}
	require.Equal(t, "rds_pi_top_sql", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestPITopSQL_Validate(t *testing.T) {
	tool := rdstools.PITopSQLTool{}
	t.Run("default group + top_n", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
		require.Nil(t, failEnv)
		a := args.(rdstools.PITopSQLArgs)
		require.Equal(t, "sql", a.GroupBy)
		require.Equal(t, int32(10), a.TopN)
	})
	t.Run("top_n too high", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"d","top_n":100}`))
		require.NotNil(t, failEnv)
	})
	t.Run("missing id", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{}`))
		require.NotNil(t, failEnv)
	})
	t.Run("bad group", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"d","group_by":"nope"}`))
		require.NotNil(t, failEnv)
	})
	t.Run("bad period", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"d","period":7}`))
		require.NotNil(t, failEnv)
	})
	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`nope`))
		require.NotNil(t, failEnv)
	})
	t.Run("id too long", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"` + longID + `"}`))
		require.NotNil(t, failEnv)
	})
}

func TestPITopSQL_Execute_OK(t *testing.T) {
	piAPI := &fakePI{keysOut: &pi.DescribeDimensionKeysOutput{
		Keys: []pitypes.DimensionKeyDescription{{
			Dimensions: map[string]string{"db.sql.statement": "SELECT * FROM t WHERE id = ?"},
			Total:      aws.Float64(3.2),
		}},
	}}
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","top_n":5}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Top 5 sql")
	require.NotNil(t, piAPI.lastKeys)
	require.Equal(t, "db.sql_tokenized", aws.ToString(piAPI.lastKeys.GroupBy.Group))
	require.Equal(t, int32(5), aws.ToInt32(piAPI.lastKeys.GroupBy.Limit))
	var keys []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &keys))
	require.Len(t, keys, 1)
	require.Equal(t, "3.2", keys[0]["load"])
}

func TestPITopSQL_Execute_MorePagesTruncated(t *testing.T) {
	piAPI := &fakePI{keysOut: &pi.DescribeDimensionKeysOutput{
		Keys:      []pitypes.DimensionKeyDescription{{Total: aws.Float64(1)}},
		NextToken: aws.String("more"),
	}}
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "beyond the top_n cap")
}

func TestPITopSQL_Execute_NoClient(t *testing.T) {
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestPITopSQL_Execute_NoRDSClient(t *testing.T) {
	deps := tools.Deps{AWS: &clients.AWSClients{PI: &fakePI{}}, Breakers: guard.NewBreakers()}
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestPITopSQL_Execute_PIDisabled(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:       aws.String("prod-db"),
			DbiResourceId:              aws.String("db-X"),
			PerformanceInsightsEnabled: aws.Bool(false),
		}},
	}}
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "Performance Insights is not enabled")
}

func TestPITopSQL_Execute_NoResourceID(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: piInstanceNoResourceID()}
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "resource ID")
}

func TestPITopSQL_Execute_InstanceNotFound(t *testing.T) {
	rdsAPI := &fakeRDS{instErr: &rdstypes.DBInstanceNotFoundFault{Message: aws.String("nope")}}
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"ghost"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestPITopSQL_Execute_APIError(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	piAPI := &fakePI{keysErr: errors.New("throttled")}
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestPITopSQL_Execute_ByteTruncated(t *testing.T) {
	piAPI := &fakePI{keysOut: &pi.DescribeDimensionKeysOutput{
		Keys: []pitypes.DimensionKeyDescription{{
			Dimensions: map[string]string{"db.sql.statement": "SELECT 1"},
			Total:      aws.Float64(1),
		}},
	}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{PI: piAPI, RDS: &fakeRDS{instOut: piEnabledInstance()}},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 1},
	}
	tool := rdstools.PITopSQLTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
}

// ─── rds_pi_sql_text ──────────────────────────────────────────────────────────

func TestPISQLText_Metadata(t *testing.T) {
	tool := rdstools.PISQLTextTool{}
	require.Equal(t, "rds_pi_sql_text", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestPISQLText_Validate(t *testing.T) {
	tool := rdstools.PISQLTextTool{}
	t.Run("valid", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","sql_id":"ABC123"}`))
		require.Nil(t, failEnv)
	})
	t.Run("missing sql_id", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
		require.NotNil(t, failEnv)
	})
	t.Run("empty sql_id", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"d","sql_id":"   "}`))
		require.NotNil(t, failEnv)
	})
	t.Run("sql_id too long", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"d","sql_id":"` + strings.Repeat("x", 1025) + `"}`))
		require.NotNil(t, failEnv)
	})
	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`nope`))
		require.NotNil(t, failEnv)
	})
	t.Run("missing id", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"sql_id":"ABC"}`))
		require.NotNil(t, failEnv)
	})
	t.Run("id too long", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"` + longID + `","sql_id":"ABC"}`))
		require.NotNil(t, failEnv)
	})
}

func TestPISQLText_Execute_OK(t *testing.T) {
	piAPI := &fakePI{detailsOut: &pi.GetDimensionKeyDetailsOutput{
		Dimensions: []pitypes.DimensionKeyDetail{{
			Dimension: aws.String("db.sql.statement"),
			Status:    pitypes.DetailStatusAvailable,
			Value:     aws.String("SELECT * FROM employees"),
		}},
	}}
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	tool := rdstools.PISQLTextTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","sql_id":"ABC123"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.False(t, env.Retryable)
	require.NotNil(t, piAPI.lastDetails)
	require.Equal(t, "ABC123", aws.ToString(piAPI.lastDetails.GroupIdentifier))
	var details []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &details))
	require.Len(t, details, 1)
	require.Equal(t, "SELECT * FROM employees", details[0]["statement"])
}

func TestPISQLText_Execute_ScrubsSecrets(t *testing.T) {
	piAPI := &fakePI{detailsOut: &pi.GetDimensionKeyDetailsOutput{
		Dimensions: []pitypes.DimensionKeyDetail{{
			Dimension: aws.String("db.sql.statement"),
			Status:    pitypes.DetailStatusAvailable,
			Value:     aws.String("SELECT * FROM users WHERE aws_key='AKIAIOSFODNN7EXAMPLE' AND password=hunter2"),
		}},
	}}
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	tool := rdstools.PISQLTextTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","sql_id":"ABC123"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotContains(t, string(env.Data), "hunter2")
	require.NotContains(t, string(env.Data), "AKIAIOSFODNN7EXAMPLE")
	require.Contains(t, string(env.Data), "[REDACTED]")

	var details []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &details))
	require.Len(t, details, 1)
	require.Equal(t, "SELECT * FROM users WHERE aws_key='[REDACTED]' AND password=[REDACTED]", details[0]["statement"])
}

func TestPISQLText_Execute_Processing(t *testing.T) {
	piAPI := &fakePI{detailsOut: &pi.GetDimensionKeyDetailsOutput{
		Dimensions: []pitypes.DimensionKeyDetail{{
			Dimension: aws.String("db.sql.statement"),
			Status:    pitypes.DetailStatusProcessing,
			Value:     aws.String("SELECT * FROM emp"),
		}},
	}}
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	tool := rdstools.PISQLTextTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","sql_id":"ABC123"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Retryable)
	require.Contains(t, env.Summary, "PROCESSING")
}

func TestPISQLText_Execute_PIDisabled(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:       aws.String("prod-db"),
			DbiResourceId:              aws.String("db-X"),
			PerformanceInsightsEnabled: aws.Bool(false),
		}},
	}}
	tool := rdstools.PISQLTextTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","sql_id":"X"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(&fakePI{}, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "Performance Insights is not enabled")
}

func TestPISQLText_Execute_APIError(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: piEnabledInstance()}
	piAPI := &fakePI{detailsErr: errors.New("throttled")}
	tool := rdstools.PISQLTextTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","sql_id":"X"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(piAPI, rdsAPI, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestPISQLText_Execute_NoClient(t *testing.T) {
	tool := rdstools.PISQLTextTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","sql_id":"X"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

// ─── rds_query_slow_log ───────────────────────────────────────────────────────

func TestSlowLog_Metadata(t *testing.T) {
	tool := rdstools.SlowLogTool{}
	require.Equal(t, "rds_query_slow_log", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestSlowLog_Validate(t *testing.T) {
	tool := rdstools.SlowLogTool{}
	t.Run("default query + limit", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
		require.Nil(t, failEnv)
		a := args.(rdstools.SlowLogArgs)
		require.NotEmpty(t, a.QueryString)
		require.Equal(t, int32(100), a.Limit)
	})
	t.Run("custom query + limit", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","query_string":"fields @message","limit":50}`))
		require.Nil(t, failEnv)
		a := args.(rdstools.SlowLogArgs)
		require.Equal(t, "fields @message", a.QueryString)
		require.Equal(t, int32(50), a.Limit)
	})
	t.Run("limit too high", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"d","limit":5000}`))
		require.NotNil(t, failEnv)
	})
	t.Run("query too long", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"d","query_string":"` + strings.Repeat("x", 4097) + `"}`))
		require.NotNil(t, failEnv)
	})
	t.Run("missing id", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{}`))
		require.NotNil(t, failEnv)
	})
	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`nope`))
		require.NotNil(t, failEnv)
	})
	t.Run("id too long", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"` + longID + `"}`))
		require.NotNil(t, failEnv)
	})
}

func TestSlowLog_Execute_OK(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:         aws.String("prod-db"),
			DbiResourceId:                aws.String("db-ABC"),
			Engine:                       aws.String("mysql"),
			EnabledCloudwatchLogsExports: []string{"slowquery", "error"},
		}},
	}}
	cwl := &fakeCWL{
		startOut: &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{
			Status: cwltypes.QueryStatusComplete,
			Results: [][]cwltypes.ResultField{{
				{Field: aws.String("@message"), Value: aws.String("slow query took 5s")},
			}},
		}},
	}
	tool := rdstools.SlowLogTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 row")
	var rows []map[string]string
	require.NoError(t, json.Unmarshal(env.Data, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "slow query took 5s", rows[0]["@message"])
}

func TestSlowLog_Execute_Aurora(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:         aws.String("aurora-1"),
			DBClusterIdentifier:          aws.String("aurora-cluster"),
			DbiResourceId:                aws.String("db-AURORA"),
			Engine:                       aws.String("aurora-mysql"),
			EnabledCloudwatchLogsExports: []string{"slowquery"},
		}},
	}}
	cwl := &fakeCWL{
		startOut: &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{
			Status: cwltypes.QueryStatusComplete,
			Results: [][]cwltypes.ResultField{{
				{Field: aws.String("@message"), Value: aws.String("aurora slow")},
			}},
		}},
	}
	tool := rdstools.SlowLogTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"aurora-1"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	// Aurora resolves to the cluster-scoped log group; the summary reports 1 group.
	require.Contains(t, env.Summary, "1 log group")
}

func TestSlowLog_Execute_ExportsDisabled(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:         aws.String("prod-db"),
			DbiResourceId:                aws.String("db-ABC"),
			EnabledCloudwatchLogsExports: nil,
		}},
	}}
	cwl := &fakeCWL{}
	tool := rdstools.SlowLogTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "does not export")
}

func TestSlowLog_Execute_NoClient(t *testing.T) {
	tool := rdstools.SlowLogTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestSlowLog_Execute_NoLogsClient(t *testing.T) {
	deps := tools.Deps{AWS: &clients.AWSClients{RDS: &fakeRDS{instOut: piEnabledInstance()}}, Breakers: guard.NewBreakers()}
	tool := rdstools.SlowLogTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestSlowLog_Execute_InstanceNotFound(t *testing.T) {
	rdsAPI := &fakeRDS{instErr: &rdstypes.DBInstanceNotFoundFault{Message: aws.String("nope")}}
	tool := rdstools.SlowLogTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"ghost"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, &fakeCWL{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestSlowLog_Execute_WindowInvalid(t *testing.T) {
	tool := rdstools.SlowLogTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","start_time":"bogus"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, &fakeRDS{instOut: piEnabledInstance()}, &fakeCWL{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestSlowLog_Execute_QueryFailed(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:         aws.String("prod-db"),
			DbiResourceId:                aws.String("db-ABC"),
			Engine:                       aws.String("postgres"),
			EnabledCloudwatchLogsExports: []string{"postgresql"},
		}},
	}}
	cwl := &fakeCWL{
		startOut:   &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{Status: cwltypes.QueryStatusFailed}},
	}
	tool := rdstools.SlowLogTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// TestSlowLog_PIBreakerOpen_StillWorks verifies a tripped PI breaker does not
// short-circuit the log-backed slow-log tool, which only needs RDS + Logs.
func TestSlowLog_PIBreakerOpen_StillWorks(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _ = breakers.PI.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier:         aws.String("prod-db"),
			DbiResourceId:                aws.String("db-ABC"),
			Engine:                       aws.String("mysql"),
			EnabledCloudwatchLogsExports: []string{"slowquery"},
		}},
	}}
	cwl := &fakeCWL{
		startOut: &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{
			Status: cwltypes.QueryStatusComplete,
			Results: [][]cwltypes.ResultField{{
				{Field: aws.String("@message"), Value: aws.String("slow")},
			}},
		}},
	}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{RDS: rdsAPI, CloudWatchLogs: cwl},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
	tool := rdstools.SlowLogTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

// ─── rds_enhanced_os_metrics ──────────────────────────────────────────────────

func TestEnhancedOS_Metadata(t *testing.T) {
	tool := rdstools.EnhancedOSMetricsTool{}
	require.Equal(t, "rds_enhanced_os_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestEnhancedOS_Validate(t *testing.T) {
	tool := rdstools.EnhancedOSMetricsTool{}
	t.Run("default limit", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
		require.Nil(t, failEnv)
		a := args.(rdstools.EnhancedOSMetricsArgs)
		require.Equal(t, int32(5), a.Limit)
	})
	t.Run("limit too high", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"d","limit":100}`))
		require.NotNil(t, failEnv)
	})
	t.Run("missing id", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{}`))
		require.NotNil(t, failEnv)
	})
	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`nope`))
		require.NotNil(t, failEnv)
	})
	t.Run("id too long", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"` + longID + `"}`))
		require.NotNil(t, failEnv)
	})
}

func TestEnhancedOS_Execute_OK(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier: aws.String("prod-db"),
			DbiResourceId:        aws.String("db-ABC"),
			MonitoringInterval:   aws.Int32(60),
		}},
	}}
	cwl := &fakeCWL{
		startOut: &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{
			Status: cwltypes.QueryStatusComplete,
			Results: [][]cwltypes.ResultField{{
				{Field: aws.String("@message"), Value: aws.String(`{"cpuUtilization":{"total":42}}`)},
			}},
		}},
	}
	tool := rdstools.EnhancedOSMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Enhanced OS metrics")
}

func TestEnhancedOS_Execute_MonitoringDisabled(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier: aws.String("prod-db"),
			DbiResourceId:        aws.String("db-ABC"),
			MonitoringInterval:   aws.Int32(0),
		}},
	}}
	tool := rdstools.EnhancedOSMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, &fakeCWL{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "Enhanced Monitoring is not enabled")
}

func TestEnhancedOS_Execute_NoResourceID(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier: aws.String("prod-db"),
			MonitoringInterval:   aws.Int32(60),
		}},
	}}
	tool := rdstools.EnhancedOSMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, &fakeCWL{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "resource ID")
}

func TestEnhancedOS_Execute_NoClient(t *testing.T) {
	tool := rdstools.EnhancedOSMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestEnhancedOS_Execute_NoLogsClient(t *testing.T) {
	deps := tools.Deps{AWS: &clients.AWSClients{RDS: &fakeRDS{instOut: piEnabledInstance()}}, Breakers: guard.NewBreakers()}
	tool := rdstools.EnhancedOSMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestEnhancedOS_Execute_QueryError(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier: aws.String("prod-db"),
			DbiResourceId:        aws.String("db-ABC"),
			MonitoringInterval:   aws.Int32(60),
		}},
	}}
	cwl := &fakeCWL{startErr: errors.New("throttled")}
	tool := rdstools.EnhancedOSMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestEnhancedOS_Execute_NoSamples(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier: aws.String("prod-db"),
			DbiResourceId:        aws.String("db-ABC"),
			MonitoringInterval:   aws.Int32(60),
		}},
	}}
	cwl := &fakeCWL{
		startOut:   &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{Status: cwltypes.QueryStatusComplete}},
	}
	tool := rdstools.EnhancedOSMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithPI(nil, rdsAPI, cwl))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "no samples")
}

// TestResolveDBInstance_RDSBreakerOpen verifies the RDS resolve step routes
// through the RDS breaker: tripping it surfaces breaker_open.
func TestResolveDBInstance_RDSBreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _ = breakers.RDS.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{PI: &fakePI{}, RDS: &fakeRDS{instOut: piEnabledInstance()}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestPISQLText_Execute_ByteTruncated(t *testing.T) {
	piAPI := &fakePI{detailsOut: &pi.GetDimensionKeyDetailsOutput{
		Dimensions: []pitypes.DimensionKeyDetail{{
			Dimension: aws.String("db.sql.statement"),
			Status:    pitypes.DetailStatusAvailable,
			Value:     aws.String("SELECT * FROM employees WHERE id = 1"),
		}},
	}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{PI: piAPI, RDS: &fakeRDS{instOut: piEnabledInstance()}},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 1},
	}
	tool := rdstools.PISQLTextTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","sql_id":"ABC"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
}

func TestEnhancedOS_Execute_ByteTruncated(t *testing.T) {
	rdsAPI := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier: aws.String("prod-db"),
			DbiResourceId:        aws.String("db-ABC"),
			MonitoringInterval:   aws.Int32(60),
		}},
	}}
	cwl := &fakeCWL{
		startOut: &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-1")},
		resultsSeq: []*cloudwatchlogs.GetQueryResultsOutput{{
			Status: cwltypes.QueryStatusComplete,
			Results: [][]cwltypes.ResultField{{
				{Field: aws.String("@message"), Value: aws.String(`{"cpuUtilization":{"total":42},"memory":{"free":1024}}`)},
			}},
		}},
	}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{RDS: rdsAPI, CloudWatchLogs: cwl},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 1},
	}
	tool := rdstools.EnhancedOSMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
}

// TestPIDBLoad_Execute_NilBreakers exercises the breaker-nil fallback paths in
// withPIBreaker / withRDSBreaker (Deps with no Breakers set still works).
func TestPIDBLoad_Execute_NilBreakers(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	piAPI := &fakePI{metricsOut: &pi.GetResourceMetricsOutput{
		MetricList: []pitypes.MetricKeyDataPoints{{
			Key:        &pitypes.ResponseResourceMetricKey{Metric: aws.String("db.load.avg")},
			DataPoints: []pitypes.DataPoint{{Timestamp: aws.Time(ts), Value: aws.Float64(1)}},
		}},
	}}
	deps := tools.Deps{
		AWS:    &clients.AWSClients{PI: piAPI, RDS: &fakeRDS{instOut: piEnabledInstance()}},
		Limits: tools.Limits{MaxToolBytes: 64 * 1024},
		// Breakers intentionally nil.
	}
	tool := rdstools.PIDBLoadTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}
