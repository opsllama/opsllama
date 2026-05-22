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

	"github.com/devops-thiago/opsllama/internal/guard"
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

func TestListNodeClaims_ValidateNodePoolUpperCase(t *testing.T) {
	tool := karpenter.ListNodeClaimsTool{}
	_, env := tool.Validate([]byte(`{"node_pool":"MyPool"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "node_pool")
}

func TestListNodeClaims_ValidateNodePoolTooLong(t *testing.T) {
	tool := karpenter.ListNodeClaimsTool{}
	// 64 lowercase letters — valid DNS chars but over the 63-char schema limit
	name64 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	_, env := tool.Validate([]byte(`{"node_pool":"` + name64 + `"}`))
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

// ── karpenter_list_nodepools additional coverage ──────────────────────────────

func TestListNodePools_DefaultMaxItems(t *testing.T) {
	deps := makeDeps(npGVR, "NodePoolList", 0, makeNodePool("default", true))
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestListNodePools_ByteTruncated(t *testing.T) {
	deps := makeDeps(npGVR, "NodePoolList", 100, makeNodePool("default", true))
	deps.Limits.MaxToolBytes = 1
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
	assert.Contains(t, result.Summary, "truncated")
}

func TestListNodePools_Forbidden(t *testing.T) {
	deps := makeNodePoolDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, &k8serrors.StatusError{
			ErrStatus: metav1.Status{
				Status: metav1.StatusFailure,
				Code:   http.StatusForbidden,
				Reason: metav1.StatusReasonForbidden,
			},
		}
	})
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, result.Outcome)
}

func TestListNodePools_ContextCanceled(t *testing.T) {
	deps := makeNodePoolDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	_, err := tool.Execute(context.Background(), args, deps)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestListNodePools_WithBreaker(t *testing.T) {
	deps := makeNodePoolDeps(makeNodePool("default", true))
	deps.Breakers = guard.NewBreakers()
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestListNodePools_BreakerOpen(t *testing.T) {
	deps := makeNodePoolDeps(makeNodePool("default", true))
	deps.Breakers = guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _ = deps.Breakers.Kubernetes.Execute(func() (any, error) { return nil, assert.AnError })
	}
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBreakerOpen, result.Outcome)
}

func TestListNodePools_ResourcesInStatus(t *testing.T) {
	np := makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodePool",
		"metadata":   map[string]any{"name": "with-resources"},
		"spec": map[string]any{
			"limits": map[string]any{"cpu": "1000"},
		},
		"status": map[string]any{
			"resources": map[string]any{
				"cpu":    "450",
				"memory": "800Gi",
			},
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "True", "message": ""},
			},
		},
	})
	deps := makeNodePoolDeps(np)
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	require.Len(t, pools, 1)
	assert.NotNil(t, pools[0]["resources"])
}

func TestListNodePools_ItemTruncated(t *testing.T) {
	np1 := makeNodePool("pool-1", true)
	np2 := makeNodePool("pool-2", true)
	deps := makeDeps(npGVR, "NodePoolList", 1)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		out := &unstructured.UnstructuredList{}
		out.Items = []unstructured.Unstructured{
			*np1.(*unstructured.Unstructured),
			*np2.(*unstructured.Unstructured),
		}
		out.SetContinue("page2")
		return true, out, nil
	})
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
}

func TestListNodePools_ItemTruncatedExactPage(t *testing.T) {
	np1 := makeNodePool("pool-1", true)
	deps := makeDeps(npGVR, "NodePoolList", 1)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		out := &unstructured.UnstructuredList{}
		out.Items = []unstructured.Unstructured{*np1.(*unstructured.Unstructured)}
		out.SetContinue("page2")
		return true, out, nil
	})
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
}

func TestListNodePools_MinimalSpec(t *testing.T) {
	np := makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodePool",
		"metadata":   map[string]any{"name": "minimal"},
	})
	deps := makeNodePoolDeps(np)
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	require.Len(t, pools, 1)
	assert.Nil(t, pools[0]["requirements"])
}

func TestListNodePools_TemplateNoSpec(t *testing.T) {
	np := makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodePool",
		"metadata":   map[string]any{"name": "no-tmpl-spec"},
		"spec": map[string]any{
			"template": map[string]any{},
		},
		"status": map[string]any{},
	})
	deps := makeNodePoolDeps(np)
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	require.Len(t, pools, 1)
	assert.Nil(t, pools[0]["requirements"])
}

func TestListNodePools_RequirementsNotSlice(t *testing.T) {
	np := makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodePool",
		"metadata":   map[string]any{"name": "req-not-slice"},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"requirements": "not-a-slice",
				},
			},
		},
		"status": map[string]any{},
	})
	deps := makeNodePoolDeps(np)
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	require.Len(t, pools, 1)
	assert.Nil(t, pools[0]["requirements"])
}

func TestListNodePools_NonSliceConditions(t *testing.T) {
	np := makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodePool",
		"metadata":   map[string]any{"name": "bad-conds"},
		"spec":       map[string]any{},
		"status": map[string]any{
			"conditions": "not-a-slice",
		},
	})
	deps := makeNodePoolDeps(np)
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestListNodePools_WeightAsFloat(t *testing.T) {
	np := makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodePool",
		"metadata":   map[string]any{"name": "float-weight"},
		"spec":       map[string]any{"weight": float64(20)},
		"status":     map[string]any{},
	})
	deps := makeNodePoolDeps(np)
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	require.Len(t, pools, 1)
	assert.EqualValues(t, 20, pools[0]["weight"])
}

func TestListNodePools_WeightAsInt(t *testing.T) {
	deps := makeDeps(npGVR, "NodePoolList", 100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		out := &unstructured.UnstructuredList{}
		out.Items = []unstructured.Unstructured{
			{Object: map[string]any{
				"apiVersion": "karpenter.sh/v1",
				"kind":       "NodePool",
				"metadata":   map[string]any{"name": "int-weight"},
				"spec":       map[string]any{"weight": 15},
				"status":     map[string]any{},
			}},
		}
		return true, out, nil
	})
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	require.Len(t, pools, 1)
	assert.EqualValues(t, 15, pools[0]["weight"])
}

func TestListNodePools_WeightUnsupportedType(t *testing.T) {
	deps := makeDeps(npGVR, "NodePoolList", 100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		out := &unstructured.UnstructuredList{}
		out.Items = []unstructured.Unstructured{
			{Object: map[string]any{
				"apiVersion": "karpenter.sh/v1",
				"kind":       "NodePool",
				"metadata":   map[string]any{"name": "str-weight"},
				"spec":       map[string]any{"weight": "heavy"},
				"status":     map[string]any{},
			}},
		}
		return true, out, nil
	})
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestListNodePools_MultiPage(t *testing.T) {
	deps := makeDeps(npGVR, "NodePoolList", 10)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	callNum := 0
	dc.PrependReactor("list", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		callNum++
		out := &unstructured.UnstructuredList{}
		if callNum == 1 {
			out.Items = []unstructured.Unstructured{
				*makeNodePool("pool-page1", true).(*unstructured.Unstructured),
			}
			out.SetContinue("page2")
		} else {
			out.Items = []unstructured.Unstructured{
				*makeNodePool("pool-page2", false).(*unstructured.Unstructured),
			}
		}
		return true, out, nil
	})
	tool := karpenter.ListNodePoolsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	var pools []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &pools))
	assert.Len(t, pools, 2)
}

// ── karpenter_list_nodeclaims additional coverage ─────────────────────────────

func TestListNodeClaims_ContextCanceled(t *testing.T) {
	deps := makeNodeClaimDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodeclaims", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	tool := karpenter.ListNodeClaimsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	_, err := tool.Execute(context.Background(), args, deps)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestListNodeClaims_ItemTruncated(t *testing.T) {
	nc1 := makeNodeClaim("nc-1", "default", "Bound", "node-1", false)
	nc2 := makeNodeClaim("nc-2", "default", "Bound", "node-2", false)
	deps := makeDeps(ncGVR, "NodeClaimList", 1)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "nodeclaims", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		out := &unstructured.UnstructuredList{}
		out.Items = []unstructured.Unstructured{
			*nc1.(*unstructured.Unstructured),
			*nc2.(*unstructured.Unstructured),
		}
		out.SetContinue("page2")
		return true, out, nil
	})
	tool := karpenter.ListNodeClaimsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
}

func TestListNodeClaims_NilStatus(t *testing.T) {
	nc := makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodeClaim",
		"metadata":   map[string]any{"name": "nc-minimal"},
	})
	deps := makeNodeClaimDeps(nc)
	tool := karpenter.ListNodeClaimsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	var claims []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &claims))
	require.Len(t, claims, 1)
	assert.Equal(t, "", claims[0]["phase"])
}

func TestListNodeClaims_MultiPage(t *testing.T) {
	deps := makeDeps(ncGVR, "NodeClaimList", 10)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	callNum := 0
	dc.PrependReactor("list", "nodeclaims", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		callNum++
		out := &unstructured.UnstructuredList{}
		if callNum == 1 {
			out.Items = []unstructured.Unstructured{
				*makeNodeClaim("nc-page1", "default", "Bound", "node-1", false).(*unstructured.Unstructured),
			}
			out.SetContinue("page2")
		} else {
			out.Items = []unstructured.Unstructured{
				*makeNodeClaim("nc-page2", "default", "Bound", "node-2", false).(*unstructured.Unstructured),
			}
		}
		return true, out, nil
	})
	tool := karpenter.ListNodeClaimsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	var claims []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &claims))
	assert.Len(t, claims, 2)
}

func TestListNodeClaims_NonMapConditionEntry(t *testing.T) {
	nc := makeUnstructured(map[string]any{
		"apiVersion": "karpenter.sh/v1",
		"kind":       "NodeClaim",
		"metadata":   map[string]any{"name": "nc-bad-cond"},
		"status": map[string]any{
			"phase":    "Pending",
			"nodeName": "",
			"conditions": []any{
				"not-a-map",
				map[string]any{"type": "Ready", "status": "True"},
			},
		},
	})
	deps := makeNodeClaimDeps(nc)
	tool := karpenter.ListNodeClaimsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
}

// ── karpenter_get_nodepool additional coverage ────────────────────────────────

func TestGetNodePool_ContextCanceled(t *testing.T) {
	deps := makeNodePoolDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	tool := karpenter.GetNodePoolTool{}
	args, _ := tool.Validate([]byte(`{"name":"default"}`))
	_, err := tool.Execute(context.Background(), args, deps)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestGetNodePool_BreakerOpen(t *testing.T) {
	deps := makeNodePoolDeps(makeNodePool("default", true))
	deps.Breakers = guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _ = deps.Breakers.Kubernetes.Execute(func() (any, error) { return nil, assert.AnError })
	}
	tool := karpenter.GetNodePoolTool{}
	args, _ := tool.Validate([]byte(`{"name":"default"}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBreakerOpen, result.Outcome)
}

func TestGetNodePool_ByteTruncated(t *testing.T) {
	deps := makeNodePoolDeps(makeNodePool("default", true))
	deps.Limits.MaxToolBytes = 1
	tool := karpenter.GetNodePoolTool{}
	args, _ := tool.Validate([]byte(`{"name":"default"}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
	assert.Contains(t, result.Summary, "truncated")
}

func TestGetNodePool_MarshalError(t *testing.T) {
	deps := makeDeps(npGVR, "NodePoolList", 100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", "nodepools", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		u := &unstructured.Unstructured{}
		u.SetName("default")
		u.Object["spec"] = make(chan int)
		return true, u, nil
	})
	tool := karpenter.GetNodePoolTool{}
	args, _ := tool.Validate([]byte(`{"name":"default"}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, result.Outcome)
	assert.Contains(t, result.Summary, "failed to marshal")
}
