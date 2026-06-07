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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
	ectools "github.com/devops-thiago/opsllama/internal/tools/elasticache"
	rdstools "github.com/devops-thiago/opsllama/internal/tools/rds"
)

type countingCW struct {
	fakeCW
	calls int
}

func (c *countingCW) GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	c.calls++
	return c.fakeCW.GetMetricData(ctx, in, optFns...)
}

func TestFetchMetricsBulk_MultiNamespace(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{
			{Id: aws.String("a"), Timestamps: []time.Time{ts}, Values: []float64{1}},
			{Id: aws.String("b"), Timestamps: []time.Time{ts}, Values: []float64{2}},
		},
	}}
	deps := depsWithCW(cw, nil)
	specs := []cwtools.NamespacedMetricSpec{
		{Namespace: "AWS/RDS", MetricSpec: cwtools.MetricSpec{ID: "a", MetricName: "CPUUtilization", Stat: "Average", Period: 300, Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}}}},
		{Namespace: "AWS/EC2", MetricSpec: cwtools.MetricSpec{ID: "b", MetricName: "CPUUtilization", Stat: "Average", Period: 300, Dimensions: []cwtools.Dimension{{Name: "InstanceId", Value: "i-1"}}}},
	}
	start := ts.Add(-time.Hour)
	series, total, env, err := cwtools.FetchMetricsBulk(context.Background(), deps, specs, start, ts)
	require.NoError(t, err)
	require.Nil(t, env)
	require.Len(t, series, 2)
	assert.Equal(t, 2, total)
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 2)
	assert.Equal(t, "AWS/RDS", aws.ToString(cw.lastGetIn.MetricDataQueries[0].MetricStat.Metric.Namespace))
	assert.Equal(t, "AWS/EC2", aws.ToString(cw.lastGetIn.MetricDataQueries[1].MetricStat.Metric.Namespace))
}

func TestPrefetchTurnMetrics_SingleGetMetricDataForRDS(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &countingCW{fakeCW: fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{
			{Id: aws.String("connections"), Label: aws.String("DatabaseConnections"), StatusCode: cwtypes.StatusCodeComplete, Timestamps: []time.Time{ts}, Values: []float64{10}},
			{Id: aws.String("read_iops"), Label: aws.String("ReadIOPS"), StatusCode: cwtypes.StatusCodeComplete, Timestamps: []time.Time{ts}, Values: []float64{5}},
			{Id: aws.String("cpu_utilization"), Label: aws.String("CPUUtilization"), StatusCode: cwtypes.StatusCodeComplete, Timestamps: []time.Time{ts}, Values: []float64{42}},
		},
	}}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})
	reg.Register(rdstools.GetIOMetricsTool{})
	reg.Register(rdstools.GetCapacityMetricsTool{})

	raw := `{"db_instance_identifier":"prod-db","period":300}`
	calls := []cwtools.ToolCallInput{
		{Name: "rds_get_connections_metric", RawArgs: json.RawMessage(raw)},
		{Name: "rds_get_io_metrics", RawArgs: json.RawMessage(raw)},
		{Name: "rds_get_capacity_metrics", RawArgs: json.RawMessage(raw)},
	}
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, calls)
	assert.Equal(t, 1, cw.calls)

	// Each tool reads its partition from the turn cache without extra API calls.
	connArgs, _ := rdstools.GetConnectionsMetricTool{}.Validate(json.RawMessage(raw))
	env, err := rdstools.GetConnectionsMetricTool{}.Execute(context.Background(), connArgs, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Equal(t, 1, cw.calls)

	ioArgs, _ := rdstools.GetIOMetricsTool{}.Validate(json.RawMessage(raw))
	env, err = rdstools.GetIOMetricsTool{}.Execute(context.Background(), ioArgs, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Equal(t, 1, cw.calls)
}

func TestFetchForTurn_PartialMetricStatus(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{
			{Id: aws.String("ok"), StatusCode: cwtypes.StatusCodeComplete, Timestamps: []time.Time{ts}, Values: []float64{1}},
			{Id: aws.String("bad"), StatusCode: cwtypes.StatusCodeInternalError, Timestamps: nil, Values: nil},
		},
	}}
	deps := depsWithCW(cw, nil)
	specs := []cwtools.NamespacedMetricSpec{
		{Namespace: "AWS/RDS", MetricSpec: cwtools.MetricSpec{ID: "ok", MetricName: "CPUUtilization", Stat: "Average", Period: 300, Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}}}},
		{Namespace: "AWS/RDS", MetricSpec: cwtools.MetricSpec{ID: "bad", MetricName: "ReadIOPS", Stat: "Average", Period: 300, Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}}}},
	}
	start := ts.Add(-time.Hour)
	series, _, env, err := cwtools.FetchMetricsBulk(context.Background(), deps, specs, start, ts)
	require.NoError(t, err)
	require.Nil(t, env)
	require.Len(t, series, 2)
	assert.Equal(t, string(cwtypes.StatusCodeComplete), series[0].StatusCode)
	assert.Equal(t, string(cwtypes.StatusCodeInternalError), series[1].StatusCode)
}

