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
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/kafka"
	"github.com/aws/aws-sdk-go-v2/service/kafka/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/msk"
)

// ─── fakes ────────────────────────────────────────────────────────────────────

type fakeKafka struct {
	describeOut *kafka.DescribeClusterOutput
	describeErr error
	bootOut     *kafka.GetBootstrapBrokersOutput
	bootErr     error
}

func (f *fakeKafka) DescribeCluster(_ context.Context, _ *kafka.DescribeClusterInput, _ ...func(*kafka.Options)) (*kafka.DescribeClusterOutput, error) {
	return f.describeOut, f.describeErr
}

func (f *fakeKafka) ListClusters(_ context.Context, _ *kafka.ListClustersInput, _ ...func(*kafka.Options)) (*kafka.ListClustersOutput, error) {
	return nil, nil
}

func (f *fakeKafka) GetBootstrapBrokers(_ context.Context, _ *kafka.GetBootstrapBrokersInput, _ ...func(*kafka.Options)) (*kafka.GetBootstrapBrokersOutput, error) {
	return f.bootOut, f.bootErr
}

type fakeCW struct {
	getOut *cloudwatch.GetMetricDataOutput
	getErr error
}

func (f *fakeCW) GetMetricData(_ context.Context, _ *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	return f.getOut, f.getErr
}

func (f *fakeCW) DescribeAlarms(_ context.Context, _ *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return nil, nil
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
	assert.Equal(t, "msk_describe_cluster", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
				assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
			}
		})
	}
}

func TestDescribeCluster_Execute_NoClient(t *testing.T) {
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeCluster_Execute_OK(t *testing.T) {
	k := &fakeKafka{
		describeOut: &kafka.DescribeClusterOutput{
			ClusterInfo: &types.ClusterInfo{
				ClusterName:         aws.String("demo-cluster"),
				ClusterArn:          aws.String("arn:aws:kafka:us-east-1:123:cluster/demo"),
				State:               types.ClusterStateActive,
				CurrentVersion:      aws.String("2.8.1"),
				EnhancedMonitoring:  types.EnhancedMonitoringPerBroker,
				NumberOfBrokerNodes: aws.Int32(3),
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "brokers=3")
	assert.Equal(t, []string{"msk_get_partition_lag_metric", "msk_get_broker_metrics"}, env.NextTools)
}

func TestDescribeCluster_Execute_Error(t *testing.T) {
	k := &fakeKafka{
		describeErr: errors.New("cluster not found"),
	}
	tool := msk.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"cluster_arn":"arn:123"}`))

	env, err := tool.Execute(context.Background(), args, depsWithClients(k, nil))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.True(t, env.Retryable)
}

// ─── msk_get_partition_lag_metric ─────────────────────────────────────────────

func TestGetPartitionLagMetric_Metadata(t *testing.T) {
	tool := msk.GetPartitionLagMetricTool{}
	assert.Equal(t, "msk_get_partition_lag_metric", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestGetPartitionLagMetric_Validate(t *testing.T) {
	tool := msk.GetPartitionLagMetricTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"cluster_name":"demo","consumer_group":"cg1"}`, true},
		{"bad json", `nope`, false},
		{"missing cluster", `{"consumer_group":"cg1"}`, false},
		{"missing group", `{"cluster_name":"demo"}`, false},
		{"bad period", `{"cluster_name":"demo","consumer_group":"cg1","period":45}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
				assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
			}
		})
	}
}

func TestGetPartitionLagMetric_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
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
	args, failEnv := tool.Validate(json.RawMessage(`{"cluster_name":"demo","consumer_group":"cg1"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "lag metrics retrieved")
}

// ─── msk_get_broker_metrics ───────────────────────────────────────────────────

func TestGetBrokerMetrics_Metadata(t *testing.T) {
	tool := msk.GetBrokerMetricsTool{}
	assert.Equal(t, "msk_get_broker_metrics", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestGetBrokerMetrics_Validate(t *testing.T) {
	tool := msk.GetBrokerMetricsTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"cluster_name":"demo"}`, true},
		{"bad json", `nope`, false},
		{"missing cluster", `{}`, false},
		{"bad period", `{"cluster_name":"demo","period":45}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
				assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
			}
		})
	}
}

func TestGetBrokerMetrics_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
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
	args, failEnv := tool.Validate(json.RawMessage(`{"cluster_name":"demo"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "broker metrics retrieved")
}
