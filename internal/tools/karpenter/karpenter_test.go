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

package karpenter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/karpenter"
)

var (
	npGVR = schema.GroupVersionResource{Group: "karpenter.sh", Version: "v1", Resource: "nodepools"}
	ncGVR = schema.GroupVersionResource{Group: "karpenter.sh", Version: "v1", Resource: "nodeclaims"}
)

// ── helpers ───────────────────────────────────────────────────────────────────

func makeUnstructured(obj map[string]any) runtime.Object {
	return &unstructured.Unstructured{Object: obj}
}

func makeDeps(gvr schema.GroupVersionResource, listKind string, maxItems int, objs ...runtime.Object) tools.Deps {
	s := runtime.NewScheme()
	s.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: gvr.Group, Version: gvr.Version, Kind: listKind},
		&unstructured.UnstructuredList{},
	)
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(s,
		map[schema.GroupVersionResource]string{gvr: listKind},
		objs...,
	)
	return tools.Deps{
		Dynamic: dc,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: maxItems},
	}
}

func makeCRDAbsentDeps(gvr schema.GroupVersionResource, listKind, resource string) tools.Deps {
	deps := makeDeps(gvr, listKind, 100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, serverNotFoundErr()
	})
	return deps
}

func makeCRDAbsentGetDeps(gvr schema.GroupVersionResource, listKind, resource string) tools.Deps {
	deps := makeDeps(gvr, listKind, 100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, serverNotFoundErr()
	})
	return deps
}

func serverNotFoundErr() error {
	return &k8serrors.StatusError{
		ErrStatus: metav1.Status{
			Status:  metav1.StatusFailure,
			Code:    http.StatusNotFound,
			Reason:  metav1.StatusReasonNotFound,
			Message: "the server could not find the requested resource",
		},
	}
}

func makeNodePool(name string, ready bool) runtime.Object {
	readyStatus := "False"
	if ready {
		readyStatus = "True"
	}
	return makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodePool",
		"metadata": map[string]any{
			"name": name,
		},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"requirements": []any{
						map[string]any{
							"key":      "karpenter.sh/capacity-type",
							"operator": "In",
							"values":   []any{"spot", "on-demand"},
						},
					},
				},
			},
			"limits": map[string]any{
				"cpu":    "1000",
				"memory": "1000Gi",
			},
			"weight": int64(10),
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":    "Ready",
					"status":  readyStatus,
					"message": "",
				},
			},
		},
	})
}

func makeNodeClaim(name, nodePool, phase, nodeName string, launchFailed bool) runtime.Object {
	launchStatus := "True"
	launchMsg := ""
	if launchFailed {
		launchStatus = "False"
		launchMsg = "InsufficientInstanceCapacity: no capacity for m5.large in us-east-1a"
	}
	lbls := map[string]any{}
	if nodePool != "" {
		lbls["karpenter.sh/nodepool"] = nodePool
	}
	return makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodeClaim",
		"metadata": map[string]any{
			"name":   name,
			"labels": lbls,
		},
		"status": map[string]any{
			"phase":    phase,
			"nodeName": nodeName,
			"conditions": []any{
				map[string]any{
					"type":    "Launched",
					"status":  launchStatus,
					"message": launchMsg,
				},
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
			},
		},
	})
}

func makeNodePoolDeps(objs ...runtime.Object) tools.Deps {
	return makeDeps(npGVR, "NodePoolList", 100, objs...)
}

func makeNodeClaimDeps(objs ...runtime.Object) tools.Deps {
	return makeDeps(ncGVR, "NodeClaimList", 100, objs...)
}

// makeNodeClaimDepsFiltered returns Deps whose list reactor honours the label
// selector so tests can assert that the node_pool filter actually filters.
func makeNodeClaimDepsFiltered(objs ...runtime.Object) (tools.Deps, []*unstructured.Unstructured) {
	us := make([]*unstructured.Unstructured, len(objs))
	for i, o := range objs {
		us[i] = o.(*unstructured.Unstructured)
	}
	deps := makeNodeClaimDeps(objs...)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodeclaims", func(a k8stesting.Action) (bool, runtime.Object, error) {
		sel := a.(k8stesting.ListAction).GetListRestrictions().Labels
		out := &unstructured.UnstructuredList{}
		for _, u := range us {
			if sel == nil || sel.Matches(labels.Set(u.GetLabels())) {
				out.Items = append(out.Items, *u)
			}
		}
		return true, out, nil
	})
	return deps, us
}

// ── karpenter_list_nodepools tests ────────────────────────────────────────────