func TestFetchForTurn_MissingResultReturnsEmptySeries(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id: aws.String("connections"), Timestamps: []time.Time{ts}, Values: []float64{1},
		}},
	}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Clock:    fixedClock{t: ts},
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})
	raw := `{"db_instance_identifier":"prod-db","period":300}`
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{
		{Name: "rds_get_connections_metric", RawArgs: json.RawMessage(raw)},
	})

	start, end, wenv := cwtools.ResolveMetricWindow(deps, "", "")
	require.Nil(t, wenv)
	groupKey := cwtools.MetricBatchGroupKey("rds", "prod-db", 300, start, end)
	specs := []cwtools.MetricSpec{{
		ID: "connections", MetricName: "DatabaseConnections", Stat: "Average", Period: 300,
		Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "prod-db"}},
	}, {
		ID: "missing", MetricName: "ReadIOPS", Stat: "Average", Period: 300,
		Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "prod-db"}},
	}}
	series, total, env, err := cwtools.FetchForTurn(context.Background(), deps, cwtools.TurnMetricRequest{
		GroupKey:  groupKey,
		Namespace: "AWS/RDS",
		Specs:     specs,
		Start:     start,
		End:       end,
	})
	require.NoError(t, err)
	require.Nil(t, env)
	require.Len(t, series, 2)
	assert.Equal(t, "connections", series[0].ID)
	assert.Equal(t, "missing", series[1].ID)
	assert.Empty(t, series[1].Points)
	assert.Equal(t, 1, total)
}

func TestBeginTurnBatch_NilState(t *testing.T) {
	cwtools.BeginTurnBatch(tools.Deps{})
}

func TestTurnBatchActive(t *testing.T) {
	deps := tools.Deps{State: &tools.ToolState{}}
	assert.False(t, cwtools.TurnBatchActive(deps))
	cwtools.BeginTurnBatch(deps)
	assert.True(t, cwtools.TurnBatchActive(deps))
}

func TestPrefetchTurnMetrics_NoOpWithoutBatchOrRegistry(t *testing.T) {
	cw := &countingCW{}
	deps := tools.Deps{AWS: &clients.AWSClients{CloudWatch: cw}, State: &tools.ToolState{}}
	cwtools.PrefetchTurnMetrics(context.Background(), deps, nil, nil)
	assert.Equal(t, 0, cw.calls)

	cwtools.PrefetchTurnMetrics(context.Background(), tools.Deps{}, tools.NewRegistry(), nil)
	assert.Equal(t, 0, cw.calls)
}

func TestPrefetchTurnMetrics_SkipsInvalidAndUnknownTools(t *testing.T) {
	cw := &countingCW{fakeCW: fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})

	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{
		{Name: "unknown_tool", RawArgs: json.RawMessage(`{}`)},
		{Name: "rds_get_connections_metric", RawArgs: json.RawMessage(`{"db_instance_identifier":""}`)},
	})
	assert.Equal(t, 0, cw.calls)
}

func TestFetchForTurn_FallbackWithoutBatch(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id: aws.String("connections"), Timestamps: []time.Time{ts}, Values: []float64{1},
		}},
	}}
	deps := depsWithCW(cw, nil)
	specs := []cwtools.MetricSpec{{
		ID: "connections", MetricName: "DatabaseConnections", Stat: "Average", Period: 300,
		Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}},
	}}
	series, total, env, err := cwtools.FetchForTurn(context.Background(), deps, cwtools.TurnMetricRequest{
		GroupKey: "missing", Namespace: "AWS/RDS", Specs: specs,
		Start: ts.Add(-time.Hour), End: ts,
	})
	require.NoError(t, err)
	require.Nil(t, env)
	assert.Equal(t, 1, total)
	require.Len(t, series, 1)
}

func TestFetchForTurn_GroupNotFoundFallback(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &countingCW{fakeCW: fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id: aws.String("connections"), Timestamps: []time.Time{ts}, Values: []float64{1},
		}},
	}}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	cwtools.BeginTurnBatch(deps)
	specs := []cwtools.MetricSpec{{
		ID: "connections", MetricName: "DatabaseConnections", Stat: "Average", Period: 300,
		Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}},
	}}
	_, _, _, err := cwtools.FetchForTurn(context.Background(), deps, cwtools.TurnMetricRequest{
		GroupKey: "rds:other:300::", Namespace: "AWS/RDS", Specs: specs,
		Start: ts.Add(-time.Hour), End: ts,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, cw.calls)
}

func TestPrefetchTurnMetrics_GroupFetchEnvPropagates(t *testing.T) {
	cw := &countingCW{}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetIOMetricsTool{})

	raw := `{"db_instance_identifier":"prod-db","period":300,"start_time":"2026-05-29T00:00:00Z","end_time":"2026-05-31T00:00:00Z"}`
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{
		{Name: "rds_get_io_metrics", RawArgs: json.RawMessage(raw)},
	})
	assert.Equal(t, 0, cw.calls)

	ioArgs, _ := rdstools.GetIOMetricsTool{}.Validate(json.RawMessage(raw))
	env, err := rdstools.GetIOMetricsTool{}.Execute(context.Background(), ioArgs, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Equal(t, 0, cw.calls)
}

