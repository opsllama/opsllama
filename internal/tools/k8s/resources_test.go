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

	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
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

// ─── helpers ─────────────────────────────────────────────────────────────────

func runListPendingPVCs(t *testing.T, kube *fake.Clientset) []map[string]any {
	t.Helper()
	tool := k8stools.ListPendingPVCsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 Pending/Lost")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	return entries
}

func verifyCheckEndpointsAllNamespaces(t *testing.T, kube *fake.Clientset) {
	t.Helper()
	tool := k8stools.CheckEndpointsTool{}
	args, failEnv := tool.Validate([]byte(`{"service":"my-svc"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "my-svc")
	require.Contains(t, env.Summary, "2 namespace(s)")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 2)
	nsSeen := map[string]bool{}
	for _, e := range entries {
		nsSeen[e["namespace"].(string)] = true
	}
	require.True(t, nsSeen["ns1"], "ns1 should be present")
	require.True(t, nsSeen["ns2"], "ns2 should be present")
}

func assertCheckEndpointsBlocked(t *testing.T, kube *fake.Clientset, inputJSON string) {
	t.Helper()
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(inputJSON))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

// ─── k8s_get_resource_quotas ─────────────────────────────────────────────────

func TestGetResourceQuotas_Empty(t *testing.T) {
	testToolEmpty(t, k8stools.GetResourceQuotasTool{}, "0 quota(s)")
}

func TestGetResourceQuotas_AllNamespaces(t *testing.T) {
	testToolAllNamespaces(t, k8stools.GetResourceQuotasTool{})
}

// runQuotaTool executes GetResourceQuotasTool against quota in namespace
// "default", asserts a single-quota OK result, and returns the envelope and the
// decoded resource entries for further per-test assertions.
func runQuotaTool(t *testing.T, quota *corev1.ResourceQuota) (tools.Envelope, []map[string]any) {
	t.Helper()
	kube := fake.NewSimpleClientset(quota)
	tool := k8stools.GetResourceQuotasTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	return env, entries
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
	env, entries := runQuotaTool(t, quota)
	require.Contains(t, env.Summary, "1 quota(s)")
	require.Equal(t, "compute-quota", entries[0]["name"])

	resources, ok := entries[0]["resources"].([]any)
	require.True(t, ok)
	found := false
	for _, r := range resources {
		rm := r.(map[string]any)
		if rm["name"] == "cpu" {
			require.Equal(t, "4", rm["hard"])
			require.Equal(t, "1", rm["used"])
			require.Equal(t, "25%", rm["pct_used"])
			found = true
		}
	}
	require.True(t, found, "cpu resource not found in quota response")
}

func TestGetResourceQuotas_SpecAndStatusMerge(t *testing.T) {
	quota := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "merged-quota", Namespace: "default"},
		Spec: corev1.ResourceQuotaSpec{
			Hard: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("6"),
				corev1.ResourceMemory: resource.MustParse("12Gi"),
			},
		},
		Status: corev1.ResourceQuotaStatus{
			Hard: corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse("6"),
			},
			Used: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("3Gi"),
				corev1.ResourcePods:   resource.MustParse("1"),
			},
		},
	}
	_, entries := runQuotaTool(t, quota)

	resources, ok := entries[0]["resources"].([]any)
	require.True(t, ok)
	require.Len(t, resources, 3)

	foundCPU := false
	foundMemory := false
	foundPods := false
	for _, r := range resources {
		rm := r.(map[string]any)
		switch rm["name"] {
		case "cpu":
			require.Equal(t, "6", rm["hard"])
			require.Equal(t, "2", rm["used"])
			require.Equal(t, "33%", rm["pct_used"])
			foundCPU = true
		case "memory":
			require.Equal(t, "12Gi", rm["hard"])
			require.Equal(t, "3Gi", rm["used"])
			require.Equal(t, "25%", rm["pct_used"])
			foundMemory = true
		case "pods":
			require.Equal(t, "0", rm["hard"])
			require.Equal(t, "1", rm["used"])
			require.Nil(t, rm["pct_used"])
			foundPods = true
		}
	}
	require.True(t, foundCPU, "cpu resource not found")
	require.True(t, foundMemory, "memory resource not found")
	require.True(t, foundPods, "pods resource not found")
}

func TestGetResourceQuotas_RBACDenied(t *testing.T) {
	testToolRBACDenied(t, k8stools.GetResourceQuotasTool{}, "resourcequotas")
}

// ─── k8s_list_pending_pvcs ───────────────────────────────────────────────────

func TestListPendingPVCs_Empty(t *testing.T) {
	testToolEmpty(t, k8stools.ListPendingPVCsTool{}, "0 Pending/Lost")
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
	entries := runListPendingPVCs(t, kube)
	require.Len(t, entries, 1)
	require.Equal(t, "pvc-pending", entries[0]["name"])
	require.Equal(t, "Pending", entries[0]["phase"])
	require.Equal(t, "5Gi", entries[0]["requested_storage"])
}

func TestListPendingPVCs_LostPhase(t *testing.T) {
	pvcLost := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "pvc-lost", Namespace: "default"},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
	}
	kube := fake.NewSimpleClientset(pvcLost)
	entries := runListPendingPVCs(t, kube)
	require.Len(t, entries, 1)
	require.Equal(t, "Lost", entries[0]["phase"])
}

func TestListPendingPVCs_AllNamespaces(t *testing.T) {
	testToolAllNamespaces(t, k8stools.ListPendingPVCsTool{})
}

func TestListPendingPVCs_RBACDenied(t *testing.T) {
	testToolRBACDenied(t, k8stools.ListPendingPVCsTool{}, "persistentvolumeclaims")
}

// ─── k8s_check_endpoints ─────────────────────────────────────────────────────

func makeEndpointSlice(sliceName, svcName, ns string, ready, notReady int) *discoveryv1.EndpointSlice {
	readyTrue := true
	readyFalse := false
	var endpoints []discoveryv1.Endpoint
	for i := 0; i < ready; i++ {
		endpoints = append(endpoints, discoveryv1.Endpoint{
			Addresses:  []string{"10.0.0.1"},
			Conditions: discoveryv1.EndpointConditions{Ready: &readyTrue},
		})
	}
	for i := 0; i < notReady; i++ {
		endpoints = append(endpoints, discoveryv1.Endpoint{
			Addresses:  []string{"10.0.0.2"},
			Conditions: discoveryv1.EndpointConditions{Ready: &readyFalse},
		})
	}
	sl := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      sliceName,
			Namespace: ns,
			Labels:    map[string]string{discoveryv1.LabelServiceName: svcName},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   endpoints,
	}
	if ready > 0 || notReady > 0 {
		proto := corev1.ProtocolTCP
		port := int32(8080)
		sl.Ports = []discoveryv1.EndpointPort{{Protocol: &proto, Port: &port}}
	}
	return sl
}

func TestCheckEndpoints_ListFiltersHealthy(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc-ok", Namespace: "default"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc-bad", Namespace: "default"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc-empty", Namespace: "default"}},
		makeEndpointSlice("svc-ok-slice", "svc-ok", "default", 2, 0),
		makeEndpointSlice("svc-bad-slice", "svc-bad", "default", 0, 1),
		makeEndpointSlice("svc-empty-slice", "svc-empty", "default", 0, 0),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 service(s) with zero ready endpoints")
	require.Contains(t, env.Summary, "out of 3 total")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 2)
}

func TestCheckEndpoints_SpecificService(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "default"}},
		makeEndpointSlice("my-svc-slice", "my-svc", "default", 3, 1),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","service":"my-svc"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "3 ready")
	require.Contains(t, env.Summary, "1 not-ready")

	var entry map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entry))
	require.InDelta(t, float64(3), entry["ready_addresses"], 0.0001)
	require.InDelta(t, float64(1), entry["not_ready_addresses"], 0.0001)
	readyIPs, ok := entry["ready_ips"].([]any)
	require.True(t, ok, "ready_ips must be present in specific-service response")
	require.Len(t, readyIPs, 3)
	notReadyIPs, ok := entry["not_ready_ips"].([]any)
	require.True(t, ok, "not_ready_ips must be present in specific-service response")
	require.Len(t, notReadyIPs, 1)
}

func TestCheckEndpoints_SpecificServiceAllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "ns1"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "ns2"}},
		makeEndpointSlice("svc-ns1-slice", "my-svc", "ns1", 2, 0),
		makeEndpointSlice("svc-ns2-slice", "my-svc", "ns2", 0, 1),
	)
	verifyCheckEndpointsAllNamespaces(t, kube)
}

func TestCheckEndpoints_SpecificServiceTruncated(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "default"}},
		makeEndpointSlice("my-svc-slice", "my-svc", "default", 3, 1),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","service":"my-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDepsWithLimit(kube, 1))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestCheckEndpoints_ServiceNotFound(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","service":"missing-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestCheckEndpoints_RBACDeniedList(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "endpointslices", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "endpointslices"}, "", errors.New("access denied"))
	})
	assertCheckEndpointsBlocked(t, kube, `{"namespace":"default"}`)
}

func TestCheckEndpoints_InvalidServiceName(t *testing.T) {
	tool := k8stools.CheckEndpointsTool{}
	_, failEnv := tool.Validate([]byte(`{"namespace":"default","service":"INVALID_SVC"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestCheckEndpoints_AllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc-a", Namespace: "ns-a"}},
		makeEndpointSlice("svc-a-slice", "svc-a", "ns-a", 0, 0),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 service(s) with zero ready endpoints")
}

// ─── metadata & validation errors ────────────────────────────────────────────

func testToolMetadata(t *testing.T, tool tools.Tool, expectedName string) {
	require.Equal(t, expectedName, tool.Name())
	require.NotEmpty(t, tool.Description())
	require.True(t, json.Valid(tool.Schema()))
}

func testToolValidationErrors(t *testing.T, tool tools.Tool) {
	t.Run("InvalidJSON", func(t *testing.T) {
		_, failEnv := tool.Validate([]byte(`{not-json`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})

	t.Run("InvalidNamespace", func(t *testing.T) {
		_, failEnv := tool.Validate([]byte(`{"namespace":"INVALID_NS"}`))
		require.NotNil(t, failEnv)
		require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	})
}

func testToolEmpty(t *testing.T, tool tools.Tool, expectedSummary string) {
	kube := fake.NewSimpleClientset()
	args, failEnv := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, expectedSummary)
}

func testToolAllNamespaces(t *testing.T, tool tools.Tool) {
	kube := fake.NewSimpleClientset()
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

func testToolRBACDenied(t *testing.T, tool tools.Tool, resource string) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: resource}, "", errors.New("access denied"))
	})
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

func testToolTruncated(t *testing.T, tool tools.Tool, seed ...runtime.Object) {
	kube := fake.NewSimpleClientset(seed...)
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDepsWithLimit(kube, 1))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestToolMetadataAndValidation(t *testing.T) {
	t.Run("GetResourceQuotas", func(t *testing.T) {
		tool := k8stools.GetResourceQuotasTool{}
		testToolMetadata(t, tool, "k8s_get_resource_quotas")
		testToolValidationErrors(t, tool)
	})
	t.Run("ListPendingPVCs", func(t *testing.T) {
		tool := k8stools.ListPendingPVCsTool{}
		testToolMetadata(t, tool, "k8s_list_pending_pvcs")
		testToolValidationErrors(t, tool)
	})
	t.Run("CheckEndpoints", func(t *testing.T) {
		tool := k8stools.CheckEndpointsTool{}
		testToolMetadata(t, tool, "k8s_check_endpoints")
		testToolValidationErrors(t, tool)
	})
}

// ─── truncation ───────────────────────────────────────────────────────────────

func makeDepsWithLimit(kube *fake.Clientset, maxBytes int) tools.Deps {
	return tools.Deps{
		Kube:   kube,
		Limits: tools.Limits{MaxToolBytes: maxBytes, MaxLogBytes: 256 * 1024, MaxItems: 100},
		Clock:  tools.RealClocker{},
	}
}

func TestGetResourceQuotas_Truncated(t *testing.T) {
	quota := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "compute-quota", Namespace: "default"},
		Status: corev1.ResourceQuotaStatus{
			Hard: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4")},
			Used: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
		},
	}
	testToolTruncated(t, k8stools.GetResourceQuotasTool{}, quota)
}

