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
