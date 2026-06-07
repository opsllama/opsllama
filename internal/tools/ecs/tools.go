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

package ecs

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

const (
	errInvalidJSON     = "invalid JSON"
	errClusterRequired = "cluster is required"
)

func isECSArn(val string) bool {
	return strings.HasPrefix(val, "arn:") && strings.Contains(val, ":ecs:")
}

func parseECSName(val string) string {
	if !isECSArn(val) {
		return val
	}
	parts := strings.Split(val, "/")
	return parts[len(parts)-1]
}

func validateClusterAndService(cluster, service string) *tools.Envelope {
	if cluster == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errClusterRequired}
	}
	if service == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "service is required"}
	}
	return nil
}

// withECSBreaker wraps a function call in the ECS circuit breaker.
func withECSBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.ECS != nil {
		return guard.Execute(deps.Breakers.ECS, fn)
	}
	return fn()
}

// mapECSError handles translating open-circuit and standard AWS errors to tools.Envelope.
func mapECSError(err error, summary string) (tools.Envelope, error) {
	env, merr := tools.MapExecutionError(err, summary)
	if merr != nil {
		return env, merr
	}
	if env.Outcome == tools.OutcomeError {
		env.Summary = fmt.Sprintf("%s: %s", summary, env.Error)
	}
	return env, nil
}

// stoppedReasonCategory maps a raw stoppedReason string to standard SRE categories.
func stoppedReasonCategory(reason string) string {
	r := strings.ToLower(reason)
	if strings.Contains(r, "cannotpullcontainer") || strings.Contains(r, "pull image") || strings.Contains(r, "image pull") || strings.Contains(r, "context canceled") {
		return "CannotPullContainer"
	}
	if strings.Contains(r, "outofmemory") || strings.Contains(r, "oom") || strings.Contains(r, "exit code 137") || strings.Contains(r, "killed") {
		return "OutOfMemoryError"
	}
	if strings.Contains(r, "resourceinitialization") || strings.Contains(r, "initialize resource") || strings.Contains(r, "eni-") || strings.Contains(r, "eni ") || strings.Contains(r, "network interface") {
		return "ResourceInitializationError"
	}
	if strings.Contains(r, "failedtostart") || strings.Contains(r, "failed to start") || strings.Contains(r, "unable to start") {
		return "TaskFailedToStart"
	}
	if strings.Contains(r, "spot") || strings.Contains(r, "interruption") {
		return "SpotInterruptionError"
	}
	if strings.Contains(r, "runtime") || strings.Contains(r, "docker") || strings.Contains(r, "container runtime") {
		return "ContainerRuntimeError"
	}
	return "Unknown"
}

// nextToolsForCategory provides next SRE tools recommendations based on ECS task failure category.
func nextToolsForCategory(category string) []string {
	switch category {
	case "CannotPullContainer":
		return []string{"ecs_describe_task_definition"}
	case "OutOfMemoryError":
		return []string{"ecs_describe_task_definition", "ecs_get_service_metrics"}
	case "SpotInterruptionError", "ContainerRuntimeError", "ResourceInitializationError":
		return []string{"ecs_describe_service", "ec2_get_instance_status"}
	default:
		return nil
	}
}

// ── ecs_describe_service ──────────────────────────────────────────────────────

// DescribeServiceArgs holds the arguments for ecs_describe_service.
type DescribeServiceArgs struct {
	Cluster string `json:"cluster"`
	Service string `json:"service"`
}

type breakerState struct {
	Enabled  bool `json:"enabled"`
	Rollback bool `json:"rollback"`
}

type deploymentSummary struct {
	ID             *string       `json:"id"`
	Status         *string       `json:"status"`
	DesiredCount   int32         `json:"desired_count"`
	RunningCount   int32         `json:"running_count"`
	PendingCount   int32         `json:"pending_count"`
	RolloutState   string        `json:"rollout_state,omitempty"`
	RolloutReason  *string       `json:"rollout_state_reason,omitempty"`
	CircuitBreaker *breakerState `json:"circuit_breaker,omitempty"`
}

type eventSummary struct {
	CreatedAt string `json:"created_at"`
	Message   string `json:"message"`
}

