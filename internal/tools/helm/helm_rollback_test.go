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

package helm_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	helmrelease "helm.sh/helm/v3/pkg/release"
	helmstorage "helm.sh/helm/v3/pkg/storage"
	helmdriver "helm.sh/helm/v3/pkg/storage/driver"
	helmtime "helm.sh/helm/v3/pkg/time"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
	helmtools "github.com/devops-thiago/opsllama/internal/tools/helm"
)

const (
	configMapManifest = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: test-config
data:
  key: value
`

	// crossNamespaceManifest has metadata.namespace set to a different namespace
	// than the one the rollback is requested for, exercising the cross-namespace guard.
	crossNamespaceManifest = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: test-config
  namespace: other-ns
data:
  key: value
`

	// clusterRoleManifest is a cluster-scoped resource for exercising the
	// non-namespaced Patch branch in applyManifest.
	clusterRoleManifest = `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: test-role
rules: []
`

	// noNameManifest has a Kind but no metadata.name, exercising the
	// generateName-unsupported error path in applyManifest.
	noNameManifest = `
apiVersion: v1
kind: ConfigMap
metadata:
  labels:
    app: test
`

	// skipBranchesManifest starts with a YAML null document (decoded to an
	// Unstructured with nil Object) which exercises the obj.Object==nil continue
	// branch. The second document is a valid ConfigMap that is applied successfully.
	// Note: the gvk.Kind=="" branch is unreachable via the k8s YAML decoder because
	// Unstructured.UnmarshalJSON enforces the presence of "kind".
	skipBranchesManifest = "null\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: real-config\ndata:\n  k: v\n"
)

// inMemoryStoreFn returns a store override backed by an in-memory driver.
func inMemoryStoreFn(store *helmstorage.Storage) func(tools.Deps, string) (*helmstorage.Storage, error) {
	return func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
		return store, nil
	}
}

// errStoreFn is a store factory that always returns an error.
func errStoreFn(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
	return nil, errors.New("store unavailable")
}

// noopMapperFn returns a RESTMapper factory that returns a no-op mapper.
// Only reached when the manifest is non-empty; empty manifests skip the mapper entirely.
func noopMapperFn(_ tools.Deps) (apimeta.RESTMapper, error) {
	return &staticRESTMapper{}, nil
}

// errMapperFn is a REST mapper factory that always errors.
func errMapperFn(_ tools.Deps) (apimeta.RESTMapper, error) {
	return nil, errors.New("mapper unavailable")
}

// mapperFnWith returns a factory that always returns a mapper pre-loaded with mapping.
func mapperFnWith(mapping *apimeta.RESTMapping) func(tools.Deps) (apimeta.RESTMapper, error) {
	return func(_ tools.Deps) (apimeta.RESTMapper, error) {
		return &staticRESTMapper{mapping: mapping}, nil
	}
}

func newMemStore() *helmstorage.Storage {
	return helmstorage.Init(helmdriver.NewMemory())
}

// useStoreAndMapper installs store as the Helm backend and mapperFn as the REST
// mapper factory, then registers t.Cleanup to restore both defaults. This avoids
// repeating four identical boilerplate lines in every Execute test.
func useStoreAndMapper(t *testing.T, store *helmstorage.Storage, mapperFn func(tools.Deps) (apimeta.RESTMapper, error)) {
	t.Helper()
	helmtools.SetHelmStoreFn(inMemoryStoreFn(store))
	helmtools.SetBuildRESTMapperFn(mapperFn)
	t.Cleanup(helmtools.ResetHelmStoreFn)
	t.Cleanup(helmtools.ResetBuildRESTMapperFn)
}

func makeHelmDeps(auditSink audit.Emitter) tools.Deps {
	logger, _ := testfakes.NewCaptureLogger()
	return tools.Deps{
		Kube:    k8sfake.NewSimpleClientset(),
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test-cluster", Namespace: "default", WriteNamespaces: []string{"default"}},
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024, MaxItems: 50},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
		Audit:   auditSink,
		RunID:   "run-helm-test",
		Logger:  logger,
	}
}

