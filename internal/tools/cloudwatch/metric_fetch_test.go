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
)

func fetchQueries() []cwtools.MetricQuery {
	return []cwtools.MetricQuery{
		{
			Namespace:  "AWS/ElastiCache",
			MetricName: "Evictions",
			Dimensions: []cwtools.Dimension{{Name: "CacheClusterId", Value: "c1"}},
			Statistic:  "Sum",
			Period:     60,
		},
		{
			Namespace:  "AWS/ElastiCache",
			MetricName: "CurrConnections",
			Dimensions: []cwtools.Dimension{{Name: "CacheClusterId", Value: "c1"}},
			Statistic:  "Average",
			Period:     60,
		},
	}
}

func TestFetchMetrics_NoClient(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	series, env, err := cwtools.FetchMetrics(context.Background(), tools.Deps{}, "x_tool", fetchQueries(), start, end)
	require.NoError(t, err)
	require.NotNil(t, env)
	assert.Nil(t, series)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "requires AWS access")
}

func TestFetchMetrics_OK_MapsByID(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	// Return results out of order (m1 before m0) to prove id-based mapping.
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{
			{
				Id:         aws.String("m1"),
				Label:      aws.String("CurrConnections"),
				StatusCode: cwtypes.StatusCodeComplete,
				Timestamps: []time.Time{ts},
				Values:     []float64{42},
			},
			{
				Id:         aws.String("m0"),
				Label:      aws.String("Evictions"),
				StatusCode: cwtypes.StatusCodeComplete,
				Timestamps: []time.Time{ts, ts.Add(time.Minute)},
				Values:     []float64{1, 2},
			},
		},
	}}
	start := ts.Add(-time.Hour)
	series, env, err := cwtools.FetchMetrics(context.Background(), depsWithCW(cw, nil), "x_tool", fetchQueries(), start, ts)
	require.NoError(t, err)
	require.Nil(t, env)
	require.Len(t, series, 2)
	// series[0] corresponds to the first query (Evictions / m0).
	assert.Equal(t, "Evictions", series[0].MetricName)
	assert.Len(t, series[0].Points, 2)
	assert.Equal(t, "2", series[0].Points[1].Value)
	// series[1] corresponds to the second query (CurrConnections / m1).
	assert.Equal(t, "CurrConnections", series[1].MetricName)
	require.Len(t, series[1].Points, 1)
	assert.Equal(t, "42", series[1].Points[0].Value)
	// Verify the request carried both queries with their dimensions.
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 2)
	assert.Equal(t, "Sum", aws.ToString(cw.lastGetIn.MetricDataQueries[0].MetricStat.Stat))
}

func TestFetchMetrics_MissingResultLeavesEmptySeries(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	// Only one of the two queries comes back; the other must still appear with
	// an empty point list (named by its query).
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:         aws.String("m0"),
			StatusCode: cwtypes.StatusCodeComplete,
			Timestamps: []time.Time{ts},
			Values:     []float64{1},
		}},
	}}
	series, env, err := cwtools.FetchMetrics(context.Background(), depsWithCW(cw, nil), "x_tool", fetchQueries(), ts.Add(-time.Hour), ts)
	require.NoError(t, err)
	require.Nil(t, env)
	require.Len(t, series, 2)
	assert.Len(t, series[0].Points, 1)
	assert.Equal(t, "CurrConnections", series[1].MetricName)
	assert.Empty(t, series[1].Points)
}

func TestFetchMetrics_MismatchedTimestampsAndValues(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	// More timestamps than values: the extra timestamp must be skipped, not panic.
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:         aws.String("m0"),
			StatusCode: cwtypes.StatusCodeComplete,
			Timestamps: []time.Time{ts, ts.Add(time.Minute), ts.Add(2 * time.Minute)},
			Values:     []float64{1, 2},
		}},
	}}
	series, env, err := cwtools.FetchMetrics(context.Background(), depsWithCW(cw, nil), "x_tool", fetchQueries()[:1], ts.Add(-time.Hour), ts)
	require.NoError(t, err)
	require.Nil(t, env)
	require.Len(t, series, 1)
	assert.Len(t, series[0].Points, 2)
}