func TestListPendingPVCs_Truncated(t *testing.T) {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "pvc-pending", Namespace: "default"},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	}
	testToolTruncated(t, k8stools.ListPendingPVCsTool{}, pvc)
}

func TestCheckEndpoints_TruncatedList(t *testing.T) {
	testToolTruncated(
		t, k8stools.CheckEndpointsTool{},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc-bad", Namespace: "default"}},
		makeEndpointSlice("svc-bad-slice", "svc-bad", "default", 0, 1),
	)
}

// ─── buildReadyCounts fallback ───────────────────────────────────────────────

func TestCheckEndpoints_NoLabelFallback(t *testing.T) {
	sl := &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Name: "orphan-slice", Namespace: "default"},
		AddressType: discoveryv1.AddressTypeIPv4,
	}
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "orphan-slice", Namespace: "default"}},
		sl,
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 service(s) with zero ready endpoints")
}

// ─── RBAC denied specific service ────────────────────────────────────────────

func TestCheckEndpoints_RBACDeniedSpecificService(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "default"}},
	)
	kube.PrependReactor("list", "endpointslices", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "endpointslices"}, "", errors.New("access denied"))
	})
	assertCheckEndpointsBlocked(t, kube, `{"namespace":"default","service":"my-svc"}`)
}

func TestCheckEndpoints_ServiceExistsNoSlices(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "ghost-svc", Namespace: "default"}},
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","service":"ghost-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "ghost-svc")
	require.Contains(t, env.Summary, "0 ready")

	var entry map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entry))
	require.InDelta(t, float64(0), entry["ready_addresses"], 0.0001)
}

