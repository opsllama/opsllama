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

package elasticache_test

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
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
	ectools "github.com/devops-thiago/opsllama/internal/tools/elasticache"
)

// ─── fakes ──────────────────────────────────────────────────────────────────

type fakeEC struct {
	clustersOut *elasticache.DescribeCacheClustersOutput
	clustersErr error
	lastCluster *elasticache.DescribeCacheClustersInput

	eventsOut  *elasticache.DescribeEventsOutput
	eventsErr  error
	lastEvents *elasticache.DescribeEventsInput
}

func (f *fakeEC) DescribeCacheClusters(_ context.Context, in *elasticache.DescribeCacheClustersInput, _ ...func(*elasticache.Options)) (*elasticache.DescribeCacheClustersOutput, error) {
	f.lastCluster = in
	return f.clustersOut, f.clustersErr
}

func (f *fakeEC) DescribeEvents(_ context.Context, in *elasticache.DescribeEventsInput, _ ...func(*elasticache.Options)) (*elasticache.DescribeEventsOutput, error) {
	f.lastEvents = in
	return f.eventsOut, f.eventsErr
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

func deps(ec clients.ElastiCacheAPI, cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{ElastiCache: ec, CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

// ─── elasticache_describe_cluster ───────────────────────────────────────────

func TestDescribeCluster_Metadata(t *testing.T) {
	tool := ectools.DescribeClusterTool{}
	require.Equal(t, "elasticache_describe_cluster", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeCluster_Validate(t *testing.T) {
	tool := ectools.DescribeClusterTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"cache_cluster_id":"prod-redis-001"}`, true},
		{"bad json", `nope`, false},
		{"missing id", `{}`, false},
		{"empty id", `{"cache_cluster_id":"   "}`, false},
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

func TestDescribeCluster_Execute_NoClient(t *testing.T) {
	tool := ectools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeCluster_Execute_OK(t *testing.T) {
	ct := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	ec := &fakeEC{clustersOut: &elasticache.DescribeCacheClustersOutput{
		CacheClusters: []ectypes.CacheCluster{{
			CacheClusterId:            aws.String("prod-redis-001"),
			CacheClusterStatus:        aws.String("available"),
			Engine:                    aws.String("redis"),
			EngineVersion:             aws.String("7.1"),
			CacheNodeType:             aws.String("cache.r6g.large"),
			NumCacheNodes:             aws.Int32(1),
			ReplicationGroupId:        aws.String("prod-redis"),
			PreferredAvailabilityZone: aws.String("us-east-1a"),
			CacheClusterCreateTime:    &ct,
			CacheNodes: []ectypes.CacheNode{{
				CacheNodeId:              aws.String("0001"),
				CacheNodeStatus:          aws.String("available"),
				CustomerAvailabilityZone: aws.String("us-east-1a"),
			}},
		}},
	}}
	tool := ectools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"prod-redis-001"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "available")
	require.Contains(t, env.Summary, "redis")
	// ShowCacheNodeInfo must be requested so node-level status is returned.
	require.NotNil(t, ec.lastCluster)
	require.True(t, aws.ToBool(ec.lastCluster.ShowCacheNodeInfo))
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "available", got["status"])
	require.Equal(t, "cache.r6g.large", got["node_type"])
}

func TestDescribeCluster_Execute_NotFound(t *testing.T) {
	ec := &fakeEC{clustersOut: &elasticache.DescribeCacheClustersOutput{}}
	tool := ectools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"missing"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "No ElastiCache cluster")
}

func TestDescribeCluster_Execute_APIError(t *testing.T) {
	ec := &fakeEC{clustersErr: errors.New("access denied")}
	tool := ectools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// ─── metric tools ───────────────────────────────────────────────────────────

func metricOutput(id string) *cloudwatch.GetMetricDataOutput {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	return &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:         aws.String(id),
			Label:      aws.String("label"),
			StatusCode: cwtypes.StatusCodeComplete,
			Timestamps: []time.Time{ts, ts.Add(time.Minute)},
			Values:     []float64{1, 2},
		}},
	}
}

func TestEvictionsMetric_OK(t *testing.T) {
	cw := &fakeCW{getOut: metricOutput("m0")}
	tool := ectools.GetEvictionsMetricTool{}
	require.Equal(t, "elasticache_get_evictions_metric", tool.Name())
	args, failEnv := tool.Validate(json.RawMessage(`{"cache_cluster_id":"prod-redis-001"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 datapoint")
	// The CacheClusterId dimension and the Evictions metric must be requested.
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 1)
	q := cw.lastGetIn.MetricDataQueries[0]
	require.Equal(t, "Evictions", aws.ToString(q.MetricStat.Metric.MetricName))
	require.Equal(t, "AWS/ElastiCache", aws.ToString(q.MetricStat.Metric.Namespace))
	require.Len(t, q.MetricStat.Metric.Dimensions, 1)
	require.Equal(t, "CacheClusterId", aws.ToString(q.MetricStat.Metric.Dimensions[0].Name))
	require.Equal(t, "prod-redis-001", aws.ToString(q.MetricStat.Metric.Dimensions[0].Value))
}

func TestReplicationLagMetric_OK(t *testing.T) {
	cw := &fakeCW{getOut: metricOutput("m0")}
	tool := ectools.GetReplicationLagMetricTool{}
	require.Equal(t, "elasticache_get_replication_lag_metric", tool.Name())
	args, failEnv := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Equal(t, "ReplicationLag", aws.ToString(cw.lastGetIn.MetricDataQueries[0].MetricStat.Metric.MetricName))
}

func TestCapacityMetrics_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	results := make([]cwtypes.MetricDataResult, 0, 4)
	for i := 0; i < 4; i++ {
		results = append(results, cwtypes.MetricDataResult{
			Id:         aws.String("m" + string(rune('0'+i))),
			StatusCode: cwtypes.StatusCodeComplete,
			Timestamps: []time.Time{ts},
			Values:     []float64{float64(i)},
		})
	}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{MetricDataResults: results}}
	tool := ectools.GetCapacityMetricsTool{}
	require.Equal(t, "elasticache_get_capacity_metrics", tool.Name())
	args, failEnv := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	// All four capacity metrics requested.
	require.Len(t, cw.lastGetIn.MetricDataQueries, 4)
	names := map[string]bool{}
	for _, q := range cw.lastGetIn.MetricDataQueries {
		names[aws.ToString(q.MetricStat.Metric.MetricName)] = true
	}
	for _, want := range []string{"EngineCPUUtilization", "DatabaseMemoryUsagePercentage", "CurrConnections", "SwapUsage"} {
		require.True(t, names[want], "expected capacity metric %q", want)
	}
}

func TestMetric_Validate_BadPeriod(t *testing.T) {
	tool := ectools.GetEvictionsMetricTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1","period":61}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestMetric_Validate_MissingID(t *testing.T) {
	tool := ectools.GetCapacityMetricsTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{}`))
	require.NotNil(t, failEnv)
}

func TestMetric_Validate_Table(t *testing.T) {
	tool := ectools.GetEvictionsMetricTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid default period", `{"cache_cluster_id":"c1"}`, true},
		{"valid explicit period", `{"cache_cluster_id":"c1","period":300}`, true},
		{"zero period uses default", `{"cache_cluster_id":"c1","period":0}`, true},
		{"bad json", `nope`, false},
		{"empty id", `{"cache_cluster_id":"  "}`, false},
		{"id too long", `{"cache_cluster_id":"` + strings.Repeat("a", 257) + `"}`, false},
		{"period not multiple", `{"cache_cluster_id":"c1","period":90}`, false},
		{"period too large", `{"cache_cluster_id":"c1","period":90000}`, false},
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

func TestMetric_Execute_NoClient(t *testing.T) {
	tool := ectools.GetEvictionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
	// Metric tools read from CloudWatch but are gated behind --enable-elasticache,
	// so the message must point users at that flag, not --enable-cloudwatch.
	require.Contains(t, env.Summary, "--enable-elasticache")
}

func TestMetric_Execute_WindowTooLarge(t *testing.T) {
	tool := ectools.GetEvictionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1","start_time":"2026-05-01T00:00:00Z","end_time":"2026-05-10T00:00:00Z"}`))
	env, err := tool.Execute(context.Background(), args, deps(nil, &fakeCW{}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "maximum")
}

func TestMetric_Execute_APIError(t *testing.T) {
	tool := ectools.GetEvictionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	env, err := tool.Execute(context.Background(), args, deps(nil, &fakeCW{getErr: errors.New("boom")}))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// ─── elasticache_describe_events ────────────────────────────────────────────

func TestDescribeEvents_Metadata(t *testing.T) {
	tool := ectools.DescribeEventsTool{}
	require.Equal(t, "elasticache_describe_events", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeEvents_Validate(t *testing.T) {
	tool := ectools.DescribeEventsTool{}
	t.Run("empty ok", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{}`))
		require.Nil(t, failEnv)
	})
	t.Run("null ok", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`null`))
		require.Nil(t, failEnv)
	})
	t.Run("bad source type", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"source_type":"node"}`))
		require.NotNil(t, failEnv)
	})
	t.Run("max records too high", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"max_records":500}`))
		require.NotNil(t, failEnv)
	})
}

func TestDescribeEvents_Execute_OK(t *testing.T) {
	d := time.Date(2026, 5, 31, 9, 0, 0, 0, time.UTC)
	ec := &fakeEC{eventsOut: &elasticache.DescribeEventsOutput{
		Events: []ectypes.Event{{
			Date:             &d,
			Message:          aws.String("Failover from primary to replica completed"),
			SourceIdentifier: aws.String("prod-redis-001"),
			SourceType:       ectypes.SourceTypeCacheCluster,
		}},
	}}
	tool := ectools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"source_type":"cache-cluster","source_identifier":"prod-redis-001"}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 ElastiCache event")
	require.NotNil(t, ec.lastEvents)
	require.Equal(t, ectypes.SourceTypeCacheCluster, ec.lastEvents.SourceType)
	require.Equal(t, "prod-redis-001", aws.ToString(ec.lastEvents.SourceIdentifier))
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "cache-cluster", rows[0]["source_type"])
}

func TestDescribeEvents_Validate_Errors(t *testing.T) {
	tool := ectools.DescribeEventsTool{}
	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`nope`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})
	t.Run("source_identifier too long", func(t *testing.T) {
		raw := `{"source_identifier":"` + strings.Repeat("a", 257) + `"}`
		_, failEnv := tool.Validate(json.RawMessage(raw))
		require.NotNil(t, failEnv)
		require.Contains(t, failEnv.Summary, "source_identifier")
	})
}

func TestDescribeCluster_Validate_TooLong(t *testing.T) {
	tool := ectools.DescribeClusterTool{}
	raw := `{"cache_cluster_id":"` + strings.Repeat("a", 257) + `"}`
	_, failEnv := tool.Validate(json.RawMessage(raw))
	require.NotNil(t, failEnv)
	require.Contains(t, failEnv.Summary, "cache_cluster_id")
}

func TestDescribeEvents_Execute_ByteTruncated(t *testing.T) {
	events := make([]ectypes.Event, 0, 200)
	d := time.Date(2026, 5, 31, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 200; i++ {
		events = append(events, ectypes.Event{
			Date:             &d,
			Message:          aws.String(strings.Repeat("x", 200)),
			SourceIdentifier: aws.String("prod-redis-001"),
			SourceType:       ectypes.SourceTypeCacheCluster,
		})
	}
	ec := &fakeEC{eventsOut: &elasticache.DescribeEventsOutput{Events: events}}
	tool := ectools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	// Tiny byte budget forces output truncation.
	d2 := deps(ec, nil)
	d2.Limits.MaxToolBytes = 256
	env, err := tool.Execute(context.Background(), args, d2)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated to byte limit")
}

func TestDescribeCluster_Execute_ByteTruncated(t *testing.T) {
	nodes := make([]ectypes.CacheNode, 0, 200)
	for i := 0; i < 200; i++ {
		nodes = append(nodes, ectypes.CacheNode{
			CacheNodeId:              aws.String(strings.Repeat("n", 50)),
			CacheNodeStatus:          aws.String("available"),
			CustomerAvailabilityZone: aws.String("us-east-1a"),
		})
	}
	ec := &fakeEC{clustersOut: &elasticache.DescribeCacheClustersOutput{
		CacheClusters: []ectypes.CacheCluster{{
			CacheClusterId:     aws.String("prod-redis-001"),
			CacheClusterStatus: aws.String("available"),
			Engine:             aws.String("redis"),
			EngineVersion:      aws.String("7.1"),
			CacheNodeType:      aws.String("cache.r6g.large"),
			NumCacheNodes:      aws.Int32(200),
			CacheNodes:         nodes,
		}},
	}}
	tool := ectools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"prod-redis-001"}`))
	d2 := deps(ec, nil)
	d2.Limits.MaxToolBytes = 256
	env, err := tool.Execute(context.Background(), args, d2)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated to byte limit")
}