func TestFetchMetrics_RejectsTooManyDatapoints(t *testing.T) {
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	// 8-day span at 60s period = 11520 datapoints per metric, over the 1440 cap.
	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(8 * 24 * time.Hour)
	q := []cwtools.MetricQuery{{
		Namespace:  "AWS/ElastiCache",
		MetricName: "Evictions",
		Dimensions: []cwtools.Dimension{{Name: "CacheClusterId", Value: "c1"}},
		Statistic:  "Sum",
		Period:     60,
	}}
	series, env, err := cwtools.FetchMetrics(context.Background(), depsWithCW(cw, nil), "x_tool", q, start, end)
	require.NoError(t, err)
	require.NotNil(t, env)
	assert.Nil(t, series)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "exceeds the cap")
	// The request must be rejected before any SDK call.
	assert.Nil(t, cw.lastGetIn)
}

func TestFetchMetrics_ScalesMaxDatapointsByQueryCount(t *testing.T) {
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	_, env, err := cwtools.FetchMetrics(context.Background(), depsWithCW(cw, nil), "x_tool", fetchQueries(), time.Now().Add(-time.Hour), time.Now())
	require.NoError(t, err)
	require.Nil(t, env)
	require.NotNil(t, cw.lastGetIn)
	// Two queries → MaxDatapoints scaled to 2 × 1440.
	assert.Equal(t, int32(2880), aws.ToInt32(cw.lastGetIn.MaxDatapoints))
}

func TestFetchMetrics_MissingResultMarshalsEmptyArray(t *testing.T) {
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	series, env, err := cwtools.FetchMetrics(context.Background(), depsWithCW(cw, nil), "x_tool", fetchQueries()[:1], time.Now().Add(-time.Hour), time.Now())
	require.NoError(t, err)
	require.Nil(t, env)
	require.Len(t, series, 1)
	// Points must be a non-nil empty slice so it marshals as [] not null.
	assert.NotNil(t, series[0].Points)
	b, _ := json.Marshal(series[0])
	assert.Contains(t, string(b), `"points":[]`)
}

func TestFetchMetrics_APIError(t *testing.T) {
	cw := &fakeCW{getErr: errors.New("boom")}
	series, env, err := cwtools.FetchMetrics(context.Background(), depsWithCW(cw, nil), "x_tool", fetchQueries(), time.Now().Add(-time.Hour), time.Now())
	require.Error(t, err)
	assert.Nil(t, series)
	assert.Nil(t, env)
}

func TestFetchMetrics_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _ = breakers.CloudWatch.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: &fakeCW{}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	_, env, err := cwtools.FetchMetrics(context.Background(), deps, "x_tool", fetchQueries(), time.Now().Add(-time.Hour), time.Now())
	// Breaker-open surfaces as a returned error for the caller to map.
	require.Error(t, err)
	assert.Nil(t, env)
	assert.True(t, guard.IsOpenCircuit(err))
}

func TestResolveWindow_Defaults(t *testing.T) {
	start, end, env := cwtools.ResolveWindow(tools.Deps{}, "", "")
	require.Nil(t, env)
	assert.WithinDuration(t, time.Now().UTC(), end, 5*time.Second)
	assert.Equal(t, time.Hour, end.Sub(start))
}

func TestResolveWindow_Explicit(t *testing.T) {
	start, end, env := cwtools.ResolveWindow(tools.Deps{}, "2026-05-31T00:00:00Z", "2026-05-31T06:00:00Z")
	require.Nil(t, env)
	assert.Equal(t, 6*time.Hour, end.Sub(start))
}

func TestResolveWindow_BadStart(t *testing.T) {
	_, _, env := cwtools.ResolveWindow(tools.Deps{}, "nope", "")
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestResolveWindow_TooLarge(t *testing.T) {
	_, _, env := cwtools.ResolveWindow(tools.Deps{}, "2026-05-01T00:00:00Z", "2026-05-10T00:00:00Z")
	require.NotNil(t, env)
	assert.Contains(t, env.Summary, "maximum")
}
