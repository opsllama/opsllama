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

package lambda_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
	lambdatools "github.com/devops-thiago/opsllama/internal/tools/lambda"
)

// Fakes

type fakeAPIError struct {
	code    string
	message string
}

func (e fakeAPIError) Error() string                 { return fmt.Sprintf("%s: %s", e.code, e.message) }
func (e fakeAPIError) ErrorCode() string             { return e.code }
func (e fakeAPIError) ErrorMessage() string          { return e.message }
func (e fakeAPIError) ErrorFault() smithy.ErrorFault { return smithy.FaultClient }

type fakeLambdaAPI struct {
	GetFunctionFunc              func(ctx context.Context, in *awslambda.GetFunctionInput, optFns ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error)
	GetFunctionConfigurationFunc func(ctx context.Context, in *awslambda.GetFunctionConfigurationInput, optFns ...func(*awslambda.Options)) (*awslambda.GetFunctionConfigurationOutput, error)
	ListEventSourceMappingsFunc  func(ctx context.Context, in *awslambda.ListEventSourceMappingsInput, optFns ...func(*awslambda.Options)) (*awslambda.ListEventSourceMappingsOutput, error)
}

func (f *fakeLambdaAPI) GetFunction(ctx context.Context, in *awslambda.GetFunctionInput, optFns ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
	if f.GetFunctionFunc != nil {
		return f.GetFunctionFunc(ctx, in, optFns...)
	}
	return nil, errors.New("unexpected GetFunction call")
}

func (f *fakeLambdaAPI) GetFunctionConfiguration(ctx context.Context, in *awslambda.GetFunctionConfigurationInput, optFns ...func(*awslambda.Options)) (*awslambda.GetFunctionConfigurationOutput, error) {
	if f.GetFunctionConfigurationFunc != nil {
		return f.GetFunctionConfigurationFunc(ctx, in, optFns...)
	}
	return nil, errors.New("unexpected GetFunctionConfiguration call")
}

func (f *fakeLambdaAPI) ListEventSourceMappings(ctx context.Context, in *awslambda.ListEventSourceMappingsInput, optFns ...func(*awslambda.Options)) (*awslambda.ListEventSourceMappingsOutput, error) {
	if f.ListEventSourceMappingsFunc != nil {
		return f.ListEventSourceMappingsFunc(ctx, in, optFns...)
	}
	return nil, errors.New("unexpected ListEventSourceMappings call")
}

type fakeCW struct {
	GetMetricDataFunc func(ctx context.Context, in *cloudwatch.GetMetricDataInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error)
}

func (f *fakeCW) GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	if f.GetMetricDataFunc != nil {
		return f.GetMetricDataFunc(ctx, in, optFns...)
	}
	return nil, errors.New("unexpected GetMetricData call")
}

func (f *fakeCW) DescribeAlarms(_ context.Context, _ *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return nil, errors.New("unexpected DescribeAlarms call")
}

type fakeCWL struct {
	StartQueryFunc      func(ctx context.Context, in *cloudwatchlogs.StartQueryInput, optFns ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error)
	GetQueryResultsFunc func(ctx context.Context, in *cloudwatchlogs.GetQueryResultsInput, optFns ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error)
}

func (f *fakeCWL) StartQuery(ctx context.Context, in *cloudwatchlogs.StartQueryInput, optFns ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error) {
	if f.StartQueryFunc != nil {
		return f.StartQueryFunc(ctx, in, optFns...)
	}
	return nil, errors.New("unexpected StartQuery call")
}

func (f *fakeCWL) GetQueryResults(ctx context.Context, in *cloudwatchlogs.GetQueryResultsInput, optFns ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error) {
	if f.GetQueryResultsFunc != nil {
		return f.GetQueryResultsFunc(ctx, in, optFns...)
	}
	return nil, errors.New("unexpected GetQueryResults call")
}

func (f *fakeCWL) StopQuery(_ context.Context, _ *cloudwatchlogs.StopQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StopQueryOutput, error) {
	return nil, nil
}

func depsWithClients(l clients.LambdaAPI, cw clients.CloudWatchAPI, cwl clients.CloudWatchLogsAPI) tools.Deps {
	return tools.Deps{
		AWS: &clients.AWSClients{
			Lambda:         l,
			CloudWatch:     cw,
			CloudWatchLogs: cwl,
		},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
		Clock:    tools.RealClocker{},
	}
}