// seedRelease adds revisions for a named release to the in-memory store.
// All but the last revision are StatusSuperseded; the last is StatusDeployed.
func seedRelease(store *helmstorage.Storage, namespace, name string, revisions int) error {
	for i := 1; i <= revisions; i++ {
		status := helmrelease.StatusSuperseded
		if i == revisions {
			status = helmrelease.StatusDeployed
		}
		rel := &helmrelease.Release{
			Name:      name,
			Namespace: namespace,
			Version:   i,
			Info:      &helmrelease.Info{Status: status, FirstDeployed: helmtime.Now()},
			Manifest:  "",
		}
		if err := store.Create(rel); err != nil {
			return fmt.Errorf("seed revision %d: %w", i, err)
		}
	}
	return nil
}

// seedReleaseWithManifest seeds two revisions where revision 1 carries manifest
// and revision 2 (current, StatusDeployed) has an empty manifest.
func seedReleaseWithManifest(store *helmstorage.Storage, namespace, name, manifest string) error {
	prev := &helmrelease.Release{
		Name:      name,
		Namespace: namespace,
		Version:   1,
		Info:      &helmrelease.Info{Status: helmrelease.StatusSuperseded, FirstDeployed: helmtime.Now()},
		Manifest:  manifest,
	}
	if err := store.Create(prev); err != nil {
		return fmt.Errorf("seed revision 1: %w", err)
	}
	cur := &helmrelease.Release{
		Name:      name,
		Namespace: namespace,
		Version:   2,
		Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed, FirstDeployed: helmtime.Now()},
		Manifest:  "",
	}
	if err := store.Create(cur); err != nil {
		return fmt.Errorf("seed revision 2: %w", err)
	}
	return nil
}

// namespacedScope implements apimeta.RESTScope for namespace-scoped resources.
type namespacedScope struct{}

func (namespacedScope) Name() apimeta.RESTScopeName { return apimeta.RESTScopeNameNamespace }

// clusterScopedScope implements apimeta.RESTScope for cluster-scoped resources.
type clusterScopedScope struct{}

func (clusterScopedScope) Name() apimeta.RESTScopeName { return apimeta.RESTScopeNameRoot }

// configMapMapping returns a RESTMapping for v1/ConfigMap (namespace-scoped).
func configMapMapping() *apimeta.RESTMapping {
	return &apimeta.RESTMapping{
		Resource:         schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"},
		GroupVersionKind: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"},
		Scope:            namespacedScope{},
	}
}

// clusterRoleMapping returns a RESTMapping for rbac/ClusterRole (cluster-scoped).
func clusterRoleMapping() *apimeta.RESTMapping {
	return &apimeta.RESTMapping{
		Resource:         schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"},
		GroupVersionKind: schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"},
		Scope:            clusterScopedScope{},
	}
}

// newAcceptAllDynamic returns a fake dynamic client whose patch reactor always succeeds.
func newAcceptAllDynamic() *dynamicfake.FakeDynamicClient {
	dc := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	dc.PrependReactor("patch", "*", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, nil
	})
	return dc
}

// newForbiddenDynamic returns a fake dynamic client whose patch reactor returns Forbidden.
func newForbiddenDynamic() *dynamicfake.FakeDynamicClient {
	dc := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	dc.PrependReactor("patch", "*", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(
			schema.GroupResource{Resource: "configmaps"}, "test-config", errors.New("access denied"))
	})
	return dc
}

// makeKubeWithSecretError returns a fake kube client whose list-secrets reactor
// always returns err. Used to exercise mapHelmError branches by simulating
// Kubernetes API errors from the Helm secrets driver.
func makeKubeWithSecretError(err error) *k8sfake.Clientset {
	fakeKube := k8sfake.NewSimpleClientset()
	fakeKube.PrependReactor("list", "secrets", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
	return fakeKube
}

// ── Metadata tests ───────────────────────────────────────────────────────────

func TestRollbackTool_Metadata(t *testing.T) {
	tool := helmtools.RollbackTool{}
	require.Equal(t, "helm_rollback", tool.Name())
	require.NotEmpty(t, tool.Description())
	s := tool.Schema()
	require.NotEmpty(t, s)
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(s, &parsed))
}

// ── Validate tests ───────────────────────────────────────────────────────────

func TestHelmRollbackValidate_MissingNamespace(t *testing.T) {
	_, env := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"release":"myapp"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "namespace")
}

