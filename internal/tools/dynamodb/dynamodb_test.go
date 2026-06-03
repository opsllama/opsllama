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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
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
	tool := ddbtools.DescribeTableTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid", `{"table_name":"my-table"}`, true},
		{"bad json", `nope`, false},
		{"missing table_name", `{}`, false},
		{"empty table_name", `{"table_name":"  "}`, false},
		{"too long name", `{"table_name":"` + strings.Repeat("a", 300) + `"}`, false},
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

func TestDescribeTable_Execute_NoClient(t *testing.T) {
	tool := ddbtools.DescribeTableTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "requires AWS access")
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
	for i := 0; i < 5; i++ {
		_, _ = breakers.DynamoDB.Execute(func() (any, error) { return nil, errors.New("boom") })
	}

	deps := tools.Deps{
		AWS:      &clients.AWSClients{DynamoDB: &fakeDDB{}},
		Breakers: breakers,
		Limits:   tools.Limits{MaxToolBytes: 1024},
	}

	tool := ddbtools.DescribeTableTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestDescribeTable_Execute_APIError(t *testing.T) {
	ddb := &fakeDDB{descErr: errors.New("access denied")}
	tool := ddbtools.DescribeTableTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(ddb, nil))
	require.NoError(t, err)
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
	tool := ddbtools.GetThrottleMetricsTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid minimal", `{"table_name":"my-table"}`, true},
		{"valid full", `{"table_name":"my-table","period":60,"start_time":"2026-05-31T12:00:00Z","end_time":"2026-05-31T13:00:00Z"}`, true},
		{"bad period", `{"table_name":"my-table","period":30}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
			}
		})
	}
}

func TestGetThrottleMetrics_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("m1"),
					Label:      aws.String("ReadThrottleEvents"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{5.0},
				},
			},
		},
	}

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
}

// ─── GetCapacityMetricsTool Tests ─────────────────────────────────────────────

func TestGetCapacityMetrics_Metadata(t *testing.T) {
	tool := ddbtools.GetCapacityMetricsTool{}
	assert.Equal(t, "dynamodb_get_capacity_metrics", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestGetCapacityMetrics_Execute_OK(t *testing.T) {
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("m1"),
					Label:      aws.String("CapacityUnits"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{10.0},
				},
			},
		},
	}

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
	ts := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	cw := &fakeCW{
		getOut: &cloudwatch.GetMetricDataOutput{
			MetricDataResults: []cwtypes.MetricDataResult{
				{
					Id:         aws.String("m1"),
					Label:      aws.String("SuccessfulRequestLatency"),
					StatusCode: cwtypes.StatusCodeComplete,
					Timestamps: []time.Time{ts},
					Values:     []float64{2.5},
				},
			},
		},
	}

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

func TestDescribeTable_RealSDK_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get("X-Amz-Target")
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		switch {
		case strings.HasSuffix(target, "DescribeTable"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"Table": {
					"TableName": "my-table",
					"TableStatus": "ACTIVE",
					"KeySchema": [
						{"AttributeName": "id", "KeyType": "HASH"}
					]
				}
			}`))
		case strings.HasSuffix(target, "DescribeTimeToLive"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"TimeToLiveDescription": {
					"TimeToLiveStatus": "ENABLED",
					"AttributeName": "ttl_attr"
				}
			}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	ddb := newTestDDBClient(t, srv)
	deps := tools.Deps{
		AWS:      &clients.AWSClients{DynamoDB: ddb},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}

	tool := ddbtools.DescribeTableTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "Table my-table")
}

func newTestDDBClient(t *testing.T, srv *httptest.Server) *dynamodb.Client {
	t.Helper()
	dir := t.TempDir()
	blankCfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankCfg, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", blankCfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))

	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion("us-east-1"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("TEST", "TEST", "")),
	)
	require.NoError(t, err)
	return dynamodb.NewFromConfig(cfg, func(o *dynamodb.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
	})
}

