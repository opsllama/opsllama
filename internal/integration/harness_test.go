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

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/tools"
)

const (
	// envEnable is the environment variable that opts a run into the integration
	// suite. Any value other than "1" skips every test in this package.
	envEnable = "INTEGRATION"

	// testNamespace is the namespace every scenario fixture is deployed into.
	// It must match the namespace declared in deploy/scenarios/*.yaml.
	testNamespace = "sre-demo"

	// fieldManager identifies this suite as the owner of server-side-applied
	// fixture objects.
	fieldManager = "opsllama-integration"
)

// harness is the shared, process-wide fixture built once in TestMain and
// consumed by every test through the package-level `env` variable.
//
// The harness deliberately uses only typed/dynamic client-go clients — never
// os/exec — to stay consistent with the project's no-shell tooling rules.
// Cluster lifecycle (creating/deleting a kind cluster) is owned by
// scripts/integration-cluster.sh and the "Integration (kind)" CI workflow; the
// harness simply connects to whatever cluster KUBECONFIG points at and applies
// the scenario fixtures via the Kubernetes API.
type harness struct {
	clients      *clients.KubeClients
	scenariosDir string
}

// env is the package-global harness. It is nil when the suite is disabled, in
// which case each test calls requireEnabled and skips before touching it.
var env *harness

// TestMain gates the whole package on INTEGRATION=1. When enabled it connects
// to the cluster from KUBECONFIG, applies the scenario fixtures, runs the
// tests, and removes the fixture namespace afterwards.
func TestMain(m *testing.M) {
	if os.Getenv(envEnable) != "1" {
		// Disabled: tests still execute but each one skips immediately.
		os.Exit(m.Run())
	}

	h, err := setup()
	if err != nil {
		fmt.Fprintf(os.Stderr, "integration: setup failed: %v\n", err)
		fmt.Fprintln(os.Stderr, "integration: ensure a cluster is reachable — run scripts/integration-cluster.sh up and export the printed KUBECONFIG")
		os.Exit(1)
	}
	env = h

	code := m.Run()

	h.teardown()
	os.Exit(code)
}

// requireEnabled skips the calling test unless the suite was enabled and a
// harness is available.
func requireEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv(envEnable) != "1" || env == nil {
		t.Skipf("integration tests disabled; set %s=1 to enable", envEnable)
	}
}

// setup connects to the cluster, verifies reachability, applies fixtures, and
// returns a ready harness.
func setup() (*harness, error) {
	scenariosDir, err := locateScenariosDir()
	if err != nil {
		return nil, err
	}

	// An empty path makes the loader fall back to KUBECONFIG / ~/.kube/config.
	kc, err := clients.NewKubeClientsFromKubeconfig(context.Background(), os.Getenv("KUBECONFIG"), "", "")
	if err != nil {
		return nil, fmt.Errorf("build kube clients: %w", err)
	}

	// Probe reachability with a short, context-bound request so an unreachable
	// API server fails fast instead of blocking on client-go's default timeout.
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer probeCancel()
	if err := kc.Kube.Discovery().RESTClient().Get().AbsPath("/version").Do(probeCtx).Error(); err != nil {
		return nil, fmt.Errorf("cluster not reachable: %w", err)
	}

	// Fixtures run against a freshly-created kind cluster (discovery warm-up plus
	// several multi-document manifests), so give them their own, more generous
	// budget instead of sharing the short reachability deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	h := &harness{clients: kc, scenariosDir: scenariosDir}
	if err := h.applyFixtures(ctx); err != nil {
		return nil, fmt.Errorf("apply fixtures: %w", err)
	}
	return h, nil
}

// applyFixtures server-side-applies the namespace first (so namespaced objects
// have a home) and then every manifest in the scenarios directory.
func (h *harness) applyFixtures(ctx context.Context) error {
	mapper, err := h.restMapper()
	if err != nil {
		return err
	}

	nsFile := filepath.Join(h.scenariosDir, "namespace.yaml")
	if err := h.applyManifest(ctx, mapper, nsFile); err != nil {
		return fmt.Errorf("apply namespace: %w", err)
	}

	entries, err := os.ReadDir(h.scenariosDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		// namespace.yaml was already applied above; skip the duplicate apply.
		if e.Name() == "namespace.yaml" {
			continue
		}
		path := filepath.Join(h.scenariosDir, e.Name())
		if err := h.applyManifest(ctx, mapper, path); err != nil {
			return fmt.Errorf("apply %s: %w", e.Name(), err)
		}
	}
	return nil
}