type serviceSummary struct {
	Name         *string             `json:"name"`
	Status       *string             `json:"status"`
	DesiredCount int32               `json:"desired_count"`
	RunningCount int32               `json:"running_count"`
	PendingCount int32               `json:"pending_count"`
	LaunchType   string              `json:"launch_type,omitempty"`
	Deployments  []deploymentSummary `json:"deployments"`
	RecentEvents []eventSummary      `json:"recent_events"`
}

func mapDeployments(svc *ecstypes.Service) []deploymentSummary {
	var dsummaries []deploymentSummary
	for _, d := range svc.Deployments {
		var cb *breakerState
		if svc.DeploymentConfiguration != nil && svc.DeploymentConfiguration.DeploymentCircuitBreaker != nil {
			cb = &breakerState{
				Enabled:  svc.DeploymentConfiguration.DeploymentCircuitBreaker.Enable,
				Rollback: svc.DeploymentConfiguration.DeploymentCircuitBreaker.Rollback,
			}
		}
		dsummaries = append(dsummaries, deploymentSummary{
			ID:             d.Id,
			Status:         d.Status,
			DesiredCount:   d.DesiredCount,
			RunningCount:   d.RunningCount,
			PendingCount:   d.PendingCount,
			RolloutState:   string(d.RolloutState),
			RolloutReason:  d.RolloutStateReason,
			CircuitBreaker: cb,
		})
	}
	return dsummaries
}

func mapEvents(events []ecstypes.ServiceEvent) []eventSummary {
	var esummaries []eventSummary
	limitEvents := 15
	for i, e := range events {
		if i >= limitEvents {
			break
		}
		var timeStr string
		if e.CreatedAt != nil {
			timeStr = e.CreatedAt.UTC().Format(time.RFC3339)
		}
		esummaries = append(esummaries, eventSummary{
			CreatedAt: timeStr,
			Message:   tools.ScrubRedact(aws.ToString(e.Message)),
		})
	}
	return esummaries
}

// DescribeServiceTool implements tools.Tool for ecs_describe_service.
type DescribeServiceTool struct{}

// Name returns the tool identifier.
func (DescribeServiceTool) Name() string { return "ecs_describe_service" }

// Description returns a short summary for the model.
func (DescribeServiceTool) Description() string {
	return "Describe an ECS service: desired/running/pending task counts, deployments, circuit-breaker state, and recent service events. Requires --enable-ecs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeServiceTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster":{"type":"string","description":"ECS Cluster name or ARN","minLength":1,"maxLength":255},
			"service":{"type":"string","description":"ECS Service name or ARN","minLength":1,"maxLength":255}
		},
		"required":["cluster","service"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeServiceTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeServiceArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	a.Cluster = strings.TrimSpace(a.Cluster)
	a.Service = strings.TrimSpace(a.Service)
	if env := validateClusterAndService(a.Cluster, a.Service); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs ecs_describe_service against the ECS API.
func (DescribeServiceTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil || deps.AWS.ECS == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "ecs_describe_service requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}
	a := args.(DescribeServiceArgs)

	result, err := withECSBreaker(deps, func() (any, error) {
		return deps.AWS.ECS.DescribeServices(ctx, &ecs.DescribeServicesInput{
			Cluster:  aws.String(a.Cluster),
			Services: []string{a.Service},
		})
	})
	if err != nil {
		return mapECSError(err, "ECS DescribeServices failed")
	}

	out := result.(*ecs.DescribeServicesOutput)
	if len(out.Services) == 0 {
		failureDetails := formatECSFailures(out.Failures)
		summary := fmt.Sprintf("Service %q not found in cluster %q", a.Service, a.Cluster)
		if len(failureDetails) > 0 {
			summary = fmt.Sprintf("Service %q not found in cluster %q. Failures: %s", a.Service, a.Cluster, strings.Join(failureDetails, "; "))
		}
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: summary,
			Data:    json.RawMessage(`{}`),
		}, nil
	}

	svc := out.Services[0]

	s := serviceSummary{
		Name:         svc.ServiceName,
		Status:       svc.Status,
		DesiredCount: svc.DesiredCount,
		RunningCount: svc.RunningCount,
		PendingCount: svc.PendingCount,
		LaunchType:   string(svc.LaunchType),
		Deployments:  mapDeployments(&svc),
		RecentEvents: mapEvents(svc.Events),
	}

	data, _ := json.Marshal(s)
	data, truncated := tools.TruncateRawForModel(data, deps.Limits.MaxToolBytes)

	sum := fmt.Sprintf("Service %s: status=%s running=%d desired=%d pending=%d",
		aws.ToString(svc.ServiceName), aws.ToString(svc.Status), svc.RunningCount, svc.DesiredCount, svc.PendingCount)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sum,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"ecs_list_stopped_tasks", "ecs_get_service_metrics"},
	}, nil
}