// Tests for lambda_get_function

func TestGetFunction_NoClient(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	args, errEnv := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	require.Nil(t, errEnv)

	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestGetFunction_Validate(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}

	// Missing args
	_, env := tool.Validate(json.RawMessage(`{}`))
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	// Too long
	longName := strings.Repeat("a", 150)
	_, env = tool.Validate(json.RawMessage(fmt.Sprintf(`{"function_name":%q}`, longName)))
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetFunction_Success(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	fake := &fakeLambdaAPI{
		GetFunctionFunc: func(_ context.Context, in *awslambda.GetFunctionInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
			require.Equal(t, "test-fn", *in.FunctionName)
			return &awslambda.GetFunctionOutput{
				Configuration: &types.FunctionConfiguration{
					FunctionName: aws.String("test-fn"),
					FunctionArn:  aws.String("arn:aws:lambda:us-east-1:123:function:test-fn"),
					Runtime:      types.RuntimeGo1x,
					MemorySize:   aws.Int32(256),
					Timeout:      aws.Int32(30),
					Handler:      aws.String("bootstrap"),
					LastModified: aws.String("2026-06-05T00:00:00Z"),
					State:        types.StateActive,
					CodeSize:     1024,
					Layers: []types.Layer{
						{Arn: aws.String("arn:layer")},
					},
					VpcConfig: &types.VpcConfigResponse{
						VpcId:            aws.String("vpc-123"),
						SubnetIds:        []string{"sub-1"},
						SecurityGroupIds: []string{"sg-1"},
					},
				},
				Concurrency: &types.Concurrency{
					ReservedConcurrentExecutions: aws.Int32(10),
				},
			}, nil
		},
	}

	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Retrieved configuration details")
	require.Contains(t, string(env.Data), "test-fn")
	require.Contains(t, string(env.Data), "vpc-123")
	require.Contains(t, string(env.Data), "arn:layer")
	require.Contains(t, string(env.Data), `"concurrency":10`)
}

func TestGetFunction_NotFound(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	fake := &fakeLambdaAPI{
		GetFunctionFunc: func(_ context.Context, _ *awslambda.GetFunctionInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
			return nil, &types.ResourceNotFoundException{Message: aws.String("Not Found")}
		},
	}

	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "No Lambda function found")
}

func TestGetFunction_AccessDenied_FallbackSuccess(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	fake := &fakeLambdaAPI{
		GetFunctionFunc: func(_ context.Context, _ *awslambda.GetFunctionInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
			return nil, errors.New("AccessDeniedException: User is not authorized to perform: lambda:GetFunction")
		},
		GetFunctionConfigurationFunc: func(_ context.Context, in *awslambda.GetFunctionConfigurationInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionConfigurationOutput, error) {
			require.Equal(t, "test-fn", *in.FunctionName)
			return &awslambda.GetFunctionConfigurationOutput{
				FunctionName: aws.String("test-fn"),
				FunctionArn:  aws.String("arn:aws:lambda:us-east-1:123:function:test-fn"),
				Runtime:      types.RuntimeGo1x,
				MemorySize:   aws.Int32(256),
				Timeout:      aws.Int32(30),
				Handler:      aws.String("bootstrap"),
				LastModified: aws.String("2026-06-05T00:00:00Z"),
				State:        types.StateActive,
			}, nil
		},
	}

	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "source: GetFunctionConfiguration")
	require.Contains(t, string(env.Data), "test-fn")
}

// Tests for lambda_get_invocation_metrics