func TestHelmRollbackValidate_InvalidNamespace(t *testing.T) {
	_, env := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"UPPER","release":"myapp"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "namespace")
}

func TestHelmRollbackValidate_MissingRelease(t *testing.T) {
	_, env := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "release")
}

func TestHelmRollbackValidate_ReleaseTooLong(t *testing.T) {
	long := strings.Repeat("a", 254)
	raw := fmt.Sprintf(`{"namespace":"default","release":%q}`, long)
	_, env := helmtools.RollbackTool{}.Validate(json.RawMessage(raw))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "release")
}

func TestHelmRollbackValidate_NegativeRevision(t *testing.T) {
	_, env := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"myapp","revision":-1}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "revision")
}

func TestHelmRollbackValidate_InvalidJSON(t *testing.T) {
	_, env := helmtools.RollbackTool{}.Validate(json.RawMessage(`not-json`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestHelmRollbackValidate_Valid_DefaultRevision(t *testing.T) {
	args, env := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"prod","release":"api-gateway"}`))
	require.Nil(t, env)
	a := args.(helmtools.RollbackArgs)
	require.Equal(t, "prod", a.Namespace)
	require.Equal(t, "api-gateway", a.Release)
	require.Equal(t, 0, a.Revision)
}

func TestHelmRollbackValidate_Valid_ExplicitRevision(t *testing.T) {
	args, env := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"staging","release":"web","revision":3}`))
	require.Nil(t, env)
	a := args.(helmtools.RollbackArgs)
	require.Equal(t, 3, a.Revision)
}

// ── Execute tests ────────────────────────────────────────────────────────────

func TestHelmRollbackExecute_StoreError(t *testing.T) {
	helmtools.SetHelmStoreFn(errStoreFn)
	t.Cleanup(helmtools.ResetHelmStoreFn)

	deps := makeHelmDeps(nil)
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"myapp"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Summary, "store unavailable")
}

