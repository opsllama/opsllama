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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8s "k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func makeFullDeps(kube *k8sfake.Clientset) tools.Deps {
	return tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test", Namespace: "default", WriteNamespaces: []string{"default"}},
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxLogBytes: 256 * 1024, MaxItems: 100},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
	}
}

func makeFailingMetricsDeps(kube *k8sfake.Clientset, resource string, err error) tools.Deps {
	mfake := metricsfake.NewSimpleClientset()
	mfake.PrependReactor("list", resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
	return tools.Deps{
		Kube:    kube,
		Metrics: mfake,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   toolStateWithMetrics(true),
	}
}

func toolStateWithMetrics(v bool) *tools.ToolState {
	s := &tools.ToolState{}
	s.SetMetricsAvailable(v)
	return s
}

// ─── k8s_get_pod_events ───────────────────────────────────────────────────────

func TestGetPodEvents_EmptyNamespace(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetPodEventsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 event(s)")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 event(s)")
}

func TestGetPodEvents_Truncated(t *testing.T) {
	now := metav1.MicroTime{Time: time.Now()}
	ev := &eventsv1.Event{
		ObjectMeta: metav1.ObjectMeta{Name: "ev1", Namespace: "default"},
		Regarding:  corev1.ObjectReference{Kind: "Pod", Name: "mypod"},
		Reason:     "BackOff",
		Note:       "Back-off restarting failed container with a long note",
		Type:       "Warning",
		EventTime:  now,
	}
	kube := k8sfake.NewSimpleClientset(ev)
	tool := k8stools.GetPodEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	deps := makeDeps(kube)
	deps.Limits.MaxToolBytes = 10
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestGetPodEvents_DefaultLimit(t *testing.T) {
	tool := k8stools.GetPodEventsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.GetPodEventsArgs)
	require.Equal(t, 30, a.Limit)
}

func TestGetPodEvents_InvalidArgs(t *testing.T) {
	tool := k8stools.GetPodEventsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":""}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── k8s_list_warning_events ─────────────────────────────────────────────────

func TestListWarningEvents_Empty(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 warning event(s)")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 warning event(s)")
}

func TestListWarningEvents_DefaultLimit(t *testing.T) {
	tool := k8stools.ListWarningEventsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.ListWarningEventsArgs)
	require.Equal(t, 50, a.Limit)
}

func TestListWarningEvents_AllNamespaces(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	// Empty namespace summary should mention "(all)"
	require.Contains(t, env.Summary, "warning event(s)")
}

// ─── k8s_get_pod_restart_evidence ────────────────────────────────────────────

func TestGetPodRestartEvidence_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetPodRestartEvidenceTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"missing"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "oom-pod")
}

func TestGetPodRestartEvidence_InvalidArgs(t *testing.T) {
	tool := k8stools.GetPodRestartEvidenceTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, `"main"`)
}

// ─── k8s_get_pod_logs ─────────────────────────────────────────────────────────

func TestGetPodLogs_MaxOutputHint(t *testing.T) {
	require.Equal(t, tools.OutputHintCategoryLog, k8stools.GetPodLogsTool{}.MaxOutputHint())
}

func TestGetPodLogs_Execute_PodNotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"missing"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	// fake client's GetLogs().Stream() fails → TryMapKubeError
	require.NoError(t, err)
	require.NotEmpty(t, env.Outcome)
}

func TestGetPodLogs_Validate_SinceSecondsPreventsTailDefault(t *testing.T) {
	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app","since_seconds":300}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.GetPodLogsArgs)
	require.Equal(t, int64(0), a.TailLines) // since_seconds takes precedence; no default tail
}

func TestGetPodLogs_Validate_TailCapAt500(t *testing.T) {
	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app","tail_lines":1000}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.GetPodLogsArgs)
	require.Equal(t, int64(500), a.TailLines)
}

