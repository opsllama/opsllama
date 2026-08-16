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

package dynamodb_test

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
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
	ddbtools "github.com/devops-thiago/opsllama/internal/tools/dynamodb"
)

// ─── Fakes ────────────────────────────────────────────────────────────────────

type fakeDDB struct {
	descOut  *dynamodb.DescribeTableOutput
	descErr  error
	ttlOut   *dynamodb.DescribeTimeToLiveOutput
	ttlErr   error
	lastDesc *dynamodb.DescribeTableInput
	lastTTL  *dynamodb.DescribeTimeToLiveInput
}

func (f *fakeDDB) DescribeTable(_ context.Context, in *dynamodb.DescribeTableInput, _ ...func(*dynamodb.Options)) (*dynamodb.DescribeTableOutput, error) {
	f.lastDesc = in
	return f.descOut, f.descErr
}

func (f *fakeDDB) DescribeTimeToLive(_ context.Context, in *dynamodb.DescribeTimeToLiveInput, _ ...func(*dynamodb.Options)) (*dynamodb.DescribeTimeToLiveOutput, error) {
	f.lastTTL = in
	return f.ttlOut, f.ttlErr
}

type fakeCW struct {
	getOut  *cloudwatch.GetMetricDataOutput
	getErr  error
	getFunc func(context.Context, *cloudwatch.GetMetricDataInput, ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error)
}

func (f *fakeCW) GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	if f.getFunc != nil {
		return f.getFunc(ctx, in, optFns...)
	}
	return f.getOut, f.getErr
}

func (f *fakeCW) DescribeAlarms(_ context.Context, _ *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return nil, nil
}

// singleResultCW builds a fakeCW whose GetMetricData echoes one datapoint per
// requested query ID so the fixture stays aligned with whatever batched spec IDs
// FetchMetrics generates (m0, m1, …) without hard-coding a fixed ID set.
func singleResultCW(label string, value float64) *fakeCW {
	ts := []time.Time{time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)}
	vs := []float64{value}
	return &fakeCW{
		getFunc: func(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
			results := make([]cwtypes.MetricDataResult, 0, len(in.MetricDataQueries))
			for _, q := range in.MetricDataQueries {
				results = append(results, cwtypes.MetricDataResult{
					Id:         q.Id,
					Label:      aws.String(label),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: ts,
					Values:     vs,
				})
			}
			return &cloudwatch.GetMetricDataOutput{MetricDataResults: results}, nil
		},
	}
}

// assertLegacyMetricField checks a per-stat response field has the legacy
// one-element-array shape, normalized "m1" id, expected metric name, and one
// datapoint with the given value string.
func assertLegacyMetricField(t *testing.T, raw any, wantMetricName, wantValue string) {
	t.Helper()
	field, ok := raw.([]any)
	require.True(t, ok, "field must be a JSON array")
	require.Len(t, field, 1)
	series, ok := field[0].(map[string]any)
	require.True(t, ok, "series must be a JSON object")
	require.Equal(t, "m1", series["id"])
	require.Equal(t, wantMetricName, series["metric_name"])
	points, ok := series["points"].([]any)
	require.True(t, ok, "points must be a JSON array")
	require.Len(t, points, 1)
	point, ok := points[0].(map[string]any)
	require.True(t, ok, "point must be a JSON object")
	require.Equal(t, wantValue, point["value"])
}

