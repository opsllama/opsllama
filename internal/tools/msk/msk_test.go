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

package msk_test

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
	"github.com/aws/aws-sdk-go-v2/service/kafka"
	"github.com/aws/aws-sdk-go-v2/service/kafka/types"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
	"github.com/opsllama/opsllama/internal/tools/msk"
)

// ─── fakes ────────────────────────────────────────────────────────────────────

type fakeKafka struct {
	describeOut    *kafka.DescribeClusterOutput
	describeErr    error
	bootOut        *kafka.GetBootstrapBrokersOutput
	bootErr        error
	lastDescribeIn *kafka.DescribeClusterInput
	lastBootIn     *kafka.GetBootstrapBrokersInput
}

func (f *fakeKafka) DescribeCluster(_ context.Context, in *kafka.DescribeClusterInput, _ ...func(*kafka.Options)) (*kafka.DescribeClusterOutput, error) {
	f.lastDescribeIn = in
	return f.describeOut, f.describeErr
}

func (f *fakeKafka) GetBootstrapBrokers(_ context.Context, in *kafka.GetBootstrapBrokersInput, _ ...func(*kafka.Options)) (*kafka.GetBootstrapBrokersOutput, error) {
	f.lastBootIn = in
	return f.bootOut, f.bootErr
}

func depsWithClients(k clients.KafkaAPI, cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{Kafka: k, CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

// ─── msk_describe_cluster ─────────────────────────────────────────────────────

func TestDescribeCluster_Metadata(t *testing.T) {
	tool := msk.DescribeClusterTool{}
	require.Equal(t, "msk_describe_cluster", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeCluster_Validate(t *testing.T) {
	tool := msk.DescribeClusterTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"cluster_arn":"arn:aws:kafka:us-east-1:123456789012:cluster/demo"}`, true},
		{"bad json", `nope`, false},
		{"missing arn", `{}`, false},
		{"arn too long", `{"cluster_arn":"` + strings.Repeat("x", 2049) + `"}`, false},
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
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeCluster_Execute_OK(t *testing.T) {
	k := &fakeKafka{
		describeOut: &kafka.DescribeClusterOutput{
			ClusterInfo: &types.ClusterInfo{
				ClusterName:               aws.String("demo-cluster"),
				ClusterArn:                aws.String("arn:aws:kafka:us-east-1:123:cluster/demo"),
				State:                     types.ClusterStateActive,
				CurrentVersion:            aws.String("K2EUQ1WTGCTBG2"),
				CurrentBrokerSoftwareInfo: &types.BrokerSoftwareInfo{KafkaVersion: aws.String("2.8.1")},
				EnhancedMonitoring:        types.EnhancedMonitoringPerBroker,
				NumberOfBrokerNodes:       aws.Int32(3),
				BrokerNodeGroupInfo: &types.BrokerNodeGroupInfo{
					InstanceType:  aws.String("kafka.m5.large"),
					ClientSubnets: []string{"subnet-1", "subnet-2"},
					StorageInfo: &types.StorageInfo{
						EbsStorageInfo: &types.EBSStorageInfo{VolumeSize: aws.Int32(100)},
					},
				},
			},
		},
		bootOut: &kafka.GetBootstrapBrokersOutput{
			BootstrapBrokerString:        aws.String("b-1.demo:9092"),
			BootstrapBrokerStringTls:     aws.String("b-1.demo:9094"),
			BootstrapBrokerStringSaslIam: aws.String("b-1.demo:9098"),
		},
	}
	tool := msk.DescribeClusterTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(k, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "brokers=3")
	// KafkaVersion must come from CurrentBrokerSoftwareInfo, not CurrentVersion
	// (the opaque config concurrency token).
	require.Contains(t, env.Summary, "version=2.8.1")
	require.Contains(t, string(env.Data), `"kafka_version":"2.8.1"`)
	require.Equal(t, []string{"msk_get_partition_lag_metric", "msk_get_broker_metrics"}, env.NextTools)
	require.NotNil(t, k.lastDescribeIn)
	require.Equal(t, "arn:123", aws.ToString(k.lastDescribeIn.ClusterArn))
	require.NotNil(t, k.lastBootIn)
	require.Equal(t, "arn:123", aws.ToString(k.lastBootIn.ClusterArn))
}

func TestDescribeCluster_Execute_Error(t *testing.T) {
	k := &fakeKafka{
		describeErr: errors.New("cluster not found"),
	}
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))

	env, err := tool.Execute(context.Background(), args, depsWithClients(k, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// ─── msk_get_partition_lag_metric ─────────────────────────────────────────────

func TestGetPartitionLagMetric_Metadata(t *testing.T) {
	tool := msk.GetPartitionLagMetricTool{}
	require.Equal(t, "msk_get_partition_lag_metric", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetPartitionLagMetric_Validate(t *testing.T) {
	tool := msk.GetPartitionLagMetricTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid with topic", `{"cluster_name":"demo","consumer_group":"cg1","topic":"orders"}`, true},
		{"missing topic", `{"cluster_name":"demo","consumer_group":"cg1"}`, false},
		{"bad json", `nope`, false},
		{"missing cluster", `{"consumer_group":"cg1","topic":"orders"}`, false},
		{"missing group", `{"cluster_name":"demo","topic":"orders"}`, false},
		{"bad period", `{"cluster_name":"demo","consumer_group":"cg1","topic":"orders","period":45}`, false},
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

func TestGetPartitionLagMetric_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("sum_lag"),
					Timestamps: []time.Time{ts},
					Values:     []float64{150},
				},
			},
		},
	}
	tool := msk.GetPartitionLagMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"cluster_name":"demo","consumer_group":"cg1","topic":"orders"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "lag metrics retrieved")

	require.NotNil(t, cw.LastGetIn)
	queries := cw.LastGetIn.MetricDataQueries
	require.Len(t, queries, 3)
	want := []struct {
		id   string
		name string
		stat string
	}{
		{"sum_lag", "SumOffsetLag", "Sum"},
		{"max_lag", "MaxOffsetLag", "Maximum"},
		{"time_lag", "EstimatedMaxTimeLag", "Maximum"},
	}
	for i, w := range want {
		require.Equal(t, w.id, aws.ToString(queries[i].Id))
		require.Equal(t, w.name, aws.ToString(queries[i].MetricStat.Metric.MetricName))
		require.Equal(t, "AWS/Kafka", aws.ToString(queries[i].MetricStat.Metric.Namespace))
		require.Equal(t, w.stat, aws.ToString(queries[i].MetricStat.Stat))
		dims := queries[i].MetricStat.Metric.Dimensions
		require.Len(t, dims, 3)
		require.Equal(t, "Cluster Name", aws.ToString(dims[0].Name))
		require.Equal(t, "demo", aws.ToString(dims[0].Value))
		require.Equal(t, "Consumer Group", aws.ToString(dims[1].Name))
		require.Equal(t, "cg1", aws.ToString(dims[1].Value))
		require.Equal(t, "Topic", aws.ToString(dims[2].Name))
		require.Equal(t, "orders", aws.ToString(dims[2].Value))
	}
}

func TestGetPartitionLagMetric_Execute_ZeroDatapoints(t *testing.T) {
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{},
		},
	}
	tool := msk.GetPartitionLagMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_name":"demo","consumer_group":"cg1","topic":"orders"}`))

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "no metrics found (verify that the cluster exists, dimensions are correct, and enhanced monitoring is enabled)")
}