// ── ecs_list_stopped_tasks ────────────────────────────────────────────────────

// ListStoppedTasksArgs holds the arguments for ecs_list_stopped_tasks.
type ListStoppedTasksArgs struct {
	Cluster string `json:"cluster"`
	Service string `json:"service,omitempty"`
	Limit   int32  `json:"limit,omitempty"`
}

// ListStoppedTasksTool implements tools.Tool for ecs_list_stopped_tasks.
type ListStoppedTasksTool struct{}

// Name returns the tool identifier.
func (ListStoppedTasksTool) Name() string { return "ecs_list_stopped_tasks" }

// Description returns a short summary for the model.
func (ListStoppedTasksTool) Description() string {
	return "List recently stopped tasks for an ECS service or cluster, returning task ARNs along with stopCodes and stoppedReasons. Requires --enable-ecs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListStoppedTasksTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster":{"type":"string","description":"ECS Cluster name or ARN","minLength":1,"maxLength":255},
			"service":{"type":"string","description":"ECS Service name or ARN to filter stopped tasks (optional)","maxLength":255},
			"limit":{"type":"integer","description":"Max stopped tasks to list (default: 20, max: 100)","minimum":1,"maximum":100}
		},
		"required":["cluster"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (ListStoppedTasksTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListStoppedTasksArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	a.Cluster = strings.TrimSpace(a.Cluster)
	a.Service = strings.TrimSpace(a.Service)
	if a.Cluster == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errClusterRequired}
	}
	if a.Limit <= 0 {
		a.Limit = 20
	}
	if a.Limit > 100 {
		a.Limit = 100
	}
	return a, nil
}

// Execute runs ecs_list_stopped_tasks.
func (ListStoppedTasksTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil || deps.AWS.ECS == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "ecs_list_stopped_tasks requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}
	a := args.(ListStoppedTasksArgs)

	listInput := &ecs.ListTasksInput{
		Cluster:       aws.String(a.Cluster),
		DesiredStatus: ecstypes.DesiredStatusStopped,
		MaxResults:    aws.Int32(a.Limit),
	}
	if a.Service != "" {
		listInput.ServiceName = aws.String(a.Service)
	}

	listResult, err := withECSBreaker(deps, func() (any, error) {
		return deps.AWS.ECS.ListTasks(ctx, listInput)
	})
	if err != nil {
		return mapECSError(err, "ECS ListTasks failed")
	}

	listOut := listResult.(*ecs.ListTasksOutput)
	if len(listOut.TaskArns) == 0 {
		summary := fmt.Sprintf("No stopped tasks found in cluster %q", a.Cluster)
		if a.Service != "" {
			summary = fmt.Sprintf("No stopped tasks found in cluster %q (filter service=%q)", a.Cluster, a.Service)
		}
		return tools.Envelope{
			Outcome: tools.OutcomeOK,
			Summary: summary,
			Data:    json.RawMessage(`[]`),
		}, nil
	}

	descResult, err := withECSBreaker(deps, func() (any, error) {
		return deps.AWS.ECS.DescribeTasks(ctx, &ecs.DescribeTasksInput{
			Cluster: aws.String(a.Cluster),
			Tasks:   listOut.TaskArns,
		})
	})
	if err != nil {
		return mapECSError(err, "ECS DescribeTasks failed")
	}

	descOut := descResult.(*ecs.DescribeTasksOutput)

	type stoppedTaskSummary struct {
		TaskArn        string `json:"task_arn"`
		StopCode       string `json:"stop_code"`
		StoppedReason  string `json:"stopped_reason"`
		StoppedAt      string `json:"stopped_at,omitempty"`
		FailedCategory string `json:"failed_category"`
	}

	var results []stoppedTaskSummary
	for _, t := range descOut.Tasks {
		var stoppedAtStr string
		if t.StoppedAt != nil {
			stoppedAtStr = t.StoppedAt.UTC().Format(time.RFC3339)
		}
		reason := aws.ToString(t.StoppedReason)
		results = append(results, stoppedTaskSummary{
			TaskArn:        aws.ToString(t.TaskArn),
			StopCode:       string(t.StopCode),
			StoppedReason:  tools.ScrubRedact(reason),
			StoppedAt:      stoppedAtStr,
			FailedCategory: stoppedReasonCategory(reason),
		})
	}

	data, _ := json.Marshal(results)
	data, truncated := tools.TruncateRawForModel(data, deps.Limits.MaxToolBytes)

	sum := fmt.Sprintf("Found %d stopped task(s) in cluster %s", len(results), a.Cluster)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sum,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"ecs_describe_task"},
	}, nil
}