func depsWithClients(ddb clients.DynamoDBAPI, cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS:      &clients.AWSClients{DynamoDB: ddb, CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

// ─── DescribeTableTool Tests ──────────────────────────────────────────────────

func TestDescribeTable_Metadata(t *testing.T) {
	tool := ddbtools.DescribeTableTool{}
	require.Equal(t, "dynamodb_describe_table", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeTable_Validate(t *testing.T) {
	testfakes.AssertValidateCases(t, ddbtools.DescribeTableTool{}, []testfakes.ValidateCase{
		{Name: "valid", Raw: `{"table_name":"my-table"}`, OK: true},
		{Name: "bad json", Raw: `nope`, OK: false},
		{Name: "missing table_name", Raw: `{}`, OK: false},
		{Name: "empty table_name", Raw: `{"table_name":"  "}`, OK: false},
		{Name: "too long name", Raw: `{"table_name":"` + strings.Repeat("a", 300) + `"}`, OK: false},
	})
}

func TestDescribeTable_Execute_NoClient(t *testing.T) {
	testfakes.AssertToolNoClient(t, ddbtools.DescribeTableTool{}, `{"table_name":"my-table"}`, "requires AWS access")
}

func TestDescribeTable_Execute_OK(t *testing.T) {
	ddb := &fakeDDB{
		descOut: &dynamodb.DescribeTableOutput{
			Table: &ddbtypes.TableDescription{
				TableName:   aws.String("my-table"),
				TableStatus: ddbtypes.TableStatusActive,
				KeySchema: []ddbtypes.KeySchemaElement{
					{AttributeName: aws.String("id"), KeyType: ddbtypes.KeyTypeHash},
				},
				BillingModeSummary: &ddbtypes.BillingModeSummary{
					BillingMode: ddbtypes.BillingModePayPerRequest,
				},
				ProvisionedThroughput: &ddbtypes.ProvisionedThroughputDescription{
					ReadCapacityUnits:  aws.Int64(10),
					WriteCapacityUnits: aws.Int64(20),
				},
				GlobalSecondaryIndexes: []ddbtypes.GlobalSecondaryIndexDescription{
					{
						IndexName:   aws.String("gsi1"),
						IndexStatus: ddbtypes.IndexStatusActive,
						KeySchema: []ddbtypes.KeySchemaElement{
							{AttributeName: aws.String("sk"), KeyType: ddbtypes.KeyTypeHash},
						},
						ProvisionedThroughput: &ddbtypes.ProvisionedThroughputDescription{
							ReadCapacityUnits:  aws.Int64(5),
							WriteCapacityUnits: aws.Int64(15),
						},
					},
				},
			},
		},
		ttlOut: &dynamodb.DescribeTimeToLiveOutput{
			TimeToLiveDescription: &ddbtypes.TimeToLiveDescription{
				TimeToLiveStatus: ddbtypes.TimeToLiveStatusEnabled,
				AttributeName:    aws.String("ttl_attr"),
			},
		},
	}

	tool := ddbtools.DescribeTableTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))
	require.Nil(t, failEnv)

	// Execute with Breakers = nil to cover breakers == nil check in withDynamoDBBreaker
	deps := tools.Deps{
		AWS:    &clients.AWSClients{DynamoDB: ddb},
		Limits: tools.Limits{MaxToolBytes: 64 * 1024},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Table my-table")

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "my-table", got["table_name"])
	require.Equal(t, "ACTIVE", got["table_status"])
	require.Equal(t, "PAY_PER_REQUEST", got["billing_mode"])
	require.Equal(t, "ENABLED", got["ttl_status"])
	require.Equal(t, "ttl_attr", got["ttl_attribute_name"])

	require.NotNil(t, ddb.lastDesc)
	require.Equal(t, "my-table", *ddb.lastDesc.TableName)
	require.NotNil(t, ddb.lastTTL)
	require.Equal(t, "my-table", *ddb.lastTTL.TableName)
}

func TestDescribeTable_Execute_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	testfakes.TripBreaker(breakers.DynamoDB)
	deps := tools.Deps{
		AWS:      &clients.AWSClients{DynamoDB: &fakeDDB{}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}
	testfakes.AssertToolBreakerOpen(t, ddbtools.DescribeTableTool{}, `{"table_name":"my-table"}`, deps)
}

func TestDescribeTable_Execute_APIError(t *testing.T) {
	ddb := &fakeDDB{descErr: errors.New("access denied")}
	env := testfakes.ExecuteTool(t, ddbtools.DescribeTableTool{}, `{"table_name":"my-table"}`, depsWithClients(ddb, nil))
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
}

// ─── GetThrottleMetricsTool Tests ─────────────────────────────────────────────

func TestGetThrottleMetrics_Metadata(t *testing.T) {
	tool := ddbtools.GetThrottleMetricsTool{}
	require.Equal(t, "dynamodb_get_throttle_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetThrottleMetrics_Validate(t *testing.T) {
	testfakes.AssertValidateCases(t, ddbtools.GetThrottleMetricsTool{}, []testfakes.ValidateCase{
		{Name: "valid minimal", Raw: `{"table_name":"my-table"}`, OK: true},
		{Name: "valid full", Raw: `{"table_name":"my-table","period":60,"start_time":"2026-05-31T12:00:00Z","end_time":"2026-05-31T13:00:00Z"}`, OK: true},
		{Name: "bad period", Raw: `{"table_name":"my-table","period":30}`, OK: false},
	})
}

func TestGetThrottleMetrics_Execute_OK(t *testing.T) {
	cw := singleResultCW("ReadThrottleEvents", 5.0)

	tool := ddbtools.GetThrottleMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","period":60}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "my-table", got["table_name"])
	require.NotEmpty(t, got["read_throttle_events"])
	require.NotEmpty(t, got["write_throttle_events"])
	require.NotEmpty(t, got["throttled_requests"])
}

func TestGetThrottleMetrics_Execute_FieldShape(t *testing.T) {
	cw := singleResultCW("ReadThrottleEvents", 5.0)

	tool := ddbtools.GetThrottleMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","period":60}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))

	// Each per-stat field keeps the legacy one-element-array shape with the
	// series ID normalized to "m1" and the expected metric_name, so batching
	// does not alter the payload or reorder the spec-to-field mapping.
	assertLegacyMetricField(t, got["read_throttle_events"], "ReadThrottleEvents", "5")
	assertLegacyMetricField(t, got["write_throttle_events"], "WriteThrottleEvents", "5")
	assertLegacyMetricField(t, got["throttled_requests"], "ThrottledRequests", "5")
}

// ─── GetCapacityMetricsTool Tests ─────────────────────────────────────────────

func TestGetCapacityMetrics_Metadata(t *testing.T) {
	tool := ddbtools.GetCapacityMetricsTool{}
	require.Equal(t, "dynamodb_get_capacity_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetCapacityMetrics_Execute_OK(t *testing.T) {
	cw := singleResultCW("CapacityUnits", 10.0)

	tool := ddbtools.GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","period":60}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "my-table", got["table_name"])
	assertLegacyMetricField(t, got["consumed_read_capacity_units"], "ConsumedReadCapacityUnits", "10")
	assertLegacyMetricField(t, got["consumed_write_capacity_units"], "ConsumedWriteCapacityUnits", "10")
	assertLegacyMetricField(t, got["provisioned_read_capacity_units"], "ProvisionedReadCapacityUnits", "10")
	assertLegacyMetricField(t, got["provisioned_write_capacity_units"], "ProvisionedWriteCapacityUnits", "10")
	assertLegacyMetricField(t, got["system_errors"], "SystemErrors", "10")
}

// ─── GetLatencyMetricsTool Tests ──────────────────────────────────────────────

func TestGetLatencyMetrics_Metadata(t *testing.T) {
	tool := ddbtools.GetLatencyMetricsTool{}
	require.Equal(t, "dynamodb_get_latency_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetLatencyMetrics_Execute_OK(t *testing.T) {
	cw := singleResultCW("SuccessfulRequestLatency", 2.5)

	// 1. With specific operation
	tool := ddbtools.GetLatencyMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","operation":"GetItem","period":60}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "my-table", got["table_name"])
	opsList := got["operations"].([]any)
	require.Len(t, opsList, 1)
	opDetails := opsList[0].(map[string]any)
	require.Equal(t, "GetItem", opDetails["operation"])
	assertLegacyMetricField(t, opDetails["p50"], "SuccessfulRequestLatency", "2.5")
	assertLegacyMetricField(t, opDetails["p95"], "SuccessfulRequestLatency", "2.5")
	assertLegacyMetricField(t, opDetails["p99"], "SuccessfulRequestLatency", "2.5")

	// 2. Without specific operation (defaults to all common operations)
	args2, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","period":60}`))
	env2, err := tool.Execute(context.Background(), args2, depsWithClients(nil, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env2.Outcome)

	var got2 map[string]any
	require.NoError(t, json.Unmarshal(env2.Data, &got2))
	opsList2 := got2["operations"].([]any)
	require.Len(t, opsList2, 6)
	for _, opRaw := range opsList2 {
		op := opRaw.(map[string]any)
		assertLegacyMetricField(t, op["p50"], "SuccessfulRequestLatency", "2.5")
		assertLegacyMetricField(t, op["p95"], "SuccessfulRequestLatency", "2.5")
		assertLegacyMetricField(t, op["p99"], "SuccessfulRequestLatency", "2.5")
	}
}

func TestDescribeTable_Execute_TTLErr(t *testing.T) {
	ddb := &fakeDDB{
		descOut: &dynamodb.DescribeTableOutput{
			Table: &ddbtypes.TableDescription{
				TableName:   aws.String("my-table"),
				TableStatus: ddbtypes.TableStatusActive,
				KeySchema: []ddbtypes.KeySchemaElement{
					{AttributeName: aws.String("id"), KeyType: ddbtypes.KeyTypeHash},
				},
				BillingModeSummary: &ddbtypes.BillingModeSummary{
					BillingMode: ddbtypes.BillingModePayPerRequest,
				},
			},
		},
		ttlErr: errors.New("access denied for ttl"),
	}
	tool := ddbtools.DescribeTableTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(ddb, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "DescribeTimeToLive failed")
}