// ─── msk_get_broker_metrics ───────────────────────────────────────────────────

func TestGetBrokerMetrics_Metadata(t *testing.T) {
	tool := msk.GetBrokerMetricsTool{}
	require.Equal(t, "msk_get_broker_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetBrokerMetrics_Validate(t *testing.T) {
	tool := msk.GetBrokerMetricsTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid with broker_id", `{"cluster_name":"demo","broker_id":"1"}`, true},
		{"valid without broker_id", `{"cluster_name":"demo"}`, true},
		{"bad json", `nope`, false},
		{"missing cluster", `{"broker_id":"1"}`, false},
		{"bad period", `{"cluster_name":"demo","broker_id":"1","period":45}`, false},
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

func TestGetBrokerMetrics_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("cpu_user"),
					Timestamps: []time.Time{ts},
					Values:     []float64{12.5},
				},
			},
		},
	}
	tool := msk.GetBrokerMetricsTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"cluster_name":"demo","broker_id":"1"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "broker metrics retrieved")

	require.NotNil(t, cw.LastGetIn)
	queries := cw.LastGetIn.MetricDataQueries
	require.Len(t, queries, 4)
	want := []struct {
		id      string
		name    string
		stat    string
		withBkr bool
	}{
		{"cpu_user", "CpuUser", "Average", true},
		{"disk_used", "KafkaDataLogsDiskUsed", "Average", true},
		{"under_replicated", "UnderReplicatedPartitions", "Maximum", true},
		{"active_controller", "ActiveControllerCount", "Maximum", false},
	}
	for i, w := range want {
		require.Equal(t, w.id, aws.ToString(queries[i].Id))
		require.Equal(t, w.name, aws.ToString(queries[i].MetricStat.Metric.MetricName))
		require.Equal(t, "AWS/Kafka", aws.ToString(queries[i].MetricStat.Metric.Namespace))
		require.Equal(t, w.stat, aws.ToString(queries[i].MetricStat.Stat))
		dims := queries[i].MetricStat.Metric.Dimensions
		if w.withBkr {
			require.Len(t, dims, 2)
			require.Equal(t, "Cluster Name", aws.ToString(dims[0].Name))
			require.Equal(t, "demo", aws.ToString(dims[0].Value))
			require.Equal(t, "Broker ID", aws.ToString(dims[1].Name))
			require.Equal(t, "1", aws.ToString(dims[1].Value))
		} else {
			require.Len(t, dims, 1)
			require.Equal(t, "Cluster Name", aws.ToString(dims[0].Name))
			require.Equal(t, "demo", aws.ToString(dims[0].Value))
		}
	}
}