func TestGetCapacityMetrics_Validate(t *testing.T) {
	tool := ddbtools.GetCapacityMetricsTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid minimal", `{"table_name":"my-table"}`, true},
		{"valid full", `{"table_name":"my-table","period":60}`, true},
		{"bad table_name", `{"table_name":""}`, false},
		{"bad JSON", `invalid`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
			}
		})
	}
}

func TestGetLatencyMetrics_Validate(t *testing.T) {
	tool := ddbtools.GetLatencyMetricsTool{}
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid minimal", `{"table_name":"my-table"}`, true},
		{"valid operation", `{"table_name":"my-table","operation":"GetItem"}`, true},
		{"invalid operation type", `{"table_name":"my-table","operation":123}`, false},
		{"bad JSON", `invalid`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.raw))
			if tc.ok {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
			}
		})
	}
}

func TestGetThrottleMetrics_Execute_Errors(t *testing.T) {
	tool := ddbtools.GetThrottleMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))

	// 1. No AWS Client
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)

	// 2. CloudWatch Error (mapped to OutcomeError, err == nil)
	cwErr := errors.New("cloudwatch failure")
	cw := &fakeCW{getErr: cwErr}
	env, err = tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)

	// 3. Context Canceled (propagated as non-nil error)
	_, err = tool.Execute(context.Background(), args, depsWithClients(nil, &fakeCW{getErr: context.Canceled}))
	require.ErrorIs(t, err, context.Canceled)
}

func TestGetCapacityMetrics_Execute_Errors(t *testing.T) {
	tool := ddbtools.GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))

	// 1. No AWS Client
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)

	// 2. CloudWatch Error (mapped to OutcomeError, err == nil)
	cwErr := errors.New("cloudwatch failure")
	cw := &fakeCW{getErr: cwErr}
	env, err = tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)

	// 3. Context Canceled (propagated as non-nil error)
	_, err = tool.Execute(context.Background(), args, depsWithClients(nil, &fakeCW{getErr: context.Canceled}))
	require.ErrorIs(t, err, context.Canceled)
}

func TestGetLatencyMetrics_Execute_Errors(t *testing.T) {
	tool := ddbtools.GetLatencyMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","operation":"GetItem"}`))

	// 1. No AWS Client
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)

	// 2. CloudWatch Error (mapped to OutcomeError, err == nil)
	cwErr := errors.New("cloudwatch failure")
	cw := &fakeCW{getErr: cwErr}
	env, err = tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)

	// 3. Context Canceled (propagated as non-nil error)
	_, err = tool.Execute(context.Background(), args, depsWithClients(nil, &fakeCW{getErr: context.Canceled}))
	require.ErrorIs(t, err, context.Canceled)
}

func TestGetLatencyMetrics_Execute_InvalidTimes(t *testing.T) {
	tool := ddbtools.GetLatencyMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","start_time":"not-a-date"}`))
	cw := &fakeCW{}
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestDescribeTable_Execute_NilTable(t *testing.T) {
	ddb := &fakeDDB{
		descOut: &dynamodb.DescribeTableOutput{Table: nil},
		ttlOut: &dynamodb.DescribeTimeToLiveOutput{
			TimeToLiveDescription: &ddbtypes.TimeToLiveDescription{
				TimeToLiveStatus: ddbtypes.TimeToLiveStatusEnabled,
			},
		},
	}
	tool := ddbtools.DescribeTableTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(ddb, nil))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "returned empty table details")
}

type sequenceCW struct {
	responses []struct {
		out *cloudwatch.GetMetricDataOutput
		err error
	}
	callCount int
}

func (s *sequenceCW) GetMetricData(_ context.Context, _ *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	if s.callCount >= len(s.responses) {
		return nil, errors.New("unexpected call")
	}
	r := s.responses[s.callCount]
	s.callCount++
	return r.out, r.err
}

func (s *sequenceCW) DescribeAlarms(_ context.Context, _ *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return nil, nil
}

