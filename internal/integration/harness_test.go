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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// envEnable is the environment variable that opts a run into the integration
// suite. Any value other than "1" skips every test in this package.
const envEnable = "INTEGRATION"

// kindClusterName is the name used when the harness provisions a throwaway
// kind cluster. Override with OPSLLAMA_KIND_CLUSTER.
const kindClusterName = "opsllama-integration"

// testNamespace is the namespace every scenario fixture is deployed into.
// It must match the namespace declared in deploy/scenarios/*.yaml.
const testNamespace = "sre-demo"

// harness is the shared, process-wide fixture built once in TestMain and
// consumed by every test through the package-level `env` variable.
type harness struct {
	clients        *clients.KubeClients
	kubeconfigPath string
	scenariosDir   string
	// createdCluster is true when the harness provisioned the kind cluster and
	// is therefore responsible for deleting it during teardown.
	createdCluster bool
}

// env is the package-global harness. It is nil when the suite is disabled, in
// which case each test calls requireEnabled and skips before touching it.
var env *harness

// TestMain gates the whole package on INTEGRATION=1. When enabled it builds a
// live cluster (or reuses one from KUBECONFIG), applies the scenario fixtures,
// runs the tests, and tears the cluster down afterwards.
func TestMain(m *testing.M) {
	if os.Getenv(envEnable) != "1" {
		// Disabled: tests still execute but each one skips immediately.
		os.Exit(m.Run())
	}

	h, err := setup()
	if err != nil {
		fmt.Fprintf(os.Stderr, "integration: setup failed: %v\n", err)
		os.Exit(1)
	}
	env = h

	code := m.Run()

	if err := h.teardown(); err != nil {
		fmt.Fprintf(os.Stderr, "integration: teardown failed: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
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

// setup provisions (or reuses) a cluster, applies fixtures, and returns a ready
// harness. The caller owns teardown.
func setup() (*harness, error) {
	scenariosDir, err := locateScenariosDir()
	if err != nil {
		return nil, err
	}

	h := &harness{scenariosDir: scenariosDir}

	if kubeconfig := os.Getenv("KUBECONFIG"); kubeconfig != "" && clusterReachable(kubeconfig) {
		// Reuse the caller-provided cluster; never delete it.
		h.kubeconfigPath = kubeconfig
	} else {
		if err := h.provisionKind(); err != nil {
			return nil, err
		}
	}

	kc, err := clients.NewKubeClientsFromKubeconfig(h.kubeconfigPath, "")
	if err != nil {
		_ = h.teardown()
		return nil, fmt.Errorf("build kube clients: %w", err)
	}
	h.clients = kc

	if err := h.applyFixtures(); err != nil {
		_ = h.teardown()
		return nil, fmt.Errorf("apply fixtures: %w", err)
	}
	return h, nil
}

// provisionKind creates the kind cluster (unless it already exists) and writes
// its kubeconfig to a temp file owned by the harness.
func (h *harness) provisionKind() error {
	if _, err := exec.LookPath("kind"); err != nil {
		return fmt.Errorf("kind not found on PATH (required unless KUBECONFIG points at a reachable cluster): %w", err)
	}

	name := clusterName()
	exists, err := kindClusterExists(name)
	if err != nil {
		return err
	}
	if !exists {
		if out, err := runCmd(5*time.Minute, "kind", "create", "cluster", "--name", name, "--wait", "120s"); err != nil {
			return fmt.Errorf("kind create cluster: %w\n%s", err, out)
		}
		h.createdCluster = true
	}

	f, err := os.CreateTemp("", "opsllama-kubeconfig-*.yaml")
	if err != nil {
		return err
	}
	path := f.Name()
	_ = f.Close()

	out, err := runCmd(time.Minute, "kind", "export", "kubeconfig", "--name", name, "--kubeconfig", path)
	if err != nil {
		return fmt.Errorf("kind export kubeconfig: %w\n%s", err, out)
	}
	h.kubeconfigPath = path
	return nil
}

// applyFixtures applies the namespace first (so dependent objects have a home)
// and then every scenario manifest in the directory.
func (h *harness) applyFixtures() error {
	nsFile := filepath.Join(h.scenariosDir, "namespace.yaml")
	if out, err := h.kubectl(2*time.Minute, "apply", "-f", nsFile); err != nil {
		return fmt.Errorf("apply namespace: %w\n%s", err, out)
	}
	if out, err := h.kubectl(2*time.Minute, "apply", "-f", h.scenariosDir); err != nil {
		return fmt.Errorf("apply scenarios: %w\n%s", err, out)
	}
	return nil
}

// teardown deletes the kind cluster when the harness created it (unless the
// caller asked to keep it via OPSLLAMA_KEEP_CLUSTER=1) and removes the temp
// kubeconfig.
func (h *harness) teardown() error {
	if h == nil {
		return nil
	}
	var firstErr error
	if h.createdCluster && os.Getenv("OPSLLAMA_KEEP_CLUSTER") != "1" {
		if out, err := runCmd(3*time.Minute, "kind", "delete", "cluster", "--name", clusterName()); err != nil {
			firstErr = fmt.Errorf("kind delete cluster: %w\n%s", err, out)
		}
	}
	// Only remove a kubeconfig the harness itself created (temp file), never the
	// caller's KUBECONFIG.
	if h.createdCluster && h.kubeconfigPath != "" {
		_ = os.Remove(h.kubeconfigPath)
	}
	return firstErr
}

// kubectl runs kubectl against the harness kubeconfig.
func (h *harness) kubectl(timeout time.Duration, args ...string) (string, error) {
	full := append([]string{"--kubeconfig", h.kubeconfigPath}, args...)
	return runCmd(timeout, "kubectl", full...)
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

func clusterName() string {
	if n := os.Getenv("OPSLLAMA_KIND_CLUSTER"); n != "" {
		return n
	}
	return kindClusterName
}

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

// clusterReachable reports whether the API server in kubeconfig answers a
// version request within a short timeout.
func clusterReachable(kubeconfig string) bool {
	out, err := runCmd(20*time.Second, "kubectl", "--kubeconfig", kubeconfig, "version", "-o", "json")
	return err == nil && len(out) > 0
}

// kindClusterExists reports whether a kind cluster named `name` is present.
func kindClusterExists(name string) (bool, error) {
	out, err := runCmd(time.Minute, "kind", "get", "clusters")
	if err != nil {
		return false, fmt.Errorf("kind get clusters: %w\n%s", err, out)
	}
	for _, line := range splitLines(out) {
		if line == name {
			return true, nil
		}
	}
	return false, nil
}

// runCmd executes name+args with a timeout, returning combined output.
func runCmd(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// Test-only harness: name+args are constant tool invocations (kind/kubectl),
	// never derived from untrusted input.
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // controlled test command
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, trimCR(s[start:i]))
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, trimCR(s[start:]))
	}
	return lines
}

func trimCR(s string) string {
	if n := len(s); n > 0 && s[n-1] == '\r' {
		return s[:n-1]
	}
	return s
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
