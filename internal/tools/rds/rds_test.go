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
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
	rdstools "github.com/devops-thiago/opsllama/internal/tools/rds"
)

// ─── fakes ──────────────────────────────────────────────────────────────────

type fakeRDS struct {
	instOut  *awsrds.DescribeDBInstancesOutput
	instErr  error
	clusOut  *awsrds.DescribeDBClustersOutput
	clusErr  error
	evOut    *awsrds.DescribeEventsOutput
	evErr    error
	pmOut    *awsrds.DescribePendingMaintenanceActionsOutput
	pmErr    error
	lastEvIn *awsrds.DescribeEventsInput
	lastPmIn *awsrds.DescribePendingMaintenanceActionsInput
}

func (f *fakeRDS) DescribeDBInstances(_ context.Context, _ *awsrds.DescribeDBInstancesInput, _ ...func(*awsrds.Options)) (*awsrds.DescribeDBInstancesOutput, error) {
	return f.instOut, f.instErr
}

func (f *fakeRDS) DescribeDBClusters(_ context.Context, _ *awsrds.DescribeDBClustersInput, _ ...func(*awsrds.Options)) (*awsrds.DescribeDBClustersOutput, error) {
	return f.clusOut, f.clusErr
}

func (f *fakeRDS) DescribeEvents(_ context.Context, in *awsrds.DescribeEventsInput, _ ...func(*awsrds.Options)) (*awsrds.DescribeEventsOutput, error) {
	f.lastEvIn = in
	return f.evOut, f.evErr
}

func (f *fakeRDS) DescribePendingMaintenanceActions(_ context.Context, in *awsrds.DescribePendingMaintenanceActionsInput, _ ...func(*awsrds.Options)) (*awsrds.DescribePendingMaintenanceActionsOutput, error) {
	f.lastPmIn = in
	return f.pmOut, f.pmErr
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
	return nil, nil
}