func TestGetInvocationMetrics_NoClient(t *testing.T) {
	tool := lambdatools.GetInvocationMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestGetInvocationMetrics_Success(t *testing.T) {
	tool := lambdatools.GetInvocationMetricsTool{}
	fakeCWClient := &fakeCW{
		GetMetricDataFunc: func(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
			require.Len(t, in.MetricDataQueries, 8)
			require.Equal(t, "FunctionName", *in.MetricDataQueries[0].MetricStat.Metric.Dimensions[0].Name)
			require.Equal(t, "test-fn", *in.MetricDataQueries[0].MetricStat.Metric.Dimensions[0].Value)
			return &cloudwatch.GetMetricDataOutput{
				MetricDataResults: []cwtypes.MetricDataResult{
					{
						Id:     aws.String("invocations"),
						Label:  aws.String("Invocations"),
						Values: []float64{100.0, 120.0},
						Timestamps: []time.Time{
							time.Now().Add(-5 * time.Minute),
							time.Now(),
						},
					},
				},
			}, nil
		},
	}

	args, _ := tool.Validate(json.RawMessage(`{"function_name":"arn:aws:lambda:us-east-1:123:function:test-fn:prod"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, fakeCWClient, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "test-fn")
	require.Contains(t, string(env.Data), "Invocations")
}

// Tests for lambda_describe_event_source_mappings

func TestDescribeEventSourceMappings_Success(t *testing.T) {
	tool := lambdatools.DescribeEventSourceMappingsTool{}
	fake := &fakeLambdaAPI{
		ListEventSourceMappingsFunc: func(_ context.Context, _ *awslambda.ListEventSourceMappingsInput, _ ...func(*awslambda.Options)) (*awslambda.ListEventSourceMappingsOutput, error) {
			return &awslambda.ListEventSourceMappingsOutput{
				EventSourceMappings: []types.EventSourceMappingConfiguration{
					{
						UUID:                 aws.String("uuid-1"),
						State:                aws.String("Enabled"),
						BatchSize:            aws.Int32(10),
						LastProcessingResult: aws.String("OK"),
						EventSourceArn:       aws.String("arn:aws:sqs:us-east-1:123:my-queue"),
					},
				},
			}, nil
		},
	}

	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Described 1 event source mapping")
	require.Contains(t, string(env.Data), "arn:aws:sqs:us-east-1:123:my-queue")
	// Verify SQS next tools recommended
	require.Contains(t, env.NextTools, "sqs_get_queue_depth")
}

// Tests for lambda_query_error_logs

func TestQueryErrorLogs_Success(t *testing.T) {
	tool := lambdatools.QueryErrorLogsTool{}
	fakeCWLClient := &fakeCWL{
		StartQueryFunc: func(_ context.Context, in *cloudwatchlogs.StartQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error) {
			require.Equal(t, "/aws/lambda/test-fn", in.LogGroupNames[0])
			return &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-123")}, nil
		},
		GetQueryResultsFunc: func(_ context.Context, _ *cloudwatchlogs.GetQueryResultsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error) {
			return &cloudwatchlogs.GetQueryResultsOutput{
				Status: cwltypes.QueryStatusComplete,
				Results: [][]cwltypes.ResultField{
					{
						{Field: aws.String("@timestamp"), Value: aws.String("2026-06-05 00:00:00.000")},
						{Field: aws.String("@message"), Value: aws.String("something went wrong: ERROR: DB Connection Timeout")},
					},
				},
			}, nil
		},
	}

	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, nil, fakeCWLClient))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "returned 1 row")
	require.Contains(t, string(env.Data), "something went wrong")
}

// Mock integration test using httptest.NewServer and real AWS SDK client

func TestLambda_Integration_RealSDK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// The mock handler maps Lambda SDK JSON API requests
		if r.URL.Path == "/2015-03-31/functions/test-fn" {
			// GetFunction API path
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Code": map[string]any{
					"Location": "https://example.com/download-code",
				},
				"Configuration": map[string]any{
					"FunctionName": "test-fn",
					"FunctionArn":  "arn:aws:lambda:us-west-2:1234:function:test-fn",
					"Runtime":      "go1.x",
					"MemorySize":   512,
					"Timeout":      15,
					"Handler":      "main",
					"LastModified": "2026-06-05T00:00:00.000+0000",
					"State":        "Active",
				},
			})
			return
		}

		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)

	cfg := testfakes.AWSTestConfig(t)

	lambdaClient := awslambda.NewFromConfig(cfg, func(o *awslambda.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
	})

	deps := tools.Deps{
		AWS:      &clients.AWSClients{Lambda: lambdaClient},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}

	tool := lambdatools.GetFunctionTool{}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Retrieved configuration details")
	require.Contains(t, string(env.Data), "test-fn")
	require.Contains(t, string(env.Data), "go1.x")
}

func TestLambdaTools_MetadataAndValidation(t *testing.T) {
	t.Run("GetFunctionTool", func(t *testing.T) {
		tool := lambdatools.GetFunctionTool{}
		require.NotEmpty(t, tool.Name())
		require.NotEmpty(t, tool.Description())
		require.NotEmpty(t, tool.Schema())

		_, env := tool.Validate(json.RawMessage(`invalid-json`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		_, env = tool.Validate(json.RawMessage(`{"function_name":""}`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	})

	t.Run("GetInvocationMetricsTool", func(t *testing.T) {
		tool := lambdatools.GetInvocationMetricsTool{}
		require.NotEmpty(t, tool.Name())
		require.NotEmpty(t, tool.Description())
		require.NotEmpty(t, tool.Schema())

		_, env := tool.Validate(json.RawMessage(`invalid-json`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		_, env = tool.Validate(json.RawMessage(`{"function_name":""}`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		longName := strings.Repeat("a", 150)
		_, env = tool.Validate(json.RawMessage(fmt.Sprintf(`{"function_name":%q}`, longName)))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		_, env = tool.Validate(json.RawMessage(`{"function_name":"fn","period":45}`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	})

	t.Run("DescribeEventSourceMappingsTool", func(t *testing.T) {
		tool := lambdatools.DescribeEventSourceMappingsTool{}
		require.NotEmpty(t, tool.Name())
		require.NotEmpty(t, tool.Description())
		require.NotEmpty(t, tool.Schema())

		_, env := tool.Validate(json.RawMessage(`invalid-json`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		_, env = tool.Validate(json.RawMessage(`{"function_name":""}`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		longName := strings.Repeat("a", 150)
		_, env = tool.Validate(json.RawMessage(fmt.Sprintf(`{"function_name":%q}`, longName)))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	})

	t.Run("QueryErrorLogsTool", func(t *testing.T) {
		tool := lambdatools.QueryErrorLogsTool{}
		require.NotEmpty(t, tool.Name())
		require.NotEmpty(t, tool.Description())
		require.NotEmpty(t, tool.Schema())

		_, env := tool.Validate(json.RawMessage(`invalid-json`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		_, env = tool.Validate(json.RawMessage(`{"function_name":""}`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		longName := strings.Repeat("a", 150)
		_, env = tool.Validate(json.RawMessage(fmt.Sprintf(`{"function_name":%q}`, longName)))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

		longQuery := strings.Repeat("q", 4097)
		_, env = tool.Validate(json.RawMessage(fmt.Sprintf(`{"function_name":"fn","query_string":%q}`, longQuery)))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
		require.Contains(t, env.Summary, "query_string must be ≤4096 characters")

		_, env = tool.Validate(json.RawMessage(`{"function_name":"fn","limit":-5}`))
		require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
		require.Contains(t, env.Summary, "limit must be between 0 and 1000")

		args, env := tool.Validate(json.RawMessage(`{"function_name":"fn","limit":0}`))
		require.Nil(t, env)
		qArgs, ok := args.(lambdatools.QueryErrorLogsArgs)
		require.True(t, ok)
		require.Equal(t, int32(100), qArgs.Limit)
	})
}

func TestDescribeEventSourceMappings_NoClient(t *testing.T) {
	tool := lambdatools.DescribeEventSourceMappingsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestDescribeEventSourceMappings_Error(t *testing.T) {
	tool := lambdatools.DescribeEventSourceMappingsTool{}
	fake := &fakeLambdaAPI{
		ListEventSourceMappingsFunc: func(_ context.Context, _ *awslambda.ListEventSourceMappingsInput, _ ...func(*awslambda.Options)) (*awslambda.ListEventSourceMappingsOutput, error) {
			return nil, errors.New("some unexpected AWS error")
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestDescribeEventSourceMappings_Success_MorePaths(t *testing.T) {
	tool := lambdatools.DescribeEventSourceMappingsTool{}
	fake := &fakeLambdaAPI{
		ListEventSourceMappingsFunc: func(_ context.Context, _ *awslambda.ListEventSourceMappingsInput, _ ...func(*awslambda.Options)) (*awslambda.ListEventSourceMappingsOutput, error) {
			now := time.Unix(1717545600, 0) // stable time
			return &awslambda.ListEventSourceMappingsOutput{
				EventSourceMappings: []types.EventSourceMappingConfiguration{
					{
						UUID:                 aws.String("uuid-1"),
						State:                aws.String("Enabled"),
						BatchSize:            aws.Int32(10),
						LastProcessingResult: aws.String("OK"),
						EventSourceArn:       aws.String("arn:aws:dynamodb:us-east-1:123:table/my-table/stream/2026-06-05"),
						LastModified:         &now,
					},
				},
			}, nil
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))

	// Path 1: DynamoDB source mapping, LastModified set
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.NextTools, "dynamodb_describe_table")

	// Path 2: Truncated output
	deps := depsWithClients(fake, nil, nil)
	deps.Limits.MaxToolBytes = 10 // force truncation
	env, err = tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestGetFunction_GenericError(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	fake := &fakeLambdaAPI{
		GetFunctionFunc: func(_ context.Context, _ *awslambda.GetFunctionInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
			return nil, errors.New("some generic AWS error")
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestGetFunction_AccessDenied_FallbackError(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	fake := &fakeLambdaAPI{
		GetFunctionFunc: func(_ context.Context, _ *awslambda.GetFunctionInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
			return nil, errors.New("AccessDeniedException: User is not authorized to perform: lambda:GetFunction")
		},
		GetFunctionConfigurationFunc: func(_ context.Context, _ *awslambda.GetFunctionConfigurationInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionConfigurationOutput, error) {
			return nil, errors.New("some error calling GetFunctionConfiguration")
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestGetFunction_Truncated(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	fake := &fakeLambdaAPI{
		GetFunctionFunc: func(_ context.Context, _ *awslambda.GetFunctionInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
			return &awslambda.GetFunctionOutput{
				Configuration: &types.FunctionConfiguration{
					FunctionName: aws.String("test-fn"),
				},
			}, nil
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	deps := depsWithClients(fake, nil, nil)
	deps.Limits.MaxToolBytes = 10 // force truncation
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
}

func TestGetInvocationMetrics_Truncated(t *testing.T) {
	tool := lambdatools.GetInvocationMetricsTool{}
	fakeCWClient := &fakeCW{
		GetMetricDataFunc: func(_ context.Context, _ *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
			return &cloudwatch.GetMetricDataOutput{
				MetricDataResults: []cwtypes.MetricDataResult{
					{
						Id:         aws.String("invocations"),
						Label:      aws.String("Invocations"),
						Values:     []float64{100.0},
						Timestamps: []time.Time{time.Now()},
					},
				},
			}, nil
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	deps := depsWithClients(nil, fakeCWClient, nil)
	deps.Limits.MaxToolBytes = 10 // force truncation
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
}

func TestGetInvocationMetrics_Error(t *testing.T) {
	tool := lambdatools.GetInvocationMetricsTool{}
	fakeCWClient := &fakeCW{
		GetMetricDataFunc: func(_ context.Context, _ *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
			return nil, errors.New("GetMetricData failed")
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, fakeCWClient, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestQueryErrorLogs_NoClient(t *testing.T) {
	tool := lambdatools.QueryErrorLogsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestQueryErrorLogs_StartQueryError(t *testing.T) {
	tool := lambdatools.QueryErrorLogsTool{}
	fakeCWLClient := &fakeCWL{
		StartQueryFunc: func(_ context.Context, _ *cloudwatchlogs.StartQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error) {
			return nil, errors.New("StartQuery failed")
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, nil, fakeCWLClient))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestQueryErrorLogs_GetQueryResultsError(t *testing.T) {
	tool := lambdatools.QueryErrorLogsTool{}
	fakeCWLClient := &fakeCWL{
		StartQueryFunc: func(_ context.Context, _ *cloudwatchlogs.StartQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error) {
			return &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-123")}, nil
		},
		GetQueryResultsFunc: func(_ context.Context, _ *cloudwatchlogs.GetQueryResultsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error) {
			return nil, errors.New("GetQueryResults failed")
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, nil, fakeCWLClient))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestQueryErrorLogs_QueryNotComplete(t *testing.T) {
	tool := lambdatools.QueryErrorLogsTool{}
	fakeCWLClient := &fakeCWL{
		StartQueryFunc: func(_ context.Context, _ *cloudwatchlogs.StartQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error) {
			return &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-123")}, nil
		},
		GetQueryResultsFunc: func(_ context.Context, _ *cloudwatchlogs.GetQueryResultsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error) {
			return &cloudwatchlogs.GetQueryResultsOutput{
				Status: cwltypes.QueryStatusFailed,
			}, nil
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(nil, nil, fakeCWLClient))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "did not complete")
}

func TestQueryErrorLogs_Truncated(t *testing.T) {
	tool := lambdatools.QueryErrorLogsTool{}
	fakeCWLClient := &fakeCWL{
		StartQueryFunc: func(_ context.Context, _ *cloudwatchlogs.StartQueryInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error) {
			return &cloudwatchlogs.StartQueryOutput{QueryId: aws.String("q-123")}, nil
		},
		GetQueryResultsFunc: func(_ context.Context, _ *cloudwatchlogs.GetQueryResultsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error) {
			return &cloudwatchlogs.GetQueryResultsOutput{
				Status: cwltypes.QueryStatusComplete,
				Results: [][]cwltypes.ResultField{
					{
						{Field: aws.String("@message"), Value: aws.String("something went wrong")},
					},
				},
			}, nil
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	deps := depsWithClients(nil, nil, fakeCWLClient)
	deps.Limits.MaxToolBytes = 10 // force truncation
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
}

func TestDescribeEventSourceMappings_NotFound(t *testing.T) {
	tool := lambdatools.DescribeEventSourceMappingsTool{}
	fake := &fakeLambdaAPI{
		ListEventSourceMappingsFunc: func(_ context.Context, _ *awslambda.ListEventSourceMappingsInput, _ ...func(*awslambda.Options)) (*awslambda.ListEventSourceMappingsOutput, error) {
			return nil, &types.ResourceNotFoundException{Message: aws.String("Not Found")}
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "No Lambda function found")
}

func TestGetFunction_AccessDenied_FallbackNotFound(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	fake := &fakeLambdaAPI{
		GetFunctionFunc: func(_ context.Context, _ *awslambda.GetFunctionInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
			return nil, errors.New("AccessDeniedException: User is not authorized to perform: lambda:GetFunction")
		},
		GetFunctionConfigurationFunc: func(_ context.Context, _ *awslambda.GetFunctionConfigurationInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionConfigurationOutput, error) {
			return nil, &types.ResourceNotFoundException{Message: aws.String("Not Found")}
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "No Lambda function found")
}

func TestGetInvocationMetrics_NoCloudWatchClient(t *testing.T) {
	tool := lambdatools.GetInvocationMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	deps := tools.Deps{
		AWS: &clients.AWSClients{
			Lambda: &fakeLambdaAPI{},
		},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestGetInvocationMetrics_TooManyDatapoints(t *testing.T) {
	tool := lambdatools.GetInvocationMetricsTool{}
	now := time.Now().UTC()
	startStr := now.Add(-6 * 24 * time.Hour).Format(time.RFC3339)
	endStr := now.Format(time.RFC3339)
	args, _ := tool.Validate(json.RawMessage(fmt.Sprintf(`{"function_name":"test-fn","start_time":%q,"end_time":%q,"period":60}`, startStr, endStr)))

	fakeCWClient := &fakeCW{}
	deps := depsWithClients(nil, fakeCWClient, nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "exceeds the cap")
}

func TestQueryErrorLogs_InvalidWindow(t *testing.T) {
	tool := lambdatools.QueryErrorLogsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn","start_time":"invalid-date"}`))

	deps := depsWithClients(nil, nil, &fakeCWL{})
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "must be RFC3339 format")
}

func TestGetInvocationMetrics_InvalidWindow(t *testing.T) {
	tool := lambdatools.GetInvocationMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn","start_time":"invalid-date"}`))

	fakeCWClient := &fakeCW{}
	deps := depsWithClients(nil, fakeCWClient, nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "must be RFC3339 format")
}

func TestGetFunction_AccessDenied_APIError(t *testing.T) {
	tool := lambdatools.GetFunctionTool{}
	fake := &fakeLambdaAPI{
		GetFunctionFunc: func(_ context.Context, _ *awslambda.GetFunctionInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionOutput, error) {
			return nil, fakeAPIError{code: "AccessDeniedException", message: "unauthorized"}
		},
		GetFunctionConfigurationFunc: func(_ context.Context, _ *awslambda.GetFunctionConfigurationInput, _ ...func(*awslambda.Options)) (*awslambda.GetFunctionConfigurationOutput, error) {
			return &awslambda.GetFunctionConfigurationOutput{
				FunctionName: aws.String("test-fn"),
			}, nil
		},
	}
	args, _ := tool.Validate(json.RawMessage(`{"function_name":"test-fn"}`))
	env, err := tool.Execute(context.Background(), args, depsWithClients(fake, nil, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "source: GetFunctionConfiguration")
}