// ─── shared metric-tool error/branch paths ────────────────────────────────────

func TestMetricTools_Validate_PeriodOutOfRange(t *testing.T) {
	cases := []struct {
		name     string
		validate func(json.RawMessage) (any, *tools.Envelope)
		raw      string
	}{
		{
			name:     "lag period too large",
			validate: msk.GetPartitionLagMetricTool{}.Validate,
			raw:      `{"cluster_name":"demo","consumer_group":"cg1","topic":"orders","period":90000}`,
		},
		{
			name:     "broker period too large",
			validate: msk.GetBrokerMetricsTool{}.Validate,
			raw:      `{"cluster_name":"demo","broker_id":"1","period":90000}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tc.validate(json.RawMessage(tc.raw))
			require.NotNil(t, failEnv)
			require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
		})
	}
}

func TestGetPartitionLagMetric_Execute_NoCloudWatch(t *testing.T) {
	tool := msk.GetPartitionLagMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_name":"demo","consumer_group":"cg1","topic":"orders"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
	require.Contains(t, env.Summary, "--enable-msk")
}

func TestGetBrokerMetrics_Execute_NoCloudWatch(t *testing.T) {
	tool := msk.GetBrokerMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_name":"demo"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestGetPartitionLagMetric_Execute_FetchError(t *testing.T) {
	cw := &testfakes.FakeCloudWatch{GetErr: errors.New("throttled by cloudwatch")}
	tool := msk.GetPartitionLagMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_name":"demo","consumer_group":"cg1","topic":"orders"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestGetBrokerMetrics_Execute_ContextCanceled(t *testing.T) {
	cw := &testfakes.FakeCloudWatch{GetErr: context.Canceled}
	tool := msk.GetBrokerMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_name":"demo"}`))
	_, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
}

// ─── msk_describe_cluster error/branch paths ──────────────────────────────────

func TestDescribeCluster_Execute_BootstrapError(t *testing.T) {
	k := &fakeKafka{
		describeOut: &kafka.DescribeClusterOutput{
			ClusterInfo: &types.ClusterInfo{
				ClusterName:         aws.String("demo-cluster"),
				State:               types.ClusterStateActive,
				CurrentVersion:      aws.String("2.8.1"),
				NumberOfBrokerNodes: aws.Int32(3),
			},
		},
		bootErr: errors.New("AccessDenied: kafka:GetBootstrapBrokers"),
	}
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(k, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "bootstrap brokers unavailable")
	require.Contains(t, string(env.Data), "bootstrap_brokers_error")
}

func TestDescribeCluster_Execute_ContextCanceled(t *testing.T) {
	k := &fakeKafka{describeErr: context.DeadlineExceeded}
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))
	_, err := tool.Execute(context.Background(), args, depsWithClients(k, nil))
	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// DescribeCluster succeeds but GetBootstrapBrokers is canceled: the context
// error must propagate as a non-nil error rather than be swallowed.
func TestDescribeCluster_Execute_BootstrapContextCanceled(t *testing.T) {
	k := &fakeKafka{
		describeOut: &kafka.DescribeClusterOutput{
			ClusterInfo: &types.ClusterInfo{
				ClusterName:         aws.String("demo"),
				State:               types.ClusterStateActive,
				NumberOfBrokerNodes: aws.Int32(1),
			},
		},
		bootErr: context.Canceled,
	}
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))
	_, err := tool.Execute(context.Background(), args, depsWithClients(k, nil))
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
}