func TestPrefetchTurnMetrics_GroupFetchErrPropagates(t *testing.T) {
	cw := &countingCW{fakeCW: fakeCW{getErr: errors.New("throttled")}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})

	raw := `{"db_instance_identifier":"prod-db","period":300}`
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{
		{Name: "rds_get_connections_metric", RawArgs: json.RawMessage(raw)},
	})
	assert.Equal(t, 1, cw.calls)

	connArgs, _ := rdstools.GetConnectionsMetricTool{}.Validate(json.RawMessage(raw))
	env, err := rdstools.GetConnectionsMetricTool{}.Execute(context.Background(), connArgs, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestPrefetchTurnMetrics_SingleGetMetricDataForElastiCache(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &countingCW{fakeCW: fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{
			{Id: aws.String("evictions_m0"), Timestamps: []time.Time{ts}, Values: []float64{1}},
			{Id: aws.String("capacity_m0"), Timestamps: []time.Time{ts}, Values: []float64{2}},
		},
	}}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(ectools.GetEvictionsMetricTool{})
	reg.Register(ectools.GetCapacityMetricsTool{})

	raw := `{"cache_cluster_id":"prod-redis-001","period":60}`
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{
		{Name: "elasticache_get_evictions_metric", RawArgs: json.RawMessage(raw)},
		{Name: "elasticache_get_capacity_metrics", RawArgs: json.RawMessage(raw)},
	})
	assert.Equal(t, 1, cw.calls)

	evArgs, _ := ectools.GetEvictionsMetricTool{}.Validate(json.RawMessage(raw))
	env, err := ectools.GetEvictionsMetricTool{}.Execute(context.Background(), evArgs, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Equal(t, 1, cw.calls)
}

func TestFetchMetricsBulk_DuplicateQueryIDRejected(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	deps := depsWithCW(&fakeCW{}, nil)
	specs := []cwtools.NamespacedMetricSpec{
		{Namespace: "AWS/RDS", MetricSpec: cwtools.MetricSpec{ID: "dup", MetricName: "CPUUtilization", Stat: "Average", Period: 300, Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}}}},
		{Namespace: "AWS/RDS", MetricSpec: cwtools.MetricSpec{ID: "dup", MetricName: "ReadIOPS", Stat: "Average", Period: 300, Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}}}},
	}
	_, _, env, err := cwtools.FetchMetricsBulk(context.Background(), deps, specs, ts.Add(-time.Hour), ts)
	require.NoError(t, err)
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestFetchMetricsBulk_EmptyNamespaceRejected(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &countingCW{}
	deps := depsWithCW(cw, nil)
	specs := []cwtools.NamespacedMetricSpec{
		{Namespace: "", MetricSpec: cwtools.MetricSpec{ID: "a", MetricName: "CPUUtilization", Stat: "Average", Period: 300, Dimensions: []cwtools.Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}}}},
	}
	_, _, env, err := cwtools.FetchMetricsBulk(context.Background(), deps, specs, ts.Add(-time.Hour), ts)
	require.NoError(t, err)
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Equal(t, 0, cw.calls)
}

func TestPrefetchTurnMetrics_DeduplicatesRepeatedToolCalls(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &countingCW{fakeCW: fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id: aws.String("connections"), Timestamps: []time.Time{ts}, Values: []float64{10},
		}},
	}}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})

	raw := `{"db_instance_identifier":"prod-db","period":300}`
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{
		{Name: "rds_get_connections_metric", RawArgs: json.RawMessage(raw)},
		{Name: "rds_get_connections_metric", RawArgs: json.RawMessage(raw)},
	})
	assert.Equal(t, 1, cw.calls)
	require.NotNil(t, cw.lastGetIn)
	assert.Len(t, cw.lastGetIn.MetricDataQueries, 1)
}

type fakeCoalescer struct{}

func (fakeCoalescer) IsMetricTurnCoalescer() {}

type fixedClock struct{ t time.Time }

func (f fixedClock) Now() time.Time { return f.t }

type mutatingClock struct{ t time.Time }

func (m *mutatingClock) Now() time.Time { return m.t }

func TestResolveMetricWindow_UsesTurnAnchor(t *testing.T) {
	anchor := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	clock := &mutatingClock{t: anchor}
	deps := tools.Deps{
		Clock: clock,
		State: &tools.ToolState{},
	}
	cwtools.BeginTurnBatch(deps)
	clock.t = anchor.Add(30 * time.Second)

	start, end, env := cwtools.ResolveMetricWindow(deps, "", "")
	require.Nil(t, env)
	assert.Equal(t, anchor, end)
	assert.Equal(t, anchor.Add(-time.Hour), start)
}

func TestTurnBatch_WrongCoalescerTypeIgnored(t *testing.T) {
	deps := tools.Deps{State: &tools.ToolState{MetricTurn: fakeCoalescer{}}}
	assert.False(t, cwtools.TurnBatchActive(deps))
}
