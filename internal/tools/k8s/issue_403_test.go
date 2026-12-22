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
	"testing"

	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	k8stools "github.com/opsllama/opsllama/internal/tools/k8s"
)

func TestListWarningEvents_LimitsFetched(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	var limitAsserted int64
	kube.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		limitAsserted = la.ListOptions.Limit
		return true, &corev1.EventList{}, nil
	})

	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":75}`))
	_, err := tool.Execute(context.Background(), args, makeFullDeps(kube))
	require.NoError(t, err)
	require.Equal(t, int64(75), limitAsserted)
}

func TestTopPods_LimitsFetched(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	var limitAsserted int64
	mfake.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		limitAsserted = la.ListOptions.Limit
		return true, &metricsv1beta1.PodMetricsList{}, nil
	})

	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":120}`))
	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, int64(120), limitAsserted)
}

func TestTopNodes_LimitsFetched(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	var limitAsserted int64
	mfake.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		limitAsserted = la.ListOptions.Limit
		return true, &metricsv1beta1.NodeMetricsList{}, nil
	})

	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)
	// makeFullDeps sets MaxItems to 100
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, int64(100), limitAsserted)
}

func TestListNodes_EarlyExitAndTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	var listCalls int
	kube.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		listCalls++
		if listCalls == 1 {
			require.Equal(t, int64(2), la.ListOptions.Limit)
			return true, &corev1.NodeList{
				ListMeta: metav1.ListMeta{Continue: "next-page-token"},
				Items: []corev1.Node{
					{ObjectMeta: metav1.ObjectMeta{Name: "n1"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "n2"}},
				},
			}, nil
		}
		t.Fatal("should not call list nodes again after limit is reached")
		return true, nil, nil
	})

	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	deps := makeFullDeps(kube)
	deps.Limits.MaxItems = 2
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "(truncated)")
	require.Equal(t, 1, listCalls)
}

func TestGetResourceQuotas_EarlyExitAndTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	var listCalls int
	kube.PrependReactor("list", "resourcequotas", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		listCalls++
		if listCalls == 1 {
			require.Equal(t, int64(2), la.ListOptions.Limit)
			return true, &corev1.ResourceQuotaList{
				ListMeta: metav1.ListMeta{Continue: "next-page"},
				Items: []corev1.ResourceQuota{
					{ObjectMeta: metav1.ObjectMeta{Name: "q1", Namespace: "default"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "q2", Namespace: "default"}},
				},
			}, nil
		}
		t.Fatal("should not call list resourcequotas again after limit is reached")
		return true, nil, nil
	})

	tool := k8stools.GetResourceQuotasTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	deps := makeFullDeps(kube)
	deps.Limits.MaxItems = 2
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "(truncated)")
	require.Equal(t, 1, listCalls)
}

func TestListPendingPVCs_EarlyExitAndTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	var listCalls int
	kube.PrependReactor("list", "persistentvolumeclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		listCalls++
		if listCalls == 1 {
			require.Equal(t, int64(2), la.ListOptions.Limit)
			return true, &corev1.PersistentVolumeClaimList{
				ListMeta: metav1.ListMeta{Continue: "next-page"},
				Items: []corev1.PersistentVolumeClaim{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "pvc1", Namespace: "default"},
						Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
					},
					{
						ObjectMeta: metav1.ObjectMeta{Name: "pvc2", Namespace: "default"},
						Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
					},
				},
			}, nil
		}
		t.Fatal("should not call list persistentvolumeclaims again after limit is reached")
		return true, nil, nil
	})

	tool := k8stools.ListPendingPVCsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	deps := makeFullDeps(kube)
	deps.Limits.MaxItems = 2
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "(truncated)")
	require.Equal(t, 1, listCalls)
}

func TestTopNodes_EarlyExit(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()

	node1 := metricsv1beta1.NodeMetrics{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}}
	node2 := metricsv1beta1.NodeMetrics{ObjectMeta: metav1.ObjectMeta{Name: "node-2"}}
	mfake.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, &metricsv1beta1.NodeMetricsList{
			Items: []metricsv1beta1.NodeMetrics{node1, node2},
		}, nil
	})

	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)
	deps.Limits.MaxItems = 1
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Equal(t, "1 node metric(s) (truncated)", env.Summary)
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
}

func TestListNodes_PageSizeCapped(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	var pageSizeAsserted int64
	kube.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		pageSizeAsserted = la.ListOptions.Limit
		return true, &corev1.NodeList{}, nil
	})

	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	deps := makeFullDeps(kube)
	deps.Limits.MaxItems = 600 // Limit > nodePageSize (500)
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, int64(500), pageSizeAsserted)
}

func TestGetResourceQuotas_PageSizeCapped(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	var pageSizeAsserted int64
	kube.PrependReactor("list", "resourcequotas", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		pageSizeAsserted = la.ListOptions.Limit
		return true, &corev1.ResourceQuotaList{}, nil
	})

	tool := k8stools.GetResourceQuotasTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	deps := makeFullDeps(kube)
	deps.Limits.MaxItems = 600 // Limit > resourcePageSize (500)
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, int64(500), pageSizeAsserted)
}

func TestListPendingPVCs_PageSizeCapped(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	var pageSizeAsserted int64
	kube.PrependReactor("list", "persistentvolumeclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		pageSizeAsserted = la.ListOptions.Limit
		return true, &corev1.PersistentVolumeClaimList{}, nil
	})

	tool := k8stools.ListPendingPVCsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	deps := makeFullDeps(kube)
	deps.Limits.MaxItems = 600 // Limit > resourcePageSize (500)
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, int64(500), pageSizeAsserted)
}