func TestDescribeCluster_Execute_Truncated(t *testing.T) {
	k := &fakeKafka{
		describeOut: &kafka.DescribeClusterOutput{
			ClusterInfo: &types.ClusterInfo{
				ClusterName:         aws.String("demo-cluster-with-a-long-name"),
				ClusterArn:          aws.String("arn:aws:kafka:us-east-1:123456789012:cluster/demo"),
				State:               types.ClusterStateActive,
				CurrentVersion:      aws.String("3.6.0"),
				NumberOfBrokerNodes: aws.Int32(6),
				BrokerNodeGroupInfo: &types.BrokerNodeGroupInfo{
					ClientSubnets: []string{"subnet-aaaa", "subnet-bbbb", "subnet-cccc"},
				},
			},
		},
		bootOut: &kafka.GetBootstrapBrokersOutput{BootstrapBrokerStringTls: aws.String("b-1.demo:9094,b-2.demo:9094")},
	}
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))
	// Tiny byte limit forces the truncation branch.
	deps := tools.Deps{
		AWS:      &clients.AWSClients{Kafka: k},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 16},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "output truncated")
}

// depsNoBreakers exercises the nil-breaker fallthrough in withMSKBreaker.
func depsNoBreakers(k clients.KafkaAPI) tools.Deps {
	return tools.Deps{
		AWS:    &clients.AWSClients{Kafka: k},
		Limits: tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

func TestDescribeCluster_Execute_NoBreaker(t *testing.T) {
	k := &fakeKafka{
		describeOut: &kafka.DescribeClusterOutput{
			ClusterInfo: &types.ClusterInfo{
				ClusterName:         aws.String("demo"),
				State:               types.ClusterStateActive,
				CurrentVersion:      aws.String("3.6.0"),
				NumberOfBrokerNodes: aws.Int32(2),
			},
		},
		bootOut: &kafka.GetBootstrapBrokersOutput{BootstrapBrokerStringTls: aws.String("b-1:9094")},
	}
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))
	env, err := tool.Execute(context.Background(), args, depsNoBreakers(k))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "brokers=2")
}

func TestGetPartitionLagMetric_Execute_TopicAndTruncate(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{Id: aws.String("sum_lag"), Timestamps: []time.Time{ts, ts, ts}, Values: []float64{1, 2, 3}},
			},
		},
	}
	tool := msk.GetPartitionLagMetricTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"cluster_name":"demo","consumer_group":"cg1","topic":"orders"}`))
	require.Nil(t, failEnv)
	// Tiny byte limit forces the truncation branch.
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 16},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "output truncated")
}

func TestGetBrokerMetrics_Execute_BrokerIDAndBadWindow(t *testing.T) {
	cw := &testfakes.FakeCloudWatch{GetOut: &cloudwatch.GetMetricDataOutput{}}
	tool := msk.GetBrokerMetricsTool{}

	// broker_id dimension branch on the happy path.
	args, _ := tool.Validate(json.RawMessage(`{"cluster_name":"demo","broker_id":"1"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	// Invalid start_time exercises the ResolveWindow error branch.
	bad, _ := tool.Validate(json.RawMessage(`{"cluster_name":"demo","broker_id":"1","start_time":"not-a-time"}`))
	env2, err := tool.Execute(context.Background(), bad, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env2.Outcome)
}

func TestGetBrokerMetrics_Execute_ClusterScope(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &testfakes.FakeCloudWatch{
		GetOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("active_controller"),
					Timestamps: []time.Time{ts},
					Values:     []float64{1.0},
				},
			},
		},
	}
	tool := msk.GetBrokerMetricsTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"cluster_name":"demo"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "broker metrics retrieved")

	require.NotNil(t, cw.LastGetIn)
	require.Len(t, cw.LastGetIn.MetricDataQueries, 1)
	q := cw.LastGetIn.MetricDataQueries[0]
	require.Equal(t, "active_controller", aws.ToString(q.Id))
	require.Equal(t, "ActiveControllerCount", aws.ToString(q.MetricStat.Metric.MetricName))
	require.Equal(t, "AWS/Kafka", aws.ToString(q.MetricStat.Metric.Namespace))
	require.Equal(t, "Maximum", aws.ToString(q.MetricStat.Stat))
	require.Len(t, q.MetricStat.Metric.Dimensions, 1)
	require.Equal(t, "Cluster Name", aws.ToString(q.MetricStat.Metric.Dimensions[0].Name))
	require.Equal(t, "demo", aws.ToString(q.MetricStat.Metric.Dimensions[0].Value))
}