func TestGetPodLogs_Validate_MissingPod(t *testing.T) {
	tool := k8stools.GetPodLogsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── k8s_get_workload_status helpers ─────────────────────────────────────────

func runGetWorkloadStatus(t *testing.T, kube *k8sfake.Clientset, kind, namespace, name string) tools.Envelope {
	t.Helper()
	tool := k8stools.GetWorkloadStatusTool{}
	b, _ := json.Marshal(map[string]string{"kind": kind, "namespace": namespace, "name": name})
	args, failEnv := tool.Validate(b)
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	return env
}

func conditionsFromEnvelope(t *testing.T, env tools.Envelope) []map[string]any {
	t.Helper()
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	raw, _ := data["conditions"].([]any)
	out := make([]map[string]any, len(raw))
	for i, c := range raw {
		out[i] = c.(map[string]any)
	}
	return out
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "desired=3")
	require.Contains(t, env.Summary, "ready=2")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "desired=5")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "desired=2")
}

func TestGetWorkloadStatus_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"missing"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "desired=0")
}

func TestGetWorkloadStatus_Validate_MissingName(t *testing.T) {
	tool := k8stools.GetWorkloadStatusTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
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
				{Type: appsv1.DeploymentAvailable, Status: "True", Reason: "MinimumReplicasAvailable"},
			},
		},
	})
	env := runGetWorkloadStatus(t, kube, "Deployment", "default", "web")
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "conditions=2")
	require.Contains(t, env.Summary, "unhealthy=1")
	conds := conditionsFromEnvelope(t, env)
	require.Len(t, conds, 2)
	require.Equal(t, "Progressing", conds[0]["type"])
	require.Equal(t, "False", conds[0]["status"])
	require.Equal(t, "ProgressDeadlineExceeded", conds[0]["reason"])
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
	env := runGetWorkloadStatus(t, kube, "Deployment", "prod", "api")
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "conditions=2")
	require.Contains(t, env.Summary, "unhealthy=0")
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
				{Type: "Available", Status: "False", Reason: "NotEnoughReplicas", Message: "2/3 replicas ready"},
			},
		},
	})
	env := runGetWorkloadStatus(t, kube, "StatefulSet", "data", "db")
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "conditions=1")
	require.Contains(t, env.Summary, "unhealthy=1")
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
				{Type: "ReplicaFailure", Status: "True", Reason: "FailedCreate", Message: "pod quota exceeded"},
			},
		},
	})
	env := runGetWorkloadStatus(t, kube, "DaemonSet", "monitoring", "agent")
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "conditions=1")
	require.Contains(t, env.Summary, "unhealthy=1")
	conds := conditionsFromEnvelope(t, env)
	require.Equal(t, "ReplicaFailure", conds[0]["type"])
	require.Equal(t, "True", conds[0]["status"])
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
				{Type: appsv1.DeploymentAvailable, Status: "True", LastTransitionTime: metav1.NewTime(ts)},
			},
		},
	})
	env := runGetWorkloadStatus(t, kube, "Deployment", "default", "web")
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	conds := conditionsFromEnvelope(t, env)
	require.Equal(t, "2026-01-15T10:30:00Z", conds[0]["last_transition_time"])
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
	env := runGetWorkloadStatus(t, kube, "Deployment", "default", "web")
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "unhealthy=1")
}

func TestGetWorkloadStatus_NoConditions(t *testing.T) {
	desired := int32(1)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "minimal", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	env := runGetWorkloadStatus(t, kube, "Deployment", "default", "minimal")
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "conditions=0")
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	_, hasConditions := data["conditions"]
	require.False(t, hasConditions, "conditions key should be omitted when empty")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "not available")
}

func TestTopNodes_MetricsAvailable_EmptyList(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeFullDeps(kube)
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 node metric(s)")
}

func TestTopNodes_CachedMetricsAvailableFalse(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "x", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   toolStateWithMetrics(false),
	}
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Contains(t, env.Summary, "not available")
}