func TestHelmRollbackExecute_ReleaseNotFound(t *testing.T) {
	store := newMemStore()
	useStoreAndMapper(t, store, noopMapperFn)

	deps := makeHelmDeps(nil)
	args, env := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"ghost"}`))
	require.Nil(t, env)

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestHelmRollbackExecute_NoPreviousRevision(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "solo", 1))
	useStoreAndMapper(t, store, noopMapperFn)

	deps := makeHelmDeps(nil)
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"solo"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	// Only one revision — no previous revision exists.
	require.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestHelmRollbackExecute_OK_EmptyManifest(t *testing.T) {
	// Empty manifests skip apply entirely → happy path without a real API server.
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "api", 2))
	useStoreAndMapper(t, store, noopMapperFn)

	deps := makeHelmDeps(nil)
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"api"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "api")
	require.Contains(t, result.Summary, "1") // rolled back to revision 1
}

func TestHelmRollbackExecute_NonEmptyManifest_NilDynamic(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", configMapManifest))
	useStoreAndMapper(t, store, noopMapperFn)

	deps := makeHelmDeps(nil)
	deps.Dynamic = nil
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Summary, "dynamic client unavailable")
}

func TestHelmRollbackExecute_NonEmptyManifest_MapperBuildError(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", configMapManifest))
	useStoreAndMapper(t, store, errMapperFn)

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Summary, "build REST mapper")
}

func TestHelmRollbackExecute_NonEmptyManifest_MapperResolveError(t *testing.T) {
	// staticRESTMapper with nil mapping returns "not found" from RESTMapping,
	// exercising the "resolve GVR" error path in applyManifest.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", configMapManifest))
	useStoreAndMapper(t, store, noopMapperFn)

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "resolve GVR")
}

func TestHelmRollbackExecute_NonEmptyManifest_ApplyForbidden(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", configMapManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newForbiddenDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, result.Outcome)
}

func TestHelmRollbackExecute_NonEmptyManifest_OK(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", configMapManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Contains(t, result.Summary, "app")
	require.Contains(t, result.Summary, "1")
}

func TestHelmRollbackExecute_ExplicitRevisionNotFound(t *testing.T) {
	// Roll back to an explicit revision that does not exist in history.
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "app", 2))
	useStoreAndMapper(t, store, noopMapperFn)

	deps := makeHelmDeps(nil)
	// Revision 99 does not exist; only 1 and 2 do.
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app","revision":99}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, result.Outcome)
	require.Contains(t, result.Summary, "99")
}

func TestHelmRollbackExecute_RecordRollbackFailure(t *testing.T) {
	// After a successful apply the store record step fails; outcome must be Error.
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "app", 2))
	helmtools.SetHelmStoreFn(inMemoryStoreFn(store))
	helmtools.SetBuildRESTMapperFn(noopMapperFn)
	helmtools.SetRecordRollbackFn(func(_ *helmstorage.Storage, _ string, _ int) error {
		return errors.New("injected store failure")
	})
	t.Cleanup(helmtools.ResetHelmStoreFn)
	t.Cleanup(helmtools.ResetBuildRESTMapperFn)
	t.Cleanup(helmtools.ResetRecordRollbackFn)

	deps := makeHelmDeps(nil)
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "injected store failure")
}

// ── defaultBuildRESTMapper unit tests ───────────────────────────────────────
// These test defaultBuildRESTMapper directly (via the exported alias in
// export_test.go) to cover the three switch branches without going through
// Execute, which would trigger a blocking fake-discovery HTTP call.

func TestDefaultBuildRESTMapper_RESTConfigPath(t *testing.T) {
	// When RESTConfig is set, a discovery client is created from it.
	// NewDiscoveryClientForConfig succeeds immediately even with a dummy host
	// (no connection is made until the mapper is actually invoked).
	deps := makeHelmDeps(nil)
	deps.RESTConfig = &rest.Config{Host: "https://127.0.0.1:9999"}

	mapper, err := helmtools.DefaultBuildRESTMapper(deps)
	require.NoError(t, err)
	require.NotNil(t, mapper)
}

func TestDefaultBuildRESTMapper_KubeFallback(t *testing.T) {
	// When RESTConfig is nil but Kube is set, deps.Kube.Discovery() is used.
	deps := makeHelmDeps(nil)
	// deps.RESTConfig is nil (makeHelmDeps does not set it)

	mapper, err := helmtools.DefaultBuildRESTMapper(deps)
	require.NoError(t, err)
	require.NotNil(t, mapper)
}

func TestDefaultBuildRESTMapper_BothNil(t *testing.T) {
	// When both RESTConfig and Kube are nil, the function returns an error.
	deps := tools.Deps{} // zero value — no RESTConfig, no Kube

	_, err := helmtools.DefaultBuildRESTMapper(deps)
	require.Error(t, err)
	require.Contains(t, err.Error(), "kubernetes client unavailable")
}

func TestHelmRollbackExecute_AuditEmittedOnError(t *testing.T) {
	store := newMemStore()
	useStoreAndMapper(t, store, noopMapperFn)

	auditSink := &testfakes.CaptureAudit{}
	deps := makeHelmDeps(auditSink)
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"missing"}`))

	_, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	require.Equal(t, "helm_rollback", ev.Action)
	require.Equal(t, "default", ev.Namespace)
	require.Equal(t, "missing", ev.Name)
	require.Equal(t, "Release", ev.Kind)
	require.Equal(t, "test-cluster", ev.Cluster)
	require.Equal(t, string(tools.OutcomeNotFound), ev.Outcome)
}

func TestHelmRollbackExecute_AuditEmittedOnSuccess(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "app", 2))
	useStoreAndMapper(t, store, noopMapperFn)

	auditSink := &testfakes.CaptureAudit{}
	deps := makeHelmDeps(auditSink)
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	_, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	require.Equal(t, "helm_rollback", ev.Action)
	require.Equal(t, string(tools.OutcomeOK), ev.Outcome)
	require.NotEmpty(t, ev.PromptHash)
}

func TestHelmRollbackExecute_ContextCancelled(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", configMapManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	dc := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	dc.PrependReactor("patch", "*", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})

	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	_, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.ErrorIs(t, err, context.Canceled)
}

func TestHelmRollbackExecute_NonEmptyManifest_BadYAML(t *testing.T) {
	const badManifest = ":{not valid yaml"
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", badManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "decode manifest")
}