// restMapper builds a discovery-backed REST mapper so arbitrary GVKs in the
// fixtures can be resolved to resources.
func (h *harness) restMapper() (apimeta.RESTMapper, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(h.clients.RESTConfig)
	if err != nil {
		return nil, fmt.Errorf("discovery client: %w", err)
	}
	groups, err := restmapper.GetAPIGroupResources(dc)
	if err != nil {
		return nil, fmt.Errorf("discover API groups: %w", err)
	}
	return restmapper.NewDiscoveryRESTMapper(groups), nil
}

// applyManifest decodes a (possibly multi-document) YAML file and server-side
// applies each object via the dynamic client.
func (h *harness) applyManifest(ctx context.Context, mapper apimeta.RESTMapper, path string) error {
	f, err := os.Open(path) //nolint:gosec // fixture path is a fixed, repo-local file
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		obj := &unstructured.Unstructured{}
		if err := dec.Decode(obj); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("decode: %w", err)
		}
		if len(obj.Object) == 0 {
			continue
		}
		if err := h.applyObject(ctx, mapper, obj); err != nil {
			return err
		}
	}
}

// applyObject resolves the object's resource and namespace scope, then performs
// a server-side apply.
func (h *harness) applyObject(ctx context.Context, mapper apimeta.RESTMapper, obj *unstructured.Unstructured) error {
	gvk := obj.GroupVersionKind()
	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return fmt.Errorf("rest mapping for %s: %w", gvk, err)
	}

	var ri dynamic.ResourceInterface
	if mapping.Scope.Name() == apimeta.RESTScopeNameNamespace {
		ns := obj.GetNamespace()
		if ns == "" {
			ns = testNamespace
		}
		ri = h.clients.Dynamic.Resource(mapping.Resource).Namespace(ns)
	} else {
		ri = h.clients.Dynamic.Resource(mapping.Resource)
	}

	data, err := obj.MarshalJSON()
	if err != nil {
		return err
	}
	force := true
	_, err = ri.Patch(ctx, obj.GetName(), types.ApplyPatchType, data, metav1.PatchOptions{
		FieldManager: fieldManager,
		Force:        &force,
	})
	if err != nil {
		return fmt.Errorf("apply %s/%s: %w", gvk.Kind, obj.GetName(), err)
	}
	return nil
}

// teardown removes the fixture namespace on a best-effort basis so repeated
// runs against a reused cluster start clean. Set OPSLLAMA_KEEP_FIXTURES=1 to
// leave the namespace in place for debugging.
func (h *harness) teardown() {
	if h == nil || os.Getenv("OPSLLAMA_KEEP_FIXTURES") == "1" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	propagation := metav1.DeletePropagationBackground
	_ = h.clients.Kube.CoreV1().Namespaces().Delete(ctx, testNamespace, metav1.DeleteOptions{
		PropagationPolicy: &propagation,
	})
}

// deps builds a tools.Deps wired to the live cluster with sensible per-run
// limits. A fresh ToolState is returned each call so cached probes don't leak
// between tests.
func (h *harness) deps() tools.Deps {
	return tools.Deps{
		Kube:       h.clients.Kube,
		Metrics:    h.clients.Metrics,
		Dynamic:    h.clients.Dynamic,
		RESTConfig: h.clients.RESTConfig,
		Target:     tools.Target{Namespace: testNamespace},
		Limits:     tools.Limits{MaxToolBytes: 1 << 20, MaxLogBytes: 256 * 1024, MaxItems: 200},
		Clock:      tools.RealClocker{},
		State:      &tools.ToolState{},
	}
}

// --- small helpers ---------------------------------------------------------

// locateScenariosDir walks up from the package directory to the repo root and
// returns the absolute path to deploy/scenarios.
func locateScenariosDir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := wd
	for {
		candidate := filepath.Join(dir, "deploy", "scenarios")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not locate deploy/scenarios above %s", wd)
		}
		dir = parent
	}
}

// runTool validates and executes a tool against the live cluster, failing the
// test on validation or transport errors.
func runTool(t *testing.T, tool tools.Tool, args any) tools.Envelope {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args for %s: %v", tool.Name(), err)
	}
	parsed, env := tool.Validate(raw)
	if env != nil {
		t.Fatalf("%s validation rejected args: %s", tool.Name(), env.Summary)
	}
	out, err := tool.Execute(context.Background(), parsed, harnessDeps(t))
	if err != nil {
		t.Fatalf("%s execute returned transport error: %v", tool.Name(), err)
	}
	return out
}

// harnessDeps returns deps for the active harness, failing if it is unset.
func harnessDeps(t *testing.T) tools.Deps {
	t.Helper()
	if env == nil {
		t.Fatal("harness not initialised")
	}
	return env.deps()
}