func TestCheckEndpoints_ListIncludesServiceWithNoSlices(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc-no-slices", Namespace: "default"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc-ok", Namespace: "default"}},
		makeEndpointSlice("svc-ok-slice", "svc-ok", "default", 1, 0),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 service(s) with zero ready endpoints")
	require.Contains(t, env.Summary, "out of 2 total")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	require.Equal(t, "svc-no-slices", entries[0]["name"])
}

func TestCheckEndpoints_RBACDeniedServiceList(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "services", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", errors.New("access denied"))
	})
	assertCheckEndpointsBlocked(t, kube, `{"namespace":"default"}`)
}

func TestCheckEndpoints_ServiceExistsNoSlicesAllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "ghost-svc", Namespace: "ns1"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "ghost-svc", Namespace: "ns2"}},
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"service":"ghost-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "ghost-svc")
	require.Contains(t, env.Summary, "2 namespace(s)")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 2)
}

func TestCheckEndpoints_ServiceNotFoundAllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"service":"missing-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestCheckEndpoints_AllNamespacesServiceListRBACDenied(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "services", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", errors.New("access denied"))
	})
	assertCheckEndpointsBlocked(t, kube, `{"service":"my-svc"}`)
}

func TestCheckEndpoints_SpecificServiceSvcGetDenied(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("get", "services", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", errors.New("access denied"))
	})
	assertCheckEndpointsBlocked(t, kube, `{"namespace":"default","service":"my-svc"}`)
}

