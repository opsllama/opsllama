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
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	appsv1 "k8s.io/api/apps/v1"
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
		Target: tools.Target{WriteNamespaces: []string{"default"}},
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

func makeHealthyPod(name string) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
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

// ─── k8s_list_unhealthy_pods ─────────────────────────────────────────────────.

func TestListUnhealthyPods_EmptyCluster(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.ListUnhealthyPodsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 unhealthy")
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 unhealthy")
}

func TestListUnhealthyPods_PaginatesMultiplePages(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			require.Empty(t, la.ListOptions.Continue)
			return true, &corev1.PodList{
				ListMeta: metav1.ListMeta{Continue: "page2"},
				Items:    []corev1.Pod{makeCrashLoopPod("pod1"), makeCrashLoopPod("pod2")},
			}, nil
		}
		require.Equal(t, "page2", la.ListOptions.Continue)
		if la.ListOptions.Continue == "page2" {
			return true, &corev1.PodList{Items: []corev1.Pod{makeCrashLoopPod("pod3")}}, nil
		}
		return true, &corev1.PodList{}, nil
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":50}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "3 unhealthy")
	require.Equal(t, 2, calls)
}

func TestListUnhealthyPods_StopsAtLimit(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		require.Equal(t, int64(500), la.ListOptions.Limit)
		return true, &corev1.PodList{
			ListMeta: metav1.ListMeta{Continue: "more"},
			Items:    []corev1.Pod{makeCrashLoopPod("pod1"), makeCrashLoopPod("pod2")},
		}, nil
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":2}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Contains(t, env.Summary, "2 unhealthy")
	require.Equal(t, 1, calls)
}

// TestListUnhealthyPods_SparseNamespaceFixedPageSize verifies the API page size
// is fixed at podPageSize (not shrunk to the user limit), so sparse namespaces
// are scanned efficiently rather than one tiny page at a time.
func TestListUnhealthyPods_SparseNamespaceFixedPageSize(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		require.Equal(t, int64(500), la.ListOptions.Limit)
		if calls == 1 {
			// A full page of healthy pods: no matches, must page again.
			return true, &corev1.PodList{
				ListMeta: metav1.ListMeta{Continue: "page2"},
				Items:    []corev1.Pod{makeHealthyPod("ok1"), makeHealthyPod("ok2")},
			}, nil
		}
		return true, &corev1.PodList{
			Items: []corev1.Pod{makeCrashLoopPod("bad1")},
		}, nil
	})
	tool := k8stools.ListUnhealthyPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":5}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Contains(t, env.Summary, "1 unhealthy")
	require.Equal(t, 2, calls)
}

// ─── k8s_list_restarted_pods ─────────────────────────────────────────────────.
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 container(s)")
}

func TestListRestartedPods_PaginatesMultiplePages(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			require.Empty(t, la.ListOptions.Continue)
			return true, &corev1.PodList{
				ListMeta: metav1.ListMeta{Continue: "page2"},
				Items:    []corev1.Pod{makeRestartedPod("pod1")},
			}, nil
		}
		require.Equal(t, "page2", la.ListOptions.Continue)
		if la.ListOptions.Continue == "page2" {
			return true, &corev1.PodList{Items: []corev1.Pod{makeRestartedPod("pod2")}}, nil
		}
		return true, &corev1.PodList{}, nil
	})
	tool := k8stools.ListRestartedPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","min_restarts":1,"limit":50}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 container(s)")
	require.Equal(t, 2, calls)
}

func TestListRestartedPods_StopsAtLimit(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		require.Equal(t, int64(500), la.ListOptions.Limit)
		return true, &corev1.PodList{
			ListMeta: metav1.ListMeta{Continue: "more"},
			Items:    []corev1.Pod{makeRestartedPod("pod1"), makeRestartedPod("pod2")},
		}, nil
	})
	tool := k8stools.ListRestartedPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","min_restarts":1,"limit":2}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Contains(t, env.Summary, "2 container(s)")
	require.Equal(t, 1, calls)
}

