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

package k8s_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8s "k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func makeFullDeps(kube *k8sfake.Clientset) tools.Deps {
	return tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxLogBytes: 256 * 1024, MaxItems: 100},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
	}
}

// ─── k8s_get_pod_events ───────────────────────────────────────────────────────

func TestGetPodEvents_EmptyNamespace(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetPodEventsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "0 event(s)")
}

func TestGetPodEvents_WithV1Events(t *testing.T) {
	now := metav1.MicroTime{Time: time.Now()}
	ev := &eventsv1.Event{
		ObjectMeta: metav1.ObjectMeta{Name: "ev1", Namespace: "default"},
		Regarding:  corev1.ObjectReference{Kind: "Pod", Name: "mypod"},
		Reason:     "BackOff",
		Note:       "Back-off restarting failed container",
		Type:       "Warning",
		EventTime:  now,
	}
	kube := k8sfake.NewSimpleClientset(ev)
	tool := k8stools.GetPodEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 event(s)")
}

func TestGetPodEvents_DefaultLimit(t *testing.T) {
	tool := k8stools.GetPodEventsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.GetPodEventsArgs)
	assert.Equal(t, 30, a.Limit)
}

func TestGetPodEvents_InvalidArgs(t *testing.T) {
	tool := k8stools.GetPodEventsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":""}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── k8s_list_warning_events ─────────────────────────────────────────────────

func TestListWarningEvents_Empty(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "0 warning event(s)")
}

func TestListWarningEvents_WithWarning(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "warn1", Namespace: "default"},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "badpod"},
		Type:           "Warning",
		Reason:         "OOMKilling",
		Message:        "Out of memory",
		Count:          3,
		FirstTimestamp: metav1.NewTime(time.Now().Add(-10 * time.Minute)),
		LastTimestamp:  metav1.NewTime(time.Now()),
	})
	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 warning event(s)")
}

func TestListWarningEvents_DefaultLimit(t *testing.T) {
	tool := k8stools.ListWarningEventsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.ListWarningEventsArgs)
	assert.Equal(t, 50, a.Limit)
}

func TestListWarningEvents_AllNamespaces(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	// Empty namespace summary should mention "(all)"
	assert.Contains(t, env.Summary, "warning event(s)")
}

// ─── k8s_get_pod_restart_evidence ────────────────────────────────────────────

func TestGetPodRestartEvidence_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetPodRestartEvidenceTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"missing"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestGetPodRestartEvidence_PodExists(t *testing.T) {
	exitCode := int32(137)
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "oom-pod", Namespace: "default"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "app"}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "app",
				RestartCount: 5,
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{
						Reason:   "OOMKilled",
						ExitCode: exitCode,
					},
				},
			}},
		},
	})
	tool := k8stools.GetPodRestartEvidenceTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"oom-pod"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "oom-pod")
}

func TestGetPodRestartEvidence_InvalidArgs(t *testing.T) {
	tool := k8stools.GetPodRestartEvidenceTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestGetPodRestartEvidence_WithContainer(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "multi", Namespace: "default"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: "init"},
				{Name: "main"},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})
	tool := k8stools.GetPodRestartEvidenceTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","pod":"multi","container":"main"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, `"main"`)
}

// ─── k8s_get_pod_logs ─────────────────────────────────────────────────────────

func TestGetPodLogs_Execute_PodNotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"missing"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	// fake client's GetLogs().Stream() fails → TryMapKubeError
	require.NoError(t, err)
	assert.NotEmpty(t, env.Outcome)
}

func TestGetPodLogs_Validate_SinceSecondsPreventsTailDefault(t *testing.T) {
	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app","since_seconds":300}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.GetPodLogsArgs)
	assert.Equal(t, int64(0), a.TailLines) // since_seconds takes precedence; no default tail
}

func TestGetPodLogs_Validate_TailCapAt500(t *testing.T) {
	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app","tail_lines":1000}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.GetPodLogsArgs)
	assert.Equal(t, int64(500), a.TailLines)
}

