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

package gitops_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/devops-thiago/opsllama/internal/guard"
	toolspkg "github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/gitops"
)

// makeUnstructured wraps a raw object map into a runtime.Object for the fake dynamic client.
func makeUnstructured(obj map[string]any) runtime.Object {
	u := &unstructured.Unstructured{Object: obj}
	return u
}

type toolMetadata interface {
	Name() string
	Description() string
	Schema() json.RawMessage
}

func TestToolMetadata(t *testing.T) {
	subjects := []toolMetadata{
		gitops.ArgoListAppsTool{},
		gitops.ArgoGetAppTool{},
		gitops.FluxListKustomizationsTool{},
		gitops.FluxListHelmReleasesTool{},
	}

	for _, subject := range subjects {
		name := subject.Name()
		assert.NotEmpty(t, name)
		assert.NotEmpty(t, subject.Description())

		rawSchema := subject.Schema()
		assert.NotEmpty(t, rawSchema)

		var schemaObj map[string]any
		require.NoError(t, json.Unmarshal(rawSchema, &schemaObj), "tool %s schema is not valid JSON", name)
	}
}

type validator interface {
	Validate(raw json.RawMessage) (any, *toolspkg.Envelope)
}

func TestValidateInvalidJSON(t *testing.T) {
	subjects := []validator{
		gitops.ArgoListAppsTool{},
		gitops.ArgoGetAppTool{},
		gitops.FluxListKustomizationsTool{},
		gitops.FluxListHelmReleasesTool{},
	}

	for _, subject := range subjects {
		_, env := subject.Validate([]byte("not json"))
		require.NotNil(t, env)
		assert.Equal(t, toolspkg.OutcomeInvalidArgs, env.Outcome)
	}
}

func makeKustomizationWithStatus(ns, name string, statusObj map[string]any) runtime.Object {
	obj := map[string]any{
		"apiVersion": "kustomize.toolkit.fluxcd.io/v1",
		"kind":       "Kustomization",
		"metadata": map[string]any{
			"name":      name,
			"namespace": ns,
		},
		"spec": map[string]any{},
	}
	if statusObj != nil {
		obj["status"] = statusObj
	}
	return makeUnstructured(obj)
}

func makeFluxKsDepsWithLimits(maxItems int, objs ...runtime.Object) toolspkg.Deps {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Kind: "KustomizationList"},
		&unstructured.UnstructuredList{},
	)
	gvr := schema.GroupVersionResource{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{gvr: "KustomizationList"},
		objs...,
	)
	return toolspkg.Deps{
		Dynamic: dynClient,
		Limits:  toolspkg.Limits{MaxToolBytes: 1024 * 1024, MaxItems: maxItems},
	}
}

func TestReadyConditionEdgeCases(t *testing.T) {
	cases := []struct {
		name      string
		statusObj map[string]any
		wantReady string
	}{
		{
			name:      "nil status",
			statusObj: nil,
			wantReady: "",
		},
		{
			name:      "conditions wrong type",
			statusObj: map[string]any{"conditions": "not-a-slice"},
			wantReady: "",
		},
		{
			name: "no Ready type condition",
			statusObj: map[string]any{
				"conditions": []any{
					map[string]any{"type": "Reconciling", "status": "True", "message": "ok"},
				},
			},
			wantReady: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj := makeKustomizationWithStatus("flux-system", "test-ks", tc.statusObj)
			deps := makeFluxKsDepsWithLimits(100, obj)

			tool := gitops.FluxListKustomizationsTool{}
			args, env := tool.Validate([]byte(`{"namespace":"flux-system"}`))
			require.Nil(t, env)

			result, err := tool.Execute(context.Background(), args, deps)
			require.NoError(t, err)
			assert.Equal(t, toolspkg.OutcomeOK, result.Outcome)

			var ks []map[string]any
			require.NoError(t, json.Unmarshal(result.Data, &ks))
			require.Len(t, ks, 1)
			assert.Equal(t, tc.wantReady, ks[0]["ready"])
		})
	}
}

func TestConditionMessageEdgeCases(t *testing.T) {
	cases := []struct {
		name        string
		statusObj   map[string]any
		wantMessage string
	}{
		{
			name:        "nil status",
			statusObj:   nil,
			wantMessage: "",
		},
		{
			name:        "conditions wrong type",
			statusObj:   map[string]any{"conditions": "not-a-slice"},
			wantMessage: "",
		},
		{
			name: "no Ready type condition",
			statusObj: map[string]any{
				"conditions": []any{
					map[string]any{"type": "Reconciling", "status": "True", "message": "progressing"},
				},
			},
			wantMessage: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj := makeKustomizationWithStatus("flux-system", "test-ks", tc.statusObj)
			deps := makeFluxKsDepsWithLimits(100, obj)

			tool := gitops.FluxListKustomizationsTool{}
			args, env := tool.Validate([]byte(`{"namespace":"flux-system"}`))
			require.Nil(t, env)

			result, err := tool.Execute(context.Background(), args, deps)
			require.NoError(t, err)
			assert.Equal(t, toolspkg.OutcomeOK, result.Outcome)

			var ks []map[string]any
			require.NoError(t, json.Unmarshal(result.Data, &ks))
			require.Len(t, ks, 1)
			assert.Equal(t, tc.wantMessage, ks[0]["message"])
		})
	}
}

// --- strField edge cases ---

func TestStrFieldEdgeCases(t *testing.T) {
	obj := makeUnstructured(map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Application",
		"metadata":   map[string]any{"name": "app1", "namespace": "argocd"},
	})
	deps := makeArgoDeps(obj)

	tool := gitops.ArgoListAppsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"argocd"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, toolspkg.OutcomeOK, result.Outcome)

	var apps []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &apps))
	require.Len(t, apps, 1)
	assert.Equal(t, "", apps[0]["project"])
	assert.Equal(t, "", apps[0]["sync_status"])

	obj2 := makeUnstructured(map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Application",
		"metadata":   map[string]any{"name": "app2", "namespace": "argocd"},
		"spec": map[string]any{
			"project": true, // bool instead of string
		},
	})
	deps2 := makeArgoDeps(obj2)
	args2, _ := tool.Validate([]byte(`{"namespace":"argocd"}`))
	result2, err := tool.Execute(context.Background(), args2, deps2)
	require.NoError(t, err)
	assert.Equal(t, toolspkg.OutcomeOK, result2.Outcome)

	var apps2 []map[string]any
	require.NoError(t, json.Unmarshal(result2.Data, &apps2))
	require.Len(t, apps2, 1)
	assert.Equal(t, "", apps2[0]["project"])
}

// --- withKubeBreaker coverage ---

func TestWithKubeBreakerPath(t *testing.T) {
	obj := makeKustomizationWithStatus("flux-system", "ks1", map[string]any{
		"conditions": []any{
			map[string]any{"type": "Ready", "status": "True", "message": "ok"},
		},
	})

	scheme := runtime.NewScheme()
	gvr := schema.GroupVersionResource{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Kind: "KustomizationList"},
		&unstructured.UnstructuredList{},
	)
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{gvr: "KustomizationList"},
		obj,
	)

	deps := toolspkg.Deps{
		Dynamic:  dynClient,
		Limits:   toolspkg.Limits{MaxToolBytes: 1024 * 1024, MaxItems: 100},
		Breakers: guard.NewBreakers(),
	}

	tool := gitops.FluxListKustomizationsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"flux-system"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, toolspkg.OutcomeOK, result.Outcome)

	var ks []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &ks))
	assert.Len(t, ks, 1)
	assert.Equal(t, "True", ks[0]["ready"])
}
