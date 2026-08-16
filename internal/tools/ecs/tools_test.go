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
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	ecstools "github.com/devops-thiago/opsllama/internal/tools/ecs"
)

// ─── Mocks ───────────────────────────────────────────────────────────────────

type mockECSClient struct {
	describeServicesFunc       func(ctx context.Context, in *ecs.DescribeServicesInput, optFns ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error)
	listTasksFunc              func(ctx context.Context, in *ecs.ListTasksInput, optFns ...func(*ecs.Options)) (*ecs.ListTasksOutput, error)
	describeTasksFunc          func(ctx context.Context, in *ecs.DescribeTasksInput, optFns ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error)
	describeTaskDefinitionFunc func(ctx context.Context, in *ecs.DescribeTaskDefinitionInput, optFns ...func(*ecs.Options)) (*ecs.DescribeTaskDefinitionOutput, error)
}

func (m *mockECSClient) DescribeServices(ctx context.Context, in *ecs.DescribeServicesInput, optFns ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error) {
	return m.describeServicesFunc(ctx, in, optFns...)
}

func (m *mockECSClient) ListTasks(ctx context.Context, in *ecs.ListTasksInput, optFns ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
	return m.listTasksFunc(ctx, in, optFns...)
}

func (m *mockECSClient) DescribeTasks(ctx context.Context, in *ecs.DescribeTasksInput, optFns ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
	return m.describeTasksFunc(ctx, in, optFns...)
}

func (m *mockECSClient) DescribeTaskDefinition(ctx context.Context, in *ecs.DescribeTaskDefinitionInput, optFns ...func(*ecs.Options)) (*ecs.DescribeTaskDefinitionOutput, error) {
	return m.describeTaskDefinitionFunc(ctx, in, optFns...)
}

type mockCloudWatchClient struct {
	getMetricDataFunc func(ctx context.Context, in *cloudwatch.GetMetricDataInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error)
}

func (m *mockCloudWatchClient) GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	return m.getMetricDataFunc(ctx, in, optFns...)
}

func (m *mockCloudWatchClient) DescribeAlarms(_ context.Context, _ *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return nil, nil
}

type fixedClocker struct {
	now time.Time
}

func (f fixedClocker) Now() time.Time { return f.now }

// ─── ecs_describe_service ─────────────────────────────────────────────────────

func TestDescribeService_Metadata(t *testing.T) {
	tool := ecstools.DescribeServiceTool{}
	require.Equal(t, "ecs_describe_service", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeService_Validate(t *testing.T) {
	tool := ecstools.DescribeServiceTool{}

	t.Run("valid", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"cluster":"prod-cluster","service":"api-service"}`))
		require.Nil(t, failEnv)
		a, ok := args.(ecstools.DescribeServiceArgs)
		require.True(t, ok)
		require.Equal(t, "prod-cluster", a.Cluster)
		require.Equal(t, "api-service", a.Service)
	})
	t.Run("valid with ARN", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"cluster":"arn:aws:ecs:us-east-1:123456789012:cluster/prod-cluster","service":"arn:aws:ecs:us-east-1:123456789012:service/prod-cluster/api-service"}`))
		require.Nil(t, failEnv)
		a, ok := args.(ecstools.DescribeServiceArgs)
		require.True(t, ok)
		require.Equal(t, "arn:aws:ecs:us-east-1:123456789012:cluster/prod-cluster", a.Cluster)
		require.Equal(t, "arn:aws:ecs:us-east-1:123456789012:service/prod-cluster/api-service", a.Service)
	})

	t.Run("missing cluster", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"service":"api-service"}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("missing service", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"cluster":"prod-cluster"}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("bad JSON", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`not-json`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})
}

