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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	helmchart "helm.sh/helm/v3/pkg/chart"
	helmrelease "helm.sh/helm/v3/pkg/release"
	helmstorage "helm.sh/helm/v3/pkg/storage"
	helmdriver "helm.sh/helm/v3/pkg/storage/driver"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/devops-thiago/opsllama/internal/tools"
	helmtools "github.com/devops-thiago/opsllama/internal/tools/helm"
)

// useStore installs store as the Helm backend and registers t.Cleanup to restore default.
func useStore(t *testing.T, store *helmstorage.Storage) {
	t.Helper()
	helmtools.SetHelmStoreFn(inMemoryStoreFn(store))
	t.Cleanup(helmtools.ResetHelmStoreFn)
}

// ── Metadata & Validation Tests ─────────────────────────────────────────────

func TestListReleasesTool_Metadata(t *testing.T) {
	tool := helmtools.ListReleasesTool{}
	require.Equal(t, "helm_list_releases", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(tool.Schema(), &parsed))
}

func TestListReleasesTool_Validate(t *testing.T) {
	tool := helmtools.ListReleasesTool{}

	// Omitted namespace is ok
	args, env := tool.Validate(json.RawMessage(`{}`))
	require.Nil(t, env)
	require.Empty(t, args.(helmtools.ListReleasesArgs).Namespace)

	// Valid namespace
	args, env = tool.Validate(json.RawMessage(`{"namespace":"my-ns"}`))
	require.Nil(t, env)
	require.Equal(t, "my-ns", args.(helmtools.ListReleasesArgs).Namespace)

	// Invalid namespace RFC 1123 label
	_, env = tool.Validate(json.RawMessage(`{"namespace":"Invalid_NS"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "namespace is not a valid RFC 1123 DNS label")

	// Invalid JSON
	_, env = tool.Validate(json.RawMessage(`{invalid`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetValuesTool_Metadata(t *testing.T) {
	tool := helmtools.GetValuesTool{}
	require.Equal(t, "helm_get_values", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(tool.Schema(), &parsed))
}

func TestGetValuesTool_Validate(t *testing.T) {
	tool := helmtools.GetValuesTool{}

	// Valid with all fields
	args, env := tool.Validate(json.RawMessage(`{"namespace":"my-ns","release":"my-rel","revision":2}`))
	require.Nil(t, env)
	require.Equal(t, "my-ns", args.(helmtools.GetValuesArgs).Namespace)
	require.Equal(t, "my-rel", args.(helmtools.GetValuesArgs).Release)
	require.Equal(t, 2, args.(helmtools.GetValuesArgs).Revision)

	// Valid without revision
	args, env = tool.Validate(json.RawMessage(`{"namespace":"my-ns","release":"my-rel"}`))
	require.Nil(t, env)
	require.Equal(t, 0, args.(helmtools.GetValuesArgs).Revision)

	// Missing namespace
	_, env = tool.Validate(json.RawMessage(`{"release":"my-rel"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "namespace is required")

	// Missing release
	_, env = tool.Validate(json.RawMessage(`{"namespace":"my-ns"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "release is required")

	// Invalid namespace DNS label
	_, env = tool.Validate(json.RawMessage(`{"namespace":"Invalid_NS","release":"my-rel"}`))
	require.NotNil(t, env)
	require.Contains(t, env.Summary, "namespace is not a valid RFC 1123 DNS label")

	// Invalid release DNS subdomain
	_, env = tool.Validate(json.RawMessage(`{"namespace":"my-ns","release":"Invalid_Rel"}`))
	require.NotNil(t, env)
	require.Contains(t, env.Summary, "release is not a valid RFC 1123 DNS subdomain")

	// Invalid revision
	_, env = tool.Validate(json.RawMessage(`{"namespace":"my-ns","release":"my-rel","revision":-1}`))
	require.NotNil(t, env)
	require.Contains(t, env.Summary, "revision must be >= 0")

	// Invalid JSON
	_, env = tool.Validate(json.RawMessage(`{invalid`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetManifestTool_Metadata(t *testing.T) {
	tool := helmtools.GetManifestTool{}
	require.Equal(t, "helm_get_manifest", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(tool.Schema(), &parsed))
}

func TestGetManifestTool_Validate(t *testing.T) {
	tool := helmtools.GetManifestTool{}

	// Valid
	args, env := tool.Validate(json.RawMessage(`{"namespace":"my-ns","release":"my-rel","revision":3}`))
	require.Nil(t, env)
	require.Equal(t, "my-ns", args.(helmtools.GetManifestArgs).Namespace)
	require.Equal(t, "my-rel", args.(helmtools.GetManifestArgs).Release)
	require.Equal(t, 3, args.(helmtools.GetManifestArgs).Revision)

	// Invalid revision
	_, env = tool.Validate(json.RawMessage(`{"namespace":"my-ns","release":"my-rel","revision":-1}`))
	require.NotNil(t, env)
	require.Contains(t, env.Summary, "revision must be >= 0")

	// Invalid JSON
	_, env = tool.Validate(json.RawMessage(`{invalid`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestReleaseHistoryTool_Metadata(t *testing.T) {
	tool := helmtools.ReleaseHistoryTool{}
	require.Equal(t, "helm_release_history", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(tool.Schema(), &parsed))
}

func TestReleaseHistoryTool_Validate(t *testing.T) {
	tool := helmtools.ReleaseHistoryTool{}

	// Valid
	args, env := tool.Validate(json.RawMessage(`{"namespace":"my-ns","release":"my-rel"}`))
	require.Nil(t, env)
	require.Equal(t, "my-ns", args.(helmtools.ReleaseHistoryArgs).Namespace)
	require.Equal(t, "my-rel", args.(helmtools.ReleaseHistoryArgs).Release)

	// Invalid JSON
	_, env = tool.Validate(json.RawMessage(`{invalid`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ── Execute: ListReleasesTool Tests ─────────────────────────────────────────

func TestListReleasesTool_Execute(t *testing.T) {
	t.Run("Empty", func(t *testing.T) {
		store := newMemStore()
		useStore(t, store)

		deps := makeHelmDeps(nil)
		tool := helmtools.ListReleasesTool{}

		env, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{Namespace: "default"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)
		require.Contains(t, env.Summary, "0 Helm release(s) found")

		var res []helmtools.ReleaseSummary
		require.NoError(t, json.Unmarshal(env.Data, &res))
		require.Empty(t, res)
	})

	t.Run("SuccessGroupAndSort", func(t *testing.T) {
		store := newMemStore()

		// Seeding releases using direct creation
		r1 := &helmrelease.Release{
			Name:      "app-b",
			Namespace: "default",
			Version:   1,
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
			Chart: &helmchart.Chart{
				Metadata: &helmchart.Metadata{Name: "chart-b", Version: "1.0.0", AppVersion: "v1"},
			},
		}
		r2v1 := &helmrelease.Release{
			Name:      "app-a",
			Namespace: "default",
			Version:   1,
			Info:      &helmrelease.Info{Status: helmrelease.StatusSuperseded},
			Chart: &helmchart.Chart{
				Metadata: &helmchart.Metadata{Name: "chart-a", Version: "0.1.0", AppVersion: "v0"},
			},
		}
		r2v2 := &helmrelease.Release{
			Name:      "app-a",
			Namespace: "default",
			Version:   2,
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
			Chart: &helmchart.Chart{
				Metadata: &helmchart.Metadata{Name: "chart-a", Version: "0.2.0", AppVersion: "v2"},
			},
		}

		require.NoError(t, store.Create(r1))
		require.NoError(t, store.Create(r2v1))
		require.NoError(t, store.Create(r2v2))

		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.ListReleasesTool{}

		env, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{Namespace: "default"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)
		require.Contains(t, env.Summary, "2 Helm release(s) found")

		var res []helmtools.ReleaseSummary
		require.NoError(t, json.Unmarshal(env.Data, &res))
		require.Len(t, res, 2)

		// Assert sorted by Name (app-a then app-b)
		require.Equal(t, "app-a", res[0].Name)
		require.Equal(t, 2, res[0].Revision)
		require.Equal(t, "chart-a", res[0].Chart)
		require.Equal(t, "0.2.0", res[0].ChartVersion)
		require.Equal(t, "v2", res[0].AppVersion)

		require.Equal(t, "app-b", res[1].Name)
		require.Equal(t, 1, res[1].Revision)
		require.Equal(t, "chart-b", res[1].Chart)
		require.Equal(t, "1.0.0", res[1].ChartVersion)
		require.Equal(t, "v1", res[1].AppVersion)
	})

	t.Run("Truncated", func(t *testing.T) {
		store := newMemStore()
		r1 := &helmrelease.Release{
			Name:      "app-a",
			Namespace: "default",
			Version:   1,
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
			Chart: &helmchart.Chart{
				Metadata: &helmchart.Metadata{Name: "chart-a", Version: "1.0.0", AppVersion: "v1"},
			},
		}
		require.NoError(t, store.Create(r1))
		useStore(t, store)

		deps := makeHelmDeps(nil)
		deps.Limits.MaxToolBytes = 10
		tool := helmtools.ListReleasesTool{}

		env, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{Namespace: "default"}, deps)
		require.NoError(t, err)
		require.True(t, env.Truncated)
		require.Contains(t, env.Summary, tools.OutputTruncatedSuffix)
	})

	t.Run("DefaultNamespaceFallback", func(t *testing.T) {
		store := newMemStore()
		useStore(t, store)

		deps := makeHelmDeps(nil)
		deps.Target.Namespace = "fallback-ns"
		tool := helmtools.ListReleasesTool{}

		// Execute with empty namespace
		env, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)
		require.Contains(t, env.Summary, `namespace "fallback-ns"`)
	})

	t.Run("StoreError", func(t *testing.T) {
		helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
			return nil, errors.New("injected store initialization error")
		})
		t.Cleanup(helmtools.ResetHelmStoreFn)

		deps := makeHelmDeps(nil)
		tool := helmtools.ListReleasesTool{}
		env, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, env.Outcome)
		require.Contains(t, env.Summary, "injected store initialization error")
	})

	t.Run("StoreContextCanceled", func(t *testing.T) {
		helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
			return nil, context.Canceled
		})
		t.Cleanup(helmtools.ResetHelmStoreFn)

		deps := makeHelmDeps(nil)
		tool := helmtools.ListReleasesTool{}
		_, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("K8sNotFound", func(t *testing.T) {
		helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
			return nil, k8serrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, "helm-secrets")
		})
		t.Cleanup(helmtools.ResetHelmStoreFn)

		deps := makeHelmDeps(nil)
		tool := helmtools.ListReleasesTool{}
		env, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	})
}

// ── Execute: GetValuesTool Tests ────────────────────────────────────────────

func TestGetValuesTool_Execute(t *testing.T) {
	t.Run("SuccessWithScrub", func(t *testing.T) {
		store := newMemStore()
		r := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Config: map[string]interface{}{
				"key":      "val1",
				"password": "super-secret-password-123",
				"nested": map[string]interface{}{
					"secret": "my-secret-key",
					"normal": "hello",
				},
				"array": []interface{}{
					"aws_access_key_id=AKIAIOSFODNN7EXAMPLE",
					map[string]interface{}{
						"api_key": "somekey",
					},
				},
			},
			Info: &helmrelease.Info{Status: helmrelease.StatusDeployed},
		}
		require.NoError(t, store.Create(r))

		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.GetValuesTool{}

		env, err := tool.Execute(context.Background(), helmtools.GetValuesArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)

		var res map[string]interface{}
		require.NoError(t, json.Unmarshal(env.Data, &res))
		require.Equal(t, "val1", res["key"])
		require.Contains(t, res["password"].(string), "[REDACTED")
		require.NotContains(t, res["password"].(string), "super-secret-password-123")

		nested := res["nested"].(map[string]interface{})
		require.Equal(t, "hello", nested["normal"])
		require.Contains(t, nested["secret"].(string), "[REDACTED")

		array := res["array"].([]interface{})
		require.Contains(t, array[0].(string), "[REDACTED")

		arrObj := array[1].(map[string]interface{})
		require.Contains(t, arrObj["api_key"].(string), "[REDACTED")
	})

	t.Run("SuccessLatest", func(t *testing.T) {
		store := newMemStore()
		r1 := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Config:    map[string]interface{}{"key": "val1"},
			Info:      &helmrelease.Info{Status: helmrelease.StatusSuperseded},
		}
		r2 := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   2,
			Config:    map[string]interface{}{"key": "val2", "other": "yes"},
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
		}
		require.NoError(t, store.Create(r1))
		require.NoError(t, store.Create(r2))

		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.GetValuesTool{}

		env, err := tool.Execute(context.Background(), helmtools.GetValuesArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)
		require.Contains(t, env.Summary, "revision 2")

		var res map[string]interface{}
		require.NoError(t, json.Unmarshal(env.Data, &res))
		require.Equal(t, "val2", res["key"])
		require.Equal(t, "yes", res["other"])
	})

	t.Run("SuccessRevision", func(t *testing.T) {
		store := newMemStore()
		r1 := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Config:    map[string]interface{}{"key": "val1"},
			Info:      &helmrelease.Info{Status: helmrelease.StatusSuperseded},
		}
		require.NoError(t, store.Create(r1))

		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.GetValuesTool{}

		env, err := tool.Execute(context.Background(), helmtools.GetValuesArgs{Namespace: "default", Release: "app", Revision: 1}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)

		var res map[string]interface{}
		require.NoError(t, json.Unmarshal(env.Data, &res))
		require.Equal(t, "val1", res["key"])
	})

	t.Run("NotFound", func(t *testing.T) {
		store := newMemStore()
		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.GetValuesTool{}

		env, err := tool.Execute(context.Background(), helmtools.GetValuesArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeNotFound, env.Outcome)
		require.Contains(t, env.Summary, "not found")
	})

	t.Run("Truncation", func(t *testing.T) {
		store := newMemStore()
		r := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Config:    map[string]interface{}{"long_field": strings.Repeat("x", 1000)},
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
		}
		require.NoError(t, store.Create(r))

		useStore(t, store)
		deps := makeHelmDeps(nil)
		deps.Limits.MaxToolBytes = 200 // Force truncation

		tool := helmtools.GetValuesTool{}
		env, err := tool.Execute(context.Background(), helmtools.GetValuesArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)
		require.True(t, env.Truncated)
		require.Contains(t, env.Summary, "truncated")
	})

	t.Run("StoreError", func(t *testing.T) {
		helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
			return nil, errors.New("failed to initialize store")
		})
		t.Cleanup(helmtools.ResetHelmStoreFn)

		deps := makeHelmDeps(nil)
		tool := helmtools.GetValuesTool{}
		env, err := tool.Execute(context.Background(), helmtools.GetValuesArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, env.Outcome)
		require.Contains(t, env.Summary, "failed to initialize store")
	})
}

// ── Execute: GetManifestTool Tests ──────────────────────────────────────────

func TestGetManifestTool_Execute(t *testing.T) {
	t.Run("SuccessWithScrub", func(t *testing.T) {
		store := newMemStore()
		r1 := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Manifest:  "apiVersion: v1\nkind: Secret\nmetadata:\n  name: my-sec\nstringData:\n  password: super-secret-password-123\n",
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
		}
		require.NoError(t, store.Create(r1))

		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.GetManifestTool{}

		env, err := tool.Execute(context.Background(), helmtools.GetManifestArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)

		var res string
		require.NoError(t, json.Unmarshal(env.Data, &res))
		require.Contains(t, res, "password:")
		require.NotContains(t, res, "super-secret-password-123")
		require.Contains(t, res, "[REDACTED")
	})

	t.Run("NotFound", func(t *testing.T) {
		store := newMemStore()
		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.GetManifestTool{}

		env, err := tool.Execute(context.Background(), helmtools.GetManifestArgs{Namespace: "default", Release: "app", Revision: 5}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	})

	t.Run("Truncation", func(t *testing.T) {
		store := newMemStore()
		largeManifest := strings.Repeat("y", 1000)
		r := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Manifest:  largeManifest,
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
		}
		require.NoError(t, store.Create(r))

		useStore(t, store)
		deps := makeHelmDeps(nil)
		deps.Limits.MaxToolBytes = 200 // Force truncation

		tool := helmtools.GetManifestTool{}
		env, err := tool.Execute(context.Background(), helmtools.GetManifestArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)
		require.True(t, env.Truncated)
		require.Contains(t, env.Summary, "truncated")

		var res string
		require.NoError(t, json.Unmarshal(env.Data, &res))
		require.Less(t, len(res), 1000)
		require.True(t, strings.HasSuffix(res, "…") || strings.Contains(res, "truncated"))
	})

	t.Run("StoreError", func(t *testing.T) {
		helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
			return nil, errors.New("failed to initialize store")
		})
		t.Cleanup(helmtools.ResetHelmStoreFn)

		deps := makeHelmDeps(nil)
		tool := helmtools.GetManifestTool{}
		env, err := tool.Execute(context.Background(), helmtools.GetManifestArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, env.Outcome)
		require.Contains(t, env.Summary, "failed to initialize store")
	})
}

// ── Execute: ReleaseHistoryTool Tests ───────────────────────────────────────

func TestReleaseHistoryTool_Execute(t *testing.T) {
	t.Run("SuccessSorted", func(t *testing.T) {
		store := newMemStore()
		r2 := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   2,
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed, Description: "Upgrade"},
			Chart: &helmchart.Chart{
				Metadata: &helmchart.Metadata{Name: "chart", Version: "1.1.0"},
			},
		}
		r1 := &helmrelease.Release{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Info:      &helmrelease.Info{Status: helmrelease.StatusSuperseded, Description: "Install"},
			Chart: &helmchart.Chart{
				Metadata: &helmchart.Metadata{Name: "chart", Version: "1.0.0"},
			},
		}

		// Create out of order to verify sorting
		require.NoError(t, store.Create(r2))
		require.NoError(t, store.Create(r1))

		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.ReleaseHistoryTool{}

		env, err := tool.Execute(context.Background(), helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeOK, env.Outcome)
		require.Contains(t, env.Summary, "2 revision(s)")

		var res []helmtools.HistorySummary
		require.NoError(t, json.Unmarshal(env.Data, &res))
		require.Len(t, res, 2)

		// Assert sorted by version ascending
		require.Equal(t, 1, res[0].Revision)
		require.Equal(t, "Install", res[0].Description)
		require.Equal(t, "1.0.0", res[0].ChartVersion)

		require.Equal(t, 2, res[1].Revision)
		require.Equal(t, "Upgrade", res[1].Description)
		require.Equal(t, "1.1.0", res[1].ChartVersion)
	})

	t.Run("NotFound", func(t *testing.T) {
		store := newMemStore()
		useStore(t, store)
		deps := makeHelmDeps(nil)
		tool := helmtools.ReleaseHistoryTool{}

		env, err := tool.Execute(context.Background(), helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	})

	t.Run("StoreError", func(t *testing.T) {
		helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
			return nil, errors.New("failed to initialize store")
		})
		t.Cleanup(helmtools.ResetHelmStoreFn)

		deps := makeHelmDeps(nil)
		tool := helmtools.ReleaseHistoryTool{}
		env, err := tool.Execute(context.Background(), helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, env.Outcome)
		require.Contains(t, env.Summary, "failed to initialize store")
	})
}

func TestMapHelmError(t *testing.T) {
	err := errors.New("injected error")
	env := helmtools.MapHelmError(err, "my-ns", "")
	require.Equal(t, tools.OutcomeError, env.Outcome)

	k8sErr := k8serrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, "helm-secrets")
	env = helmtools.MapHelmError(k8sErr, "my-ns", "")
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Equal(t, "helm releases in namespace \"my-ns\": secrets \"helm-secrets\" not found", env.Summary)

	env = helmtools.MapHelmError(k8sErr, "my-ns", "my-rel")
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Equal(t, "release my-ns/my-rel: secrets \"helm-secrets\" not found", env.Summary)

	// test helmdriver.ErrReleaseNotFound with empty release
	env = helmtools.MapHelmError(helmdriver.ErrReleaseNotFound, "my-ns", "")
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Contains(t, env.Summary, "helm releases in namespace \"my-ns\"")

	// test helmdriver.ErrReleaseNotFound with non-empty release
	env = helmtools.MapHelmError(helmdriver.ErrReleaseNotFound, "my-ns", "my-rel")
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Contains(t, env.Summary, "release my-ns/my-rel")

	// test errNoSuchRevision with non-empty release
	env = helmtools.MapHelmError(helmtools.ErrNoSuchRevision, "my-ns", "my-rel")
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Contains(t, env.Summary, "release my-ns/my-rel")

	// test k8serrors.IsForbidden
	forbidErr := k8serrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "helm-secrets", errors.New("forbidden"))
	env = helmtools.MapHelmError(forbidErr, "my-ns", "")
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)

	// test k8serrors.IsUnauthorized
	unauthErr := k8serrors.NewUnauthorized("unauthorized")
	env = helmtools.MapHelmError(unauthErr, "my-ns", "")
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

func TestScrubValues(t *testing.T) {
	t.Run("NilValues", func(t *testing.T) {
		require.Nil(t, helmtools.ScrubValues(nil, false))
	})

	t.Run("ComprehensiveScrub", func(t *testing.T) {
		input := map[string]interface{}{
			"normal_key": "normal_value",
			"password":   "secret-pass",
			"secret":     12345, // sensitive key name, non-string value (should be redacted now)
			"nested_map": map[string]interface{}{
				"aws_key": "aws_access_key_id=AKIAIOSFODNN7EXAMPLE",
			},
			"normal_array": []interface{}{
				"aws_access_key_id=AKIAIOSFODNN7EXAMPLE",
				123,
				map[string]interface{}{
					"token": "sensitive-token",
				},
				[]interface{}{
					"aws_access_key_id=AKIAIOSFODNN7EXAMPLE",
				},
			},
			"password_list": []interface{}{
				"pass1",
				"pass2",
				999, // default value in sensitive slice (should be redacted now)
			},
			"password_object": map[string]interface{}{
				"value": "rawsecret",
				"nested_list": []interface{}{
					"nestedsecret",
				},
			},
			"normal_bytes": []byte("aws_access_key_id=AKIAIOSFODNN7EXAMPLE"), // non-sensitive key but contains secret bytes
			"secret_bytes": []byte("some-secret-token"),                      // sensitive key containing bytes
		}

		res := helmtools.ScrubValues(input, false)
		require.NotNil(t, res)

		// Assertions
		require.Equal(t, "normal_value", res["normal_key"])
		require.Equal(t, "[REDACTED]", res["password"])
		require.Equal(t, "[REDACTED]", res["secret"]) // successfully redacted scalar int

		nested := res["nested_map"].(map[string]interface{})
		require.Contains(t, nested["aws_key"].(string), "[REDACTED]")

		normArr := res["normal_array"].([]interface{})
		require.Contains(t, normArr[0].(string), "[REDACTED]")
		require.Equal(t, 123, normArr[1])

		arrMap := normArr[2].(map[string]interface{})
		require.Equal(t, "[REDACTED]", arrMap["token"])

		nestedArr := normArr[3].([]interface{})
		require.Contains(t, nestedArr[0].(string), "[REDACTED]")

		passList := res["password_list"].([]interface{})
		require.Equal(t, "[REDACTED]", passList[0])
		require.Equal(t, "[REDACTED]", passList[1])
		require.Equal(t, "[REDACTED]", passList[2]) // successfully redacted scalar int in sensitive slice

		passObj := res["password_object"].(map[string]interface{})
		require.Equal(t, "[REDACTED]", passObj["value"])

		nestedSecrets := passObj["nested_list"].([]interface{})
		require.Equal(t, "[REDACTED]", nestedSecrets[0])

		require.Contains(t, res["normal_bytes"].(string), "[REDACTED]") // correctly scrubbed []byte value
		require.Equal(t, "[REDACTED]", res["secret_bytes"])             // successfully redacted []byte under sensitive key
	})
}

func TestHelmInspectTools_ContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	deps := makeHelmDeps(nil)

	t.Run("ListReleases", func(t *testing.T) {
		tool := helmtools.ListReleasesTool{}
		_, err := tool.Execute(ctx, helmtools.ListReleasesArgs{}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("GetValues", func(t *testing.T) {
		tool := helmtools.GetValuesTool{}
		_, err := tool.Execute(ctx, helmtools.GetValuesArgs{Namespace: "default", Release: "app"}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("GetManifest", func(t *testing.T) {
		tool := helmtools.GetManifestTool{}
		_, err := tool.Execute(ctx, helmtools.GetManifestArgs{Namespace: "default", Release: "app"}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("ReleaseHistory", func(t *testing.T) {
		tool := helmtools.ReleaseHistoryTool{}
		_, err := tool.Execute(ctx, helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})
}

type nilHistoryDriver struct {
	helmdriver.Driver
}

func (d nilHistoryDriver) History(_ string) ([]*helmrelease.Release, error) {
	return []*helmrelease.Release{
		nil,
		{
			Name:      "app",
			Namespace: "default",
			Version:   1,
			Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
		},
	}, nil
}

func TestReleaseHistoryTool_Execute_WithNilReleases(t *testing.T) {
	drv := nilHistoryDriver{Driver: helmdriver.NewMemory()}
	store := helmstorage.Init(drv)

	r1 := &helmrelease.Release{
		Name:      "app",
		Namespace: "default",
		Version:   1,
		Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
	}
	require.NoError(t, store.Create(r1))

	useStore(t, store)
	deps := makeHelmDeps(nil)
	tool := helmtools.ReleaseHistoryTool{}

	env, err := tool.Execute(context.Background(), helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var res []helmtools.HistorySummary
	require.NoError(t, json.Unmarshal(env.Data, &res))
	require.Len(t, res, 1)
	require.Equal(t, 1, res[0].Revision)
}

func TestReleaseHistoryTool_Validate_InvalidArgs(t *testing.T) {
	tool := helmtools.ReleaseHistoryTool{}
	_, env := tool.Validate(json.RawMessage(`{"namespace":"","release":"app"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetManifestTool_Validate_InvalidArgs(t *testing.T) {
	tool := helmtools.GetManifestTool{}
	_, env := tool.Validate(json.RawMessage(`{"namespace":"default","release":"app","revision":-5}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "revision must be >= 0")
}

func TestGetValuesTool_Execute_NilConfig(t *testing.T) {
	store := newMemStore()
	r := &helmrelease.Release{
		Name:      "app",
		Namespace: "default",
		Version:   1,
		Config:    nil,
		Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
	}
	require.NoError(t, store.Create(r))

	useStore(t, store)
	deps := makeHelmDeps(nil)
	tool := helmtools.GetValuesTool{}

	env, err := tool.Execute(context.Background(), helmtools.GetValuesArgs{Namespace: "default", Release: "app"}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestListReleasesTool_Execute_WithNilReleasesAndNilChart(t *testing.T) {
	store := newMemStore()
	r1 := &helmrelease.Release{
		Name:      "app1",
		Namespace: "default",
		Version:   1,
		Chart:     nil,
		Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
	}
	require.NoError(t, store.Create(r1))

	helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
		return store, nil
	})
	t.Cleanup(helmtools.ResetHelmStoreFn)

	deps := makeHelmDeps(nil)
	tool := helmtools.ListReleasesTool{}

	env, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

type contextCancelDriver struct {
	helmdriver.Driver
}

func (d contextCancelDriver) List(_ func(*helmrelease.Release) bool) ([]*helmrelease.Release, error) {
	return nil, context.Canceled
}

func (d contextCancelDriver) Get(_ string) (*helmrelease.Release, error) {
	return nil, context.Canceled
}

func (d contextCancelDriver) History(_ string) ([]*helmrelease.Release, error) {
	return nil, context.Canceled
}

func (d contextCancelDriver) Query(_ map[string]string) ([]*helmrelease.Release, error) {
	return nil, context.Canceled
}

func TestHelmInspectTools_ContextErrorDuringStoreOperations(t *testing.T) {
	drv := contextCancelDriver{Driver: helmdriver.NewMemory()}
	store := helmstorage.Init(drv)
	useStore(t, store)

	deps := makeHelmDeps(nil)

	t.Run("ListReleases", func(t *testing.T) {
		tool := helmtools.ListReleasesTool{}
		_, err := tool.Execute(context.Background(), helmtools.ListReleasesArgs{}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("GetValues", func(t *testing.T) {
		tool := helmtools.GetValuesTool{}
		_, err := tool.Execute(context.Background(), helmtools.GetValuesArgs{Namespace: "default", Release: "app"}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("GetManifest", func(t *testing.T) {
		tool := helmtools.GetManifestTool{}
		_, err := tool.Execute(context.Background(), helmtools.GetManifestArgs{Namespace: "default", Release: "app"}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("ReleaseHistory", func(t *testing.T) {
		tool := helmtools.ReleaseHistoryTool{}
		_, err := tool.Execute(context.Background(), helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestReleaseHistoryTool_Execute_HelmStoreFnContextError(t *testing.T) {
	helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
		return nil, context.Canceled
	})
	t.Cleanup(helmtools.ResetHelmStoreFn)

	deps := makeHelmDeps(nil)
	tool := helmtools.ReleaseHistoryTool{}
	_, err := tool.Execute(context.Background(), helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
	require.ErrorIs(t, err, context.Canceled)
}

func TestReleaseHistoryTool_Execute_ContextCancelledMidExecution(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
		cancel()
		return newMemStore(), nil
	})
	t.Cleanup(helmtools.ResetHelmStoreFn)

	deps := makeHelmDeps(nil)
	tool := helmtools.ReleaseHistoryTool{}
	_, err := tool.Execute(ctx, helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
	require.ErrorIs(t, err, context.Canceled)
}

type cancelMidHistoryDriver struct {
	helmdriver.Driver
	cancel func()
}

func (d cancelMidHistoryDriver) History(_ string) ([]*helmrelease.Release, error) {
	d.cancel()
	return nil, context.Canceled
}

func (d cancelMidHistoryDriver) Query(_ map[string]string) ([]*helmrelease.Release, error) {
	d.cancel()
	return nil, context.Canceled
}

func TestReleaseHistoryTool_Execute_ContextCancelledDuringHistory(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drv := cancelMidHistoryDriver{Driver: helmdriver.NewMemory(), cancel: cancel}
	store := helmstorage.Init(drv)

	r := &helmrelease.Release{
		Name:      "app",
		Namespace: "default",
		Version:   1,
		Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
	}
	require.NoError(t, store.Create(r))
	useStore(t, store)

	deps := makeHelmDeps(nil)
	tool := helmtools.ReleaseHistoryTool{}
	_, err := tool.Execute(ctx, helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
	require.ErrorIs(t, err, context.Canceled)
}

func TestReleaseHistoryTool_Execute_Truncation(t *testing.T) {
	store := newMemStore()
	r := &helmrelease.Release{
		Name:      "app",
		Namespace: "default",
		Version:   1,
		Info:      &helmrelease.Info{Status: helmrelease.StatusDeployed},
	}
	require.NoError(t, store.Create(r))
	useStore(t, store)

	deps := makeHelmDeps(nil)
	deps.Limits.MaxToolBytes = 5

	tool := helmtools.ReleaseHistoryTool{}
	env, err := tool.Execute(context.Background(), helmtools.ReleaseHistoryArgs{Namespace: "default", Release: "app"}, deps)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, tools.OutputTruncatedSuffix)
}