func TestListNodePools_HappyPath(t *testing.T) {
	deps := makeNodePoolDeps(
		makeNodePool("default", true),
		makeNodePool("spot-only", false),
	)

	tool := karpenter.ListNodePoolsTool{}
	args, env := tool.Validate([]byte(`{}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2")

	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	assert.Len(t, pools, 2)
}

func TestListNodePools_Empty(t *testing.T) {
	deps := makeNodePoolDeps()

	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "0")
}

func TestListNodePools_CRDAbsent(t *testing.T) {
	deps := makeCRDAbsentDeps(npGVR, "NodePoolList", "nodepools")

	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
	assert.Contains(t, result.Summary, "Karpenter NodePool CRD not installed")
}

func TestListNodePools_ReadyStatusInResult(t *testing.T) {
	deps := makeNodePoolDeps(makeNodePool("default", true))

	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	require.Len(t, pools, 1)
	assert.Equal(t, "default", pools[0]["name"])
	assert.Equal(t, "True", pools[0]["ready_status"])
}

func TestListNodePools_RequirementsInResult(t *testing.T) {
	deps := makeNodePoolDeps(makeNodePool("default", true))

	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	require.Len(t, pools, 1)
	reqs, ok := pools[0]["requirements"].([]any)
	require.True(t, ok, "requirements should be a slice")
	assert.NotEmpty(t, reqs)
}

func TestListNodePools_ValidateInvalidJSON(t *testing.T) {
	tool := karpenter.ListNodePoolsTool{}
	_, env := tool.Validate([]byte("not json"))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ── karpenter_list_nodeclaims tests ───────────────────────────────────────────

func TestListNodeClaims_HappyPath(t *testing.T) {
	deps := makeNodeClaimDeps(
		makeNodeClaim("nc-1", "default", "Bound", "node-1", false),
		makeNodeClaim("nc-2", "default", "Pending", "", false),
	)

	tool := karpenter.ListNodeClaimsTool{}
	args, env := tool.Validate([]byte(`{}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2")

	var claims []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &claims))
	assert.Len(t, claims, 2)
}

func TestListNodeClaims_Empty(t *testing.T) {
	deps := makeNodeClaimDeps()

	tool := karpenter.ListNodeClaimsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "0")
}

func TestListNodeClaims_CRDAbsent(t *testing.T) {
	deps := makeCRDAbsentDeps(ncGVR, "NodeClaimList", "nodeclaims")

	tool := karpenter.ListNodeClaimsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
	assert.Contains(t, result.Summary, "Karpenter NodeClaim CRD not installed")
}

func TestListNodeClaims_LaunchFailureInResult(t *testing.T) {
	deps := makeNodeClaimDeps(makeNodeClaim("nc-failed", "default", "Pending", "", true))

	tool := karpenter.ListNodeClaimsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	var claims []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &claims))
	require.Len(t, claims, 1)
	assert.Equal(t, "False", claims[0]["launch_status"])
	assert.Contains(t, claims[0]["launch_message"], "InsufficientInstanceCapacity")
}

func TestListNodeClaims_NodePoolFilter(t *testing.T) {
	ncMatch := makeNodeClaim("nc-match", "default", "Bound", "node-1", false)
	ncOther := makeNodeClaim("nc-other", "other-pool", "Bound", "node-2", false)

	deps, _ := makeNodeClaimDepsFiltered(ncMatch, ncOther)

	tool := karpenter.ListNodeClaimsTool{}
	args, env := tool.Validate([]byte(`{"node_pool":"default"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)

	var claims []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &claims))
	require.Len(t, claims, 1)
	assert.Equal(t, "nc-match", claims[0]["name"])
}

func TestListNodeClaims_ValidateInvalidJSON(t *testing.T) {
	tool := karpenter.ListNodeClaimsTool{}
	_, env := tool.Validate([]byte("not json"))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestListNodeClaims_ValidateInvalidNodePool(t *testing.T) {
	tool := karpenter.ListNodeClaimsTool{}
	_, env := tool.Validate([]byte(`{"node_pool":"INVALID POOL!"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "node_pool")
}

// ── karpenter_get_nodepool tests ──────────────────────────────────────────────

func TestGetNodePool_HappyPath(t *testing.T) {
	deps := makeNodePoolDeps(makeNodePool("default", true))

	tool := karpenter.GetNodePoolTool{}
	args, env := tool.Validate([]byte(`{"name":"default"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "default")
}

func TestGetNodePool_NotFound(t *testing.T) {
	deps := makeNodePoolDeps()

	tool := karpenter.GetNodePoolTool{}
	args, env := tool.Validate([]byte(`{"name":"missing"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestGetNodePool_CRDAbsent(t *testing.T) {
	deps := makeCRDAbsentGetDeps(npGVR, "NodePoolList", "nodepools")

	tool := karpenter.GetNodePoolTool{}
	args, _ := tool.Validate([]byte(`{"name":"default"}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
	assert.Contains(t, result.Summary, "Karpenter NodePool CRD not installed")
}

func TestGetNodePool_ValidateRequiresName(t *testing.T) {
	tool := karpenter.GetNodePoolTool{}

	_, env := tool.Validate([]byte(`{}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	_, env = tool.Validate([]byte(`{"name":""}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetNodePool_ValidateInvalidDNSName(t *testing.T) {
	tool := karpenter.GetNodePoolTool{}
	_, env := tool.Validate([]byte(`{"name":"INVALID_NAME!"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "RFC 1123")
}

func TestGetNodePool_ValidateInvalidJSON(t *testing.T) {
	tool := karpenter.GetNodePoolTool{}
	_, env := tool.Validate([]byte("not json"))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ── metadata tests ────────────────────────────────────────────────────────────

type toolMetadata interface {
	Name() string
	Description() string
	Schema() json.RawMessage
}

func TestToolMetadata(t *testing.T) {
	subjects := []toolMetadata{
		karpenter.ListNodePoolsTool{},
		karpenter.ListNodeClaimsTool{},
		karpenter.GetNodePoolTool{},
	}
	for _, s := range subjects {
		name := s.Name()
		assert.NotEmpty(t, name)
		assert.NotEmpty(t, s.Description())
		raw := s.Schema()
		assert.NotEmpty(t, raw)
		var schemaObj map[string]any
		require.NoError(t, json.Unmarshal(raw, &schemaObj), "tool %s schema must be valid JSON", name)
	}
}