func TestGetThrottleMetrics_Execute_SequentialFailures(t *testing.T) {
	tool := ddbtools.GetThrottleMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))

	t.Run("Call2_ContextCanceled", func(t *testing.T) {
		cw := &sequenceCW{
			responses: []struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}{
				{out: &cloudwatch.GetMetricDataOutput{}},
				{err: context.Canceled},
			},
		}
		_, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("Call2_APIError", func(t *testing.T) {
		cw := &sequenceCW{
			responses: []struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}{
				{out: &cloudwatch.GetMetricDataOutput{}},
				{err: errors.New("api error")},
			},
		}
		env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeError, env.Outcome)
	})

	t.Run("Call3_ContextCanceled", func(t *testing.T) {
		cw := &sequenceCW{
			responses: []struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}{
				{out: &cloudwatch.GetMetricDataOutput{}},
				{out: &cloudwatch.GetMetricDataOutput{}},
				{err: context.Canceled},
			},
		}
		_, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("Call3_APIError", func(t *testing.T) {
		cw := &sequenceCW{
			responses: []struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}{
				{out: &cloudwatch.GetMetricDataOutput{}},
				{out: &cloudwatch.GetMetricDataOutput{}},
				{err: errors.New("api error")},
			},
		}
		env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeError, env.Outcome)
	})
}

func TestGetCapacityMetrics_Execute_SequentialFailures(t *testing.T) {
	tool := ddbtools.GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table"}`))

	for callIdx := 1; callIdx <= 4; callIdx++ {
		t.Run(fmt.Sprintf("Call%d_ContextCanceled", callIdx+1), func(t *testing.T) {
			responses := make([]struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}, callIdx+1)
			for i := 0; i < callIdx; i++ {
				responses[i].out = &cloudwatch.GetMetricDataOutput{}
			}
			responses[callIdx].err = context.Canceled

			cw := &sequenceCW{responses: responses}
			_, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
			require.ErrorIs(t, err, context.Canceled)
		})

		t.Run(fmt.Sprintf("Call%d_APIError", callIdx+1), func(t *testing.T) {
			responses := make([]struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}, callIdx+1)
			for i := 0; i < callIdx; i++ {
				responses[i].out = &cloudwatch.GetMetricDataOutput{}
			}
			responses[callIdx].err = errors.New("api error")

			cw := &sequenceCW{responses: responses}
			env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
			require.NoError(t, err)
			assert.Equal(t, tools.OutcomeError, env.Outcome)
		})
	}
}

func TestGetLatencyMetrics_Execute_SequentialFailures(t *testing.T) {
	tool := ddbtools.GetLatencyMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"table_name":"my-table","operation":"GetItem"}`))

	t.Run("Call2_ContextCanceled", func(t *testing.T) {
		cw := &sequenceCW{
			responses: []struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}{
				{out: &cloudwatch.GetMetricDataOutput{}},
				{err: context.Canceled},
			},
		}
		_, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("Call2_APIError", func(t *testing.T) {
		cw := &sequenceCW{
			responses: []struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}{
				{out: &cloudwatch.GetMetricDataOutput{}},
				{err: errors.New("api error")},
			},
		}
		env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeError, env.Outcome)
	})

	t.Run("Call3_ContextCanceled", func(t *testing.T) {
		cw := &sequenceCW{
			responses: []struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}{
				{out: &cloudwatch.GetMetricDataOutput{}},
				{out: &cloudwatch.GetMetricDataOutput{}},
				{err: context.Canceled},
			},
		}
		_, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("Call3_APIError", func(t *testing.T) {
		cw := &sequenceCW{
			responses: []struct {
				out *cloudwatch.GetMetricDataOutput
				err error
			}{
				{out: &cloudwatch.GetMetricDataOutput{}},
				{out: &cloudwatch.GetMetricDataOutput{}},
				{err: errors.New("api error")},
			},
		}
		env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeError, env.Outcome)
	})
}
