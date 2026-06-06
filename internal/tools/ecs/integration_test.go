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

package ecs_test

import (
	"context"
	"encoding/json"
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
	awsecs "github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	ecstools "github.com/devops-thiago/opsllama/internal/tools/ecs"
)

// TestECS_Integration_DescribeService_DescribeTask_RealSDK drives ECS describe tools
// through a real AWS SDK client pointed at a local httptest server.
//
// Note: This exercises the actual request serialization and response deserialization
// (AWS JSON 1.1) end-to-end. This is chosen as a hermetic, lightweight stand-in for
// a full LocalStack integration test to keep the test suite fast and self-contained,
// avoiding external Docker/LocalStack runtime dependencies during unit test execution,
// which is the established pattern for AWS integrations across this codebase (e.g. SQS,
// RDS, and CloudWatch tools).
func TestECS_Integration_DescribeService_DescribeTask_RealSDK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get("X-Amz-Target")
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")

		switch {
		case strings.HasSuffix(target, "DescribeServices"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"services": []map[string]any{
					{
						"serviceName":  "api-service",
						"status":       "ACTIVE",
						"desiredCount": 3,
						"runningCount": 3,
						"pendingCount": 0,
						"launchType":   "FARGATE",
						"deploymentConfiguration": map[string]any{
							"deploymentCircuitBreaker": map[string]any{
								"enable":   true,
								"rollback": true,
							},
						},
						"deployments": []map[string]any{
							{
								"id":           "ecs-svc/123",
								"status":       "PRIMARY",
								"desiredCount": 3,
								"runningCount": 3,
								"pendingCount": 0,
								"rolloutState": "COMPLETED",
							},
						},
						"events": []map[string]any{
							{
								"createdAt": float64(time.Now().Unix()),
								"message":   "service api-service has reached a steady state.",
							},
						},
					},
				},
			})
		case strings.HasSuffix(target, "DescribeTasks"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tasks": []map[string]any{
					{
						"taskArn":           "arn:aws:ecs:us-west-2:1234:task/task-1",
						"taskDefinitionArn": "arn:aws:ecs:us-west-2:1234:task-def/api:1",
						"lastStatus":        "STOPPED",
						"desiredStatus":     "STOPPED",
						"stoppedReason":     "ResourceInitializationError: unable to pull container image",
						"stopCode":          "TaskFailedToStart",
						"containers": []map[string]any{
							{
								"name":       "api",
								"lastStatus": "STOPPED",
								"exitCode":   1,
								"reason":     "CannotPullContainerError: context canceled",
							},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	deps := tools.Deps{
		AWS:      &clients.AWSClients{ECS: newTestECSClient(t, srv)},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}

	// 1. Test ecs_describe_service
	serviceTool := ecstools.DescribeServiceTool{}
	serviceArgs, failS := serviceTool.Validate(json.RawMessage(`{"cluster":"prod-cluster","service":"api-service"}`))
	require.Nil(t, failS)
	envS, err := serviceTool.Execute(context.Background(), serviceArgs, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, envS.Outcome)
	assert.Contains(t, envS.Summary, "api-service")

	// 2. Test ecs_describe_task
	taskTool := ecstools.DescribeTaskTool{}
	taskArgs, failT := taskTool.Validate(json.RawMessage(`{"cluster":"prod-cluster","tasks":["task-1"]}`))
	require.Nil(t, failT)
	envT, err := taskTool.Execute(context.Background(), taskArgs, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, envT.Outcome)
	assert.Contains(t, envT.Summary, "Described 1 tasks")
	assert.Contains(t, string(envT.Data), "CannotPullContainer")
}

func newTestECSClient(t *testing.T, srv *httptest.Server) *awsecs.Client {
	t.Helper()
	dir := t.TempDir()
	blankCfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankCfg, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", blankCfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))

	cfg, err := config.LoadDefaultConfig(
		context.Background(),
		config.WithRegion("us-west-2"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("TEST", "TEST", "")),
	)
	require.NoError(t, err)
	return awsecs.NewFromConfig(cfg, func(o *awsecs.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
	})
}