func TestDescribeEvents_Execute_MorePages(t *testing.T) {
	ec := &fakeEC{eventsOut: &elasticache.DescribeEventsOutput{
		Events: []ectypes.Event{{Message: aws.String("x")}},
		Marker: aws.String("next"),
	}}
	tool := ectools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "more events exist")
}

func TestDescribeEvents_Execute_NoClient(t *testing.T) {
	tool := ectools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeEvents_Execute_APIError(t *testing.T) {
	ec := &fakeEC{eventsErr: errors.New("boom")}
	tool := ectools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// ─── breaker integration ────────────────────────────────────────────────────

func TestDescribeCluster_Execute_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 6; i++ {
		_, _ = breakers.ElastiCache.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	d := tools.Deps{
		AWS:      &clients.AWSClients{ElastiCache: &fakeEC{}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	tool := ectools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	env, err := tool.Execute(context.Background(), args, d)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

// ─── metadata / schema coverage ─────────────────────────────────────────────

type metaTool interface {
	Name() string
	Description() string
	Schema() json.RawMessage
}

func TestMetricTools_Metadata(t *testing.T) {
	cases := map[string]metaTool{
		"elasticache_get_evictions_metric":       ectools.GetEvictionsMetricTool{},
		"elasticache_get_replication_lag_metric": ectools.GetReplicationLagMetricTool{},
		"elasticache_get_capacity_metrics":       ectools.GetCapacityMetricsTool{},
	}
	for wantName, tool := range cases {
		t.Run(wantName, func(t *testing.T) {
			require.Equal(t, wantName, tool.Name())
			require.NotEmpty(t, tool.Description())
			schema := tool.Schema()
			require.NotEmpty(t, schema)
			// Schema must be valid JSON.
			var m map[string]any
			require.NoError(t, json.Unmarshal(schema, &m))
		})
	}
}

func TestMetricTools_NoClient_AllPointToElastiCacheFlag(t *testing.T) {
	metricTools := []metaTool{
		ectools.GetReplicationLagMetricTool{},
		ectools.GetCapacityMetricsTool{},
	}
	for _, mt := range metricTools {
		ex := mt.(interface {
			Validate(json.RawMessage) (any, *tools.Envelope)
			Execute(context.Context, any, tools.Deps) (tools.Envelope, error)
		})
		args, failEnv := ex.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
		require.Nil(t, failEnv)
		env, err := ex.Execute(context.Background(), args, tools.Deps{})
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, env.Outcome)
		require.Contains(t, env.Summary, "--enable-elasticache")
	}
}

func TestMetric_Execute_ByteTruncated(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	times := make([]time.Time, 0, 500)
	vals := make([]float64, 0, 500)
	for i := 0; i < 500; i++ {
		times = append(times, ts.Add(time.Duration(i)*time.Minute))
		vals = append(vals, float64(i))
	}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:         aws.String("m0"),
			StatusCode: cwtypes.StatusCodeComplete,
			Timestamps: times,
			Values:     vals,
		}},
	}}
	tool := ectools.GetEvictionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	d2 := deps(nil, cw)
	d2.Limits.MaxToolBytes = 256
	env, err := tool.Execute(context.Background(), args, d2)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated to byte limit")
}