// TestListRestartedPods_SparseNamespaceFixedPageSize verifies the API page size
// stays at podPageSize across iterations instead of shrinking as results
// accumulate, so large sparse namespaces are paged efficiently.
func TestListRestartedPods_SparseNamespaceFixedPageSize(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		require.Equal(t, int64(500), la.ListOptions.Limit)
		if calls < 3 {
			return true, &corev1.PodList{
				ListMeta: metav1.ListMeta{Continue: fmt.Sprintf("page%d", calls+1)},
				Items:    []corev1.Pod{makeRestartedPod(fmt.Sprintf("pod%d", calls))},
			}, nil
		}
		return true, &corev1.PodList{
			Items: []corev1.Pod{makeRestartedPod("pod3")},
		}, nil
	})
	tool := k8stools.ListRestartedPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","min_restarts":1,"limit":50}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Contains(t, env.Summary, "3 container(s)")
	require.Equal(t, 3, calls)
}

// ─── k8s_get_pod ─────────────────────────────────────────────────────────────.

func TestGetPod_NotFound(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.GetPodTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","name":"missing"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

// ─── Validate tests ───────────────────────────────────────────────────────────.

func TestGetPodLogs_DefaultsTo100Lines(t *testing.T) {
	tool := k8stools.GetPodLogsTool{}
	// Neither tail_lines nor since_seconds — should default to 100, not error
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","pod":"app"}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.GetPodLogsArgs)
	require.Equal(t, int64(100), a.TailLines)
}

func TestGetWorkloadStatus_InvalidKind(t *testing.T) {
	tool := k8stools.GetWorkloadStatusTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Job","name":"myjob"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestListRestartedPods_DefaultMinRestarts(t *testing.T) {
	tool := k8stools.ListRestartedPodsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	a := args.(k8stools.ListRestartedPodsArgs)
	require.Equal(t, 1, a.MinRestarts)
}

// ─── k8s_list_failing_workloads ──────────────────────────────────────────────.

func makeFailingDeployment(name, ns string, desired, ready int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: ready, UpdatedReplicas: ready},
	}
}

func makeFailingStatefulSet(name, ns string, desired, ready int32) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       appsv1.StatefulSetSpec{Replicas: &desired},
		Status:     appsv1.StatefulSetStatus{ReadyReplicas: ready, UpdatedReplicas: ready},
	}
}

func makeFailingDaemonSet(name, ns string, desired, ready int32) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Status: appsv1.DaemonSetStatus{
			DesiredNumberScheduled: desired,
			NumberReady:            ready,
			UpdatedNumberScheduled: ready,
		},
	}
}

func TestListFailingWorkloads_Validate_NamespaceTooLong(t *testing.T) {
	tool := k8stools.ListFailingWorkloadsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"` + strings.Repeat("a", 64) + `"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestListFailingWorkloads_AllHealthy(t *testing.T) {
	kube := fake.NewSimpleClientset(
		makeFailingDeployment("ok-deploy", "default", 2, 2),
		makeFailingStatefulSet("ok-ss", "default", 1, 1),
		makeFailingDaemonSet("ok-ds", "default", 3, 3),
	)
	tool := k8stools.ListFailingWorkloadsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 failing")
}

func TestListFailingWorkloads_FailingKinds(t *testing.T) {
	tests := []struct {
		name     string
		fixtures []runtime.Object
		kind     string
		wkName   string
	}{
		{
			name: "Deployment",
			fixtures: []runtime.Object{
				makeFailingDeployment("bad-deploy", "default", 3, 1),
				makeFailingDeployment("ok-deploy", "default", 2, 2),
			},
			kind:   "Deployment",
			wkName: "bad-deploy",
		},
		{
			name:     "StatefulSet",
			fixtures: []runtime.Object{makeFailingStatefulSet("bad-ss", "default", 3, 0)},
			kind:     "StatefulSet",
			wkName:   "bad-ss",
		},
		{
			name:     "DaemonSet",
			fixtures: []runtime.Object{makeFailingDaemonSet("bad-ds", "default", 5, 3)},
			kind:     "DaemonSet",
			wkName:   "bad-ds",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kube := fake.NewSimpleClientset(tc.fixtures...)
			tool := k8stools.ListFailingWorkloadsTool{}
			args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
			env, err := tool.Execute(context.Background(), args, makeDeps(kube))
			require.NoError(t, err)
			require.Equal(t, tools.OutcomeOK, env.Outcome)
			require.Contains(t, env.Summary, "1 failing")
			var result []map[string]any
			require.NoError(t, json.Unmarshal(env.Data, &result))
			require.Len(t, result, 1)
			require.Equal(t, tc.kind, result[0]["kind"])
			require.Equal(t, tc.wkName, result[0]["name"])
		})
	}
}