func depsWithRDS(r clients.RDSAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{RDS: r},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

func depsWithCW(cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

// ─── rds_describe_instance ──────────────────────────────────────────────────

func TestDescribeInstance_Metadata(t *testing.T) {
	tool := rdstools.DescribeInstanceTool{}
	require.Equal(t, "rds_describe_instance", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeInstance_Validate(t *testing.T) {
	tool := rdstools.DescribeInstanceTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"db_instance_identifier":"prod-db"}`, true},
		{"bad json", `nope`, false},
		{"missing id", `{}`, false},
		{"blank id", `{"db_instance_identifier":"   "}`, false},
		{"too long", `{"db_instance_identifier":"` + strings256() + `"}`, false},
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

func TestDescribeInstance_Execute_OK(t *testing.T) {
	f := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier: aws.String("prod-db"),
			DBInstanceStatus:     aws.String("available"),
			Engine:               aws.String("postgres"),
			EngineVersion:        aws.String("15.4"),
			DBInstanceClass:      aws.String("db.r6g.large"),
			AllocatedStorage:     aws.Int32(100),
			StorageType:          aws.String("gp3"),
			Iops:                 aws.Int32(3000),
			MultiAZ:              aws.Bool(true),
			AvailabilityZone:     aws.String("us-east-1a"),
			StorageEncrypted:     aws.Bool(true),
			Endpoint:             &rdstypes.Endpoint{Address: aws.String("prod-db.abc.us-east-1.rds.amazonaws.com"), Port: aws.Int32(5432)},
			DBParameterGroups:    []rdstypes.DBParameterGroupStatus{{DBParameterGroupName: aws.String("custom-pg15")}},
		}},
	}}
	tool := rdstools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "prod-db")
	require.Contains(t, env.Summary, "available")

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "postgres", got["engine"])
	require.Equal(t, "prod-db.abc.us-east-1.rds.amazonaws.com:5432", got["endpoint"])
	require.Equal(t, true, got["multi_az"])
}

func TestDescribeInstance_Execute_NotFound(t *testing.T) {
	f := &fakeRDS{instOut: &awsrds.DescribeDBInstancesOutput{}}
	tool := rdstools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"missing"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestDescribeInstance_Execute_NoClient(t *testing.T) {
	tool := rdstools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeInstance_Execute_APIError(t *testing.T) {
	f := &fakeRDS{instErr: errors.New("access denied")}
	tool := rdstools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestDescribeInstance_Execute_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _ = breakers.RDS.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{RDS: &fakeRDS{}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	tool := rdstools.DescribeInstanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

// ─── rds_describe_cluster ───────────────────────────────────────────────────

func TestDescribeCluster_Metadata(t *testing.T) {
	tool := rdstools.DescribeClusterTool{}
	require.Equal(t, "rds_describe_cluster", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeCluster_Execute_OK(t *testing.T) {
	f := &fakeRDS{clusOut: &awsrds.DescribeDBClustersOutput{
		DBClusters: []rdstypes.DBCluster{{
			DBClusterIdentifier: aws.String("prod-aurora"),
			Status:              aws.String("available"),
			Engine:              aws.String("aurora-postgresql"),
			EngineVersion:       aws.String("15.4"),
			Endpoint:            aws.String("prod-aurora.cluster-abc.us-east-1.rds.amazonaws.com"),
			ReaderEndpoint:      aws.String("prod-aurora.cluster-ro-abc.us-east-1.rds.amazonaws.com"),
			Port:                aws.Int32(5432),
			DBClusterMembers: []rdstypes.DBClusterMember{
				{DBInstanceIdentifier: aws.String("writer-1"), IsClusterWriter: aws.Bool(true), PromotionTier: aws.Int32(0)},
				{DBInstanceIdentifier: aws.String("reader-1"), IsClusterWriter: aws.Bool(false), PromotionTier: aws.Int32(1)},
			},
		}},
	}}
	tool := rdstools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_cluster_identifier":"prod-aurora"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 member(s) (1 writer)")

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	members := got["members"].([]any)
	require.Len(t, members, 2)
	require.Equal(t, "writer", members[0].(map[string]any)["role"])
	require.Equal(t, "reader", members[1].(map[string]any)["role"])
	// Promotion tier 0 (highest-priority failover) must be emitted, not dropped.
	require.InDelta(t, float64(0), members[0].(map[string]any)["promotion_tier"], 0.0001)
	require.InDelta(t, float64(1), members[1].(map[string]any)["promotion_tier"], 0.0001)
}

func TestDescribeCluster_Execute_NotFound(t *testing.T) {
	f := &fakeRDS{clusOut: &awsrds.DescribeDBClustersOutput{}}
	tool := rdstools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_cluster_identifier":"missing"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestDescribeCluster_Execute_NoClient(t *testing.T) {
	tool := rdstools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_cluster_identifier":"prod-aurora"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeCluster_Execute_APIError(t *testing.T) {
	f := &fakeRDS{clusErr: errors.New("access denied")}
	tool := rdstools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_cluster_identifier":"prod-aurora"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestDescribeCluster_Validate(t *testing.T) {
	tool := rdstools.DescribeClusterTool{}
	for _, raw := range []string{`{}`, `nope`, `{"db_cluster_identifier":"` + strings256() + `"}`} {
		_, failEnv := tool.Validate(json.RawMessage(raw))
		require.NotNil(t, failEnv, raw)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	}
}

// ─── rds_describe_events ────────────────────────────────────────────────────

func TestDescribeEvents_Metadata(t *testing.T) {
	tool := rdstools.DescribeEventsTool{}
	require.Equal(t, "rds_describe_events", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeEvents_Validate(t *testing.T) {
	tool := rdstools.DescribeEventsTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid default type", `{"source_identifier":"prod-db"}`, true},
		{"valid cluster", `{"source_identifier":"prod-aurora","source_type":"db-cluster"}`, true},
		{"missing id", `{}`, false},
		{"bad source type", `{"source_identifier":"x","source_type":"db-snapshot"}`, false},
		{"duration too large", `{"source_identifier":"x","duration_minutes":99999}`, false},
		{"explicit zero rejected", `{"source_identifier":"x","duration_minutes":0}`, false},
		{"bad json", `nope`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				require.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
			}
		})
	}
}

func TestDescribeEvents_Execute_OK(t *testing.T) {
	when := time.Date(2026, 5, 31, 9, 0, 0, 0, time.UTC)
	f := &fakeRDS{evOut: &awsrds.DescribeEventsOutput{
		Events: []rdstypes.Event{{
			Date:            &when,
			Message:         aws.String("DB instance restarted"),
			EventCategories: []string{"availability"},
			SourceType:      rdstypes.SourceTypeDbInstance,
		}},
	}}
	tool := rdstools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"source_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 event(s)")
	// Default look-back of 24h and instance source type flow into the request.
	require.NotNil(t, f.lastEvIn)
	require.Equal(t, int32(1440), aws.ToInt32(f.lastEvIn.Duration))
	require.Equal(t, rdstypes.SourceTypeDbInstance, f.lastEvIn.SourceType)
}

func TestDescribeEvents_Execute_MorePages(t *testing.T) {
	f := &fakeRDS{evOut: &awsrds.DescribeEventsOutput{
		Events: []rdstypes.Event{{Message: aws.String("evt")}},
		Marker: aws.String("more"),
	}}
	tool := rdstools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"source_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "beyond the page cap")
}

func TestDescribeEvents_Execute_ClusterDurationFlow(t *testing.T) {
	f := &fakeRDS{evOut: &awsrds.DescribeEventsOutput{}}
	tool := rdstools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"source_identifier":"prod-aurora","source_type":"db-cluster","duration_minutes":120}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotNil(t, f.lastEvIn)
	require.Equal(t, int32(120), aws.ToInt32(f.lastEvIn.Duration))
	require.Equal(t, rdstypes.SourceTypeDbCluster, f.lastEvIn.SourceType)
	require.Contains(t, env.Summary, "db-cluster")
}

func TestDescribeEvents_Execute_NoClient(t *testing.T) {
	tool := rdstools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"source_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeEvents_Execute_APIError(t *testing.T) {
	f := &fakeRDS{evErr: errors.New("throttled")}
	tool := rdstools.DescribeEventsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"source_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// ─── rds_describe_pending_maintenance ───────────────────────────────────────

func TestDescribePendingMaintenance_Metadata(t *testing.T) {
	tool := rdstools.DescribePendingMaintenanceTool{}
	require.Equal(t, "rds_describe_pending_maintenance", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribePendingMaintenance_Execute_OK(t *testing.T) {
	apply := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	f := &fakeRDS{pmOut: &awsrds.DescribePendingMaintenanceActionsOutput{
		PendingMaintenanceActions: []rdstypes.ResourcePendingMaintenanceActions{{
			ResourceIdentifier: aws.String("arn:aws:rds:us-east-1:111122223333:db:prod-db"),
			PendingMaintenanceActionDetails: []rdstypes.PendingMaintenanceAction{{
				Action:           aws.String("system-update"),
				Description:      aws.String("New Operating System update is available"),
				CurrentApplyDate: &apply,
				OptInStatus:      aws.String(""),
			}},
		}},
	}}
	tool := rdstools.DescribePendingMaintenanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{"resource_identifier":"arn:aws:rds:us-east-1:111122223333:db:prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 pending maintenance action(s)")
	require.NotNil(t, f.lastPmIn)
	require.Equal(t, "arn:aws:rds:us-east-1:111122223333:db:prod-db", aws.ToString(f.lastPmIn.ResourceIdentifier))
}

func TestDescribePendingMaintenance_Execute_EmptyOK(t *testing.T) {
	f := &fakeRDS{pmOut: &awsrds.DescribePendingMaintenanceActionsOutput{}}
	tool := rdstools.DescribePendingMaintenanceTool{}
	args, failEnv := tool.Validate(json.RawMessage(`null`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 pending maintenance action(s)")
}

func TestDescribePendingMaintenance_Execute_AllDateBranchesAndMorePages(t *testing.T) {
	auto := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	forced := time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)
	f := &fakeRDS{pmOut: &awsrds.DescribePendingMaintenanceActionsOutput{
		PendingMaintenanceActions: []rdstypes.ResourcePendingMaintenanceActions{{
			ResourceIdentifier: aws.String("arn:aws:rds:us-east-1:111122223333:db:prod-db"),
			PendingMaintenanceActionDetails: []rdstypes.PendingMaintenanceAction{{
				Action:               aws.String("db-upgrade"),
				Description:          aws.String("Engine version upgrade"),
				AutoAppliedAfterDate: &auto,
				ForcedApplyDate:      &forced,
				OptInStatus:          aws.String("next-maintenance"),
			}},
		}},
		Marker: aws.String("more"),
	}}
	tool := rdstools.DescribePendingMaintenanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "beyond the page cap")

	var got []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Len(t, got, 1)
	actions := got[0]["actions"].([]any)
	require.Len(t, actions, 1)
	a0 := actions[0].(map[string]any)
	require.Equal(t, "2026-06-10T00:00:00Z", a0["auto_applied_after_date"])
	require.Equal(t, "2026-06-20T00:00:00Z", a0["forced_apply_date"])
}

func TestDescribePendingMaintenance_Validate_TooLong(t *testing.T) {
	tool := rdstools.DescribePendingMaintenanceTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"resource_identifier":"` + strings256() + `"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestDescribePendingMaintenance_Execute_NoClient(t *testing.T) {
	tool := rdstools.DescribePendingMaintenanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribePendingMaintenance_Execute_APIError(t *testing.T) {
	f := &fakeRDS{pmErr: errors.New("throttled")}
	tool := rdstools.DescribePendingMaintenanceTool{}
	args, _ := tool.Validate(json.RawMessage(`{}`))
	env, err := tool.Execute(context.Background(), args, depsWithRDS(f))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// strings256 returns a 256-character string for max-length validation tests.
func strings256() string {
	b := make([]byte, 256)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}

// ─── metric tools ───────────────────────────────────────────────────────────

func metricFakeCW() *fakeCW {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	return &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:         aws.String("cpu_utilization"),
			Label:      aws.String("CPUUtilization"),
			StatusCode: cwtypes.StatusCodeComplete,
			Timestamps: []time.Time{ts, ts.Add(5 * time.Minute)},
			Values:     []float64{42.0, 47.5},
		}},
	}}
}

func TestMetricTools_Metadata(t *testing.T) {
	for _, tool := range []tools.Tool{
		rdstools.GetConnectionsMetricTool{},
		rdstools.GetIOMetricsTool{},
		rdstools.GetCapacityMetricsTool{},
	} {
		require.NotEmpty(t, tool.Name())
		require.NotEmpty(t, tool.Description())
		require.NotEmpty(t, tool.Schema())
	}
}

func TestMetricTools_Names(t *testing.T) {
	require.Equal(t, "rds_get_connections_metric", rdstools.GetConnectionsMetricTool{}.Name())
	require.Equal(t, "rds_get_io_metrics", rdstools.GetIOMetricsTool{}.Name())
	require.Equal(t, "rds_get_capacity_metrics", rdstools.GetCapacityMetricsTool{}.Name())
}

func TestMetric_Validate(t *testing.T) {
	tool := rdstools.GetCapacityMetricsTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"db_instance_identifier":"prod-db"}`, true},
		{"valid period", `{"db_instance_identifier":"prod-db","period":300}`, true},
		{"missing id", `{}`, false},
		{"bad period", `{"db_instance_identifier":"prod-db","period":61}`, false},
		{"period too small", `{"db_instance_identifier":"prod-db","period":30}`, false},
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

func TestMetric_Execute_OK(t *testing.T) {
	cw := metricFakeCW()
	tool := rdstools.GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "prod-db")
	require.Contains(t, env.Summary, "datapoint")
	// All four capacity metrics queried against the AWS/RDS namespace, keyed by
	// DBInstanceIdentifier.
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 4)
	q := cw.lastGetIn.MetricDataQueries[0]
	require.Equal(t, "AWS/RDS", aws.ToString(q.MetricStat.Metric.Namespace))
	require.Equal(t, "DBInstanceIdentifier", aws.ToString(q.MetricStat.Metric.Dimensions[0].Name))
	require.Equal(t, "prod-db", aws.ToString(q.MetricStat.Metric.Dimensions[0].Value))
}

func TestMetric_Execute_IODimensionCount(t *testing.T) {
	cw := metricFakeCW()
	tool := rdstools.GetIOMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	_, err := tool.Execute(context.Background(), args, depsWithCW(cw))
	require.NoError(t, err)
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 5)
}