func TestTopNodes_NameAndSchema(t *testing.T) {
	tool := k8stools.TopNodesTool{}
	require.Equal(t, "k8s_top_nodes", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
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
	require.Contains(t, env.Summary, "not available")
}

func TestTopPods_MetricsAvailable_EmptyList(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeFullDeps(kube)
	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 pod metric(s)")
}

func TestTopPods_DefaultLimit(t *testing.T) {
	tool := k8stools.TopPodsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.TopPodsArgs)
	require.Equal(t, 50, a.Limit)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "Rollout restart triggered")
}

func TestRolloutRestart_DaemonSet_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"DaemonSet","name":"missing"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestRolloutRestart_StatefulSet_Success(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "data"},
	})
	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"data","kind":"StatefulSet","name":"db"}`))
	deps := makeDeps(kube)
	deps.Target.WriteNamespaces = []string{"data"}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestRolloutRestart_Validate_MissingKind(t *testing.T) {
	tool := k8stools.RolloutRestartTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"CronJob","name":"x"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── k8s_watch_rollout_status ─────────────────────────────────────────────────

func TestWatchRolloutStatus_Validate_InvalidKind(t *testing.T) {
	tool := k8stools.WatchRolloutStatusTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Job","name":"myjob"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestWatchRolloutStatus_Validate_MaxLengthNamespace(t *testing.T) {
	tool := k8stools.WatchRolloutStatusTool{}
	long := strings.Repeat("a", 254)
	_, failEnv := tool.Validate([]byte(`{"namespace":"` + long + `","kind":"Deployment","name":"web"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestWatchRolloutStatus_Validate_DefaultTimeouts(t *testing.T) {
	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.WatchRolloutStatusArgs)
	require.Equal(t, 120, a.TimeoutSecs)
	require.Equal(t, 5, a.PollIntervalSecs)
}

func TestWatchRolloutStatus_Deployment_NotFound_ReturnsImmediately(t *testing.T) {
	// Non-existent deployment → rolloutReady returns error → no ticker wait.
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"missing","timeout_seconds":5}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "rollout complete")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestWatchRolloutStatus_StatefulSet_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"StatefulSet","name":"missing","timeout_seconds":5}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 unhealthy")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 unhealthy")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

// ─── RolloutRestart audit path ────────────────────────────────────────────────

func TestRolloutRestart_WithAudit_Success(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
	})
	deps := makeDeps(kube)
	deps.RunID = "run-abc123"
	deps.Audit = auditNop{}

	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestRolloutRestart_WithAudit_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeDeps(kube)
	deps.Audit = auditNop{}

	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"DaemonSet","name":"missing"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

// auditNop is a no-op audit.Emitter for tests that just need the audit path exercised.
type auditNop struct{}

func (auditNop) Emit(_ *audit.Event) {}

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
		k8stools.ListNodesTool{},
		k8stools.DescribeNodeTool{},
		k8stools.GetNodeEventsTool{},
		k8stools.RolloutUndoTool{},
	}
	for _, tool := range toolList {
		t.Run(tool.Name(), func(t *testing.T) {
			require.NotEmpty(t, tool.Name())
			require.NotEmpty(t, tool.Description())
			require.NotEmpty(t, tool.Schema())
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
		require.ErrorIs(t, r.err, context.Canceled)
		require.Equal(t, tools.Envelope{}, r.env)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.False(t, env.Truncated)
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
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.True(t, env.Retryable)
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

// ─── events.go branch coverage ───────────────────────────────────────────────

func TestGetPodEvents_ZeroEventTime(t *testing.T) {
	// Event with no EventTime → eventsV1ToEntries FirstTime stays nil.
	ev := &eventsv1.Event{
		ObjectMeta: metav1.ObjectMeta{Name: "ev1", Namespace: "default"},
		Regarding:  corev1.ObjectReference{Kind: "Pod", Name: "mypod"},
		Reason:     "Killing",
		Type:       "Normal",
		// EventTime intentionally zero
	}
	kube := k8sfake.NewSimpleClientset(ev)
	tool := k8stools.GetPodEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 event(s)")
}

func TestListWarningEvents_ZeroTimestamps(t *testing.T) {
	// Core event with both FirstTimestamp and LastTimestamp zero → neither time field set.
	kube := k8sfake.NewSimpleClientset(&corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "warn1", Namespace: "default"},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "pod1"},
		Type:           "Warning",
		Reason:         "BackOff",
		// FirstTimestamp and LastTimestamp intentionally zero
	})
	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 warning event(s)")
}

