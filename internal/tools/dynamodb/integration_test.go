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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	ddbtools "github.com/devops-thiago/opsllama/internal/tools/dynamodb"
)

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

// validateCase is one Validate() table row: raw args and whether they're valid.
type validateCase struct {
	name string
	raw  string
	ok   bool
}

// assertValidateCases runs a tool's Validate over the cases, asserting the
// invalid-args envelope is present only for the cases marked invalid.
func assertValidateCases(t *testing.T, tool tools.Tool, cases []validateCase) {
	t.Helper()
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

func TestGetCapacityMetrics_Validate(t *testing.T) {
	assertValidateCases(t, ddbtools.GetCapacityMetricsTool{}, []validateCase{
		{"valid minimal", `{"table_name":"my-table"}`, true},
		{"valid full", `{"table_name":"my-table","period":60}`, true},
		{"bad table_name", `{"table_name":""}`, false},
		{"bad JSON", `invalid`, false},
	})
}

func TestGetLatencyMetrics_Validate(t *testing.T) {
	assertValidateCases(t, ddbtools.GetLatencyMetricsTool{}, []validateCase{
		{"valid minimal", `{"table_name":"my-table"}`, true},
		{"valid operation", `{"table_name":"my-table","operation":"GetItem"}`, true},
		{"invalid operation type", `{"table_name":"my-table","operation":123}`, false},
		{"bad JSON", `invalid`, false},
	})
}

// assertMetricExecuteErrors covers the three standard failure modes shared by
// the DynamoDB metric tools: no AWS client and a CloudWatch error both map to an
// OutcomeError envelope (nil Go error), while context cancellation propagates as
// a non-nil error so the agent loop stops promptly.
func assertMetricExecuteErrors(t *testing.T, tool tools.Tool, raw string) {
	t.Helper()
	args, failEnv := tool.Validate(json.RawMessage(raw))
	require.Nil(t, failEnv)

	// 1. No AWS client.
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)

	// 2. CloudWatch error (mapped to OutcomeError, err == nil).
	env, err = tool.Execute(context.Background(), args, depsWithClients(nil, &fakeCW{getErr: errors.New("cloudwatch failure")}))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)

	// 3. Context canceled (propagated as a non-nil error).
	_, err = tool.Execute(context.Background(), args, depsWithClients(nil, &fakeCW{getErr: context.Canceled}))
	require.ErrorIs(t, err, context.Canceled)
}

func TestGetThrottleMetrics_Execute_Errors(t *testing.T) {
	assertMetricExecuteErrors(t, ddbtools.GetThrottleMetricsTool{}, `{"table_name":"my-table"}`)
}

func TestGetCapacityMetrics_Execute_Errors(t *testing.T) {
	assertMetricExecuteErrors(t, ddbtools.GetCapacityMetricsTool{}, `{"table_name":"my-table"}`)
}

func TestGetLatencyMetrics_Execute_Errors(t *testing.T) {
	assertMetricExecuteErrors(t, ddbtools.GetLatencyMetricsTool{}, `{"table_name":"my-table","operation":"GetItem"}`)
}

// TestGetLatencyMetrics_Execute_Truncated drives the truncation paths: a tiny
// MaxToolBytes forces both the per-series field truncation (anySubTruncated) and
// the whole-payload truncation, so the envelope is marked truncated and the
// summary gains the byte-limit note.
func TestGetLatencyMetrics_Execute_Truncated(t *testing.T) {
	cw := singleResultCW("SuccessfulRequestLatency", 2.5)
	tool := ddbtools.GetLatencyMetricsTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"table_name":"my-table","operation":"GetItem","period":60}`))
	require.Nil(t, failEnv)

	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatch: cw},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 8},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.True(t, env.Truncated)
	assert.Contains(t, env.Summary, "truncated")
}

// TestGetThrottleMetrics_Execute_DatapointCap exercises the shared spec
// validation: batching caps the combined datapoint count across all specs, so a
// wide window with a small period is rejected as invalid_args before any AWS
// call (the fake would error if GetMetricData were reached).
func TestGetThrottleMetrics_Execute_DatapointCap(t *testing.T) {
	tool := ddbtools.GetThrottleMetricsTool{}
	// 2-day window at 60s = 2880 datapoints per spec × 3 specs, far above the cap.
	args, failEnv := tool.Validate(json.RawMessage(`{"table_name":"my-table","period":60,"start_time":"2026-05-01T00:00:00Z","end_time":"2026-05-03T00:00:00Z"}`))
	require.Nil(t, failEnv)

	cw := &sequenceCW{} // no responses: any GetMetricData call would fail the test
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Equal(t, 0, cw.callCount)
	assert.NotEmpty(t, env.NextTools)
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

// oneResponse builds a sequenceCW that serves a single GetMetricData response.
// Any second call returns an "unexpected call" error, so these tests fail loudly
// if a tool ever issues more than the one batched call it now promises.
func oneResponse(out *cloudwatch.GetMetricDataOutput, err error) *sequenceCW {
	return &sequenceCW{responses: []struct {
		out *cloudwatch.GetMetricDataOutput
		err error
	}{{out: out, err: err}}}
}

// assertSingleBatchedCall verifies a DynamoDB metric tool collapses all its
// metric reads into exactly one GetMetricData call and surfaces that single
// call's outcome: a context cancellation as a non-nil error, an API error as an
// OutcomeError envelope, and success as OutcomeOK.
func assertSingleBatchedCall(t *testing.T, tool tools.Tool, raw string) {
	t.Helper()
	args, failEnv := tool.Validate(json.RawMessage(raw))
	require.Nil(t, failEnv)

	t.Run("ContextCanceled", func(t *testing.T) {
		cw := oneResponse(nil, context.Canceled)
		_, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, cw.callCount)
	})

	t.Run("APIError", func(t *testing.T) {
		cw := oneResponse(nil, errors.New("api error"))
		env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeError, env.Outcome)
		assert.Equal(t, 1, cw.callCount)
	})

	t.Run("Success", func(t *testing.T) {
		cw := oneResponse(&cloudwatch.GetMetricDataOutput{}, nil)
		env, err := tool.Execute(context.Background(), args, depsWithClients(nil, cw))
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env.Outcome)
		assert.Equal(t, 1, cw.callCount)
	})
}

func TestGetThrottleMetrics_Execute_SingleBatchedCall(t *testing.T) {
	assertSingleBatchedCall(t, ddbtools.GetThrottleMetricsTool{}, `{"table_name":"my-table"}`)
}

func TestGetCapacityMetrics_Execute_SingleBatchedCall(t *testing.T) {
	assertSingleBatchedCall(t, ddbtools.GetCapacityMetricsTool{}, `{"table_name":"my-table"}`)
}

func TestGetLatencyMetrics_Execute_SingleBatchedCall(t *testing.T) {
	// Without an operation the tool batches all 6 operations × 3 percentiles
	// (18 metrics) into the same single GetMetricData call.
	assertSingleBatchedCall(t, ddbtools.GetLatencyMetricsTool{}, `{"table_name":"my-table"}`)
}