func TestDescribeService_Execute_NoAWSClient(t *testing.T) {
	tool := ecstools.DescribeServiceTool{}
	deps := tools.Deps{}
	env, err := tool.Execute(context.Background(), ecstools.DescribeServiceArgs{Cluster: "c", Service: "s"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)")
}

func TestDescribeService_Execute_Success(t *testing.T) {
	tool := ecstools.DescribeServiceTool{}

	mock := &mockECSClient{
		describeServicesFunc: func(_ context.Context, in *ecs.DescribeServicesInput, _ ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error) {
			require.Equal(t, "prod-cluster", *in.Cluster)
			require.Equal(t, "api-service", in.Services[0])

			return &ecs.DescribeServicesOutput{
				Services: []ecstypes.Service{
					{
						ServiceName:  aws.String("api-service"),
						Status:       aws.String("ACTIVE"),
						DesiredCount: 3,
						RunningCount: 3,
						PendingCount: 0,
						LaunchType:   ecstypes.LaunchTypeFargate,
						Deployments: []ecstypes.Deployment{
							{
								Id:           aws.String("dep-123"),
								Status:       aws.String("PRIMARY"),
								DesiredCount: 3,
								RunningCount: 3,
								PendingCount: 0,
								RolloutState: ecstypes.DeploymentRolloutStateCompleted,
							},
						},
						Events: []ecstypes.ServiceEvent{
							{
								Id:        aws.String("evt-1"),
								CreatedAt: aws.Time(time.Now()),
								Message:   aws.String("(service api-service) has reached a steady state."),
							},
						},
					},
				},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.DescribeServiceArgs{Cluster: "prod-cluster", Service: "api-service"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "status=ACTIVE running=3 desired=3 pending=0")
	require.Contains(t, string(env.Data), "dep-123")
	require.Contains(t, string(env.Data), "steady state")
}

func TestDescribeService_Execute_ServiceNotFound(t *testing.T) {
	tool := ecstools.DescribeServiceTool{}

	// Case 1: Simple not found
	mock := &mockECSClient{
		describeServicesFunc: func(_ context.Context, _ *ecs.DescribeServicesInput, _ ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error) {
			return &ecs.DescribeServicesOutput{
				Services: []ecstypes.Service{},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.DescribeServiceArgs{Cluster: "c", Service: "s"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Contains(t, env.Summary, "not found")

	// Case 2: Not found with API failures
	mockFailures := &mockECSClient{
		describeServicesFunc: func(_ context.Context, _ *ecs.DescribeServicesInput, _ ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error) {
			return &ecs.DescribeServicesOutput{
				Services: []ecstypes.Service{},
				Failures: []ecstypes.Failure{
					{
						Arn:    aws.String("arn:aws:ecs:us-east-1:123456789012:service/s"),
						Reason: aws.String("MISSING"),
						Detail: aws.String("Service does not exist"),
					},
				},
			}, nil
		},
	}
	depsFailures := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockFailures,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}
	envFailures, err := tool.Execute(context.Background(), ecstools.DescribeServiceArgs{Cluster: "c", Service: "s"}, depsFailures)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, envFailures.Outcome)
	require.Contains(t, envFailures.Summary, "Failures: Failure for arn:aws:ecs:us-east-1:123456789012:service/s: MISSING (Service does not exist)")
}

// ─── ecs_list_stopped_tasks ───────────────────────────────────────────────────

func TestListStoppedTasks_Metadata(t *testing.T) {
	tool := ecstools.ListStoppedTasksTool{}
	require.Equal(t, "ecs_list_stopped_tasks", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestListStoppedTasks_Validate(t *testing.T) {
	tool := ecstools.ListStoppedTasksTool{}

	args, failEnv := tool.Validate(json.RawMessage(`{"cluster":"prod-cluster","limit":50}`))
	require.Nil(t, failEnv)
	a := args.(ecstools.ListStoppedTasksArgs)
	require.Equal(t, "prod-cluster", a.Cluster)
	require.Equal(t, int32(50), a.Limit)
}

func TestListStoppedTasks_Execute_Success(t *testing.T) {
	tool := ecstools.ListStoppedTasksTool{}

	mock := &mockECSClient{
		listTasksFunc: func(_ context.Context, in *ecs.ListTasksInput, _ ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
			require.Equal(t, "prod-cluster", *in.Cluster)
			require.Equal(t, "api-service", *in.ServiceName)
			require.Equal(t, ecstypes.DesiredStatusStopped, in.DesiredStatus)
			return &ecs.ListTasksOutput{
				TaskArns: []string{"arn:aws:ecs:us-west-2:1234:task/task-1"},
			}, nil
		},
		describeTasksFunc: func(_ context.Context, in *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			require.Equal(t, "prod-cluster", *in.Cluster)
			require.Equal(t, "arn:aws:ecs:us-west-2:1234:task/task-1", in.Tasks[0])
			return &ecs.DescribeTasksOutput{
				Tasks: []ecstypes.Task{
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-1"),
						StopCode:      ecstypes.TaskStopCodeEssentialContainerExited,
						StoppedReason: aws.String("Essential container in task exited with ExitCode=137 OOMKilled"),
						StoppedAt:     aws.Time(time.Now()),
					},
				},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "prod-cluster", Service: "api-service", Limit: 20}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Found 1 stopped task")
	require.Contains(t, string(env.Data), "OutOfMemoryError")
}

// ─── ecs_describe_task ────────────────────────────────────────────────────────

func TestDescribeTask_Metadata(t *testing.T) {
	tool := ecstools.DescribeTaskTool{}
	require.Equal(t, "ecs_describe_task", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeTask_Validate(t *testing.T) {
	tool := ecstools.DescribeTaskTool{}

	t.Run("valid", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"cluster":"prod-cluster","tasks":["task-1","task-2"]}`))
		require.Nil(t, failEnv)
		a := args.(ecstools.DescribeTaskArgs)
		require.Equal(t, "prod-cluster", a.Cluster)
		require.Len(t, a.Tasks, 2)
	})

	t.Run("too many tasks", func(t *testing.T) {
		var tasks []string
		for i := 0; i < 101; i++ {
			tasks = append(tasks, fmt.Sprintf("task-%d", i))
		}
		tasksJSON, err := json.Marshal(tasks)
		require.NoError(t, err)
		_, failEnv := tool.Validate(json.RawMessage(fmt.Sprintf(`{"cluster":"c","tasks":%s}`, string(tasksJSON))))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})
}

func TestDescribeTask_Execute_Success(t *testing.T) {
	tool := ecstools.DescribeTaskTool{}

	mock := &mockECSClient{
		describeTasksFunc: func(_ context.Context, in *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			require.Equal(t, "prod-cluster", *in.Cluster)
			require.Equal(t, "task-1", in.Tasks[0])
			return &ecs.DescribeTasksOutput{
				Tasks: []ecstypes.Task{
					{
						TaskArn:           aws.String("arn:aws:ecs:us-west-2:1234:task/task-1"),
						TaskDefinitionArn: aws.String("arn:aws:ecs:us-west-2:1234:task-def/api:1"),
						LastStatus:        aws.String("STOPPED"),
						DesiredStatus:     aws.String("STOPPED"),
						StoppedReason:     aws.String("ResourceInitializationError: unable to pull container image"),
						StopCode:          ecstypes.TaskStopCodeTaskFailedToStart,
						Containers: []ecstypes.Container{
							{
								Name:       aws.String("api"),
								LastStatus: aws.String("STOPPED"),
								ExitCode:   aws.Int32(1),
								Reason:     aws.String("CannotPullContainerError: context canceled"),
							},
						},
					},
				},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.DescribeTaskArgs{Cluster: "prod-cluster", Tasks: []string{"task-1"}}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Described 1 tasks")
	require.Contains(t, string(env.Data), "CannotPullContainer")
	require.Contains(t, env.NextTools, "ecs_describe_task_definition")
}

func TestDescribeTask_Execute_TasksNotFound(t *testing.T) {
	tool := ecstools.DescribeTaskTool{}

	// Case 1: Simple not found
	mock := &mockECSClient{
		describeTasksFunc: func(_ context.Context, _ *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			return &ecs.DescribeTasksOutput{
				Tasks: []ecstypes.Task{},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.DescribeTaskArgs{Cluster: "c", Tasks: []string{"task-1"}}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Contains(t, env.Summary, "not found")

	// Case 2: Not found with API failures
	mockFailures := &mockECSClient{
		describeTasksFunc: func(_ context.Context, _ *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			return &ecs.DescribeTasksOutput{
				Tasks: []ecstypes.Task{},
				Failures: []ecstypes.Failure{
					{
						Arn:    aws.String("arn:aws:ecs:us-east-1:123456789012:task/task-1"),
						Reason: aws.String("MISSING"),
						Detail: aws.String("Task does not exist"),
					},
				},
			}, nil
		},
	}
	depsFailures := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockFailures,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}
	envFailures, err := tool.Execute(context.Background(), ecstools.DescribeTaskArgs{Cluster: "c", Tasks: []string{"task-1"}}, depsFailures)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, envFailures.Outcome)
	require.Contains(t, envFailures.Summary, "Failures: Failure for arn:aws:ecs:us-east-1:123456789012:task/task-1: MISSING (Task does not exist)")
}

// ─── ecs_describe_task_definition ─────────────────────────────────────────────

func TestDescribeTaskDef_Metadata(t *testing.T) {
	tool := ecstools.DescribeTaskDefTool{}
	require.Equal(t, "ecs_describe_task_definition", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeTaskDef_Validate(t *testing.T) {
	tool := ecstools.DescribeTaskDefTool{}

	args, failEnv := tool.Validate(json.RawMessage(`{"task_definition":"api:1"}`))
	require.Nil(t, failEnv)
	a := args.(ecstools.DescribeTaskDefArgs)
	require.Equal(t, "api:1", a.TaskDefinition)
}

func TestDescribeTaskDef_Execute_Success(t *testing.T) {
	tool := ecstools.DescribeTaskDefTool{}

	mock := &mockECSClient{
		describeTaskDefinitionFunc: func(_ context.Context, in *ecs.DescribeTaskDefinitionInput, _ ...func(*ecs.Options)) (*ecs.DescribeTaskDefinitionOutput, error) {
			require.Equal(t, "api:1", *in.TaskDefinition)
			return &ecs.DescribeTaskDefinitionOutput{
				TaskDefinition: &ecstypes.TaskDefinition{
					TaskDefinitionArn: aws.String("arn:aws:ecs:us-west-2:1234:task-def/api:1"),
					Family:            aws.String("api"),
					Cpu:               aws.String("256"),
					Memory:            aws.String("512"),
					NetworkMode:       ecstypes.NetworkModeAwsvpc,
					ContainerDefinitions: []ecstypes.ContainerDefinition{
						{
							Name:      aws.String("api-container"),
							Image:     aws.String("1234.dkr.ecr.us-west-2.amazonaws.com/api:v1"),
							Cpu:       256,
							Essential: aws.Bool(true),
							Environment: []ecstypes.KeyValuePair{
								{
									Name:  aws.String("ENV_VAR_1"),
									Value: aws.String("VALUE_1"),
								},
							},
							Secrets: []ecstypes.Secret{
								{
									Name:      aws.String("DATABASE_URL"),
									ValueFrom: aws.String("arn:aws:ssm:us-west-2:1234:parameter/db_url"),
								},
							},
							HealthCheck: &ecstypes.HealthCheck{
								Command:     []string{"CMD-SHELL", "curl -f http://localhost/ || exit 1"},
								Interval:    aws.Int32(30),
								Timeout:     aws.Int32(5),
								Retries:     aws.Int32(3),
								StartPeriod: aws.Int32(10),
							},
						},
					},
				},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.DescribeTaskDefArgs{TaskDefinition: "api:1"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Task Definition api: CPU=256 Memory=512")
	require.Contains(t, string(env.Data), "api-container")
	require.Contains(t, string(env.Data), "DATABASE_URL")
	require.Contains(t, string(env.Data), "secret_references")
	require.Contains(t, string(env.Data), "health_check")
	require.Contains(t, string(env.Data), "CMD-SHELL")
	require.Contains(t, string(env.Data), `"interval":30`)
	require.Contains(t, string(env.Data), `"timeout":5`)
	require.Contains(t, string(env.Data), `"retries":3`)
	require.Contains(t, string(env.Data), `"start_period":10`)
}

// ─── ecs_get_service_metrics ──────────────────────────────────────────────────

func TestGetServiceMetrics_Metadata(t *testing.T) {
	tool := ecstools.GetServiceMetricsTool{}
	require.Equal(t, "ecs_get_service_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetServiceMetrics_Validate(t *testing.T) {
	tool := ecstools.GetServiceMetricsTool{}

	t.Run("valid", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"cluster":"prod-cluster","service":"api-service"}`))
		require.Nil(t, failEnv)
		a := args.(ecstools.GetServiceMetricsArgs)
		require.Equal(t, "prod-cluster", a.Cluster)
		require.Equal(t, "api-service", a.Service)
	})

	t.Run("valid with ARN", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"cluster":"arn:aws:ecs:us-west-2:1234:cluster/prod-cluster","service":"arn:aws:ecs:us-west-2:1234:service/prod-cluster/api-service"}`))
		require.Nil(t, failEnv)
		a := args.(ecstools.GetServiceMetricsArgs)
		require.Equal(t, "arn:aws:ecs:us-west-2:1234:cluster/prod-cluster", a.Cluster)
		require.Equal(t, "arn:aws:ecs:us-west-2:1234:service/prod-cluster/api-service", a.Service)
	})
}

func TestGetServiceMetrics_Execute_Success(t *testing.T) {
	tool := ecstools.GetServiceMetricsTool{}

	fixedTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	callCount := 0
	mock := &mockCloudWatchClient{
		getMetricDataFunc: func(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
			require.Equal(t, fixedTime.Add(-1*time.Hour), *in.StartTime)
			require.Equal(t, fixedTime, *in.EndTime)
			require.Len(t, in.MetricDataQueries, 4, "should batch all 4 specs into a single GetMetricData call")
			callCount++

			// Assert that ARNs are normalized to names for CloudWatch dimensions
			dimMap := make(map[string]string)
			for _, d := range in.MetricDataQueries[0].MetricStat.Metric.Dimensions {
				dimMap[*d.Name] = *d.Value
			}
			require.Equal(t, "prod-cluster", dimMap["ClusterName"])
			require.Equal(t, "api-service", dimMap["ServiceName"])

			// Verify query IDs and namespaces
			ids := make(map[string]string, 4) // id → namespace
			for _, q := range in.MetricDataQueries {
				ids[*q.Id] = *q.MetricStat.Metric.Namespace
			}
			require.Equal(t, "AWS/ECS", ids["cpu"])
			require.Equal(t, "AWS/ECS", ids["mem"])
			require.Equal(t, "ECS/ContainerInsights", ids["running"])
			require.Equal(t, "ECS/ContainerInsights", ids["pending"])

			return &cloudwatch.GetMetricDataOutput{
				MetricDataResults: []cwtypes.MetricDataResult{
					{
						Id:         aws.String("cpu"),
						Timestamps: []time.Time{fixedTime},
						Values:     []float64{45.2},
						StatusCode: cwtypes.StatusCodeComplete,
					},
					{
						Id:         aws.String("mem"),
						Timestamps: []time.Time{fixedTime},
						Values:     []float64{62.8},
						StatusCode: cwtypes.StatusCodeComplete,
					},
					{
						Id:         aws.String("running"),
						Timestamps: []time.Time{fixedTime},
						Values:     []float64{2.0},
						StatusCode: cwtypes.StatusCodeComplete,
					},
					{
						Id:         aws.String("pending"),
						Timestamps: []time.Time{fixedTime},
						Values:     []float64{0.0},
						StatusCode: cwtypes.StatusCodeComplete,
					},
				},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			CloudWatch: mock,
		},
		Clock:  fixedClocker{now: fixedTime},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.GetServiceMetricsArgs{
		Cluster: "arn:aws:ecs:us-west-2:1234:cluster/prod-cluster",
		Service: "arn:aws:ecs:us-west-2:1234:service/prod-cluster/api-service",
	}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Service api-service Metrics: returned 4 data point(s)")
	require.Contains(t, string(env.Data), "cpu")
	require.Contains(t, string(env.Data), "mem")
	require.Contains(t, string(env.Data), "running")
	require.Contains(t, string(env.Data), "pending")
	require.Contains(t, string(env.Data), "45.2")
	require.Contains(t, string(env.Data), "62.8")
	require.Equal(t, 1, callCount, "FetchMetricsBulk should issue exactly one GetMetricData call")
}

// ─── guard integration: breaker open ─────────────────────────────────────────

func TestDescribeService_Execute_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	permErr := errors.New("permanent failure")
	for i := 0; i < 5; i++ {
		_, _ = breakers.ECS.Execute(func() (any, error) { return nil, permErr })
	}

	deps := tools.Deps{
		Breakers: breakers,
		AWS: &clients.AWSClients{
			ECS: &mockECSClient{},
		},
	}

	tool := ecstools.DescribeServiceTool{}
	env, err := tool.Execute(context.Background(), ecstools.DescribeServiceArgs{Cluster: "c", Service: "s"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestECS_stoppedReasonCategory(t *testing.T) {
	// We'll use ListStoppedTasksTool to trigger it, or since stoppedReasonCategory is internal, we can indirect test it via executing ListStoppedTasks.
	// Actually, let's write a test case verifying various stoppedReason values mapped correctly in ListStoppedTasks Execute.
	mock := &mockECSClient{
		listTasksFunc: func(_ context.Context, _ *ecs.ListTasksInput, _ ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
			return &ecs.ListTasksOutput{
				TaskArns: []string{
					"arn:aws:ecs:us-west-2:1234:task/task-1",
					"arn:aws:ecs:us-west-2:1234:task/task-2",
					"arn:aws:ecs:us-west-2:1234:task/task-3",
					"arn:aws:ecs:us-west-2:1234:task/task-4",
					"arn:aws:ecs:us-west-2:1234:task/task-5",
					"arn:aws:ecs:us-west-2:1234:task/task-6",
				},
			}, nil
		},
		describeTasksFunc: func(_ context.Context, _ *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			return &ecs.DescribeTasksOutput{
				Tasks: []ecstypes.Task{
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-1"),
						StoppedReason: aws.String("unable to pull image"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-2"),
						StoppedReason: aws.String("outofmemory limit exceeded"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-3"),
						StoppedReason: aws.String("eni attachment failed"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-4"),
						StoppedReason: aws.String("failed to start container"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-5"),
						StoppedReason: aws.String("spot interruption occurred"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-6"),
						StoppedReason: aws.String("docker runtime error"),
					},
				},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	tool := ecstools.ListStoppedTasksTool{}
	env, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "prod-cluster", Limit: 20}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	dataStr := string(env.Data)
	require.Contains(t, dataStr, "CannotPullContainer")
	require.Contains(t, dataStr, "OutOfMemoryError")
	require.Contains(t, dataStr, "ResourceInitializationError")
	require.Contains(t, dataStr, "TaskFailedToStart")
	require.Contains(t, dataStr, "SpotInterruptionError")
	require.Contains(t, dataStr, "ContainerRuntimeError")
}

func TestListStoppedTasks_Validate_EdgeCases(t *testing.T) {
	tool := ecstools.ListStoppedTasksTool{}

	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage("bad-json"))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("empty cluster", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"cluster":""}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("limit negative", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"cluster":"c","limit":-1}`))
		require.Nil(t, failEnv)
		a := args.(ecstools.ListStoppedTasksArgs)
		require.Equal(t, int32(20), a.Limit)
	})

	t.Run("limit too high", func(t *testing.T) {
		args, failEnv := tool.Validate(json.RawMessage(`{"cluster":"c","limit":101}`))
		require.Nil(t, failEnv)
		a := args.(ecstools.ListStoppedTasksArgs)
		require.Equal(t, int32(100), a.Limit)
	})
}

func TestDescribeTask_Validate_EdgeCases(t *testing.T) {
	tool := ecstools.DescribeTaskTool{}

	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage("bad-json"))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("empty cluster", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"cluster":"","tasks":["t"]}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("empty tasks list", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"cluster":"c","tasks":[]}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("empty task value", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"cluster":"c","tasks":[""]}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("too many tasks", func(t *testing.T) {
		var tasks []string
		for i := 0; i < 101; i++ {
			tasks = append(tasks, fmt.Sprintf("task-%d", i))
		}
		tasksJSON, err := json.Marshal(tasks)
		require.NoError(t, err)
		_, failEnv := tool.Validate(json.RawMessage(fmt.Sprintf(`{"cluster":"c","tasks":%s}`, string(tasksJSON))))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
		require.Contains(t, failEnv.Summary, "at most 100 tasks are allowed")
	})
}

func TestDescribeTaskDef_Validate_EdgeCases(t *testing.T) {
	tool := ecstools.DescribeTaskDefTool{}

	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage("bad-json"))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("empty task definition", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"task_definition":""}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})
}