// ── ecs_describe_task ─────────────────────────────────────────────────────────

// DescribeTaskArgs holds the arguments for ecs_describe_task.
type DescribeTaskArgs struct {
	Cluster string   `json:"cluster"`
	Tasks   []string `json:"tasks"`
}

type containerSummary struct {
	Name         string `json:"name"`
	LastStatus   string `json:"last_status"`
	ExitCode     *int32 `json:"exit_code,omitempty"`
	Reason       string `json:"reason,omitempty"`
	HealthStatus string `json:"health_status,omitempty"`
}

type taskDetail struct {
	TaskArn           string             `json:"task_arn"`
	TaskDefinitionArn string             `json:"task_definition_arn"`
	LastStatus        string             `json:"last_status"`
	DesiredStatus     string             `json:"desired_status"`
	Containers        []containerSummary `json:"containers"`
	StoppedReason     string             `json:"stopped_reason,omitempty"`
	StopCode          string             `json:"stop_code,omitempty"`
	FailedCategory    string             `json:"failed_category,omitempty"`
}

func mapTasks(tasks []ecstypes.Task) ([]taskDetail, []string) {
	var taskSummaries []taskDetail
	var categoriesFound []string
	for _, t := range tasks {
		var containers []containerSummary
		for _, c := range t.Containers {
			containers = append(containers, containerSummary{
				Name:         aws.ToString(c.Name),
				LastStatus:   aws.ToString(c.LastStatus),
				ExitCode:     c.ExitCode,
				Reason:       tools.ScrubRedact(aws.ToString(c.Reason)),
				HealthStatus: string(c.HealthStatus),
			})
		}

		reason := aws.ToString(t.StoppedReason)
		cat := ""
		if t.LastStatus != nil && strings.ToLower(*t.LastStatus) == "stopped" {
			cat = stoppedReasonCategory(reason)
			categoriesFound = append(categoriesFound, cat)
		}

		taskSummaries = append(taskSummaries, taskDetail{
			TaskArn:           aws.ToString(t.TaskArn),
			TaskDefinitionArn: aws.ToString(t.TaskDefinitionArn),
			LastStatus:        aws.ToString(t.LastStatus),
			DesiredStatus:     aws.ToString(t.DesiredStatus),
			Containers:        containers,
			StoppedReason:     tools.ScrubRedact(reason),
			StopCode:          string(t.StopCode),
			FailedCategory:    cat,
		})
	}
	return taskSummaries, categoriesFound
}

func buildNextTools(categoriesFound []string) []string {
	var nextTools []string
	nextToolsMap := make(map[string]bool)
	nextToolsMap["ecs_describe_task_definition"] = true // default helpful tool

	for _, cat := range categoriesFound {
		for _, tName := range nextToolsForCategory(cat) {
			nextToolsMap[tName] = true
		}
	}
	for tName := range nextToolsMap {
		nextTools = append(nextTools, tName)
	}
	sort.Strings(nextTools)
	return nextTools
}

// DescribeTaskTool implements tools.Tool for ecs_describe_task.
type DescribeTaskTool struct{}

// Name returns the tool identifier.
func (DescribeTaskTool) Name() string { return "ecs_describe_task" }