func TestHelmRollbackExecute_CrossNamespaceManifest(t *testing.T) {
	// A manifest whose metadata.namespace differs from the requested namespace
	// must be rejected — cross-namespace rollback is a security boundary violation.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", crossNamespaceManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "cross-namespace")
}

func TestHelmRollbackExecute_KubeNotFoundFromStore(t *testing.T) {
	// When the Kubernetes secrets driver returns a 404 (e.g. the namespace does
	// not exist), mapHelmError should classify it as OutcomeNotFound.
	// Use the real defaultHelmStore so the k8s error propagates through the driver.
	helmtools.SetBuildRESTMapperFn(noopMapperFn)
	t.Cleanup(helmtools.ResetBuildRESTMapperFn)

	deps := makeHelmDeps(nil)
	deps.Kube = makeKubeWithSecretError(k8serrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "missing-ns"))
	deps.Target.WriteNamespaces = []string{"missing-ns"}
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"missing-ns","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestHelmRollbackExecute_NilKubeClient(t *testing.T) {
	// Without overriding helmStoreFn the defaultHelmStore path runs and
	// checks deps.Kube; nil must return OutcomeError with a clear message.
	deps := makeHelmDeps(nil)
	deps.Kube = nil
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Summary, "kubernetes client unavailable")
}

// TestHelmRollbackExecute_StoreKubeErrors exercises the three mapHelmError paths
// that are reached when the Helm secrets driver returns a Kubernetes status error:
// Forbidden → Blocked, Unauthorized → Blocked, and an unclassified error → Error.
func TestHelmRollbackExecute_StoreKubeErrors(t *testing.T) {
	cases := []struct {
		name     string
		storeErr error
		want     tools.Outcome
	}{
		{
			name:     "forbidden",
			storeErr: k8serrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", errors.New("denied")),
			want:     tools.OutcomeBlocked,
		},
		{
			name:     "unauthorized",
			storeErr: k8serrors.NewUnauthorized("no token"),
			want:     tools.OutcomeBlocked,
		},
		{
			name:     "generic",
			storeErr: errors.New("connection refused"),
			want:     tools.OutcomeError,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			helmtools.SetBuildRESTMapperFn(noopMapperFn)
			t.Cleanup(helmtools.ResetBuildRESTMapperFn)

			deps := makeHelmDeps(nil)
			deps.Kube = makeKubeWithSecretError(tc.storeErr)
			args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

			result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
			require.NoError(t, err)
			require.Equal(t, tc.want, result.Outcome)
		})
	}
}

func TestHelmRollbackExecute_ClusterScopedResource(t *testing.T) {
	// A cluster-scoped resource exercises the non-namespaced Patch branch
	// (the else arm of mapping.Scope.Name() == RESTScopeNameNamespace).
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", clusterRoleManifest))
	useStoreAndMapper(t, store, mapperFnWith(clusterRoleMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestHelmRollbackExecute_ManifestSkipsInvalidDocs(t *testing.T) {
	// skipBranchesManifest starts with a YAML null doc (decoded to nil Object),
	// which must be silently skipped before the valid ConfigMap is applied.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", skipBranchesManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestHelmRollbackExecute_ManifestResourceNoName(t *testing.T) {
	// A resource with a Kind but no metadata.name must fail — generateName is
	// not supported by SSA rollback.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", noNameManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "metadata.name")
}

func TestHelmRollbackExecute_EmitAuditWithTraceSpan(t *testing.T) {
	// A context that carries a valid OTel span triggers the traceID/spanID
	// assignment branch in emitHelmAudit.
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "app", 2))
	useStoreAndMapper(t, store, noopMapperFn)

	auditSink := &testfakes.CaptureAudit{}
	deps := makeHelmDeps(auditSink)

	tp := testfakes.NewInMemoryTracerProvider(testfakes.NewInMemorySpanExporter())
	ctx, span := tp.Tracer("test").Start(context.Background(), "test-op")
	defer span.End()

	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))
	result, err := helmtools.RollbackTool{}.Execute(ctx, args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)

	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	require.NotEmpty(t, ev.TraceID, "traceID must be propagated from span context")
	require.NotEmpty(t, ev.SpanID, "spanID must be propagated from span context")
}