func TestListFailingWorkloads_AllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset(
		makeFailingDeployment("bad-a", "ns-a", 2, 0),
		makeFailingDeployment("bad-b", "ns-b", 2, 0),
	)
	tool := k8stools.ListFailingWorkloadsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 failing")
	require.Contains(t, env.Summary, `"all"`)
}

func TestListFailingWorkloads_RespectsLimit(t *testing.T) {
	// Two failing Deployments + a failing StatefulSet: limit=2 must cap total at 2
	// regardless of how many kinds are queried.
	kube := fake.NewSimpleClientset(
		makeFailingDeployment("bad-1", "default", 2, 0),
		makeFailingDeployment("bad-2", "default", 2, 0),
		makeFailingStatefulSet("bad-ss", "default", 3, 0),
	)
	tool := k8stools.ListFailingWorkloadsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":2}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Contains(t, env.Summary, "2 failing")
}

func TestListFailingWorkloadsTool_Interface(t *testing.T) {
	tool := k8stools.ListFailingWorkloadsTool{}
	require.Equal(t, "k8s_list_failing_workloads", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestListFailingWorkloads_Validate_InvalidJSON(t *testing.T) {
	tool := k8stools.ListFailingWorkloadsTool{}
	_, failEnv := tool.Validate([]byte(`{bad json`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestListFailingWorkloads_Execute_KubeErrors(t *testing.T) {
	for _, resource := range []string{"deployments", "statefulsets", "daemonsets"} {
		t.Run(resource, func(t *testing.T) {
			kube := fake.NewSimpleClientset()
			kube.PrependReactor("list", resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("list failed")
			})
			tool := k8stools.ListFailingWorkloadsTool{}
			args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
			env, err := tool.Execute(context.Background(), args, makeDeps(kube))
			require.NoError(t, err)
			require.Equal(t, tools.OutcomeError, env.Outcome)
		})
	}
}

func TestListFailingWorkloads_Truncated(t *testing.T) {
	kube := fake.NewSimpleClientset(
		makeFailingDeployment("bad-deploy", "default", 2, 0),
	)
	tool := k8stools.ListFailingWorkloadsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	deps := tools.Deps{
		Kube:   kube,
		Limits: tools.Limits{MaxToolBytes: 1, MaxLogBytes: 256 * 1024, MaxItems: 100},
		Clock:  tools.RealClocker{},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestListFailingWorkloads_Pagination(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			require.Empty(t, la.ListOptions.Continue)
			return true, &appsv1.DeploymentList{
				ListMeta: metav1.ListMeta{Continue: "page2"},
				Items:    []appsv1.Deployment{*makeFailingDeployment("bad-1", "default", 2, 0)},
			}, nil
		}
		require.Equal(t, "page2", la.ListOptions.Continue)
		return true, &appsv1.DeploymentList{
			Items: []appsv1.Deployment{*makeFailingDeployment("bad-2", "default", 2, 0)},
		}, nil
	})
	tool := k8stools.ListFailingWorkloadsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":50}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 failing")
	require.Equal(t, 2, calls)
}
