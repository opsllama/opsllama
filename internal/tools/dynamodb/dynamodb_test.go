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
	"github.com/stretchr/testify/assert"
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
	getOut *cloudwatch.GetMetricDataOutput
	getErr error
}

func (f *fakeCW) GetMetricData(_ context.Context, _ *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	return f.getOut, f.getErr
}

func (f *fakeCW) DescribeAlarms(_ context.Context, _ *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return nil, nil
}

// singleResultCW builds a fakeCW returning GetMetricData series for queries
// m0 through m4 (one datapoint each) — the shared fixture for the metric tools' OK tests.
func singleResultCW(label string, value float64) *fakeCW {
	ts := []time.Time{time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)}
	vs := []float64{value}
	return &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{Id: aws.String("m0"), Label: aws.String(label), StatusCode: cwtypes.StatusCodeComplete, Timestamps: ts, Values: vs},
				{Id: aws.String("m1"), Label: aws.String(label), StatusCode: cwtypes.StatusCodeComplete, Timestamps: ts, Values: vs},
				{Id: aws.String("m2"), Label: aws.String(label), StatusCode: cwtypes.StatusCodeComplete, Timestamps: ts, Values: vs},
				{Id: aws.String("m3"), Label: aws.String(label), StatusCode: cwtypes.StatusCodeComplete, Timestamps: ts, Values: vs},
				{Id: aws.String("m4"), Label: aws.String(label), StatusCode: cwtypes.StatusCodeComplete, Timestamps: ts, Values: vs},
			},
		},
	}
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
	assert.Equal(t, "dynamodb_describe_table", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "Table my-table")

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	assert.Equal(t, "my-table", got["table_name"])
	assert.Equal(t, "ACTIVE", got["table_status"])
	assert.Equal(t, "PAY_PER_REQUEST", got["billing_mode"])
	assert.Equal(t, "ENABLED", got["ttl_status"])
	assert.Equal(t, "ttl_attr", got["ttl_attribute_name"])

	require.NotNil(t, ddb.lastDesc)
	assert.Equal(t, "my-table", *ddb.lastDesc.TableName)
	require.NotNil(t, ddb.lastTTL)
	assert.Equal(t, "my-table", *ddb.lastTTL.TableName)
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
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.True(t, env.Retryable)
}

// ─── GetThrottleMetricsTool Tests ─────────────────────────────────────────────

func TestGetThrottleMetrics_Metadata(t *testing.T) {
	tool := ddbtools.GetThrottleMetricsTool{}
	assert.Equal(t, "dynamodb_get_throttle_metrics", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	assert.Equal(t, "my-table", got["table_name"])
	assert.NotEmpty(t, got["read_throttle_events"])
	assert.NotEmpty(t, got["write_throttle_events"])
	assert.NotEmpty(t, got["throttled_requests"])

	// Each per-stat field keeps the legacy one-element-array shape with the
	// series ID normalized to "m1", so batching does not alter the payload.
	readField := got["read_throttle_events"].([]any)
	require.Len(t, readField, 1)
	assert.Equal(t, "m1", readField[0].(map[string]any)["id"])

	writeField := got["write_throttle_events"].([]any)
	require.Len(t, writeField, 1)
	assert.Equal(t, "m1", writeField[0].(map[string]any)["id"])

	throttledField := got["throttled_requests"].([]any)
	require.Len(t, throttledField, 1)
	assert.Equal(t, "m1", throttledField[0].(map[string]any)["id"])
}

// ─── GetCapacityMetricsTool Tests ─────────────────────────────────────────────

func TestGetCapacityMetrics_Metadata(t *testing.T) {
	tool := ddbtools.GetCapacityMetricsTool{}
	assert.Equal(t, "dynamodb_get_capacity_metrics", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestGetCapacityMetrics_Execute_OK(t *testing.T) {
	cw := singleResultCW("CapacityUnits", 10.0)

	tool := ddbtools.GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","period":60}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	assert.Equal(t, "my-table", got["table_name"])
	assert.NotEmpty(t, got["consumed_read_capacity_units"])
	assert.NotEmpty(t, got["consumed_write_capacity_units"])
	assert.NotEmpty(t, got["provisioned_read_capacity_units"])
	assert.NotEmpty(t, got["provisioned_write_capacity_units"])
	assert.NotEmpty(t, got["system_errors"])
}

// ─── GetLatencyMetricsTool Tests ──────────────────────────────────────────────

func TestGetLatencyMetrics_Metadata(t *testing.T) {
	tool := ddbtools.GetLatencyMetricsTool{}
	assert.Equal(t, "dynamodb_get_latency_metrics", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestGetLatencyMetrics_Execute_OK(t *testing.T) {
	cw := singleResultCW("SuccessfulRequestLatency", 2.5)

	// 1. With specific operation
	tool := ddbtools.GetLatencyMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","operation":"GetItem","period":60}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	assert.Equal(t, "my-table", got["table_name"])
	opsList := got["operations"].([]any)
	assert.Len(t, opsList, 1)
	opDetails := opsList[0].(map[string]any)
	assert.Equal(t, "GetItem", opDetails["operation"])

	// 2. Without specific operation (defaults to all common operations)
	args2, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","period":60}`))
	env2, err := tool.Execute(context.Background(), args2, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env2.Outcome)

	var got2 map[string]any
	require.NoError(t, json.Unmarshal(env2.Data, &got2))
	opsList2 := got2["operations"].([]any)
	assert.Len(t, opsList2, 6)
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
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "DescribeTimeToLive failed")
}