func TestGetPodLogs_Validate_MissingPod(t *testing.T) {
	tool := k8stools.GetPodLogsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── k8s_get_workload_status ─────────────────────────────────────────────────

func TestGetWorkloadStatus_Deployment(t *testing.T) {
	desired := int32(3)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas:     2,
			UpdatedReplicas:   3,
			AvailableReplicas: 2,
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "desired=3")
	assert.Contains(t, env.Summary, "ready=2")
}

func TestGetWorkloadStatus_DaemonSet(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "monitoring"},
		Status: appsv1.DaemonSetStatus{
			DesiredNumberScheduled: 5,
			NumberReady:            5,
			NumberAvailable:        5,
			UpdatedNumberScheduled: 5,
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"monitoring","kind":"DaemonSet","name":"agent"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "desired=5")
}

func TestGetWorkloadStatus_StatefulSet(t *testing.T) {
	desired := int32(2)
	kube := k8sfake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "data"},
		Spec:       appsv1.StatefulSetSpec{Replicas: &desired},
		Status: appsv1.StatefulSetStatus{
			ReadyReplicas:   2,
			UpdatedReplicas: 2,
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"data","kind":"StatefulSet","name":"db"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "desired=2")
}

func TestGetWorkloadStatus_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"missing"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestGetWorkloadStatus_DerefInt32_Nil(t *testing.T) {
	// Deployment with nil Spec.Replicas → derefInt32 returns 0.
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "default"},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"d"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "desired=0")
}

func TestGetWorkloadStatus_Validate_MissingName(t *testing.T) {
	tool := k8stools.GetWorkloadStatusTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestGetWorkloadStatus_Deployment_StuckRollout(t *testing.T) {
	desired := int32(3)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas:     1,
			UpdatedReplicas:   1,
			AvailableReplicas: 1,
			Conditions: []appsv1.DeploymentCondition{
				{
					Type:    appsv1.DeploymentProgressing,
					Status:  "False",
					Reason:  "ProgressDeadlineExceeded",
					Message: "Deployment \"web\" has timed out progressing.",
				},
				{
					Type:   appsv1.DeploymentAvailable,
					Status: "True",
					Reason: "MinimumReplicasAvailable",
				},
			},
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "conditions=2")
	assert.Contains(t, env.Summary, "unhealthy=1")

	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	conds := data["conditions"].([]any)
	require.Len(t, conds, 2)
	first := conds[0].(map[string]any)
	assert.Equal(t, "Progressing", first["type"])
	assert.Equal(t, "False", first["status"])
	assert.Equal(t, "ProgressDeadlineExceeded", first["reason"])
}

func TestGetWorkloadStatus_Deployment_Healthy_NoUnhealthy(t *testing.T) {
	desired := int32(2)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "prod"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas:     2,
			UpdatedReplicas:   2,
			AvailableReplicas: 2,
			Conditions: []appsv1.DeploymentCondition{
				{Type: appsv1.DeploymentAvailable, Status: "True", Reason: "MinimumReplicasAvailable"},
				{Type: appsv1.DeploymentProgressing, Status: "True", Reason: "NewReplicaSetAvailable"},
			},
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"prod","kind":"Deployment","name":"api"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "conditions=2")
	assert.Contains(t, env.Summary, "unhealthy=0")
}

func TestGetWorkloadStatus_StatefulSet_WithConditions(t *testing.T) {
	desired := int32(3)
	kube := k8sfake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "data"},
		Spec:       appsv1.StatefulSetSpec{Replicas: &desired},
		Status: appsv1.StatefulSetStatus{
			ReadyReplicas:   2,
			UpdatedReplicas: 2,
			Conditions: []appsv1.StatefulSetCondition{
				{
					Type:    "Available",
					Status:  "False",
					Reason:  "NotEnoughReplicas",
					Message: "2/3 replicas ready",
				},
			},
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"data","kind":"StatefulSet","name":"db"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "conditions=1")
	assert.Contains(t, env.Summary, "unhealthy=1")
}

