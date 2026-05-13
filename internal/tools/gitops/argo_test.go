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
	k8stesting "k8s.io/client-go/testing"

	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/gitops"
)

var argoGVR = schema.GroupVersionResource{Group: "argoproj.io", Version: "v1alpha1", Resource: "applications"}

// makeArgoDeps builds a Deps with a fake dynamic client pre-loaded with the given objects.
func makeArgoDeps(objs ...runtime.Object) tools.Deps {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "argoproj.io", Version: "v1alpha1", Kind: "ApplicationList"},
		&unstructured.UnstructuredList{},
	)
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{argoGVR: "ApplicationList"},
		objs...,
	)
	return tools.Deps{
		Dynamic: dynClient,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: 100},
	}
}

func makeArgoApp(ns, name, project, syncStatus, healthStatus string) runtime.Object {
	return makeUnstructured(map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Application",
		"metadata": map[string]any{
			"name":      name,
			"namespace": ns,
		},
		"spec": map[string]any{
			"project": project,
			"destination": map[string]any{
				"server":    "https://kubernetes.default.svc",
				"namespace": "prod",
			},
		},
		"status": map[string]any{
			"sync":   map[string]any{"status": syncStatus},
			"health": map[string]any{"status": healthStatus},
		},
	})
}

func TestArgoListApps_HappyPath(t *testing.T) {
	deps := makeArgoDeps(
		makeArgoApp("argocd", "frontend", "default", "Synced", "Healthy"),
		makeArgoApp("argocd", "backend", "default", "OutOfSync", "Degraded"),
	)

	tool := gitops.ArgoListAppsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"argocd"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2")

	var apps []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &apps))
	assert.Len(t, apps, 2)
}

func TestArgoListApps_AllNamespaces(t *testing.T) {
	deps := makeArgoDeps(
		makeArgoApp("argocd", "app1", "p1", "Synced", "Healthy"),
	)

	tool := gitops.ArgoListAppsTool{}
	args, env := tool.Validate([]byte(`{}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestArgoListApps_Empty(t *testing.T) {
	deps := makeArgoDeps()

	tool := gitops.ArgoListAppsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"argocd"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "0")
}

func TestArgoListApps_CRDAbsent(t *testing.T) {
	// Simulate "CRD not installed" by injecting a 404 reactor.
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: "argoproj.io", Version: "v1alpha1", Kind: "ApplicationList"},
		&unstructured.UnstructuredList{},
	)
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{argoGVR: "ApplicationList"},
	)
	dynClient.Fake.PrependReactor("list", "applications", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewNotFound(schema.GroupResource{Group: "argoproj.io", Resource: "applications"}, "")
	})
	deps := tools.Deps{Dynamic: dynClient, Limits: tools.Limits{MaxToolBytes: 1024 * 1024}}

	tool := gitops.ArgoListAppsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"argocd"}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestArgoGetApp_HappyPath(t *testing.T) {
	deps := makeArgoDeps(makeArgoApp("argocd", "frontend", "default", "Synced", "Healthy"))

	tool := gitops.ArgoGetAppTool{}
	args, env := tool.Validate([]byte(`{"namespace":"argocd","name":"frontend"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "argocd/frontend")
}

func TestArgoGetApp_NotFound(t *testing.T) {
	deps := makeArgoDeps() // no apps

	tool := gitops.ArgoGetAppTool{}
	args, env := tool.Validate([]byte(`{"namespace":"argocd","name":"missing"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestArgoGetApp_ValidateRequiresFields(t *testing.T) {
	tool := gitops.ArgoGetAppTool{}

	_, env := tool.Validate([]byte(`{"namespace":"argocd"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	_, env = tool.Validate([]byte(`{"name":"app"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestArgoListApps_SyncStatusInResult(t *testing.T) {
	deps := makeArgoDeps(makeArgoApp("argocd", "myapp", "myproject", "OutOfSync", "Degraded"))

	tool := gitops.ArgoListAppsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"argocd"}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)

	var apps []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &apps))
	require.Len(t, apps, 1)
	assert.Equal(t, "OutOfSync", apps[0]["sync_status"])
	assert.Equal(t, "Degraded", apps[0]["health_status"])
	assert.Equal(t, "myproject", apps[0]["project"])
}