// Description returns a short summary for the model.
func (DescribeTaskTool) Description() string {
	return "Describe one or more ECS tasks: per-container exit codes, lastStatus, health status, stoppedReason details, and failure category mappings. Requires --enable-ecs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeTaskTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster":{"type":"string","description":"ECS Cluster name or ARN","minLength":1,"maxLength":255},
			"tasks":{
				"type":"array",
				"description":"List of ECS Task names, ARNs, or IDs (max 100)",
				"minItems":1,
				"maxItems":100,
				"items":{"type":"string","minLength":1}
			}
		},
		"required":["cluster","tasks"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeTaskTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeTaskArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	a.Cluster = strings.TrimSpace(a.Cluster)
	if a.Cluster == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errClusterRequired}
	}
	if len(a.Tasks) == 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "at least one task is required"}
	}
	if len(a.Tasks) > 100 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "at most 100 tasks are allowed"}
	}
	for i := range a.Tasks {
		a.Tasks[i] = strings.TrimSpace(a.Tasks[i])
		if a.Tasks[i] == "" {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "task values must not be empty"}
		}
	}
	return a, nil
}

// Execute runs ecs_describe_task.
func (DescribeTaskTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil || deps.AWS.ECS == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "ecs_describe_task requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}
	a := args.(DescribeTaskArgs)

	result, err := withECSBreaker(deps, func() (any, error) {
		return deps.AWS.ECS.DescribeTasks(ctx, &ecs.DescribeTasksInput{
			Cluster: aws.String(a.Cluster),
			Tasks:   a.Tasks,
		})
	})
	if err != nil {
		return mapECSError(err, "ECS DescribeTasks failed")
	}

	out := result.(*ecs.DescribeTasksOutput)
	if len(out.Tasks) == 0 {
		failureDetails := formatECSFailures(out.Failures)
		summary := fmt.Sprintf("Tasks %v not found in cluster %q", a.Tasks, a.Cluster)
		if len(failureDetails) > 0 {
			summary = fmt.Sprintf("Tasks %v not found in cluster %q. Failures: %s", a.Tasks, a.Cluster, strings.Join(failureDetails, "; "))
		}
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: summary,
			Data:    json.RawMessage(`[]`),
		}, nil
	}

	taskSummaries, categoriesFound := mapTasks(out.Tasks)
	nextTools := buildNextTools(categoriesFound)

	data, _ := json.Marshal(taskSummaries)
	data, truncated := tools.TruncateRawForModel(data, deps.Limits.MaxToolBytes)

	sum := fmt.Sprintf("Described %d tasks in cluster %s", len(taskSummaries), a.Cluster)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sum,
		Data:      data,
		Truncated: truncated,
		NextTools: nextTools,
	}, nil
}

// ── ecs_describe_task_definition ──────────────────────────────────────────────

// DescribeTaskDefArgs holds the arguments for ecs_describe_task_definition.
type DescribeTaskDefArgs struct {
	TaskDefinition string `json:"task_definition"`
}

type secretSummary struct {
	Name      string `json:"name"`
	ValueFrom string `json:"value_from"`
}

type logSummary struct {
	LogDriver string            `json:"log_driver"`
	Options   map[string]string `json:"options,omitempty"`
}

type healthCheckSummary struct {
	Command     []string `json:"command,omitempty"`
	Interval    *int32   `json:"interval,omitempty"`
	Timeout     *int32   `json:"timeout,omitempty"`
	Retries     *int32   `json:"retries,omitempty"`
	StartPeriod *int32   `json:"start_period,omitempty"`
}

type containerDefSummary struct {
	Name              string              `json:"name"`
	Image             string              `json:"image"`
	CPU               int32               `json:"cpu"`
	Memory            *int32              `json:"memory,omitempty"`
	MemoryReservation *int32              `json:"memory_reservation,omitempty"`
	Essential         bool                `json:"essential"`
	EnvNames          []string            `json:"environment_variables,omitempty"`
	SecretNames       []secretSummary     `json:"secret_references,omitempty"`
	LogConfig         *logSummary         `json:"log_configuration,omitempty"`
	HealthCheck       *healthCheckSummary `json:"health_check,omitempty"`
}

type taskDefDetail struct {
	TaskDefinitionArn string                `json:"task_definition_arn"`
	CPU               string                `json:"cpu,omitempty"`
	Memory            string                `json:"memory,omitempty"`
	NetworkMode       string                `json:"network_mode,omitempty"`
	Containers        []containerDefSummary `json:"containers"`
}

