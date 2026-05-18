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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func makeDeps(kube *fake.Clientset) tools.Deps {
	return tools.Deps{
		Kube:   kube,
		Limits: tools.Limits{MaxToolBytes: 1024 * 1024, MaxLogBytes: 256 * 1024, MaxItems: 100},
		Clock:  tools.RealClocker{},
	}
}

func makeCrashLoopPod(name string) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			}},
		},
	}
}

func makeRestartedPod(name string) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "api",
				RestartCount: 3,
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137},
				},
			}},
		},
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

func TestListUnhealthyPods_PaginatesMultiplePages(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			assert.Empty(t, la.ListOptions.Continue)
			return true, &corev1.PodList{
				ListMeta: metav1.ListMeta{Continue: "page2"},
				Items:    []corev1.Pod{makeCrashLoopPod("pod1"), makeCrashLoopPod("pod2")},
			}, nil
		}
		assert.Equal(t, "page2", la.ListOptions.Continue)
		return true, &corev1.PodList{Items: []corev1.Pod{makeCrashLoopPod("pod3")}}, nil
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":50}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "3 unhealthy")
	assert.Equal(t, 2, calls)
}

func TestListUnhealthyPods_StopsAtLimit(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		return true, &corev1.PodList{
			ListMeta: metav1.ListMeta{Continue: "more"},
			Items:    []corev1.Pod{makeCrashLoopPod("pod1"), makeCrashLoopPod("pod2")},
		}, nil
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":2}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Contains(t, env.Summary, "2 unhealthy")
	assert.Equal(t, 1, calls)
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

func TestListRestartedPods_PaginatesMultiplePages(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			assert.Empty(t, la.ListOptions.Continue)
			return true, &corev1.PodList{
				ListMeta: metav1.ListMeta{Continue: "page2"},
				Items:    []corev1.Pod{makeRestartedPod("pod1")},
			}, nil
		}
		assert.Equal(t, "page2", la.ListOptions.Continue)
		return true, &corev1.PodList{Items: []corev1.Pod{makeRestartedPod("pod2")}}, nil
	})
	tool := k8stools.ListRestartedPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","min_restarts":1,"limit":50}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "2 container(s)")
	assert.Equal(t, 2, calls)
}

func TestListRestartedPods_StopsAtLimit(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		return true, &corev1.PodList{
			ListMeta: metav1.ListMeta{Continue: "more"},
			Items:    []corev1.Pod{makeRestartedPod("pod1"), makeRestartedPod("pod2")},
		}, nil
	})
	tool := k8stools.ListRestartedPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","min_restarts":1,"limit":2}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Contains(t, env.Summary, "2 container(s)")
	assert.Equal(t, 1, calls)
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