func TestHelmRollbackExecute_WithCircuitBreaker(t *testing.T) {
	// Passing a real Breakers instance exercises the guard.Execute path in
	// withKubeBreaker; a successful apply should still return OutcomeOK.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", configMapManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	deps.Breakers = guard.NewBreakers()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
}

func TestHelmRollbackExecute_ClusterScopedResourceWithNamespace(t *testing.T) {
	// A cluster-scoped resource that explicitly defines a namespace must be rejected.
	const clusterRoleWithNamespaceManifest = `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: test-role
  namespace: default
rules: []
`
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifest(store, "default", "app", clusterRoleWithNamespaceManifest))
	useStoreAndMapper(t, store, mapperFnWith(clusterRoleMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "cluster-scoped but targets namespace")
}

func TestHelmRollbackExecute_AuditScrubbedError(t *testing.T) {
	// An audit event error string must be scrubbed using tools.ScrubRedact to
	// avoid leaking credentials/tokens.
	secretErr := errors.New("api failure with password=mySecretPassword")
	helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
		return nil, secretErr
	})
	t.Cleanup(helmtools.ResetHelmStoreFn)

	auditSink := &testfakes.CaptureAudit{}
	deps := makeHelmDeps(auditSink)
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	_, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	require.Equal(t, string(tools.OutcomeError), ev.Outcome)
	require.NotContains(t, ev.Error, "mySecretPassword")
	require.Contains(t, ev.Error, "[REDACTED]")
}

// staticRESTMapper is a minimal RESTMapper that knows about one resource
// for testing the apply path.
type staticRESTMapper struct {
	mapping *apimeta.RESTMapping
}

func (m *staticRESTMapper) KindFor(_ schema.GroupVersionResource) (schema.GroupVersionKind, error) {
	return schema.GroupVersionKind{}, nil
}

func (m *staticRESTMapper) KindsFor(_ schema.GroupVersionResource) ([]schema.GroupVersionKind, error) {
	return nil, nil
}

func (m *staticRESTMapper) ResourceFor(_ schema.GroupVersionResource) (schema.GroupVersionResource, error) {
	return schema.GroupVersionResource{}, nil
}

func (m *staticRESTMapper) ResourcesFor(_ schema.GroupVersionResource) ([]schema.GroupVersionResource, error) {
	return nil, nil
}

func (m *staticRESTMapper) RESTMapping(_ schema.GroupKind, _ ...string) (*apimeta.RESTMapping, error) {
	if m.mapping != nil {
		return m.mapping, nil
	}
	return nil, errors.New("not found")
}

func (m *staticRESTMapper) RESTMappings(_ schema.GroupKind, _ ...string) ([]*apimeta.RESTMapping, error) {
	return nil, nil
}
func (m *staticRESTMapper) ResourceSingularizer(_ string) (string, error) { return "", nil }

func TestRecordRollback(t *testing.T) {
	t.Run("GetError", func(t *testing.T) {
		store := newMemStore()
		err := helmtools.RecordRollback(store, "non-existent", 1)
		require.Error(t, err)
	})

	t.Run("Success", func(t *testing.T) {
		store := newMemStore()
		r1 := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
		}
		require.NoError(t, store.Create(r1))

		err := helmtools.RecordRollback(store, "app", 1)
		require.NoError(t, err)

		prev, err := store.Get("app", 1)
		require.NoError(t, err)
		require.Equal(t, helmrelease.StatusSuperseded, prev.Info.Status)

		latest, err := store.Last("app")
		require.NoError(t, err)
		require.Equal(t, 2, latest.Version)
		require.Equal(t, helmrelease.StatusDeployed, latest.Info.Status)
		require.Contains(t, latest.Info.Description, "Rollback to 1")
	})
}

// ── delete-stale (true rollback semantics) tests ─────────────────────────────

