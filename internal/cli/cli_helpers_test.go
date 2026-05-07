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

package cli

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/config"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/telemetry"
)

// ─── buildToolRegistry ────────────────────────────────────────────────────────

func TestBuildToolRegistry_NoRollout(t *testing.T) {
	cfg := &config.Config{EnableRolloutRestart: false}
	reg := buildToolRegistry(cfg, slog.Default())
	assert.NotNil(t, reg)
}

func TestBuildToolRegistry_WithRollout(t *testing.T) {
	cfg := &config.Config{EnableRolloutRestart: true}
	reg := buildToolRegistry(cfg, slog.Default())
	assert.NotNil(t, reg)
}

// ─── connectKubernetes ────────────────────────────────────────────────────────

func TestConnectKubernetes_AmbiguousFlags_ReturnsError(t *testing.T) {
	cfg := &config.Config{Cluster: "my-cluster", Kubeconfig: "/some/path"}
	_, _, err := connectKubernetes(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ambiguous")
}

func TestConnectKubernetes_NoFlags_FallsBackToKubeconfig(t *testing.T) {
	// Point at a guaranteed-absent path so the test is deterministic regardless
	// of whether a real ~/.kube/config exists in the environment.
	cfg := &config.Config{Kubeconfig: "/no/such/kubeconfig/file"}
	_, _, err := connectKubernetes(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kubernetes")
}

func TestConnectKubernetes_EKSPath_ReturnsError(t *testing.T) {
	// Point the EKS client at a local httptest server that always returns 403
	// so DescribeCluster fails offline, covering the error-return path in
	// connectViaEKS without making real AWS API calls.
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	t.Setenv("AWS_ENDPOINT_URL_EKS", srv.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "fake-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-secret")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	cfg := &config.Config{Cluster: "test-cluster", Region: "us-east-1"}
	_, _, err := connectKubernetes(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	assert.Positive(t, requests.Load(), "AWS_ENDPOINT_URL_EKS must be honoured: local server received no requests")
}

func TestConnectViaEKS_NoRegion_ReturnsError(t *testing.T) {
	// Disable all region sources so NewAWSClients returns "region is required",
	// covering the early-return error path in connectViaEKS.
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	dir := t.TempDir()
	blankCfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankCfg, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", blankCfg)

	cfg := &config.Config{Cluster: "test-cluster"} // no Region
	_, _, err := connectViaEKS(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "region")
}

// ─── connectViaKubeconfig ─────────────────────────────────────────────────────

func TestConnectViaKubeconfig_ValidKubeconfig_Succeeds(t *testing.T) {
	kubeconfig := `
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://localhost:6443
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: token-user
  name: test
current-context: test
users:
- name: token-user
  user:
    token: fake-token
`
	dir := t.TempDir()
	f := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(f, []byte(kubeconfig), 0o600))

	cfg := &config.Config{Kubeconfig: f}
	kc, err := connectViaKubeconfig(cfg, slog.Default())
	require.NoError(t, err)
	assert.NotNil(t, kc)
}

func TestConnectViaKubeconfig_NonExistentPath(t *testing.T) {
	cfg := &config.Config{Kubeconfig: "/no/such/kubeconfig/file"}
	_, err := connectViaKubeconfig(cfg, slog.Default())
	require.Error(t, err)
}

func TestConnectViaKubeconfig_EmptyPath_FallsBackToDefault(t *testing.T) {
	// Empty Kubeconfig triggers the clientcmd.RecommendedHomeFile fallback branch.
	// In CI ~/.kube/config does not exist → error; in a dev environment it may
	// succeed. Either outcome is valid; what matters is the branch is exercised.
	cfg := &config.Config{}
	kc, err := connectViaKubeconfig(cfg, slog.Default())
	if err != nil {
		assert.Contains(t, err.Error(), "kubernetes")
	} else {
		assert.NotNil(t, kc)
	}
}

func TestConnectViaKubeconfig_ExecPluginInPath_Rejected(t *testing.T) {
	kubeconfig := `
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://localhost:6443
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: exec-user
  name: test
current-context: test
users:
- name: exec-user
  user:
    exec:
      command: aws
      args: ["eks", "get-token"]
      apiVersion: client.authentication.k8s.io/v1beta1
`
	dir := t.TempDir()
	f := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(f, []byte(kubeconfig), 0o600))

	cfg := &config.Config{Kubeconfig: f}
	_, err := connectViaKubeconfig(cfg, slog.Default())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exec plugin")
}

// ─── buildDeps ────────────────────────────────────────────────────────────────

func TestBuildDeps_ReturnsPopulatedDeps(t *testing.T) {
	def := guard.DefaultBudget()
	cfg := &config.Config{
		Cluster:   "test-cluster",
		Namespace: "default",
		Region:    "us-east-1",
		Budget:    def,
	}
	kc := &clients.KubeClients{} // Kube and Metrics fields are nil interfaces; that is fine.
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	deps := buildDeps(cfg, "run-abc", kc, nil, audit.Nop{}, tel, slog.Default())

	assert.Equal(t, "test-cluster", deps.Target.Cluster)
	assert.Equal(t, "default", deps.Target.Namespace)
	assert.Equal(t, "us-east-1", deps.Target.Region)
	assert.NotNil(t, deps.Breakers)
	assert.NotNil(t, deps.State)
	assert.Equal(t, "run-abc", deps.RunID)
}