func TestGetWorkloadStatus_DaemonSet_ReplicaFailure(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "monitoring"},
		Status: appsv1.DaemonSetStatus{
			DesiredNumberScheduled: 3,
			NumberReady:            2,
			NumberAvailable:        2,
			UpdatedNumberScheduled: 2,
			Conditions: []appsv1.DaemonSetCondition{
				{
					Type:    "ReplicaFailure",
					Status:  "True",
					Reason:  "FailedCreate",
					Message: "pod quota exceeded",
				},
			},
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"monitoring","kind":"DaemonSet","name":"agent"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "conditions=1")
	assert.Contains(t, env.Summary, "unhealthy=1")

	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	conds := data["conditions"].([]any)
	first := conds[0].(map[string]any)
	assert.Equal(t, "ReplicaFailure", first["type"])
	assert.Equal(t, "True", first["status"])
}

func TestGetWorkloadStatus_Deployment_LastTransitionTime_Formatted(t *testing.T) {
	desired := int32(1)
	ts := time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 1,
			Conditions: []appsv1.DeploymentCondition{
				{
					Type:               appsv1.DeploymentAvailable,
					Status:             "True",
					LastTransitionTime: metav1.NewTime(ts),
				},
			},
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	conds := data["conditions"].([]any)
	first := conds[0].(map[string]any)
	assert.Equal(t, "2026-01-15T10:30:00Z", first["last_transition_time"])
}

func TestGetWorkloadStatus_UnknownConditionStatus(t *testing.T) {
	desired := int32(2)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 1,
			Conditions: []appsv1.DeploymentCondition{
				{Type: appsv1.DeploymentProgressing, Status: "Unknown", Reason: "Progressing"},
			},
		},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "unhealthy=1")
}

func TestGetWorkloadStatus_NoConditions(t *testing.T) {
	desired := int32(1)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "minimal", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"minimal"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "conditions=0")

	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	_, hasConditions := data["conditions"]
	assert.False(t, hasConditions, "conditions key should be omitted when empty")
}

// ─── k8s_top_nodes ────────────────────────────────────────────────────────────

func TestTopNodes_MetricsUnavailable(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:   kube,
		Target: tools.Target{Cluster: "x", Namespace: "default"},
		Limits: tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:  tools.RealClocker{},
		State:  &tools.ToolState{},
		// No Metrics client → unavailable
	}
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "not available")
}

func TestTopNodes_MetricsAvailable_EmptyList(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeFullDeps(kube)
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "0 node metric(s)")
}

func TestTopNodes_CachedMetricsAvailableFalse(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	avail := false
	deps := tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "x", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{MetricsAvailable: &avail},
	}
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Contains(t, env.Summary, "not available")
}

func TestTopNodes_NameAndSchema(t *testing.T) {
	tool := k8stools.TopNodesTool{}
	assert.Equal(t, "k8s_top_nodes", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

// ─── k8s_top_pods ────────────────────────────────────────────────────────────

func TestTopPods_MetricsUnavailable(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:   kube,
		Target: tools.Target{Cluster: "x", Namespace: "default"},
		Limits: tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:  tools.RealClocker{},
		State:  &tools.ToolState{},
	}
	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Contains(t, env.Summary, "not available")
}

func TestTopPods_MetricsAvailable_EmptyList(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeFullDeps(kube)
	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "0 pod metric(s)")
}

func TestTopPods_DefaultLimit(t *testing.T) {
	tool := k8stools.TopPodsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.TopPodsArgs)
	assert.Equal(t, 50, a.Limit)
}

// ─── k8s_rollout_restart ─────────────────────────────────────────────────────

func TestRolloutRestart_Deployment_Success(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
	})
	tool := k8stools.RolloutRestartTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "Rollout restart triggered")
}