func TestListWarningEvents_CreationTimestampFallback(t *testing.T) {
	// Core event with FirstTimestamp/LastTimestamp zero but CreationTimestamp set
	// → created_at must be surfaced so the sort key is visible in the output.
	created := time.Now().Add(-5 * time.Minute).UTC().Truncate(time.Second)
	kube := k8sfake.NewSimpleClientset(&corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "warn2",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(created),
		},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "pod1"},
		Type:           "Warning",
		Reason:         "BackOff",
		// FirstTimestamp and LastTimestamp intentionally zero
	})
	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var entries []struct {
		FirstTime *time.Time `json:"first_time"`
		LastTime  *time.Time `json:"last_time"`
		CreatedAt *time.Time `json:"created_at"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	require.Nil(t, entries[0].FirstTime, "first_time must be absent when FirstTimestamp is zero")
	require.Nil(t, entries[0].LastTime, "last_time must be absent when LastTimestamp is zero")
	require.NotNil(t, entries[0].CreatedAt, "created_at must be set from CreationTimestamp")
	require.WithinDuration(t, created, *entries[0].CreatedAt, time.Second)
}

func TestListWarningEvents_Validate_InvalidNamespace(t *testing.T) {
	tool := k8stools.ListWarningEventsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"-bad"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── metrics.go branch coverage ──────────────────────────────────────────────

func TestTopNodes_MetricsAvailable_NilState(t *testing.T) {
	// metricsAvailable with State==nil: result not cached, no panic.
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "x", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   nil, // no state → can't cache
	}
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestTopPods_Validate_InvalidNamespace(t *testing.T) {
	tool := k8stools.TopPodsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"-bad"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestTopPods_Execute_NoNamespaceAtAll(t *testing.T) {
	// Neither args.Namespace nor deps.Target.Namespace set → returns invalid args.
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
		// Target.Namespace intentionally empty
	}
	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ─── workload_status.go NotFound for DaemonSet/StatefulSet ───────────────────

func TestGetWorkloadStatus_DaemonSetNotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"DaemonSet","name":"missing"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestGetWorkloadStatus_StatefulSetNotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"StatefulSet","name":"missing"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

// ─── pods.go branch coverage ─────────────────────────────────────────────────

func TestListUnhealthyPods_HealthyRunningPod(t *testing.T) {
	// A Running pod with no container issues → podHealthSummary returns nil → not counted.
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "healthy", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 unhealthy")
}

func TestListUnhealthyPods_Validate_InvalidNamespace(t *testing.T) {
	tool := k8stools.ListUnhealthyPodsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"-bad"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestListRestartedPods_Validate_InvalidNamespace(t *testing.T) {
	tool := k8stools.ListRestartedPodsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"-bad"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestListRestartedPods_SinceMinutes_FiltersOldRestarts(t *testing.T) {
	// Pod whose last restart finished 2 hours ago; since_minutes=30 should exclude it.
	twoHoursAgo := time.Now().Add(-2 * time.Hour)
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "old-restart", Namespace: "default"},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "app",
				RestartCount: 5,
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{
						Reason:     "OOMKilled",
						ExitCode:   137,
						FinishedAt: metav1.NewTime(twoHoursAgo),
					},
				},
			}},
		},
	})
	tool := k8stools.ListRestartedPodsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","min_restarts":1,"since_minutes":30}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 container(s)")
}

func TestGetPod_Validate_InvalidNamespace(t *testing.T) {
	tool := k8stools.GetPodTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"-bad","name":"pod"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestListUnhealthyPods_ImagePullBackOff(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "img-err", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app",
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"},
				},
			}},
		},
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Contains(t, env.Summary, "1 unhealthy")
}

// ─── WatchRolloutStatus validate edge cases ───────────────────────────────────

func TestWatchRolloutStatus_Validate_PollIntervalExceedsTimeout(t *testing.T) {
	// poll_interval_seconds > timeout_seconds → poll_interval clamped to timeout.
	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":10,"poll_interval_seconds":60}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.WatchRolloutStatusArgs)
	require.Equal(t, 10, a.PollIntervalSecs)
}

func TestWatchRolloutStatus_Validate_MaxTimeoutClamped(t *testing.T) {
	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":9999}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.WatchRolloutStatusArgs)
	require.Equal(t, 300, a.TimeoutSecs)
}

func TestWatchRolloutStatus_Validate_MaxPollIntervalClamped(t *testing.T) {
	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":300,"poll_interval_seconds":999}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.WatchRolloutStatusArgs)
	require.Equal(t, 60, a.PollIntervalSecs)
}

// ─── WatchRolloutStatus Execute: deadline and ctx.Done paths ─────────────────

// fixedClock always returns the same time. Used where we need a static clock.
type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

// advancingClock returns the first time on the first call, and the second on all subsequent calls.
type advancingClock struct {
	first, after time.Time
	n            int
}

func (c *advancingClock) Now() time.Time {
	if c.n == 0 {
		c.n++
		return c.first
	}
	return c.after
}

func TestWatchRolloutStatus_TimeoutExceeded(t *testing.T) {
	// Deployment exists but is not ready (desired=1, ready=0).
	desired := int32(1)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0, UpdatedReplicas: 0},
	})
	// First Now() computes deadline = t0 + 10s.
	// Second Now() returns t0 + 3600s (well past deadline) → After() is true.
	t0 := time.Now()
	deps := makeDeps(kube)
	deps.Clock = &advancingClock{first: t0, after: t0.Add(3600 * time.Second)}

	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":10,"poll_interval_seconds":1}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "not complete after")
}

func TestWatchRolloutStatus_ContextCanceled(t *testing.T) {
	// Deployment exists but is not ready; context is pre-canceled.
	desired := int32(1)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0},
	})
	deps := makeDeps(kube)
	// Clock is far in the future so deadline is never crossed via After().
	deps.Clock = fixedClock{t: time.Now()}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":120,"poll_interval_seconds":1}`))
	_, err := tool.Execute(ctx, args, deps)
	require.ErrorIs(t, err, context.Canceled)
}