func TestMetric_Execute_NoClient(t *testing.T) {
	tool := rdstools.GetConnectionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
	// The hint points at --enable-rds (the gate for these tools), not
	// --enable-cloudwatch, even though they read through CloudWatch.
	require.Contains(t, env.Summary, "--enable-rds")
}

func TestMetric_Execute_TooManyDatapoints(t *testing.T) {
	cw := metricFakeCW()
	tool := rdstools.GetConnectionsMetricTool{}
	// 36h window at period 60 = 2160 datapoints > 1440 cap.
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","period":60,"start_time":"2026-05-30T00:00:00Z","end_time":"2026-05-31T12:00:00Z"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "datapoints")
}

func TestMetric_Execute_CombinedDatapointsExceedCap(t *testing.T) {
	cw := metricFakeCW()
	tool := rdstools.GetIOMetricsTool{}
	// 5 IO metrics over 2 days at period 300 = 5 * 576 = 2880 combined datapoints,
	// which exceeds the request-wide cap of 1440 even though each series alone
	// (576) is under it. Must be rejected, not silently paginated.
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","period":300,"start_time":"2026-05-29T00:00:00Z","end_time":"2026-05-31T00:00:00Z"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "datapoints")
	require.Contains(t, env.Summary, "metric(s)")
}

func TestMetric_Execute_APIError(t *testing.T) {
	cw := &fakeCW{getErr: errors.New("throttled")}
	tool := rdstools.GetConnectionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

func TestMetric_Execute_ConnectionsOK(t *testing.T) {
	cw := metricFakeCW()
	tool := rdstools.GetConnectionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","period":300}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 1)
	require.Equal(t, "DatabaseConnections", aws.ToString(cw.lastGetIn.MetricDataQueries[0].MetricStat.Metric.MetricName))
}

func TestMetric_Execute_WindowTooLarge(t *testing.T) {
	cw := metricFakeCW()
	tool := rdstools.GetIOMetricsTool{}
	// 8-day span exceeds the 7-day hard cap; period large enough to stay under
	// the datapoint cap so the window check is what trips.
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db","period":3600,"start_time":"2026-05-01T00:00:00Z","end_time":"2026-05-09T00:00:00Z"}`))
	env, err := tool.Execute(context.Background(), args, depsWithCW(cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "maximum")
}

func TestMetric_Execute_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for i := 0; i < 3; i++ {
		_, _ = breakers.CloudWatch.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: metricFakeCW()},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	tool := rdstools.GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestMetric_Validate_ErrorBranches(t *testing.T) {
	// Exercise the error branch of each metric tool's Validate wrapper.
	for _, tool := range []tools.Tool{
		rdstools.GetConnectionsMetricTool{},
		rdstools.GetIOMetricsTool{},
		rdstools.GetCapacityMetricsTool{},
	} {
		_, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"` + strings256() + `"}`))
		require.NotNil(t, failEnv, tool.Name())
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	}
}

func TestMetricBatchPlanner_InvalidWindowSkippedDuringPrefetch(t *testing.T) {
	cw := &fakeCW{}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})

	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{{
		Name:    "rds_get_connections_metric",
		RawArgs: json.RawMessage(`{"db_instance_identifier":"prod-db","start_time":"not-a-date"}`),
	}})
	require.Nil(t, cw.lastGetIn)
}

func TestMetricBatchPlanner_PrefetchBuildsSpecs(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id: aws.String("connections"), Timestamps: []time.Time{ts}, Values: []float64{10},
		}},
	}}
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		State:    &tools.ToolState{},
	}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})
	reg.Register(rdstools.GetIOMetricsTool{})

	raw := `{"db_instance_identifier":"prod-db","period":300}`
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{
		{Name: "rds_get_connections_metric", RawArgs: json.RawMessage(raw)},
		{Name: "rds_get_io_metrics", RawArgs: json.RawMessage(raw)},
	})
	require.NotNil(t, cw.lastGetIn)
	require.Len(t, cw.lastGetIn.MetricDataQueries, 6)
}

func TestMetric_Execute_WithTurnBatchUsesPrefetchedCache(t *testing.T) {
	cw := metricFakeCW()
	deps := depsWithCW(cw)
	deps.State = &tools.ToolState{}
	reg := tools.NewRegistry()
	reg.Register(rdstools.GetConnectionsMetricTool{})

	raw := `{"db_instance_identifier":"prod-db","period":300}`
	cwtools.BeginTurnBatch(deps)
	cwtools.PrefetchTurnMetrics(context.Background(), deps, reg, []cwtools.ToolCallInput{{
		Name: "rds_get_connections_metric", RawArgs: json.RawMessage(raw),
	}})
	require.NotNil(t, cw.lastGetIn)

	tool := rdstools.GetConnectionsMetricTool{}
	args, _ := tool.Validate(json.RawMessage(raw))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}