func TestRolloutRestart_DaemonSet_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"DaemonSet","name":"missing"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestRolloutRestart_StatefulSet_Success(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "data"},
	})
	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"data","kind":"StatefulSet","name":"db"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestRolloutRestart_Validate_MissingKind(t *testing.T) {
	tool := k8stools.RolloutRestartTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"CronJob","name":"x"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── k8s_watch_rollout_status ─────────────────────────────────────────────────

func TestWatchRolloutStatus_Validate_InvalidKind(t *testing.T) {
	tool := k8stools.WatchRolloutStatusTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Job","name":"myjob"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestWatchRolloutStatus_Validate_MaxLengthNamespace(t *testing.T) {
	tool := k8stools.WatchRolloutStatusTool{}
	long := strings.Repeat("a", 254)
	_, failEnv := tool.Validate([]byte(`{"namespace":"` + long + `","kind":"Deployment","name":"web"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestWatchRolloutStatus_Validate_DefaultTimeouts(t *testing.T) {
	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.WatchRolloutStatusArgs)
	assert.Equal(t, 120, a.TimeoutSecs)
	assert.Equal(t, 5, a.PollIntervalSecs)
}

func TestWatchRolloutStatus_Deployment_NotFound_ReturnsImmediately(t *testing.T) {
	// Non-existent deployment → rolloutReady returns error → no ticker wait.
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"missing","timeout_seconds":5}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestWatchRolloutStatus_Deployment_ReadyImmediately(t *testing.T) {
	// A Deployment where UpdatedReplicas==0 && ReadyReplicas==0 == desired(0)
	// is immediately ready (0-replica deployment).
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
	})
	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":5}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "rollout complete")
}

func TestWatchRolloutStatus_DaemonSet_ReadyImmediately(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "monitoring"},
		Status: appsv1.DaemonSetStatus{
			DesiredNumberScheduled: 2,
			NumberReady:            2,
			UpdatedNumberScheduled: 2,
		},
	})
	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"monitoring","kind":"DaemonSet","name":"agent","timeout_seconds":5}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestWatchRolloutStatus_StatefulSet_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"StatefulSet","name":"missing","timeout_seconds":5}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

// ─── podHealthSummary (via ListUnhealthyPods) ─────────────────────────────────

func TestListUnhealthyPods_UnknownPhase(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "unknown-pod", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase:  corev1.PodUnknown,
			Reason: "NodeLost",
		},
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 unhealthy")
}

func TestListUnhealthyPods_FailedPhase(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "failed-pod", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase:  corev1.PodFailed,
			Reason: "Evicted",
		},
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 unhealthy")
}

// ─── GetPod (podDetail paths) ─────────────────────────────────────────────────

func TestGetPod_Running(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "running", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	})
	tool := k8stools.GetPodTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","name":"running"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestGetPod_Waiting(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "waiting", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app",
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"},
				},
			}},
		},
	})
	tool := k8stools.GetPodTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","name":"waiting"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestGetPod_Terminated(t *testing.T) {
	exitCode := int32(1)
	lastExitCode := int32(137)
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "crashed", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app",
				State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{
						Reason:   "Error",
						ExitCode: exitCode,
					},
				},
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{
						Reason:   "OOMKilled",
						ExitCode: lastExitCode,
					},
				},
			}},
		},
	})
	tool := k8stools.GetPodTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","name":"crashed"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
}

// (rollout_audit_test.go covers the audit path for RolloutRestart)

// ─── Tool metadata (Name / Description / Schema) ─────────────────────────────
// Call Name/Description/Schema on every k8s tool that had 0% coverage so that
// the metadata methods are counted in the coverage report.

func TestAllK8sToolsMetadata(t *testing.T) {
	type metaTool interface {
		Name() string
		Description() string
		Schema() json.RawMessage
	}
	toolList := []metaTool{
		k8stools.GetPodEventsTool{},
		k8stools.ListWarningEventsTool{},
		k8stools.GetPodRestartEvidenceTool{},
		k8stools.TopPodsTool{},
		k8stools.ListUnhealthyPodsTool{},
		k8stools.GetPodTool{},
		k8stools.ListRestartedPodsTool{},
		k8stools.GetPodLogsTool{},
		k8stools.GetWorkloadStatusTool{},
		k8stools.RolloutRestartTool{},
		k8stools.WatchRolloutStatusTool{},
	}
	for _, tool := range toolList {
		t.Run(tool.Name(), func(t *testing.T) {
			assert.NotEmpty(t, tool.Name())
			assert.NotEmpty(t, tool.Description())
			assert.NotEmpty(t, tool.Schema())
		})
	}
}

// ─── k8s_get_pod_logs context cancellation ────────────────────────────────────

func TestGetPodLogs_Execute_ContextCancelledMidStream(t *testing.T) {
	// streamStarted is closed by the server once headers are flushed and the
	// body phase begins — ensuring Stream() has already returned before we
	// cancel the context.
	streamStarted := make(chan struct{})
	releaseServer := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(streamStarted)
		<-releaseServer // block until the test tears down
	}))
	t.Cleanup(func() { close(releaseServer); srv.Close() })

	kube, err := k8s.NewForConfig(&rest.Config{Host: srv.URL})
	require.NoError(t, err)

	deps := makeFullDeps(k8sfake.NewSimpleClientset())
	deps.Kube = kube

	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app"}`))
	require.Nil(t, failEnv)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type execResult struct {
		env tools.Envelope
		err error
	}
	resultCh := make(chan execResult, 1)
	go func() {
		env, err := tool.Execute(ctx, args, deps)
		resultCh <- execResult{env, err}
	}()

	// Wait until Stream() has returned (headers received) before cancelling,
	// so the cancellation is observed during io.ReadFull not during Stream().
	const timeout = 5 * time.Second
	select {
	case <-streamStarted:
	case <-time.After(timeout):
		t.Fatal("timed out waiting for stream to start")
	}
	cancel()

	select {
	case r := <-resultCh:
		assert.ErrorIs(t, r.err, context.Canceled)
		assert.Equal(t, tools.Envelope{}, r.env)
	case <-time.After(timeout):
		t.Fatal("timed out waiting for Execute to return after cancellation")
	}
}

func TestGetPodLogs_Execute_Success(t *testing.T) {
	const logContent = "2026-01-01T00:00:00Z ERR something failed\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(logContent))
	}))
	defer srv.Close()

	kube, err := k8s.NewForConfig(&rest.Config{Host: srv.URL})
	require.NoError(t, err)

	deps := makeFullDeps(k8sfake.NewSimpleClientset())
	deps.Kube = kube

	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"myapp"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.False(t, env.Truncated)
}

func TestGetPodLogs_Execute_StreamReadError(t *testing.T) {
	// Server sends HTTP 200 headers successfully so Stream() returns, but the
	// transport wrapper replaces the response body with a reader that always
	// returns a non-EOF error, exercising the error-envelope path.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	kube, err := k8s.NewForConfig(&rest.Config{
		Host: srv.URL,
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			return &readErrorTransport{base: rt}
		},
	})
	require.NoError(t, err)

	deps := makeFullDeps(k8sfake.NewSimpleClientset())
	deps.Kube = kube

	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.True(t, env.Retryable)
}

// readErrorTransport wraps a RoundTripper and replaces every response body
// with a reader that immediately returns a synthetic transport error.
type readErrorTransport struct{ base http.RoundTripper }

func (r *readErrorTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &alwaysErrorReader{resp.Body}
	return resp, nil
}

type alwaysErrorReader struct{ io.ReadCloser }

func (alwaysErrorReader) Read(_ []byte) (int, error) {
	return 0, errors.New("simulated transport error")
}