func TestMetric_Execute_ContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tool := ectools.GetEvictionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cache_cluster_id":"c1"}`))
	// A cancelled context propagates as a returned error (so the agent loop stops
	// promptly) rather than a zero-value envelope.
	_, err := tool.Execute(ctx, args, deps(nil, &fakeCW{getErr: context.Canceled}))
	require.ErrorIs(t, err, context.Canceled)
}

func TestMetricBatchPlanner_PrefetchBuildsSpecs(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{
			{Id: aws.String("replication_lag_m0"), Timestamps: []time.Time{ts}, Values: []float64{1}},
			{Id: aws.String("evictions_m0"), Timestamps: []time.Time{ts}, Values: []float64{2}},
		},
	}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(ectools.GetReplicationLagMetricTool{})
	reg.Register(ectools.GetEvictionsMetricTool{})

	raw := `{"cache_cluster_id":"prod-redis-001","period":60}`
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{
		{Name: "elasticache_get_replication_lag_metric", RawArgs: json.RawMessage(raw)},
		{Name: "elasticache_get_evictions_metric", RawArgs: json.RawMessage(raw)},
	})
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 2)
}

func TestMetricBatchPlanner_InvalidWindowSkippedDuringPrefetch(t *testing.T) {
	cw := &fakeCW{}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(ectools.GetEvictionsMetricTool{})

	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{{
		Name:    "elasticache_get_evictions_metric",
		RawArgs: json.RawMessage(`{"cache_cluster_id":"prod-redis-001","start_time":"not-a-date"}`),
	}})
	require.Nil(t, cw.lastGetIn)
}