func TestCheckEndpoints_ServiceExistsNoSlicesTruncated(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "ghost-svc", Namespace: "default"}},
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","service":"ghost-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDepsWithLimit(kube, 1))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
}

func TestCheckEndpoints_ServiceExistsNoSlicesAllNamespacesTruncated(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "ghost-svc", Namespace: "ns1"}},
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"service":"ghost-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDepsWithLimit(kube, 1))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
}

func TestCheckEndpoints_SpecificServiceAllNamespacesTruncated(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "ns1"}},
		makeEndpointSlice("svc-ns1-slice", "my-svc", "ns1", 1, 0),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"service":"my-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDepsWithLimit(kube, 1))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
}

func TestCheckEndpoints_ExternalNameExcluded(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc-normal", Namespace: "default"}},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "svc-external", Namespace: "default"},
			Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "example.com"},
		},
		makeEndpointSlice("svc-normal-slice", "svc-normal", "default", 0, 1),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "out of 1 total")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	for _, e := range entries {
		require.NotEqual(t, "svc-external", e["name"], "ExternalName service must not appear in results")
	}
}

func TestCheckEndpoints_SpecificServiceAllNamespacesExternalName(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "ext-svc", Namespace: "ns1"},
			Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "example.com"},
		},
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"service":"ext-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome, "ExternalName service in all-namespaces mode must not return NotFound")
	require.Contains(t, env.Summary, "1 namespace(s)")
	require.Contains(t, string(env.Data), "example.com", "ExternalName entry must carry external_name marker")
}

