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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmrelease "helm.sh/helm/v3/pkg/release"
	helmstorage "helm.sh/helm/v3/pkg/storage"
	helmdriver "helm.sh/helm/v3/pkg/storage/driver"
	helmtime "helm.sh/helm/v3/pkg/time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/testutil"
	"github.com/devops-thiago/opsllama/internal/tools"
	helmtools "github.com/devops-thiago/opsllama/internal/tools/helm"
)

// inMemoryStoreFn returns a store override backed by an in-memory driver.
func inMemoryStoreFn(store *helmstorage.Storage) func(tools.Deps, string) (*helmstorage.Storage, error) {
	return func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
		return store, nil
	}
}

// noopMapperFn returns a RESTMapper factory that returns a no-op mapper.
// Only reached when the manifest is non-empty; empty manifests skip the mapper entirely.
func noopMapperFn(_ tools.Deps) (apimeta.RESTMapper, error) {
	return &staticRESTMapper{}, nil
}

func newMemStore() *helmstorage.Storage {
	return helmstorage.Init(helmdriver.NewMemory())
}

func makeHelmDeps(auditSink audit.Emitter) tools.Deps {
	logger, _ := testutil.NewCaptureLogger()
	return tools.Deps{
		Kube:    k8sfake.NewSimpleClientset(),
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test-cluster", Namespace: "default"},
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

// ── Validate tests ───────────────────────────────────────────────────────────

func TestHelmRollbackValidate_MissingNamespace(t *testing.T) {
	_, env := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"release":"myapp"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "namespace")
}

func TestHelmRollbackValidate_MissingRelease(t *testing.T) {
	_, env := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"default"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "release")
}

func TestHelmRollbackValidate_NegativeRevision(t *testing.T) {
	_, env := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"myapp","revision":-1}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "revision")
}

func TestHelmRollbackValidate_InvalidJSON(t *testing.T) {
	_, env := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`not-json`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestHelmRollbackValidate_Valid_DefaultRevision(t *testing.T) {
	args, env := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"prod","release":"api-gateway"}`))
	require.Nil(t, env)
	a := args.(helmtools.HelmRollbackArgs)
	assert.Equal(t, "prod", a.Namespace)
	assert.Equal(t, "api-gateway", a.Release)
	assert.Equal(t, 0, a.Revision)
}

func TestHelmRollbackValidate_Valid_ExplicitRevision(t *testing.T) {
	args, env := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"staging","release":"web","revision":3}`))
	require.Nil(t, env)
	a := args.(helmtools.HelmRollbackArgs)
	assert.Equal(t, 3, a.Revision)
}

// ── Execute tests ────────────────────────────────────────────────────────────

func TestHelmRollbackExecute_ReleaseNotFound(t *testing.T) {
	store := newMemStore()
	helmtools.SetHelmStoreFn(inMemoryStoreFn(store))
	helmtools.SetBuildRESTMapperFn(noopMapperFn)
	t.Cleanup(helmtools.ResetHelmStoreFn)
	t.Cleanup(helmtools.ResetBuildRESTMapperFn)

	deps := makeHelmDeps(nil)
	args, env := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"ghost"}`))
	require.Nil(t, env)

	result, err := helmtools.HelmRollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestHelmRollbackExecute_NoPreviousRevision(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "solo", 1))
	helmtools.SetHelmStoreFn(inMemoryStoreFn(store))
	helmtools.SetBuildRESTMapperFn(noopMapperFn)
	t.Cleanup(helmtools.ResetHelmStoreFn)
	t.Cleanup(helmtools.ResetBuildRESTMapperFn)

	deps := makeHelmDeps(nil)
	args, _ := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"solo"}`))

	result, err := helmtools.HelmRollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	// Only one revision — no previous revision exists.
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestHelmRollbackExecute_OK_EmptyManifest(t *testing.T) {
	// Empty manifests skip apply entirely → happy path without a real API server.
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "api", 2))
	helmtools.SetHelmStoreFn(inMemoryStoreFn(store))
	helmtools.SetBuildRESTMapperFn(noopMapperFn)
	t.Cleanup(helmtools.ResetHelmStoreFn)
	t.Cleanup(helmtools.ResetBuildRESTMapperFn)

	deps := makeHelmDeps(nil)
	args, _ := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"api"}`))

	result, err := helmtools.HelmRollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "api")
	assert.Contains(t, result.Summary, "1") // rolled back to revision 1
}

func TestHelmRollbackExecute_AuditEmittedOnError(t *testing.T) {
	store := newMemStore()
	helmtools.SetHelmStoreFn(inMemoryStoreFn(store))
	helmtools.SetBuildRESTMapperFn(noopMapperFn)
	t.Cleanup(helmtools.ResetHelmStoreFn)
	t.Cleanup(helmtools.ResetBuildRESTMapperFn)

	auditSink := &testutil.CaptureAudit{}
	deps := makeHelmDeps(auditSink)
	args, _ := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"missing"}`))

	_, err := helmtools.HelmRollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	assert.Equal(t, "helm_rollback", ev.Action)
	assert.Equal(t, "default", ev.Namespace)
	assert.Equal(t, "missing", ev.Name)
	assert.Equal(t, "Release", ev.Kind)
	assert.Equal(t, "test-cluster", ev.Cluster)
	assert.Equal(t, string(tools.OutcomeNotFound), ev.Outcome)
}

func TestHelmRollbackExecute_AuditEmittedOnSuccess(t *testing.T) {
	store := newMemStore()
	require.NoError(t, seedRelease(store, "default", "app", 2))
	helmtools.SetHelmStoreFn(inMemoryStoreFn(store))
	helmtools.SetBuildRESTMapperFn(noopMapperFn)
	t.Cleanup(helmtools.ResetHelmStoreFn)
	t.Cleanup(helmtools.ResetBuildRESTMapperFn)

	auditSink := &testutil.CaptureAudit{}
	deps := makeHelmDeps(auditSink)
	args, _ := helmtools.HelmRollbackTool{}.Validate(json.RawMessage(`{"namespace":"default","release":"app"}`))

	_, err := helmtools.HelmRollbackTool{}.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	assert.Equal(t, "helm_rollback", ev.Action)
	assert.Equal(t, string(tools.OutcomeOK), ev.Outcome)
	assert.NotEmpty(t, ev.PromptHash)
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
	return nil, fmt.Errorf("not found")
}
func (m *staticRESTMapper) RESTMappings(_ schema.GroupKind, _ ...string) ([]*apimeta.RESTMapping, error) {
	return nil, nil
}
func (m *staticRESTMapper) ResourceSingularizer(_ string) (string, error) { return "", nil }
