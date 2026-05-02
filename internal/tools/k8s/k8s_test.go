package k8s_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/thiago-gonzaga/sre-agent/internal/tools"
	k8stools "github.com/thiago-gonzaga/sre-agent/internal/tools/k8s"
)

func makeDeps(kube *fake.Clientset) tools.Deps {
	return tools.Deps{
		Kube:   kube,
		Limits: tools.Limits{MaxToolBytes: 1024 * 1024, MaxLogBytes: 256 * 1024, MaxItems: 100},
		Clock:  tools.RealClock{},
	}
}

// ─── k8s_list_unhealthy_pods ─────────────────────────────────────────────────

func TestListUnhealthyPods_EmptyCluster(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.ListUnhealthyPodsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "0 unhealthy")
}

func TestListUnhealthyPods_FindsCrashLoop(t *testing.T) {
	kube := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-pod", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app",
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
				},
			}},
		},
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 unhealthy")
}

// ─── k8s_list_restarted_pods ─────────────────────────────────────────────────

func TestListRestartedPods_FindsRestarts(t *testing.T) {
	exitCode := int32(137)
	kube := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "restarted", Namespace: "default"},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "api",
				RestartCount: 3,
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{
						Reason:   "OOMKilled",
						ExitCode: exitCode,
					},
				},
			}},
		},
	})
	tool := k8stools.ListRestartedPodsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","min_restarts":1}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 container(s)")
}

// ─── k8s_get_pod ─────────────────────────────────────────────────────────────

func TestGetPod_NotFound(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.GetPodTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","name":"missing"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

// ─── Validate tests ───────────────────────────────────────────────────────────

func TestGetPodLogs_DefaultsTo100Lines(t *testing.T) {
	tool := k8stools.GetPodLogsTool{}
	// Neither tail_lines nor since_seconds — should default to 100, not error
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app"}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.GetPodLogsArgs)
	assert.Equal(t, int64(100), a.TailLines)
}

func TestGetWorkloadStatus_InvalidKind(t *testing.T) {
	tool := k8stools.GetWorkloadStatusTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Job","name":"myjob"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestListRestartedPods_DefaultMinRestarts(t *testing.T) {
	tool := k8stools.ListRestartedPodsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.ListRestartedPodsArgs)
	assert.Equal(t, 1, a.MinRestarts)
}