func mapContainerDefinitions(containerDefs []ecstypes.ContainerDefinition) []containerDefSummary {
	var containers []containerDefSummary
	for _, c := range containerDefs {
		var envNames []string
		for _, env := range c.Environment {
			envNames = append(envNames, aws.ToString(env.Name))
		}

		var secretRefs []secretSummary
		for _, s := range c.Secrets {
			secretRefs = append(secretRefs, secretSummary{
				Name:      aws.ToString(s.Name),
				ValueFrom: tools.ScrubRedact(aws.ToString(s.ValueFrom)),
			})
		}

		var logConf *logSummary
		if c.LogConfiguration != nil {
			opts := make(map[string]string)
			for k, v := range c.LogConfiguration.Options {
				opts[k] = tools.ScrubRedact(v)
			}
			logConf = &logSummary{
				LogDriver: string(c.LogConfiguration.LogDriver),
				Options:   opts,
			}
		}

		var hc *healthCheckSummary
		if c.HealthCheck != nil {
			hc = &healthCheckSummary{
				Command:     c.HealthCheck.Command,
				Interval:    c.HealthCheck.Interval,
				Timeout:     c.HealthCheck.Timeout,
				Retries:     c.HealthCheck.Retries,
				StartPeriod: c.HealthCheck.StartPeriod,
			}
		}

		containers = append(containers, containerDefSummary{
			Name:              aws.ToString(c.Name),
			Image:             aws.ToString(c.Image),
			CPU:               c.Cpu,
			Memory:            c.Memory,
			MemoryReservation: c.MemoryReservation,
			Essential:         aws.ToBool(c.Essential),
			EnvNames:          envNames,
			SecretNames:       secretRefs,
			LogConfig:         logConf,
			HealthCheck:       hc,
		})
	}
	return containers
}

// DescribeTaskDefTool implements tools.Tool for ecs_describe_task_definition.
type DescribeTaskDefTool struct{}

// Name returns the tool identifier.
func (DescribeTaskDefTool) Name() string { return "ecs_describe_task_definition" }

// Description returns a short summary for the model.
func (DescribeTaskDefTool) Description() string {
	return "Describe an ECS Task Definition: cpu/memory limits, logging configuration, container definitions, and secret references (names/ARNs only). Requires --enable-ecs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeTaskDefTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"task_definition":{"type":"string","description":"ECS Task Definition family, family:revision, or full ARN","minLength":1}
		},
		"required":["task_definition"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeTaskDefTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeTaskDefArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	a.TaskDefinition = strings.TrimSpace(a.TaskDefinition)
	if a.TaskDefinition == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "task_definition is required"}
	}
	return a, nil
}

// Execute runs ecs_describe_task_definition.
func (DescribeTaskDefTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil || deps.AWS.ECS == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "ecs_describe_task_definition requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}
	a := args.(DescribeTaskDefArgs)

	result, err := withECSBreaker(deps, func() (any, error) {
		return deps.AWS.ECS.DescribeTaskDefinition(ctx, &ecs.DescribeTaskDefinitionInput{
			TaskDefinition: aws.String(a.TaskDefinition),
		})
	})
	if err != nil {
		return mapECSError(err, "ECS DescribeTaskDefinition failed")
	}

	out := result.(*ecs.DescribeTaskDefinitionOutput)
	td := out.TaskDefinition

	summary := taskDefDetail{
		TaskDefinitionArn: aws.ToString(td.TaskDefinitionArn),
		CPU:               aws.ToString(td.Cpu),
		Memory:            aws.ToString(td.Memory),
		NetworkMode:       string(td.NetworkMode),
		Containers:        mapContainerDefinitions(td.ContainerDefinitions),
	}

	data, _ := json.Marshal(summary)
	data, truncated := tools.TruncateRawForModel(data, deps.Limits.MaxToolBytes)

	sum := fmt.Sprintf("Task Definition %s: CPU=%s Memory=%s",
		aws.ToString(td.Family), aws.ToString(td.Cpu), aws.ToString(td.Memory))
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sum,
		Data:      data,
		Truncated: truncated,
	}, nil
}