// ─── getPodEvents: EventsV1 fallback to CoreV1 ───────────────────────────────

func TestGetPodEvents_EventsV1Fails_FallsBackToCoreV1(t *testing.T) {
	// Seed a core/v1 event for the pod.
	kube := k8sfake.NewSimpleClientset(&corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev1", Namespace: "default"},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "mypod"},
		Type:           "Warning",
		Reason:         "BackOff",
		Message:        "restarting",
		Count:          1,
	})
	// Make events.k8s.io/v1 list fail; let core/v1 list fall through.
	kube.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetResource().Group == "events.k8s.io" {
			return true, nil, errors.New("events API unavailable")
		}
		return false, nil, nil
	})

	tool := k8stools.GetPodEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 event(s)")
	require.Contains(t, env.Summary, "core/v1")
}

// ─── buildRestartEvidence: evErr != nil path ─────────────────────────────────

func TestGetPodRestartEvidence_EventsAPIFails_PopulatesEventsNote(t *testing.T) {
	// Pod exists; both events APIs fail → evErr is non-nil → EventsNote is set.
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "mypod", Namespace: "default"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	})
	kube.PrependReactor("list", "events", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("events backend unavailable")
	})

	tool := k8stools.GetPodRestartEvidenceTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","pod":"mypod"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	// EventsNote should be present in the JSON data.
	require.Contains(t, string(env.Data), "events unavailable")
}