const (
	// keepConfigMapManifest renders a single ConfigMap named "keep".
	keepConfigMapManifest = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: keep
data:
  k: v
`

	// keepAndStaleConfigMapsManifest renders two ConfigMaps: "keep" and "stale".
	keepAndStaleConfigMapsManifest = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: keep
data:
  k: v
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: stale
data:
  k: v
`

	// staleClusterRoleManifest renders a single cluster-scoped ClusterRole.
	staleClusterRoleManifest = `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: stale-role
rules: []
`

	// keepDeploymentV1beta1Manifest and keepDeploymentV1Manifest represent the same
	// Deployment resource at two different apiVersions to exercise version-change safety.
	keepDeploymentV1beta1Manifest = `
apiVersion: apps/v1beta1
kind: Deployment
metadata:
  name: keep
  namespace: default
spec: {}
`

	keepDeploymentV1Manifest = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: keep
  namespace: default
spec: {}
`
)

// seedReleaseWithManifests seeds revision 1 (target, superseded) with
// targetManifest and revision 2 (current, deployed) with currentManifest.
func seedReleaseWithManifests(store *helmstorage.Storage, namespace, name, targetManifest, currentManifest string) error {
	prev := &helmrelease.Release{
		Name:      name,
		Namespace: namespace,
		Version:   1,
		Info:      &helmrelease.Info{Status: helmrelease.StatusSuperseded, FirstDeployed: helmtime.Now()},
		Manifest:  targetManifest,
	}
	if err := store.Create(prev); err != nil {
		return fmt.Errorf("seed revision 1: %w", err)
	}
	cur := &helmrelease.Release{
		Name:      name,
		Namespace: namespace,
		Version:   2,
		Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed, FirstDeployed: helmtime.Now()},
		Manifest:  currentManifest,
	}
	if err := store.Create(cur); err != nil {
		return fmt.Errorf("seed revision 2: %w", err)
	}
	return nil
}

// newDeleteRecordingDynamic returns a fake dynamic client that accepts patches
// and records the names passed to Delete, optionally failing deletes with delErr.
func newDeleteRecordingDynamic(delErr error) (*dynamicfake.FakeDynamicClient, *[]string) {
	dc := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	deleted := &[]string{}
	dc.PrependReactor("patch", "*", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, nil
	})
	dc.PrependReactor("delete", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		da := action.(k8stesting.DeleteAction)
		*deleted = append(*deleted, da.GetName())
		return true, nil, delErr
	})
	return dc, deleted
}

// runDeleteStaleAndAssertEmpty wires a configmap mapper against store, executes a
// DeleteStale rollback for "app" in "default", and asserts OutcomeOK with no
// deletions. Extracted to eliminate boilerplate shared by multiple test cases.
func runDeleteStaleAndAssertEmpty(t *testing.T, store *helmstorage.Storage) {
	t.Helper()
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	dc, deleted := newDeleteRecordingDynamic(nil)
	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Empty(t, *deleted)
}

func TestHelmRollbackExecute_DeleteStale_DeletesAbsentResource(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", keepConfigMapManifest, keepAndStaleConfigMapsManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	dc, deleted := newDeleteRecordingDynamic(nil)
	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	// Only the resource absent from the target revision is deleted.
	require.Equal(t, []string{"stale"}, *deleted)
}

func TestHelmRollbackExecute_DeleteStale_Disabled_NoDelete(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", keepConfigMapManifest, keepAndStaleConfigMapsManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	dc, deleted := newDeleteRecordingDynamic(nil)
	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	// Default tool: DeleteStale is false.
	args, _ := helmtools.RollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Empty(t, *deleted)
}

func TestHelmRollbackExecute_DeleteStale_NoStaleResources(t *testing.T) {
	// Current and target are identical: nothing to delete.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", keepConfigMapManifest, keepConfigMapManifest))
	runDeleteStaleAndAssertEmpty(t, store)
}

func TestHelmRollbackExecute_DeleteStale_DeleteForbidden(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", keepConfigMapManifest, keepAndStaleConfigMapsManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	forbidden := k8serrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "stale", errors.New("access denied"))
	dc, _ := newDeleteRecordingDynamic(forbidden)
	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, result.Outcome)
}

func TestHelmRollbackExecute_DeleteStale_NotFoundIgnored(t *testing.T) {
	// A stale resource already gone (NotFound) must not fail the rollback.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", keepConfigMapManifest, keepAndStaleConfigMapsManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	notFound := k8serrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, "stale")
	dc, deleted := newDeleteRecordingDynamic(notFound)
	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Equal(t, []string{"stale"}, *deleted)
}

func TestHelmRollbackExecute_DeleteStale_ClusterScopedResource(t *testing.T) {
	// A cluster-scoped stale resource is deleted through the non-namespaced branch.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", "", staleClusterRoleManifest))
	useStoreAndMapper(t, store, mapperFnWith(clusterRoleMapping()))

	dc, deleted := newDeleteRecordingDynamic(nil)
	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Equal(t, []string{"stale-role"}, *deleted)
}

func TestHelmRollbackExecute_DeleteStale_NilDynamic(t *testing.T) {
	// Target manifest is empty so apply is a no-op, but the current revision has
	// a stale resource. With no dynamic client the prune step must error.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", "", keepAndStaleConfigMapsManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = nil
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Summary, "dynamic client unavailable")
}

// keepConfigMapExplicitNSManifest is the "keep" ConfigMap with an explicit
// metadata.namespace equal to the rollback namespace. Paired with
// keepConfigMapManifest (which omits the namespace) it exercises the
// namespace-normalization keying: the resource must NOT be treated as stale.
const keepConfigMapExplicitNSManifest = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: keep
  namespace: default
data:
  k: v
`

func TestHelmRollbackExecute_DeleteStale_NamespaceOmittedVsExplicit_NotStale(t *testing.T) {
	// Target revision omits metadata.namespace; current revision sets it
	// explicitly to the rollback namespace. The resource exists in both and
	// must not be deleted.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", keepConfigMapManifest, keepConfigMapExplicitNSManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	dc, deleted := newDeleteRecordingDynamic(nil)
	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, result.Outcome)
	require.Empty(t, *deleted, "resource present in both revisions must not be deleted despite namespace omitted vs explicit")
}

