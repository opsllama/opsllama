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

func TestClusterOverview_Metadata(t *testing.T) {
	tool := k8stools.ClusterOverviewTool{}
	require.Equal(t, "k8s_cluster_overview", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestClusterOverview_Validate(t *testing.T) {
	tool := k8stools.ClusterOverviewTool{}

	// Valid validation
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	require.Equal(t, "default", args.(k8stools.ClusterOverviewArgs).Namespace)

	// Invalid JSON validation
	_, failEnv = tool.Validate([]byte(`{`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)

	// Invalid namespace validation
	_, failEnv = tool.Validate([]byte(`{"namespace":"invalid_ns!"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestClusterOverview_Empty(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.ClusterOverviewTool{}

	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 node(s)")

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	require.Equal(t, "default", overview.Namespace)
	require.Equal(t, 0, overview.Nodes.TotalCount)
	require.Equal(t, 0, overview.Workloads.Deployments.TotalCount)
	require.Equal(t, 0, overview.Pods.TotalCount)
	require.Equal(t, 0, overview.Events.WarningCount)
}

func TestClusterOverview_Healthy(t *testing.T) {
	kube := fake.NewSimpleClientset(
		// Nodes
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
				},
			},
		},
		// Deployments
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "deploy-1", Namespace: "default"},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(2)},
			Status:     appsv1.DeploymentStatus{ReadyReplicas: 2, UpdatedReplicas: 2},
		},
		// Pods
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "default"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "c1", Ready: true},
				},
			},
		},
	)

	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	require.Equal(t, 1, overview.Nodes.TotalCount)
	require.Equal(t, 1, overview.Nodes.HealthyCount)
	require.Equal(t, 0, overview.Nodes.UnhealthyCount)

	require.Equal(t, 1, overview.Workloads.Deployments.TotalCount)
	require.Equal(t, 1, overview.Workloads.Deployments.HealthyCount)
	require.Equal(t, 0, overview.Workloads.Deployments.DegradedCount)

	require.Equal(t, 1, overview.Pods.TotalCount)
	require.Equal(t, 1, overview.Pods.RunningCount)
	require.Equal(t, 0, overview.Pods.UnhealthyCount)
}

func TestClusterOverview_Unhealthy(t *testing.T) {
	kube := fake.NewSimpleClientset(
		// Unhealthy Node (NotReady + DiskPressure)
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "node-broken"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeReady, Status: corev1.ConditionFalse},
					{Type: corev1.NodeDiskPressure, Status: corev1.ConditionTrue},
				},
			},
		},
		// Degraded Deployment with ProgressDeadlineExceeded condition to test condition mapping callback
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "deploy-broken", Namespace: "default"},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(3)},
			Status: appsv1.DeploymentStatus{
				ReadyReplicas:   1,
				UpdatedReplicas: 1,
				Conditions: []appsv1.DeploymentCondition{
					{
						Type:   appsv1.DeploymentProgressing,
						Status: corev1.ConditionFalse,
						Reason: "ProgressDeadlineExceeded",
					},
				},
			},
		},
		// Unhealthy Pod
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-broken", Namespace: "default"},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "c1", State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
					}},
				},
			},
		},
		// Warning Event
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "event-1", Namespace: "default"},
			Type:           "Warning",
			Reason:         "FailedScheduling",
			Message:        "no nodes available",
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "pod-broken", Namespace: "default"},
		},
	)

	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	// Nodes
	require.Equal(t, 1, overview.Nodes.TotalCount)
	require.Equal(t, 1, overview.Nodes.UnhealthyCount)
	require.Contains(t, overview.Nodes.UnhealthyNodes, "node-broken")

	// Workloads
	require.Equal(t, 1, overview.Workloads.Deployments.TotalCount)
	require.Equal(t, 1, overview.Workloads.Deployments.DegradedCount)
	require.Contains(t, overview.Workloads.Deployments.DegradedList, "default/deploy-broken")

	// Pods
	require.Equal(t, 1, overview.Pods.TotalCount)
	require.Equal(t, 1, overview.Pods.PendingCount)
	require.Equal(t, 1, overview.Pods.UnhealthyCount)
	require.Contains(t, overview.Pods.UnhealthyList, "default/pod-broken")

	// Events
	require.Equal(t, 1, overview.Events.WarningCount)
}

func TestClusterOverview_StatefulSetAndDaemonSet(t *testing.T) {
	kube := fake.NewSimpleClientset(
		// StatefulSets
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: "ss-healthy", Namespace: "default"},
			Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(1)},
			Status:     appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1},
		},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: "ss-broken", Namespace: "default"},
			Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(3)},
			Status: appsv1.StatefulSetStatus{
				ReadyReplicas:   1,
				UpdatedReplicas: 1,
				Conditions: []appsv1.StatefulSetCondition{
					{
						Type:   "Available",
						Status: corev1.ConditionFalse,
						Reason: "FailedCreate",
					},
				},
			},
		},
		// DaemonSets
		&appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Name: "ds-healthy", Namespace: "default"},
			Status: appsv1.DaemonSetStatus{
				DesiredNumberScheduled: 2,
				NumberReady:            2,
				UpdatedNumberScheduled: 2,
			},
		},
		&appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Name: "ds-broken", Namespace: "default"},
			Status: appsv1.DaemonSetStatus{
				DesiredNumberScheduled: 3,
				NumberReady:            1,
				UpdatedNumberScheduled: 1,
				Conditions: []appsv1.DaemonSetCondition{
					{
						Type:   "ReplicaFailure",
						Status: corev1.ConditionTrue,
						Reason: "FailedCreate",
					},
				},
			},
		},
	)

	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	// StatefulSets
	require.Equal(t, 2, overview.Workloads.StatefulSets.TotalCount)
	require.Equal(t, 1, overview.Workloads.StatefulSets.HealthyCount)
	require.Equal(t, 1, overview.Workloads.StatefulSets.DegradedCount)
	require.Contains(t, overview.Workloads.StatefulSets.DegradedList, "default/ss-broken")

	// DaemonSets
	require.Equal(t, 2, overview.Workloads.DaemonSets.TotalCount)
	require.Equal(t, 1, overview.Workloads.DaemonSets.HealthyCount)
	require.Equal(t, 1, overview.Workloads.DaemonSets.DegradedCount)
	require.Contains(t, overview.Workloads.DaemonSets.DegradedList, "default/ds-broken")
}

func TestClusterOverview_PodPhases(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-running", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-pending", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodPending},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-failed", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodFailed},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-succeeded", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-unknown", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodUnknown},
		},
	)

	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	require.Equal(t, 5, overview.Pods.TotalCount)
	require.Equal(t, 1, overview.Pods.RunningCount)
	require.Equal(t, 1, overview.Pods.PendingCount)
	require.Equal(t, 1, overview.Pods.FailedCount)
	require.Equal(t, 1, overview.Pods.SucceededCount)
	require.Equal(t, 1, overview.Pods.UnknownCount)
}

func TestClusterOverview_Pagination(t *testing.T) {
	kube := fake.NewSimpleClientset()

	nodeCalls := 0
	kube.PrependReactor("list", "nodes", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		nodeCalls++
		if nodeCalls == 1 {
			return true, &corev1.NodeList{
				ListMeta: metav1.ListMeta{Continue: "nodes-page-2"},
				Items: []corev1.Node{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "node-p1"},
						Status: corev1.NodeStatus{
							Conditions: []corev1.NodeCondition{
								{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
							},
						},
					},
				},
			}, nil
		}
		return true, &corev1.NodeList{
			Items: []corev1.Node{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "node-p2"},
					Status: corev1.NodeStatus{
						Conditions: []corev1.NodeCondition{
							{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
						},
					},
				},
			},
		}, nil
	})

	deplCalls := 0
	kube.PrependReactor("list", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		deplCalls++
		if deplCalls == 1 {
			return true, &appsv1.DeploymentList{
				ListMeta: metav1.ListMeta{Continue: "depl-page-2"},
				Items: []appsv1.Deployment{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "depl-p1", Namespace: "default"},
						Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
						Status:     appsv1.DeploymentStatus{ReadyReplicas: 1, UpdatedReplicas: 1},
					},
				},
			}, nil
		}
		return true, &appsv1.DeploymentList{
			Items: []appsv1.Deployment{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "depl-p2", Namespace: "default"},
					Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
					Status:     appsv1.DeploymentStatus{ReadyReplicas: 1, UpdatedReplicas: 1},
				},
			},
		}, nil
	})

	ssCalls := 0
	kube.PrependReactor("list", "statefulsets", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		ssCalls++
		if ssCalls == 1 {
			return true, &appsv1.StatefulSetList{
				ListMeta: metav1.ListMeta{Continue: "ss-page-2"},
				Items: []appsv1.StatefulSet{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "ss-p1", Namespace: "default"},
						Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(1)},
						Status:     appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1},
					},
				},
			}, nil
		}
		return true, &appsv1.StatefulSetList{
			Items: []appsv1.StatefulSet{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "ss-p2", Namespace: "default"},
					Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(1)},
					Status:     appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1},
				},
			},
		}, nil
	})

	dsCalls := 0
	kube.PrependReactor("list", "daemonsets", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		dsCalls++
		if dsCalls == 1 {
			return true, &appsv1.DaemonSetList{
				ListMeta: metav1.ListMeta{Continue: "ds-page-2"},
				Items: []appsv1.DaemonSet{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "ds-p1", Namespace: "default"},
						Status: appsv1.DaemonSetStatus{
							DesiredNumberScheduled: 1,
							NumberReady:            1,
							UpdatedNumberScheduled: 1,
						},
					},
				},
			}, nil
		}
		return true, &appsv1.DaemonSetList{
			Items: []appsv1.DaemonSet{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "ds-p2", Namespace: "default"},
					Status: appsv1.DaemonSetStatus{
						DesiredNumberScheduled: 1,
						NumberReady:            1,
						UpdatedNumberScheduled: 1,
					},
				},
			},
		}, nil
	})

	podCalls := 0
	kube.PrependReactor("list", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		podCalls++
		if podCalls == 1 {
			return true, &corev1.PodList{
				ListMeta: metav1.ListMeta{Continue: "pods-page-2"},
				Items: []corev1.Pod{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "pod-p1", Namespace: "default"},
						Status:     corev1.PodStatus{Phase: corev1.PodRunning},
					},
				},
			}, nil
		}
		return true, &corev1.PodList{
			Items: []corev1.Pod{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "pod-p2", Namespace: "default"},
					Status:     corev1.PodStatus{Phase: corev1.PodRunning},
				},
			},
		}, nil
	})

	eventCalls := 0
	kube.PrependReactor("list", "events", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		eventCalls++
		if eventCalls == 1 {
			return true, &corev1.EventList{
				ListMeta: metav1.ListMeta{Continue: "events-page-2"},
				Items: []corev1.Event{
					{ObjectMeta: metav1.ObjectMeta{Name: "ev-p1", Namespace: "default"}, Type: "Warning"},
				},
			}, nil
		}
		return true, &corev1.EventList{
			Items: []corev1.Event{
				{ObjectMeta: metav1.ObjectMeta{Name: "ev-p2", Namespace: "default"}, Type: "Warning"},
			},
		}, nil
	})

	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	require.Equal(t, 2, overview.Nodes.TotalCount)
	require.Equal(t, 2, overview.Workloads.Deployments.TotalCount)
	require.Equal(t, 2, overview.Workloads.StatefulSets.TotalCount)
	require.Equal(t, 2, overview.Workloads.DaemonSets.TotalCount)
	require.Equal(t, 2, overview.Pods.TotalCount)
	require.Equal(t, 2, overview.Events.WarningCount)
}

func TestClusterOverview_Errors(t *testing.T) {
	tests := []struct {
		name     string
		resource string
	}{
		{"nodes_error", "nodes"},
		{"deployments_error", "deployments"},
		{"statefulsets_error", "statefulsets"},
		{"daemonsets_error", "daemonsets"},
		{"pods_error", "pods"},
		{"events_error", "events"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kube := fake.NewSimpleClientset()
			kube.PrependReactor("list", tc.resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("list " + tc.resource + " failed")
			})
			tool := k8stools.ClusterOverviewTool{}
			args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
			env, err := tool.Execute(context.Background(), args, makeDeps(kube))
			require.NoError(t, err)
			require.Equal(t, tools.OutcomeError, env.Outcome)
		})
	}
}

func TestClusterOverview_Truncation(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
				},
			},
		},
	)

	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	deps := makeDeps(kube)
	deps.Limits.MaxToolBytes = 10 // Set very low limit to trigger truncation

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "(truncated)")
}

func TestClusterOverview_ListsCapping(t *testing.T) {
	// Create 11 unhealthy nodes, 11 degraded deployments/statefulsets/daemonsets, 11 unhealthy pods
	var objects []runtime.Object

	for i := 1; i <= 11; i++ {
		objects = append(objects, &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("node-%d", i)},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeReady, Status: corev1.ConditionFalse},
				},
			},
		})
		objects = append(objects, &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("deploy-%d", i), Namespace: "default"},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(3)},
			Status:     appsv1.DeploymentStatus{ReadyReplicas: 1, UpdatedReplicas: 1},
		})
		objects = append(objects, &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("ss-%d", i), Namespace: "default"},
			Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(3)},
			Status:     appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1},
		})
		objects = append(objects, &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("ds-%d", i), Namespace: "default"},
			Status: appsv1.DaemonSetStatus{
				DesiredNumberScheduled: 3,
				NumberReady:            1,
				UpdatedNumberScheduled: 1,
			},
		})
		objects = append(objects, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("pod-%d", i), Namespace: "default"},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "c1", State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
					}},
				},
			},
		})
	}

	kube := fake.NewSimpleClientset(objects...)
	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	// Verify that counts reflect the actual total
	require.Equal(t, 11, overview.Nodes.TotalCount)
	require.Equal(t, 11, overview.Nodes.UnhealthyCount)
	// But the lists are capped at 10 items
	require.Len(t, overview.Nodes.UnhealthyNodes, 10)

	require.Equal(t, 11, overview.Workloads.Deployments.TotalCount)
	require.Equal(t, 11, overview.Workloads.Deployments.DegradedCount)
	require.Len(t, overview.Workloads.Deployments.DegradedList, 10)

	require.Equal(t, 11, overview.Workloads.StatefulSets.TotalCount)
	require.Equal(t, 11, overview.Workloads.StatefulSets.DegradedCount)
	require.Len(t, overview.Workloads.StatefulSets.DegradedList, 10)

	require.Equal(t, 11, overview.Workloads.DaemonSets.TotalCount)
	require.Equal(t, 11, overview.Workloads.DaemonSets.DegradedCount)
	require.Len(t, overview.Workloads.DaemonSets.DegradedList, 10)

	require.Equal(t, 11, overview.Pods.TotalCount)
	require.Equal(t, 11, overview.Pods.UnhealthyCount)
	require.Len(t, overview.Pods.UnhealthyList, 10)
}

func int32Ptr(i int32) *int32 {
	return &i
}

func TestClusterOverview_MaxItemsCapping(t *testing.T) {
	// Create 3 nodes, 3 deployments, 3 statefulsets, 3 daemonsets, 3 pods, 3 warning events
	kube := fake.NewSimpleClientset(
		// Nodes
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-2"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-3"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},

		// Deployments
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "deploy-1", Namespace: "default"}, Spec: appsv1.DeploymentSpec{Replicas: int32Ptr(1)}, Status: appsv1.DeploymentStatus{ReadyReplicas: 1, UpdatedReplicas: 1}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "deploy-2", Namespace: "default"}, Spec: appsv1.DeploymentSpec{Replicas: int32Ptr(1)}, Status: appsv1.DeploymentStatus{ReadyReplicas: 1, UpdatedReplicas: 1}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "deploy-3", Namespace: "default"}, Spec: appsv1.DeploymentSpec{Replicas: int32Ptr(1)}, Status: appsv1.DeploymentStatus{ReadyReplicas: 1, UpdatedReplicas: 1}},

		// StatefulSets
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "ss-1", Namespace: "default"}, Spec: appsv1.StatefulSetSpec{Replicas: int32Ptr(1)}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "ss-2", Namespace: "default"}, Spec: appsv1.StatefulSetSpec{Replicas: int32Ptr(1)}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "ss-3", Namespace: "default"}, Spec: appsv1.StatefulSetSpec{Replicas: int32Ptr(1)}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1}},

		// DaemonSets
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "ds-1", Namespace: "default"}, Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 1, NumberReady: 1, UpdatedNumberScheduled: 1}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "ds-2", Namespace: "default"}, Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 1, NumberReady: 1, UpdatedNumberScheduled: 1}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "ds-3", Namespace: "default"}, Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 1, NumberReady: 1, UpdatedNumberScheduled: 1}},

		// Pods
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-2", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-3", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},

		// Warning Events
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "event-1", Namespace: "default"}, Type: "Warning", Reason: "FailedScheduling", Message: "error 1"},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "event-2", Namespace: "default"}, Type: "Warning", Reason: "FailedScheduling", Message: "error 2"},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "event-3", Namespace: "default"}, Type: "Warning", Reason: "FailedScheduling", Message: "error 3"},
	)

	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	deps := makeDeps(kube)
	deps.Limits.MaxItems = 2 // Cap at 2 items per resource type

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, " (truncated)")

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	// Verify that each resource count is capped at 2 and Truncated is true
	require.Equal(t, 2, overview.Nodes.TotalCount)
	require.True(t, overview.Nodes.Truncated)

	require.Equal(t, 2, overview.Workloads.Deployments.TotalCount)
	require.True(t, overview.Workloads.Deployments.Truncated)

	require.Equal(t, 2, overview.Workloads.StatefulSets.TotalCount)
	require.True(t, overview.Workloads.StatefulSets.Truncated)

	require.Equal(t, 2, overview.Workloads.DaemonSets.TotalCount)
	require.True(t, overview.Workloads.DaemonSets.Truncated)

	require.Equal(t, 2, overview.Pods.TotalCount)
	require.True(t, overview.Pods.Truncated)

	require.Equal(t, 2, overview.Events.WarningCount)
	require.True(t, overview.Events.Truncated)
}

func TestClusterOverview_MaxItemsCapping_Pagination(t *testing.T) {
	kube := fake.NewSimpleClientset()

	calls := 0
	kube.PrependReactor("list", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		return true, &corev1.PodList{
			ListMeta: metav1.ListMeta{Continue: "more-pods"},
			Items: []corev1.Pod{
				{ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
				{ObjectMeta: metav1.ObjectMeta{Name: "pod-2", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
			},
		}, nil
	})

	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	deps := makeDeps(kube)
	deps.Limits.MaxItems = 1 // Cap at 1 item

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	// Since we capped at 1, total count should be 1
	require.Equal(t, 1, overview.Pods.TotalCount)
	require.True(t, overview.Pods.Truncated)
	// And calls should be exactly 1, since errLimitReached broke early and prevented page 2 from being fetched!
	require.Equal(t, 1, calls)
}

func TestClusterOverview_DynamicPageSize(t *testing.T) {
	tests := []struct {
		name             string
		maxItems         int
		expectedPageSize int64
	}{
		{
			name:             "default limit when MaxItems is <= 0",
			maxItems:         0,
			expectedPageSize: 100,
		},
		{
			name:             "small limit",
			maxItems:         5,
			expectedPageSize: 5,
		},
		{
			name:             "large limit capped at resourcePageSize",
			maxItems:         1000,
			expectedPageSize: 500,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kube := fake.NewSimpleClientset()
			var observedLimits []int64

			reactor := func(action k8stesting.Action) (bool, runtime.Object, error) {
				if listAction, ok := action.(k8stesting.ListActionImpl); ok {
					observedLimits = append(observedLimits, listAction.GetListOptions().Limit)
				} else if listActionPtr, ok := action.(*k8stesting.ListActionImpl); ok {
					observedLimits = append(observedLimits, listActionPtr.GetListOptions().Limit)
				}
				return false, nil, nil
			}
			kube.PrependReactor("list", "nodes", reactor)
			kube.PrependReactor("list", "deployments", reactor)
			kube.PrependReactor("list", "statefulsets", reactor)
			kube.PrependReactor("list", "daemonsets", reactor)
			kube.PrependReactor("list", "pods", reactor)
			kube.PrependReactor("list", "events", reactor)

			tool := k8stools.ClusterOverviewTool{}
			args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

			deps := makeDeps(kube)
			deps.Limits.MaxItems = tc.maxItems

			_, err := tool.Execute(context.Background(), args, deps)
			require.NoError(t, err)

			require.NotEmpty(t, observedLimits)
			for _, limit := range observedLimits {
				require.Equal(t, tc.expectedPageSize, limit)
			}
		})
	}
}

func TestClusterOverview_DefaultMaxItems(t *testing.T) {
	var objects []runtime.Object
	for i := 1; i <= 105; i++ {
		objects = append(objects, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("pod-%d", i), Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		})
	}

	kube := fake.NewSimpleClientset(objects...)
	tool := k8stools.ClusterOverviewTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	deps := makeDeps(kube)
	deps.Limits.MaxItems = 0 // Trigger default cap of 100

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var overview k8stools.ClusterOverview
	err = json.Unmarshal(env.Data, &overview)
	require.NoError(t, err)

	require.Equal(t, 100, overview.Pods.TotalCount)
	require.True(t, overview.Pods.Truncated)
}