// ─── ownerKind / ownerName: truthy branch ────────────────────────────────────

func TestListRestartedPods_WithOwnerReference(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "owned-pod",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "ReplicaSet", Name: "web-abc123"},
			},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "app",
				RestartCount: 2,
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: 1},
				},
			}},
		},
	})
	tool := k8stools.ListRestartedPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","min_restarts":1}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, string(env.Data), "ReplicaSet")
	require.Contains(t, string(env.Data), "web-abc123")
}

// ─── TopPods: namespace fallback from deps.Target ────────────────────────────

func TestTopPods_NamespaceFromTarget(t *testing.T) {
	// Namespace not in args but set on Target → falls back to Target.Namespace.
	kube := k8sfake.NewSimpleClientset()
	deps := makeFullDeps(kube) // Target.Namespace = "default"
	tool := k8stools.TopPodsTool{}
	// Validate with empty namespace → default limit applied but namespace stays "".
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	// Should succeed (uses "default" from Target) and report 0 pod metrics.
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 pod metric(s)")
}

// ─── getWorkloadConditions: DaemonSet/StatefulSet error paths ────────────────

func TestGetWorkloadStatus_DaemonSet_ConditionsFetchFails(t *testing.T) {
	kube := k8sfake.NewSimpleClientset(&appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default"},
		Status: appsv1.DaemonSetStatus{
			DesiredNumberScheduled: 1,
			NumberReady:            1,
			UpdatedNumberScheduled: 1,
		},
	})
	// The first Get (from getWorkloadReplicas) succeeds; the second Get
	// (from getWorkloadConditions) returns an error.
	call := 0
	kube.PrependReactor("get", "daemonsets", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		call++
		if call >= 2 {
			return true, nil, errors.New("transient failure")
		}
		return false, nil, nil
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"DaemonSet","name":"agent"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.NotEqual(t, tools.OutcomeOK, env.Outcome)
}

func TestGetWorkloadStatus_StatefulSet_ConditionsFetchFails(t *testing.T) {
	desired := int32(1)
	kube := k8sfake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default"},
		Spec:       appsv1.StatefulSetSpec{Replicas: &desired},
		Status:     appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1},
	})
	call := 0
	kube.PrependReactor("get", "statefulsets", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		call++
		if call >= 2 {
			return true, nil, errors.New("transient failure")
		}
		return false, nil, nil
	})
	tool := k8stools.GetWorkloadStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"StatefulSet","name":"db"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.NotEqual(t, tools.OutcomeOK, env.Outcome)
}

// ─── TopNodes / TopPods error and loop-body paths ────────────────────────────

