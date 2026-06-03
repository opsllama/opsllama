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