// ── ecs_get_service_metrics ───────────────────────────────────────────────────

// GetServiceMetricsArgs holds the arguments for ecs_get_service_metrics.
type GetServiceMetricsArgs struct {
	Cluster string `json:"cluster"`
	Service string `json:"service"`
}

// GetServiceMetricsTool implements tools.Tool for ecs_get_service_metrics.
type GetServiceMetricsTool struct{}

// Name returns the tool identifier.
func (GetServiceMetricsTool) Name() string { return "ecs_get_service_metrics" }

// Description returns a short summary for the model.
func (GetServiceMetricsTool) Description() string {
	return "Retrieve CPU and memory utilization, plus task count metrics, for an ECS service over the last 1 hour using a 5-minute period. Requires --enable-ecs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetServiceMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster":{"type":"string","description":"ECS Cluster name or ARN","minLength":1,"maxLength":255},
			"service":{"type":"string","description":"ECS Service name or ARN","minLength":1,"maxLength":255}
		},
		"required":["cluster","service"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetServiceMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetServiceMetricsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	a.Cluster = strings.TrimSpace(a.Cluster)
	a.Service = strings.TrimSpace(a.Service)
	if env := validateClusterAndService(a.Cluster, a.Service); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs ecs_get_service_metrics.
func (GetServiceMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "ecs_get_service_metrics requires AWS access; start opsllama with --enable-ecs and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}
	a := args.(GetServiceMetricsArgs)

	start, end, wenv := cloudwatch.ResolveWindow(deps, "", "")
	if wenv != nil {
		return *wenv, nil
	}

	clusterName := parseECSName(a.Cluster)
	serviceName := parseECSName(a.Service)

	dims := []cloudwatch.Dimension{
		{Name: "ClusterName", Value: clusterName},
		{Name: "ServiceName", Value: serviceName},
	}

	ecsSpecs := []cloudwatch.MetricSpec{
		{ID: "cpu", MetricName: "CPUUtilization", Stat: "Average", Period: 300, Dimensions: dims},
		{ID: "mem", MetricName: "MemoryUtilization", Stat: "Average", Period: 300, Dimensions: dims},
	}

	ciSpecs := []cloudwatch.MetricSpec{
		{ID: "running", MetricName: "RunningTaskCount", Stat: "Average", Period: 300, Dimensions: dims},
		{ID: "pending", MetricName: "PendingTaskCount", Stat: "Average", Period: 300, Dimensions: dims},
	}

	series1, total1, env1, err1 := cloudwatch.FetchMetrics(ctx, deps, "AWS/ECS", ecsSpecs, start, end)
	if env1 != nil {
		return *env1, nil
	}
	if err1 != nil {
		return tools.MapExecutionError(err1, "CloudWatch GetMetricData failed for ECS service metrics")
	}

	series2, total2, env2, err2 := cloudwatch.FetchMetrics(ctx, deps, "ECS/ContainerInsights", ciSpecs, start, end)
	if env2 != nil {
		return *env2, nil
	}
	if err2 != nil {
		return tools.MapExecutionError(err2, "CloudWatch GetMetricData failed for ContainerInsights metrics")
	}

	series1 = append(series1, series2...)
	total := total1 + total2

	raw, marshalErr := json.Marshal(series1)
	if marshalErr != nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: "failed to marshal metrics", Error: marshalErr.Error()}, nil
	}
	data, truncated := tools.TruncateRawForModel(raw, deps.Limits.MaxToolBytes)

	sum := fmt.Sprintf("Service %s Metrics: returned %d data point(s) over the last 1 hour", serviceName, total)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sum,
		Data:      data,
		Truncated: truncated,
	}, nil
}

func formatECSFailures(failures []ecstypes.Failure) []string {
	var failureDetails []string
	for _, f := range failures {
		reason := "unknown reason"
		if f.Reason != nil {
			reason = *f.Reason
		}
		arn := "unknown arn"
		if f.Arn != nil {
			arn = *f.Arn
		}
		detail := ""
		if f.Detail != nil {
			detail = fmt.Sprintf(" (%s)", *f.Detail)
		}
		failureDetails = append(failureDetails, fmt.Sprintf("Failure for %s: %s%s", arn, reason, detail))
	}
	return failureDetails
}