func TestTopNodes_MetricsAvailable_ContextCanceled(t *testing.T) {
	// metricsAvailable returns (false, context.Canceled) → Execute propagates error.
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	mfake.PrependReactor("list", "nodes", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	deps := tools.Deps{
		Kube:    kube,
		Metrics: mfake,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{}, // no cached value → hits the API
	}
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	_, err := tool.Execute(context.Background(), args, deps)
	require.ErrorIs(t, err, context.Canceled)
}

func TestTopNodes_ListFails(t *testing.T) {
	// metricsAvailable is pre-cached as true; the actual List in Execute fails.
	kube := k8sfake.NewSimpleClientset()
	deps := makeFailingMetricsDeps(kube, "nodes", errors.New("metrics backend error"))
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.NotEqual(t, tools.OutcomeOK, env.Outcome)
}

func TestTopPods_InvalidTargetNamespace(t *testing.T) {
	// args.Namespace == "" → falls back to Target.Namespace which is invalid.
	kube := k8sfake.NewSimpleClientset()
	deps := makeFullDeps(kube)
	deps.Target.Namespace = "-bad-ns"
	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestTopNodes_WithNodeMetrics(t *testing.T) {
	cpu := resource.MustParse("500m")
	mem := resource.MustParse("512Mi")
	nm := metricsv1beta1.NodeMetrics{
		ObjectMeta: metav1.ObjectMeta{Name: "node1"},
		Usage: corev1.ResourceList{
			corev1.ResourceCPU:    cpu,
			corev1.ResourceMemory: mem,
		},
	}
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	avail := true
	mfake.PrependReactor("list", "nodes", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, &metricsv1beta1.NodeMetricsList{Items: []metricsv1beta1.NodeMetrics{nm}}, nil
	})
	deps := tools.Deps{
		Kube:    kube,
		Metrics: mfake,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   toolStateWithMetrics(avail),
	}
	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 node metric(s)")
	require.Contains(t, string(env.Data), "node1")
}

func TestTopPods_MetricsAvailable_ContextCanceled(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	mfake.PrependReactor("list", "nodes", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	deps := tools.Deps{
		Kube:    kube,
		Metrics: mfake,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
	}
	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	_, err := tool.Execute(context.Background(), args, deps)
	require.ErrorIs(t, err, context.Canceled)
}

func TestTopPods_ListFails(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeFailingMetricsDeps(kube, "pods", errors.New("pod metrics backend error"))
	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.NotEqual(t, tools.OutcomeOK, env.Outcome)
}

func TestTopPods_WithContainerMetrics(t *testing.T) {
	cpu := resource.MustParse("250m")
	mem := resource.MustParse("128Mi")
	pm := metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{Name: "mypod", Namespace: "default"},
		Containers: []metricsv1beta1.ContainerMetrics{
			{Name: "app", Usage: corev1.ResourceList{
				corev1.ResourceCPU:    cpu,
				corev1.ResourceMemory: mem,
			}},
		},
	}
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	avail := true
	mfake.PrependReactor("list", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, &metricsv1beta1.PodMetricsList{Items: []metricsv1beta1.PodMetrics{pm}}, nil
	})
	deps := tools.Deps{
		Kube:    kube,
		Metrics: mfake,
		Target:  tools.Target{Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:   tools.RealClocker{},
		State:   toolStateWithMetrics(avail),
	}
	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 pod metric(s)")
	require.Contains(t, string(env.Data), "app")
}

func TestGetPodLogs_Execute_CloseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("some logs"))
	}))
	defer srv.Close()

	kube, err := k8s.NewForConfig(&rest.Config{
		Host: srv.URL,
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			return &closeErrorTransport{base: rt}
		},
	})
	require.NoError(t, err)

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	deps := makeFullDeps(k8sfake.NewSimpleClientset())
	deps.Kube = kube
	deps.Logger = logger

	tool := k8stools.GetPodLogsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	require.Contains(t, buf.String(), "close stream")
	require.Contains(t, buf.String(), "simulated close error")
}

type closeErrorTransport struct{ base http.RoundTripper }

func (r *closeErrorTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &closeErrorReader{resp.Body}
	return resp, nil
}

type closeErrorReader struct{ io.ReadCloser }

func (closeErrorReader) Close() error {
	return errors.New("simulated close error")
}

func TestGetPodRestartEvidence_Execute_PreviousLogsCloseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/log") {
			w.Header().Del("Content-Type")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("previous logs content"))
			return
		}
		if strings.Contains(r.URL.Path, "/events") {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(&eventsv1.EventList{})
			return
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "mypod", Namespace: "default"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(pod)
	}))
	defer srv.Close()

	kube, err := k8s.NewForConfig(&rest.Config{
		Host: srv.URL,
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			return &closeErrorTransport{base: rt}
		},
	})
	require.NoError(t, err)

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	// k8sfake clientset is only used to satisfy dependencies; kube is the actual client config targeting srv.URL
	clientset := k8sfake.NewSimpleClientset()

	deps := makeFullDeps(clientset)
	deps.Kube = kube
	deps.Logger = logger

	tool := k8stools.GetPodRestartEvidenceTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","pod":"mypod","container":"app"}`))

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	require.Contains(t, buf.String(), "close stream")
	require.Contains(t, buf.String(), "simulated close error")
}
