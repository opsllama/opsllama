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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

// ─── k8s_get_resource_quotas ─────────────────────────────────────────────────

func TestGetResourceQuotas_Empty(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.GetResourceQuotasTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "0 quota(s)")
}

func TestGetResourceQuotas_AllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.GetResourceQuotasTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestGetResourceQuotas_ShowsUsage(t *testing.T) {
	quota := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "compute-quota", Namespace: "default"},
		Status: corev1.ResourceQuotaStatus{
			Hard: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
				corev1.ResourcePods:   resource.MustParse("10"),
			},
			Used: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1"),
				corev1.ResourceMemory: resource.MustParse("2Gi"),
				corev1.ResourcePods:   resource.MustParse("3"),
			},
		},
	}
	kube := fake.NewSimpleClientset(quota)
	tool := k8stools.GetResourceQuotasTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 quota(s)")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	assert.Equal(t, "compute-quota", entries[0]["name"])

	resources, ok := entries[0]["resources"].([]any)
	require.True(t, ok)
	// Find the CPU resource entry and verify percentage is present.
	found := false
	for _, r := range resources {
		rm := r.(map[string]any)
		if rm["name"] == "cpu" {
			assert.Equal(t, "4", rm["hard"])
			assert.Equal(t, "1", rm["used"])
			assert.Equal(t, "25%", rm["pct_used"])
			found = true
		}
	}
	assert.True(t, found, "cpu resource not found in quota response")
}

func TestGetResourceQuotas_RBACDenied(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "resourcequotas", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "resourcequotas"}, "", errors.New("access denied"))
	})
	tool := k8stools.GetResourceQuotasTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

func TestGetResourceQuotas_InvalidNamespace(t *testing.T) {
	tool := k8stools.GetResourceQuotasTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"INVALID_NS"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── k8s_list_pending_pvcs ───────────────────────────────────────────────────

func TestListPendingPVCs_Empty(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.ListPendingPVCsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "0 non-Bound")
}

func TestListPendingPVCs_SkipsBoundPVCs(t *testing.T) {
	sc := "gp3"
	pvcBound := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "pvc-bound", Namespace: "default"},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &sc,
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	pvcPending := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "pvc-pending", Namespace: "default"},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &sc,
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	}
	kube := fake.NewSimpleClientset(pvcBound, pvcPending)
	tool := k8stools.ListPendingPVCsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 non-Bound")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	assert.Equal(t, "pvc-pending", entries[0]["name"])
	assert.Equal(t, "Pending", entries[0]["phase"])
	assert.Equal(t, "5Gi", entries[0]["requested_storage"])
}

func TestListPendingPVCs_LostPhase(t *testing.T) {
	pvcLost := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "pvc-lost", Namespace: "default"},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
	}
	kube := fake.NewSimpleClientset(pvcLost)
	tool := k8stools.ListPendingPVCsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 non-Bound")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	assert.Equal(t, "Lost", entries[0]["phase"])
}

func TestListPendingPVCs_AllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.ListPendingPVCsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestListPendingPVCs_RBACDenied(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "persistentvolumeclaims", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "persistentvolumeclaims"}, "", errors.New("access denied"))
	})
	tool := k8stools.ListPendingPVCsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

// ─── k8s_check_endpoints ─────────────────────────────────────────────────────

func makeEndpoints(name, ns string, ready, notReady int) *corev1.Endpoints {
	readyAddrs := make([]corev1.EndpointAddress, ready)
	for i := range readyAddrs {
		readyAddrs[i] = corev1.EndpointAddress{IP: "10.0.0.1"}
	}
	notReadyAddrs := make([]corev1.EndpointAddress, notReady)
	for i := range notReadyAddrs {
		notReadyAddrs[i] = corev1.EndpointAddress{IP: "10.0.0.2"}
	}
	ep := &corev1.Endpoints{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
	}
	if ready > 0 || notReady > 0 {
		ep.Subsets = []corev1.EndpointSubset{{
			Addresses:         readyAddrs,
			NotReadyAddresses: notReadyAddrs,
			Ports:             []corev1.EndpointPort{{Protocol: corev1.ProtocolTCP, Port: 8080}},
		}}
	}
	return ep
}

func TestCheckEndpoints_ListFiltersHealthy(t *testing.T) {
	kube := fake.NewSimpleClientset(
		makeEndpoints("svc-ok", "default", 2, 0),
		makeEndpoints("svc-bad", "default", 0, 1),
		makeEndpoints("svc-empty", "default", 0, 0),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	// svc-ok has ready endpoints — excluded. svc-bad and svc-empty have zero ready — included.
	assert.Contains(t, env.Summary, "2 service(s) with zero ready endpoints")
	assert.Contains(t, env.Summary, "out of 3 total")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	assert.Len(t, entries, 2)
}

func TestCheckEndpoints_SpecificService(t *testing.T) {
	kube := fake.NewSimpleClientset(makeEndpoints("my-svc", "default", 3, 1))
	tool := k8stools.CheckEndpointsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","service":"my-svc"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "3 ready")
	assert.Contains(t, env.Summary, "1 not-ready")

	var entry map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entry))
	assert.Equal(t, float64(3), entry["ready_addresses"])
	assert.Equal(t, float64(1), entry["not_ready_addresses"])
}

func TestCheckEndpoints_ServiceNotFound(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","service":"missing-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestCheckEndpoints_RBACDeniedList(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "endpoints", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "endpoints"}, "", errors.New("access denied"))
	})
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

func TestCheckEndpoints_InvalidServiceName(t *testing.T) {
	tool := k8stools.CheckEndpointsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","service":"INVALID_SVC"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestCheckEndpoints_AllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset(makeEndpoints("svc-a", "ns-a", 0, 0))
	tool := k8stools.CheckEndpointsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "1 service(s) with zero ready endpoints")
}