func TestCheckEndpoints_SpecificServiceExternalName(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "my-ext-svc", Namespace: "default"},
			Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "google.com"},
		},
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","service":"my-ext-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "ExternalName service pointing to google.com")
	require.Contains(t, string(env.Data), "google.com", "ExternalName entry must carry external_name marker")
}

func TestCheckEndpoints_OrphanedSliceIgnored(t *testing.T) {
	kube := fake.NewSimpleClientset(
		makeEndpointSlice("my-svc-slice", "my-svc", "default", 3, 0),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","service":"my-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestCheckEndpoints_OrphanedSliceIgnoredAllNamespaces(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "ns2"}},
		makeEndpointSlice("my-svc-slice", "my-svc", "ns1", 3, 0),
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"service":"my-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 namespace(s)")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	require.Equal(t, "ns2", entries[0]["namespace"])
}

func TestListPendingPVCs_EmptyPhaseExcluded(t *testing.T) {
	pvcEmptyPhase := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "pvc-no-phase", Namespace: "default"},
		Status:     corev1.PersistentVolumeClaimStatus{},
	}
	pvcPending := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "pvc-pending", Namespace: "default"},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	}
	kube := fake.NewSimpleClientset(pvcEmptyPhase, pvcPending)
	entries := runListPendingPVCs(t, kube)
	require.Len(t, entries, 1)
	require.Equal(t, "pvc-pending", entries[0]["name"])
}

func TestCheckEndpoints_NilReadyTreatedAsNotReady(t *testing.T) {
	nilReadySlice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "nil-ready-slice",
			Namespace: "default",
			Labels:    map[string]string{discoveryv1.LabelServiceName: "nil-svc"},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints: []discoveryv1.Endpoint{
			{Addresses: []string{"10.0.0.1"}, Conditions: discoveryv1.EndpointConditions{Ready: nil}},
		},
	}
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "nil-svc", Namespace: "default"}},
		nilReadySlice,
	)
	tool := k8stools.CheckEndpointsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","service":"nil-svc"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var entry map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entry))
	require.InDelta(t, float64(0), entry["ready_addresses"], 0.0001, "nil Ready must not be counted as ready")
	require.InDelta(t, float64(1), entry["not_ready_addresses"], 0.0001, "nil Ready must be counted as not-ready")
}

func TestCheckEndpoints_AllNamespacesServiceWithAndWithoutSlices(t *testing.T) {
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "ns1"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "my-svc", Namespace: "ns2"}},
		makeEndpointSlice("svc-ns1-slice", "my-svc", "ns1", 2, 0),
	)
	verifyCheckEndpointsAllNamespaces(t, kube)
}