func TestMetric_Execute_WithTurnBatchUsesPrefetchedCache(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id: aws.String("evictions_m0"), Timestamps: []time.Time{ts}, Values: []float64{3},
		}},
	}}
	d := deps(nil, cw)
	d.State = &tools.ToolState{}
	reg := tools.NewRegistry()
	reg.Register(ectools.GetEvictionsMetricTool{})

	raw := `{"cache_cluster_id":"prod-redis-001","period":60}`
	cwtools.BeginTurnBatch(d)
	cwtools.PrefetchTurnMetrics(context.Background(), d, reg, []cwtools.ToolCallInput{{
		Name: "elasticache_get_evictions_metric", RawArgs: json.RawMessage(raw),
	}})
	require.NotNil(t, cw.lastGetIn)

	tool := ectools.GetEvictionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(raw))
	env, err := tool.Execute(context.Background(), args, d)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotNil(t, cw.lastGetIn)
}

func TestDescribeEvents_DefaultMaxRecords(t *testing.T) {
	ec := &fakeEC{eventsOut: &elasticache.DescribeEventsOutput{}}
	tool := ectools.DescribeEventsTool{}
	// max_records omitted → default applied; tool still issues the call.
	args, failEnv := tool.Validate(json.RawMessage(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps(ec, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotNil(t, ec.lastEvents)
	require.Equal(t, int32(50), aws.ToInt32(ec.lastEvents.MaxRecords))
}