// malformedManifest fails YAML decoding, used to exercise prune decode errors.
const malformedManifest = "foo: bar: baz"

func TestHelmRollbackExecute_DeleteStale_CurrentDecodeError(t *testing.T) {
	// Target manifest is empty (apply is skipped), current manifest is malformed
	// so the prune step's decode of the current revision fails.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", "", malformedManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "decode manifest")
}

func TestHelmRollbackExecute_DeleteStale_SkipsNoNameResource(t *testing.T) {
	// A stale current resource without metadata.name has nothing addressable to
	// delete and must be skipped, leaving the rollback successful.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", "", noNameManifest))
	runDeleteStaleAndAssertEmpty(t, store)
}

func TestHelmRollbackExecute_DeleteStale_MappingError(t *testing.T) {
	// The stale resource's GVK cannot be resolved by the mapper, surfacing the
	// "resolve GVR" error from the delete path.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", "", configMapManifest))
	useStoreAndMapper(t, store, noopMapperFn) // nil mapping → RESTMapping returns not found

	deps := makeHelmDeps(nil)
	deps.Dynamic = newAcceptAllDynamic()
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "resolve GVR")
}

func TestHelmRollbackExecute_DeleteStale_ScopeError(t *testing.T) {
	// A namespaced stale resource targeting a different namespace must be
	// rejected by the scope guard before any delete is issued.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", "", crossNamespaceManifest))
	useStoreAndMapper(t, store, mapperFnWith(configMapMapping()))

	dc, deleted := newDeleteRecordingDynamic(nil)
	deps := makeHelmDeps(nil)
	deps.Dynamic = dc
	args, _ := helmtools.RollbackTool{DeleteStale: true}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	result, err := helmtools.RollbackTool{DeleteStale: true}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, result.Outcome)
	require.Contains(t, result.Error, "cross-namespace rollback is not permitted")
	require.Empty(t, *deleted)
}

func TestHelmRollbackExecute_DeleteStale_ApiVersionChangeNotStale(t *testing.T) {
	// When a chart upgrades a resource's apiVersion across releases (e.g.
	// apps/v1beta1 → apps/v1), the resource must not be classified as stale.
	// Kubernetes identity is Group+Kind+namespace+name; version is not part of it.
	store := newMemStore()
	require.NoError(t, seedReleaseWithManifests(store, "default", "app", keepDeploymentV1beta1Manifest, keepDeploymentV1Manifest))
	runDeleteStaleAndAssertEmpty(t, store)
}
