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

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/gitops"
)

var (
	ksGVR = schema.GroupVersionResource{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}
	hrGVR = schema.GroupVersionResource{Group: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases"}
)

func makeFluxKsDeps(maxItems int, objs ...runtime.Object) tools.Deps {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Kind: "KustomizationList"},
		&unstructured.UnstructuredList{},
	)
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{ksGVR: "KustomizationList"},
		objs...,
	)
	return tools.Deps{
		Dynamic: dynClient,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: maxItems},
	}
}

func makeFluxHrDeps(objs ...runtime.Object) tools.Deps {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "helm.toolkit.fluxcd.io", Version: "v2", Kind: "HelmReleaseList"},
		&unstructured.UnstructuredList{},
	)
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{hrGVR: "HelmReleaseList"},
		objs...,
	)
	return tools.Deps{
		Dynamic: dynClient,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: 100},
	}
}

func makeKustomization(ns, name string, ready bool, suspended bool, revision string) runtime.Object {
	readyStatus := "False"
	if ready {
		readyStatus = "True"
	}
	return makeUnstructured(map[string]any{
		"apiVersion": "kustomize.toolkit.fluxcd.io/v1",
		"kind":       "Kustomization",
		"metadata": map[string]any{
			"name":      name,
			"namespace": ns,
		},
		"spec": map[string]any{
			"suspend": suspended,
			"path":    "./clusters/prod",
			"sourceRef": map[string]any{
				"kind": "GitRepository",
				"name": "fleet-infra",
			},
		},
		"status": map[string]any{
			"lastAppliedRevision": revision,
			"conditions": []any{
				map[string]any{
					"type":    "Ready",
					"status":  readyStatus,
					"message": "Applied revision: " + revision,
				},
			},
		},
	})
}

func makeHelmRelease(ns, name string, ready bool, suspended bool, chart string) runtime.Object {
	readyStatus := "False"
	if ready {
		readyStatus = "True"
	}
	return makeUnstructured(map[string]any{
		"apiVersion": "helm.toolkit.fluxcd.io/v2",
		"kind":       "HelmRelease",
		"metadata": map[string]any{
			"name":      name,
			"namespace": ns,
		},
		"spec": map[string]any{
			"suspend": suspended,
			"chart": map[string]any{
				"spec": map[string]any{
					"chart": chart,
					"sourceRef": map[string]any{
						"kind": "HelmRepository",
						"name": "stable",
					},
				},
			},
		},
		"status": map[string]any{
			"lastAppliedRevision": "1.2.3",
			"conditions": []any{
				map[string]any{
					"type":    "Ready",
					"status":  readyStatus,
					"message": "Release reconciliation succeeded",
				},
			},
		},
	})
}

// --- Kustomization tests ---

func TestFluxListKustomizations_HappyPath(t *testing.T) {
	deps := makeFluxKsDeps(100,
		makeKustomization("flux-system", "infra", true, false, "main/abc123"),
		makeKustomization("flux-system", "apps", false, true, "main/def456"),
	)

	tool := gitops.FluxListKustomizationsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"flux-system"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2")

	var ks []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &ks))
	assert.Len(t, ks, 2)

	names := map[string]bool{}
	for _, k := range ks {
		names[k["name"].(string)] = true
	}
	assert.True(t, names["infra"])
	assert.True(t, names["apps"])
}

func TestFluxListKustomizations_Empty(t *testing.T) {
	deps := makeFluxKsDeps(100)

	tool := gitops.FluxListKustomizationsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "0")
}

func TestFluxListKustomizations_CRDAbsent(t *testing.T) {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Kind: "KustomizationList"},
		&unstructured.UnstructuredList{},
	)
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{ksGVR: "KustomizationList"},
	)
	dynClient.PrependReactor("list", "kustomizations", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewNotFound(schema.GroupResource{Group: "kustomize.toolkit.fluxcd.io", Resource: "kustomizations"}, "")
	})
	deps := tools.Deps{Dynamic: dynClient, Limits: tools.Limits{MaxToolBytes: 1024 * 1024}}

	tool := gitops.FluxListKustomizationsTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
	assert.Contains(t, result.Summary, "Flux Kustomization CRD not installed")
}

func TestFluxListKustomizations_SuspendedFlag(t *testing.T) {
	deps := makeFluxKsDeps(100, makeKustomization("flux-system", "paused", false, true, ""))

	tool := gitops.FluxListKustomizationsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"flux-system"}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)

	var ks []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &ks))
	require.Len(t, ks, 1)
	assert.Equal(t, true, ks[0]["suspended"])
}

// --- HelmRelease tests ---

func TestFluxListHelmReleases_HappyPath(t *testing.T) {
	deps := makeFluxHrDeps(
		makeHelmRelease("default", "nginx", true, false, "nginx"),
		makeHelmRelease("default", "cert-manager", false, false, "cert-manager"),
	)

	tool := gitops.FluxListHelmReleasesTool{}
	args, env := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2")

	var hrs []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &hrs))
	assert.Len(t, hrs, 2)
}

func TestFluxListHelmReleases_Empty(t *testing.T) {
	deps := makeFluxHrDeps()

	tool := gitops.FluxListHelmReleasesTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "0")
}

func TestFluxListHelmReleases_CRDAbsent(t *testing.T) {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "helm.toolkit.fluxcd.io", Version: "v2", Kind: "HelmReleaseList"},
		&unstructured.UnstructuredList{},
	)
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{hrGVR: "HelmReleaseList"},
	)
	dynClient.PrependReactor("list", "helmreleases", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewNotFound(schema.GroupResource{Group: "helm.toolkit.fluxcd.io", Resource: "helmreleases"}, "")
	})
	deps := tools.Deps{Dynamic: dynClient, Limits: tools.Limits{MaxToolBytes: 1024 * 1024}}

	tool := gitops.FluxListHelmReleasesTool{}
	args, _ := tool.Validate([]byte(`{}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
	assert.Contains(t, result.Summary, "Flux HelmRelease CRD not installed")
}

func TestFluxListHelmReleases_ChartField(t *testing.T) {
	deps := makeFluxHrDeps(makeHelmRelease("monitoring", "prometheus", true, false, "kube-prometheus-stack"))

	tool := gitops.FluxListHelmReleasesTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"monitoring"}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)

	var hrs []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &hrs))
	require.Len(t, hrs, 1)
	assert.Equal(t, "kube-prometheus-stack", hrs[0]["chart"])
}