func TestDescribeTaskDef_Execute_NoAWSClient(t *testing.T) {
	tool := ecstools.DescribeTaskDefTool{}
	deps := tools.Deps{}
	env, err := tool.Execute(context.Background(), ecstools.DescribeTaskDefArgs{TaskDefinition: "td"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)")
}

func TestGetServiceMetrics_Validate_EdgeCases(t *testing.T) {
	tool := ecstools.GetServiceMetricsTool{}

	t.Run("bad json", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage("bad-json"))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("empty cluster", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"cluster":"","service":"s"}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("empty service", func(t *testing.T) {
		_, failEnv := tool.Validate(json.RawMessage(`{"cluster":"c","service":""}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})
}

func TestGetServiceMetrics_Execute_NoAWSClient(t *testing.T) {
	tool := ecstools.GetServiceMetricsTool{}
	deps := tools.Deps{}
	env, err := tool.Execute(context.Background(), ecstools.GetServiceMetricsArgs{Cluster: "c", Service: "s"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access")
}

func TestListStoppedTasks_Execute_NoAWSClient(t *testing.T) {
	tool := ecstools.ListStoppedTasksTool{}
	deps := tools.Deps{}
	env, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "c", Limit: 20}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)")
}

func TestDescribeTask_Execute_NoAWSClient(t *testing.T) {
	tool := ecstools.DescribeTaskTool{}
	deps := tools.Deps{}
	env, err := tool.Execute(context.Background(), ecstools.DescribeTaskArgs{Cluster: "c", Tasks: []string{"t"}}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)")
}

func TestDescribeService_Execute_APIFailure(t *testing.T) {
	tool := ecstools.DescribeServiceTool{}
	mock := &mockECSClient{
		describeServicesFunc: func(_ context.Context, _ *ecs.DescribeServicesInput, _ ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error) {
			return nil, errors.New("aws failure")
		},
	}
	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
	}
	env, err := tool.Execute(context.Background(), ecstools.DescribeServiceArgs{Cluster: "c", Service: "s"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "failed: aws failure")
}

func TestGetServiceMetrics_Execute_CloudWatchBreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	permErr := errors.New("permanent failure")
	for i := 0; i < 5; i++ {
		_, _ = breakers.CloudWatch.Execute(func() (any, error) { return nil, permErr })
	}

	deps := tools.Deps{
		Breakers: breakers,
		AWS: &clients.AWSClients{
			CloudWatch: &mockCloudWatchClient{},
		},
	}

	tool := ecstools.GetServiceMetricsTool{}
	env, err := tool.Execute(context.Background(), ecstools.GetServiceMetricsArgs{Cluster: "c", Service: "s"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestDescribeTask_Execute_NextTools(t *testing.T) {
	tool := ecstools.DescribeTaskTool{}

	mock := &mockECSClient{
		describeTasksFunc: func(_ context.Context, _ *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			return &ecs.DescribeTasksOutput{
				Tasks: []ecstypes.Task{
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-1"),
						LastStatus:    aws.String("STOPPED"),
						StoppedReason: aws.String("oom exit code 137"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-2"),
						LastStatus:    aws.String("STOPPED"),
						StoppedReason: aws.String("spot interruption"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-3"),
						LastStatus:    aws.String("RUNNING"), // not stopped, shouldn't trigger category
						StoppedReason: aws.String("oom exit code 137"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-4"),
						LastStatus:    aws.String("STOPPED"),
						StoppedReason: aws.String("cannotpullcontainer: image not found"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-5"),
						LastStatus:    aws.String("STOPPED"),
						StoppedReason: aws.String("container runtime error: docker socket timeout"),
					},
					{
						TaskArn:       aws.String("arn:aws:ecs:us-west-2:1234:task/task-6"),
						LastStatus:    aws.String("STOPPED"),
						StoppedReason: aws.String("some unknown reason here"),
					},
				},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.DescribeTaskArgs{Cluster: "prod-cluster", Tasks: []string{"task-1", "task-2", "task-3", "task-4", "task-5", "task-6"}}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	// Since we had OutOfMemoryError, SpotInterruptionError, and ContainerRuntimeError:
	// OutOfMemoryError -> ecs_describe_task_definition, ecs_get_service_metrics
	// SpotInterruptionError -> ecs_describe_service, ec2_get_instance_status
	// ContainerRuntimeError -> ecs_describe_service, ec2_get_instance_status
	// Plus default: ecs_describe_task_definition
	require.Contains(t, env.NextTools, "ecs_describe_task_definition")
	require.Contains(t, env.NextTools, "ecs_get_service_metrics")
	require.Contains(t, env.NextTools, "ecs_describe_service")
	require.Contains(t, env.NextTools, "ec2_get_instance_status")
}

func TestDescribeService_Execute_DeploymentCircuitBreakerAndLimitEventsAndTruncation(t *testing.T) {
	tool := ecstools.DescribeServiceTool{}

	// 1. Circuit Breaker is active, Events >= 15
	events := make([]ecstypes.ServiceEvent, 20)
	for i := 0; i < 20; i++ {
		events[i] = ecstypes.ServiceEvent{
			Id:        aws.String(fmt.Sprintf("evt-%d", i)),
			CreatedAt: aws.Time(time.Now()),
			Message:   aws.String("Event message details"),
		}
	}

	mock := &mockECSClient{
		describeServicesFunc: func(_ context.Context, _ *ecs.DescribeServicesInput, _ ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error) {
			return &ecs.DescribeServicesOutput{
				Services: []ecstypes.Service{
					{
						ServiceName:  aws.String("api-service"),
						Status:       aws.String("ACTIVE"),
						DesiredCount: 3,
						RunningCount: 3,
						PendingCount: 0,
						DeploymentConfiguration: &ecstypes.DeploymentConfiguration{
							DeploymentCircuitBreaker: &ecstypes.DeploymentCircuitBreaker{
								Enable:   true,
								Rollback: true,
							},
						},
						Deployments: []ecstypes.Deployment{
							{
								Id:           aws.String("dep-123"),
								Status:       aws.String("PRIMARY"),
								DesiredCount: 3,
								RunningCount: 3,
								PendingCount: 0,
								RolloutState: ecstypes.DeploymentRolloutStateCompleted,
							},
						},
						Events: events,
					},
				},
			}, nil
		},
	}

	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}

	env, err := tool.Execute(context.Background(), ecstools.DescribeServiceArgs{Cluster: "c", Service: "s"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, string(env.Data), "circuit_breaker")
	require.Contains(t, string(env.Data), "rollback")

	// 2. Truncation
	depsTrunc := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mock,
		},
		Limits: tools.Limits{MaxToolBytes: 5},
	}
	envTrunc, err := tool.Execute(context.Background(), ecstools.DescribeServiceArgs{Cluster: "c", Service: "s"}, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)
	require.Contains(t, envTrunc.Summary, tools.OutputTruncatedSuffix)
}

func TestListStoppedTasks_Execute_NoServiceFilterAndErrorsAndTruncation(t *testing.T) {
	tool := ecstools.ListStoppedTasksTool{}

	// 1. Success without Service Filter
	mockSuccess := &mockECSClient{
		listTasksFunc: func(_ context.Context, in *ecs.ListTasksInput, _ ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
			require.Nil(t, in.ServiceName)
			return &ecs.ListTasksOutput{
				TaskArns: []string{"arn-1"},
			}, nil
		},
		describeTasksFunc: func(_ context.Context, _ *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			return &ecs.DescribeTasksOutput{
				Tasks: []ecstypes.Task{
					{
						TaskArn:       aws.String("arn-1"),
						StopCode:      ecstypes.TaskStopCodeEssentialContainerExited,
						StoppedReason: aws.String("oom"),
					},
				},
			}, nil
		},
	}
	deps := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockSuccess,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}
	env, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "c"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	// 2. ListTasks API Failure
	mockListFail := &mockECSClient{
		listTasksFunc: func(_ context.Context, _ *ecs.ListTasksInput, _ ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
			return nil, errors.New("list failure")
		},
	}
	depsListFail := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockListFail,
		},
	}
	envLF, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "c"}, depsListFail)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, envLF.Outcome)
	require.Contains(t, envLF.Summary, "ListTasks failed")

	// 3. No tasks found
	mockNoTasks := &mockECSClient{
		listTasksFunc: func(_ context.Context, _ *ecs.ListTasksInput, _ ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
			return &ecs.ListTasksOutput{TaskArns: []string{}}, nil
		},
	}
	depsNoTasks := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockNoTasks,
		},
	}
	envNT, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "c"}, depsNoTasks)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, envNT.Outcome)
	require.Equal(t, "No stopped tasks found in cluster \"c\"", envNT.Summary)

	envNTWithSvc, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "c", Service: "s"}, depsNoTasks)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, envNTWithSvc.Outcome)
	require.Equal(t, "No stopped tasks found in cluster \"c\" (filter service=\"s\")", envNTWithSvc.Summary)

	// 4. DescribeTasks API Failure
	mockDescFail := &mockECSClient{
		listTasksFunc: func(_ context.Context, _ *ecs.ListTasksInput, _ ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
			return &ecs.ListTasksOutput{TaskArns: []string{"arn-1"}}, nil
		},
		describeTasksFunc: func(_ context.Context, _ *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			return nil, errors.New("desc failure")
		},
	}
	depsDescFail := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockDescFail,
		},
	}
	envDF, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "c"}, depsDescFail)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, envDF.Outcome)
	require.Contains(t, envDF.Summary, "DescribeTasks failed")

	// 5. Truncation
	depsTrunc := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockSuccess,
		},
		Limits: tools.Limits{MaxToolBytes: 5},
	}
	envTrunc, err := tool.Execute(context.Background(), ecstools.ListStoppedTasksArgs{Cluster: "c"}, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)
}

func TestDescribeTask_Execute_ErrorAndTruncation(t *testing.T) {
	tool := ecstools.DescribeTaskTool{}

	// 1. Error
	mockFail := &mockECSClient{
		describeTasksFunc: func(_ context.Context, _ *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			return nil, errors.New("desc failure")
		},
	}
	depsFail := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockFail,
		},
	}
	envF, err := tool.Execute(context.Background(), ecstools.DescribeTaskArgs{Cluster: "c", Tasks: []string{"t"}}, depsFail)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, envF.Outcome)

	// 2. Truncation
	mockSuccess := &mockECSClient{
		describeTasksFunc: func(_ context.Context, _ *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
			return &ecs.DescribeTasksOutput{
				Tasks: []ecstypes.Task{
					{
						TaskArn:    aws.String("arn-1"),
						LastStatus: aws.String("RUNNING"),
					},
				},
			}, nil
		},
	}
	depsTrunc := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockSuccess,
		},
		Limits: tools.Limits{MaxToolBytes: 5},
	}
	envTrunc, err := tool.Execute(context.Background(), ecstools.DescribeTaskArgs{Cluster: "c", Tasks: []string{"t"}}, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)
}

func TestDescribeTaskDef_Execute_ErrorAndLogConfigAndTruncation(t *testing.T) {
	tool := ecstools.DescribeTaskDefTool{}

	// 1. Error
	mockFail := &mockECSClient{
		describeTaskDefinitionFunc: func(_ context.Context, _ *ecs.DescribeTaskDefinitionInput, _ ...func(*ecs.Options)) (*ecs.DescribeTaskDefinitionOutput, error) {
			return nil, errors.New("desc def failure")
		},
	}
	depsFail := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockFail,
		},
	}
	envF, err := tool.Execute(context.Background(), ecstools.DescribeTaskDefArgs{TaskDefinition: "td"}, depsFail)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, envF.Outcome)

	// 2. LogConfiguration and Truncation
	mockSuccess := &mockECSClient{
		describeTaskDefinitionFunc: func(_ context.Context, _ *ecs.DescribeTaskDefinitionInput, _ ...func(*ecs.Options)) (*ecs.DescribeTaskDefinitionOutput, error) {
			return &ecs.DescribeTaskDefinitionOutput{
				TaskDefinition: &ecstypes.TaskDefinition{
					TaskDefinitionArn: aws.String("arn-1"),
					Family:            aws.String("fam"),
					ContainerDefinitions: []ecstypes.ContainerDefinition{
						{
							Name:  aws.String("c1"),
							Image: aws.String("img"),
							LogConfiguration: &ecstypes.LogConfiguration{
								LogDriver: ecstypes.LogDriverAwslogs,
								Options: map[string]string{
									"awslogs-group": "group",
								},
							},
						},
					},
				},
			}, nil
		},
	}

	depsSuccess := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockSuccess,
		},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}
	env, err := tool.Execute(context.Background(), ecstools.DescribeTaskDefArgs{TaskDefinition: "td"}, depsSuccess)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, string(env.Data), "log_configuration")

	depsTrunc := tools.Deps{
		AWS: &clients.AWSClients{
			ECS: mockSuccess,
		},
		Limits: tools.Limits{MaxToolBytes: 5},
	}
	envTrunc, err := tool.Execute(context.Background(), ecstools.DescribeTaskDefArgs{TaskDefinition: "td"}, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)
}

func TestGetServiceMetrics_Execute_MissingValuesAndErrorsAndTruncation(t *testing.T) {
	tool := ecstools.GetServiceMetricsTool{}

	// 1. Missing values (len(Timestamps) > len(Values))
	fixedTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	mockMissing := &mockCloudWatchClient{
		getMetricDataFunc: func(_ context.Context, _ *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
			return &cloudwatch.GetMetricDataOutput{
				MetricDataResults: []cwtypes.MetricDataResult{
					{
						Id:         aws.String("cpu"),
						Timestamps: []time.Time{fixedTime, fixedTime.Add(5 * time.Minute)},
						Values:     []float64{45.2}, // only 1 value, 2 timestamps
					},
				},
			}, nil
		},
	}
	depsMissing := tools.Deps{
		AWS: &clients.AWSClients{
			CloudWatch: mockMissing,
		},
		Clock:  fixedClocker{now: fixedTime},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}
	env, err := tool.Execute(context.Background(), ecstools.GetServiceMetricsArgs{Cluster: "c", Service: "s"}, depsMissing)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "returned 1 data point") // only 1 was processed

	// 2. API Failure
	mockFail := &mockCloudWatchClient{
		getMetricDataFunc: func(_ context.Context, _ *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
			return nil, errors.New("cw failure")
		},
	}
	depsFail := tools.Deps{
		AWS: &clients.AWSClients{
			CloudWatch: mockFail,
		},
		Clock: fixedClocker{now: fixedTime},
	}
	envF, err := tool.Execute(context.Background(), ecstools.GetServiceMetricsArgs{Cluster: "c", Service: "s"}, depsFail)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, envF.Outcome)

	// 3. Truncation
	depsTrunc := tools.Deps{
		AWS: &clients.AWSClients{
			CloudWatch: mockMissing,
		},
		Clock:  fixedClocker{now: fixedTime},
		Limits: tools.Limits{MaxToolBytes: 5},
	}
	envTrunc, err := tool.Execute(context.Background(), ecstools.GetServiceMetricsArgs{Cluster: "c", Service: "s"}, depsTrunc)
	require.NoError(t, err)
	require.True(t, envTrunc.Truncated)
}
