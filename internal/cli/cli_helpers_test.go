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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/stretchr/testify/require"

	"github.com/spf13/viper"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/audit"
	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/telemetry"
	"github.com/opsllama/opsllama/internal/testfakes"
)

// stubEKS is a clients.EKSAPI implementation that returns canned results,
// letting EKS-path tests run without the AWS SDK or any network access.
type stubEKS struct {
	describeErr error
	describeOut *eks.DescribeClusterOutput
}

func (s *stubEKS) DescribeCluster(_ context.Context, _ *eks.DescribeClusterInput, _ ...func(*eks.Options)) (*eks.DescribeClusterOutput, error) {
	return s.describeOut, s.describeErr
}

func (s *stubEKS) ListClusters(_ context.Context, _ *eks.ListClustersInput, _ ...func(*eks.Options)) (*eks.ListClustersOutput, error) {
	return &eks.ListClustersOutput{}, nil
}

// stubNewAWSClients replaces the package-level newAWSClients factory with one
// that returns an AWSClients backed by the given stub EKS client, restoring the
// original when the test finishes.
func stubNewAWSClients(t *testing.T, stub *stubEKS) {
	t.Helper()
	orig := newAWSClients
	t.Cleanup(func() { newAWSClients = orig })
	newAWSClients = func(_ context.Context, _, _, _ string) (*clients.AWSClients, error) {
		return &clients.AWSClients{EKS: stub}, nil
	}
}

const validKubeconfigYAML = `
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

// ─── buildToolRegistry ────────────────────────────────────────────────────────

// The rollout gates guard write-capable tools, so these assert both halves:
// present when the flag is on, and absent when it is off. Asserting only
// NotNil(reg) — as these did — would pass even if the write tools were
// registered unconditionally, which is the failure that actually matters.
func TestBuildToolRegistry_RolloutGates(t *testing.T) {
	restartTools := []string{"k8s_rollout_restart", "k8s_watch_rollout_status", "k8s_poll_operation"}
	undoTools := []string{"k8s_rollout_undo"}

	t.Run("all rollout gates off", func(t *testing.T) {
		reg := buildToolRegistry(&config.Config{}, slog.Default())
		require.NotNil(t, reg)
		for _, name := range append(append([]string{}, restartTools...), undoTools...) {
			_, ok := reg.Lookup(name)
			require.Falsef(t, ok, "%s is write-capable and must not be registered with its gate off", name)
		}
	})

	t.Run("rollout restart on", func(t *testing.T) {
		reg := buildToolRegistry(&config.Config{EnableRolloutRestart: true}, slog.Default())
		for _, name := range restartTools {
			_, ok := reg.Lookup(name)
			require.Truef(t, ok, "%s should be registered when EnableRolloutRestart is set", name)
		}
		// The undo gate is independent and still off.
		_, ok := reg.Lookup("k8s_rollout_undo")
		require.False(t, ok, "EnableRolloutRestart must not also enable rollout undo")
	})

	t.Run("rollout undo on", func(t *testing.T) {
		reg := buildToolRegistry(&config.Config{EnableRolloutUndo: true}, slog.Default())
		_, ok := reg.Lookup("k8s_rollout_undo")
		require.True(t, ok, "k8s_rollout_undo should be registered when EnableRolloutUndo is set")
		// The restart gate is independent and still off.
		for _, name := range restartTools {
			_, ok := reg.Lookup(name)
			require.Falsef(t, ok, "EnableRolloutUndo must not also enable %s", name)
		}
	})
}

func TestBuildToolRegistry_WithKEDA(t *testing.T) {
	cfg := &config.Config{EnableKEDA: true}
	reg := buildToolRegistry(cfg, slog.Default())
	require.NotNil(t, reg)
	_, ok := reg.Lookup("keda_list_scaledobjects")
	require.True(t, ok)
}

func TestBuildToolRegistry_WithArgoCD(t *testing.T) {
	cfg := &config.Config{EnableArgoCD: true}
	reg := buildToolRegistry(cfg, slog.Default())
	require.NotNil(t, reg)
	_, ok := reg.Lookup("argo_list_apps")
	require.True(t, ok)
}

func TestBuildToolRegistry_WithFlux(t *testing.T) {
	cfg := &config.Config{EnableFlux: true}
	reg := buildToolRegistry(cfg, slog.Default())
	require.NotNil(t, reg)
	_, ok := reg.Lookup("flux_list_kustomizations")
	require.True(t, ok)
}

// ─── connectKubernetes ────────────────────────────────────────────────────────

func TestConnectKubernetes_AmbiguousFlags_ReturnsError(t *testing.T) {
	cfg := &config.Config{Cluster: "my-cluster", Kubeconfig: "/some/path"}
	_, _, err := connectKubernetes(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "ambiguous")
}

func TestConnectKubernetes_InvalidKubeconfig_ReturnsError(t *testing.T) {
	cfg := &config.Config{Kubeconfig: "/no/such/kubeconfig/file"}
	_, _, err := connectKubernetes(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "kubernetes")
}

func TestConnectKubernetes_EKSPath_ReturnsError(t *testing.T) {
	// Inject a stub EKS client whose DescribeCluster returns a sentinel error.
	// This removes any dependency on AWS SDK endpoint resolution / the network,
	// and lets us assert the failure originates from the EKS DescribeCluster
	// call (via errors.Is) rather than a pre-flight credential/region failure.
	sentinel := errors.New("describe cluster denied")
	stubNewAWSClients(t, &stubEKS{describeErr: sentinel})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := &config.Config{Cluster: "test-cluster", Region: "us-east-1"}
	_, _, err := connectKubernetes(ctx, cfg, slog.Default())
	require.Error(t, err)
	require.ErrorIs(t, err, sentinel)
	require.Contains(t, err.Error(), "test-cluster")
}

func TestConnectKubernetes_EKSPath_NoDuplicateDescribeClusterPrefix(t *testing.T) {
	// The inner aws.DescribeCluster already prefixes errors with
	// "eks: describe cluster"; the outer connect wrap must not repeat
	// "describe cluster" so CLI error messages stay readable.
	sentinel := errors.New("access denied")
	stubNewAWSClients(t, &stubEKS{describeErr: sentinel})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := &config.Config{Cluster: "test-cluster", Region: "us-east-1"}
	_, _, err := connectKubernetes(ctx, cfg, slog.Default())
	require.Error(t, err)
	require.Equal(t, 1, strings.Count(err.Error(), "describe cluster"),
		"error message should not repeat 'describe cluster': %q", err.Error())
}

func TestConnectKubernetes_EKSPath_DecodeError(t *testing.T) {
	// DescribeCluster succeeds and returns a cluster whose certificate-authority
	// data is not valid base64, so the failure surfaces in NewKubeClientsFromEKS
	// when decoding the CA — exercised without any network round-trip.
	stubNewAWSClients(t, &stubEKS{describeOut: &eks.DescribeClusterOutput{
		Cluster: &eksTypes.Cluster{
			Name:                 aws.String("test-cluster"),
			Endpoint:             aws.String("https://localhost:6443"),
			CertificateAuthority: &eksTypes.Certificate{Data: aws.String("invalid-base64-content!!!")},
		},
	}})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := &config.Config{Cluster: "test-cluster", Region: "us-east-1"}
	_, _, err := connectKubernetes(ctx, cfg, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "decode CA")
}

func TestConnectViaEKS_NoRegion_ReturnsError(t *testing.T) {
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	dir := t.TempDir()
	blankCfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankCfg, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", blankCfg)

	cfg := &config.Config{Cluster: "test-cluster"}
	_, _, err := connectViaEKS(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "region")
}

// ─── connectViaKubeconfig ─────────────────────────────────────────────────────

func TestConnectViaKubeconfig_ValidKubeconfig_Succeeds(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(f, []byte(validKubeconfigYAML), 0o600))

	cfg := &config.Config{Kubeconfig: f}
	kc, err := connectViaKubeconfig(context.Background(), cfg, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, kc)
}

func TestConnectViaKubeconfig_NonExistentPath(t *testing.T) {
	cfg := &config.Config{Kubeconfig: "/no/such/kubeconfig/file"}
	_, err := connectViaKubeconfig(context.Background(), cfg, slog.Default())
	require.Error(t, err)
}

func TestConnectViaKubeconfig_EmptyPath_FallsBackToDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := &config.Config{}
	_, err := connectViaKubeconfig(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "kubernetes")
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
	_, err := connectViaKubeconfig(context.Background(), cfg, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "exec plugin")
}

// ─── buildDeps ────────────────────────────────────────────────────────────────

func TestBuildDeps_ReturnsPopulatedDeps(t *testing.T) {
	def := guard.DefaultBudget()
	cfg := &config.Config{
		Cluster:    "test-cluster",
		Namespace:  "default",
		WriteScope: []string{"default"},
		Region:     "us-east-1",
		Budget:     def,
	}
	kc := &clients.KubeClients{} // Kube and Metrics fields are nil interfaces; that is fine.
	allClusters := map[string]*clients.KubeClients{"test-cluster": kc}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	deps, err := buildDeps(cfg, "run-abc", allClusters, nil, audit.Nop{}, tel, nil)
	require.NoError(t, err)

	require.Equal(t, "test-cluster", deps.Target.Cluster)
	require.Equal(t, "default", deps.Target.Namespace)
	require.Equal(t, []string{"default"}, deps.Target.WriteNamespaces)
	require.Equal(t, "us-east-1", deps.Target.Region)
	require.NotNil(t, deps.Breakers)
	require.NotNil(t, deps.State)
	require.Equal(t, "run-abc", deps.RunID)
}

func TestBuildDeps_PrometheusWithProxy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	def := guard.DefaultBudget()
	cfg := &config.Config{
		Cluster:          "test-cluster",
		EnablePrometheus: true,
		PrometheusURL:    srv.URL,
		ProxyURL:         "http://127.0.0.1:9",
		Budget:           def,
	}
	allClusters := map[string]*clients.KubeClients{"test-cluster": {}}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	deps, err := buildDeps(cfg, "run-proxy", allClusters, nil, audit.Nop{}, tel, nil)
	require.NoError(t, err)
	require.NotNil(t, deps.Prometheus)
}

func TestBuildDeps_PrometheusWithInvalidProxy(t *testing.T) {
	def := guard.DefaultBudget()
	cfg := &config.Config{
		Cluster:          "test-cluster",
		EnablePrometheus: true,
		PrometheusURL:    "http://prometheus:9090",
		ProxyURL:         "://bad",
		Budget:           def,
	}
	allClusters := map[string]*clients.KubeClients{"test-cluster": {}}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	_, err := buildDeps(cfg, "run-proxy", allClusters, nil, audit.Nop{}, tel, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "prometheus: proxy client")
}

func TestBuildDeps_PrometheusWithHeaders(t *testing.T) {
	var gotAuth, gotTenant string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotTenant = r.Header.Get("X-Scope-OrgID")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer srv.Close()

	def := guard.DefaultBudget()
	cfg := &config.Config{
		Cluster:           "test-cluster",
		EnablePrometheus:  true,
		PrometheusURL:     srv.URL,
		PrometheusHeaders: "Authorization=Bearer prom-secret,X-Scope-OrgID=monitoring",
		Budget:            def,
	}
	allClusters := map[string]*clients.KubeClients{"test-cluster": {}}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	deps, err := buildDeps(cfg, "run-headers", allClusters, nil, audit.Nop{}, tel, nil)
	require.NoError(t, err)
	require.NotNil(t, deps.Prometheus)

	_, _, _, qerr := deps.Prometheus.Query(context.Background(), "up", time.Now())
	require.NoError(t, qerr)
	require.Equal(t, "Bearer prom-secret", gotAuth)
	require.Equal(t, "monitoring", gotTenant)
}

func TestBuildDeps_KubeconfigClusterName(t *testing.T) {
	def := guard.DefaultBudget()
	cfg := &config.Config{Budget: def}
	allClusters := map[string]*clients.KubeClients{
		"": {ClusterName: "queroponto-cluster"},
	}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	deps, err := buildDeps(cfg, "run-kc", allClusters, nil, audit.Nop{}, tel, nil)
	require.NoError(t, err)
	require.Equal(t, "queroponto-cluster", deps.Target.Cluster)
}

func TestBuildDeps_MultiCluster(t *testing.T) {
	def := guard.DefaultBudget()
	cfg := &config.Config{
		Cluster:   "prod",
		Clusters:  []string{"prod", "staging"},
		Namespace: "default",
		Region:    "us-east-1",
		Budget:    def,
	}
	kc1 := &clients.KubeClients{}
	kc2 := &clients.KubeClients{}
	allClusters := map[string]*clients.KubeClients{
		"prod":    kc1,
		"staging": kc2,
	}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	deps, err := buildDeps(cfg, "run-multi", allClusters, nil, audit.Nop{}, tel, nil)
	require.NoError(t, err)

	// Primary should be cfg.Clusters[0] = "prod"
	require.Equal(t, "prod", deps.Target.Cluster)
	require.Equal(t, []string{"prod", "staging"}, deps.Target.Clusters)
	require.Equal(t, allClusters, deps.AllClusters)
	require.Equal(t, "run-multi", deps.RunID)
}

// ─── initJobStore ─────────────────────────────────────────────────────────────

func TestInitJobStore_ReturnsStoreOnSuccess(t *testing.T) {
	// HOME = temp dir → the jobs sub-directory can be created, store is returned.
	t.Setenv("HOME", t.TempDir())
	store := initJobStore(context.Background(), slog.Default())
	require.NotNil(t, store, "initJobStore should return a non-nil store when the dir is writable")
	store.Close()
}

func TestInitJobStore_ReturnsNilWhenNewStoreFails(t *testing.T) {
	// Block the jobs path with a regular file so os.MkdirAll fails inside NewStore.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	opsDir := filepath.Join(tmp, ".opsllama")
	require.NoError(t, os.MkdirAll(opsDir, 0o700))
	// Write a plain file where the "jobs" directory should be created.
	require.NoError(t, os.WriteFile(filepath.Join(opsDir, "jobs"), []byte("x"), 0o600))

	store := initJobStore(context.Background(), slog.Default())
	require.Nil(t, store, "initJobStore should return nil when the job store cannot be initialised")
}

// ─── nonZeroFloat64Ptr ────────────────────────────────────────────────────────

func TestNonZeroFloat64Ptr_ZeroReturnsNil(t *testing.T) {
	require.Nil(t, nonZeroFloat64Ptr(0), "zero should map to nil (server default)")
}

func TestNonZeroFloat64Ptr_NonZeroReturnsPointer(t *testing.T) {
	p := nonZeroFloat64Ptr(1.1)
	require.NotNil(t, p)
	require.InDelta(t, 1.1, *p, 0.0001)
}

// ─── runAsk & newOllamaClient Integration ──────────────────────────────────────

func TestRunAsk_WithProxyFlag(t *testing.T) {
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls: []testfakes.OllamaToolCall{
				{
					Name: "final_report",
					Arguments: map[string]any{
						"status":      "no_findings",
						"summary":     "All checks passed.",
						"next_action": "none",
						"confidence":  "high",
					},
				},
			},
		},
	}
	fakeSrv := testfakes.NewFakeOllamaServer(t, turns)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	v := viper.New()
	config.SetDefaults(v)
	v.Set("ollama-host", fakeSrv.URL)
	v.Set("kubeconfig", kf)
	v.Set("model", "test-model")
	v.Set("max-iterations", 3)
	v.Set("proxy", "http://127.0.0.1:9")
	v.Set("otel-endpoint", "127.0.0.1:4317")
	v.Set("otel-insecure", true)

	cmd := NewRootCmd()
	cmd.SetOut(io.Discard)

	err := runAsk(cmd, v, "Check cluster health")
	require.NoError(t, err)
}

func TestRunAsk_Success(t *testing.T) {
	// 1. Setup Fake Ollama Server
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls: []testfakes.OllamaToolCall{
				{
					Name: "final_report",
					Arguments: map[string]any{
						"status":      "no_findings",
						"summary":     "All checks passed. Cluster is fully functional.",
						"next_action": "none",
						"confidence":  "high",
					},
				},
			},
		},
	}
	fakeSrv := testfakes.NewFakeOllamaServer(t, turns)

	// 2. Setup a valid kubeconfig file
	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	// 3. Setup Viper and Cobra Command
	v := viper.New()
	config.SetDefaults(v)
	v.Set("ollama-host", fakeSrv.URL)
	v.Set("kubeconfig", kf)
	v.Set("model", "test-model")
	v.Set("max-iterations", 3)

	var outBuf, errBuf bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)

	// 4. Run runAsk
	err := runAsk(cmd, v, "Check cluster health")
	require.NoError(t, err)
	require.Equal(t, 1, fakeSrv.TurnsConsumed())

	// Report goes to stdout with no turn progress lines; progress goes to stderr.
	require.Contains(t, outBuf.String(), "SRE Agent Report")
	require.NotContains(t, outBuf.String(), "[turn ")
	require.Contains(t, errBuf.String(), "[turn 1/3")
}

func TestRunAsk_JSONOutputCleanStdout(t *testing.T) {
	rawSummary := "## Summary\n\n**All checks** passed."
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls: []testfakes.OllamaToolCall{
				{
					Name: "final_report",
					Arguments: map[string]any{
						"status":      "no_findings",
						"summary":     rawSummary,
						"next_action": "none",
						"confidence":  "high",
					},
				},
			},
		},
	}
	fakeSrv := testfakes.NewFakeOllamaServer(t, turns)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	v := viper.New()
	config.SetDefaults(v)
	v.Set("ollama-host", fakeSrv.URL)
	v.Set("kubeconfig", kf)
	v.Set("model", "test-model")
	v.Set("max-iterations", 3)
	v.Set("json", true)

	var outBuf, errBuf bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)

	require.NoError(t, runAsk(cmd, v, "Check cluster health"))
	require.NotContains(t, outBuf.String(), "[turn ")
	require.NotContains(t, errBuf.String(), "[turn ")

	var got agent.FinalReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &got))
	require.Equal(t, agent.StatusNoFindings, got.Status)
	require.Equal(t, rawSummary, got.Summary)
}

func TestRunAsk_ConfigError(t *testing.T) {
	v := viper.New()
	config.SetDefaults(v)
	v.Set("log-level", "invalid-level") // This will trigger a config validation error

	cmd := NewRootCmd()
	cmd.SetOut(io.Discard)

	err := runAsk(cmd, v, "Check cluster health")
	require.Error(t, err)
	require.Contains(t, err.Error(), "log-level")
}

func TestRunAsk_OllamaError(t *testing.T) {
	v := viper.New()
	config.SetDefaults(v)
	v.Set("ollama-host", "http://localhost:12345") // Non-existent address
	v.Set("kubeconfig", "/dev/null")               // Dummy path

	cmd := NewRootCmd()
	cmd.SetOut(io.Discard)

	err := runAsk(cmd, v, "Check cluster health")
	require.Error(t, err)
}

func TestRunAsk_AgentRunError(t *testing.T) {
	// Setup Fake Ollama Server but with empty turns to trigger chat error
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	v := viper.New()
	config.SetDefaults(v)
	v.Set("ollama-host", fakeSrv.URL)
	v.Set("kubeconfig", kf)
	v.Set("model", "test-model")
	v.Set("max-iterations", 3)

	var buf bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&buf)

	err := runAsk(cmd, v, "Check cluster health")
	require.NoError(t, err)

	output := buf.String()
	require.Contains(t, output, "blocked")
	require.Contains(t, output, "Ollama returned an error")
}

func TestInitRunContext_BuildDepsErrorResourceCleanup(t *testing.T) {
	// 1. Setup Fake Ollama Server
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	// 2. Setup a valid kubeconfig file
	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	// Setup audit file path and home env for jobs
	auditPath := filepath.Join(dir, "audit.json")
	t.Setenv("HOME", dir)

	// 3. Setup a Config with invalid prometheus url to trigger buildDeps error
	cfg := &config.Config{
		Model:                "test-model",
		OllamaHost:           fakeSrv.URL,
		Kubeconfig:           kf,
		AuditFile:            auditPath,
		EnableRolloutRestart: true,
		EnablePrometheus:     true,
		PrometheusURL:        "http://invalid URL", // Bypasses cfg.Validate() since we call initRunContext directly, but triggers error inside buildDeps via promapi.NewClient
	}

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	// Call initRunContext directly
	_, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "prometheus: failed to build client")
}

func TestInitRunContext_BuildDepsErrorWithDroppedAuditEventsAndCloseFailure(t *testing.T) {
	// 1. Setup Fake Ollama Server
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	// 2. Setup a valid kubeconfig file
	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	// Setup audit file path
	auditPath := filepath.Join(dir, "audit.json")

	// 3. Stub marshalJSON to fail, causing any emitted audit events to be counted as dropped
	audit.SetMarshalJSONForTest(func(v any) ([]byte, error) {
		return nil, errors.New("simulated JSON marshal failure")
	})
	defer audit.SetMarshalJSONForTest(nil)

	// Intercept audit writer creation to emit an event (which will drop) and to set CloseErrForTest
	audit.OnWriterCreated = func(w *audit.Writer) {
		w.Emit(&audit.Event{
			Action: "test_action_init_fail",
		})
	}
	defer func() { audit.OnWriterCreated = nil }()

	audit.CloseErrForTest = errors.New("simulated audit close error")
	defer func() { audit.CloseErrForTest = nil }()

	// 4. Setup a Config with invalid prometheus url to trigger buildDeps error
	cfg := &config.Config{
		Model:            "test-model",
		OllamaHost:       fakeSrv.URL,
		Kubeconfig:       kf,
		AuditFile:        auditPath,
		EnablePrometheus: true,
		PrometheusURL:    "http://invalid URL",
	}

	// We want to capture the log warnings and errors
	logFile := filepath.Join(dir, "init-fail.log")
	tel := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName: "test",
		LogFile:     logFile,
	})
	defer tel.Shutdown(context.Background())

	// Call initRunContext directly
	_, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, tel.Logger)
	require.Error(t, err)
	require.Contains(t, err.Error(), "prometheus: failed to build client")

	// Verify that the log contains the expected warning about dropped events and audit close failure during init
	logData, err := os.ReadFile(filepath.Clean(logFile)) //nolint:gosec
	require.NoError(t, err)
	logStr := string(logData)
	require.Contains(t, logStr, "initialization aborted with dropped audit events")
	// The run never started on this path, so it must not claim completion.
	require.NotContains(t, logStr, "run completed")
	require.Contains(t, logStr, "dropped_count")
	require.Contains(t, logStr, "audit close during initialization failure")
	require.Contains(t, logStr, "simulated audit close error")
}

func TestInitRunContext_InvalidProxyError(t *testing.T) {
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	cfg := &config.Config{
		Model:      "test-model",
		OllamaHost: fakeSrv.URL,
		ProxyURL:   "://bad",
	}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	_, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "proxy:")
}

func TestInitRunContext_ConnectKubernetesError(t *testing.T) {
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	cfg := &config.Config{
		Model:      "test-model",
		OllamaHost: fakeSrv.URL,
		Kubeconfig: "/nonexistent/kubeconfig/path",
	}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	_, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.Error(t, err)
	require.Contains(t, err.Error(), "kubernetes")
}

func TestInitRunContext_AuditWriterError(t *testing.T) {
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	cfg := &config.Config{
		Model:      "test-model",
		OllamaHost: fakeSrv.URL,
		Kubeconfig: kf,
		AuditFile:  dir, // directory path triggers error in audit.NewWriter
	}
	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	_, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.Error(t, err)
}

func TestRunAsk_SecretsFile(t *testing.T) {
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls: []testfakes.OllamaToolCall{
				{
					Name: "final_report",
					Arguments: map[string]any{
						"status":      "no_findings",
						"summary":     "All checks passed.",
						"next_action": "none",
						"confidence":  "high",
					},
				},
			},
		},
	}
	fakeSrv := testfakes.NewFakeOllamaServer(t, turns)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	secretsFile := filepath.Join(dir, "secrets.env")
	require.NoError(t, os.WriteFile(secretsFile, []byte("DATADOG_HEADERS=123"), 0o600))

	logFile := filepath.Join(dir, "run.log")

	v := viper.New()
	config.SetDefaults(v)
	v.Set("ollama-host", fakeSrv.URL)
	v.Set("kubeconfig", kf)
	v.Set("model", "test-model")
	v.Set("max-iterations", 1)
	v.Set("secrets-file", secretsFile)
	v.Set("log-file", logFile)

	cmd := NewRootCmd()
	cmd.SetOut(io.Discard)

	err := runAsk(cmd, v, "Check cluster health")
	require.NoError(t, err)

	logData, err := os.ReadFile(filepath.Clean(logFile)) //nolint:gosec
	require.NoError(t, err)
	require.Contains(t, string(logData), "loaded secrets file")
	require.Contains(t, string(logData), secretsFile)
}

func TestRunAsk_WithDroppedAuditEvents(t *testing.T) {
	// 1. Setup Fake Ollama Server
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls: []testfakes.OllamaToolCall{
				{
					Name: "final_report",
					Arguments: map[string]any{
						"status":      "no_findings",
						"summary":     "All checks passed. Cluster is fully functional.",
						"next_action": "none",
						"confidence":  "high",
					},
				},
			},
		},
	}
	fakeSrv := testfakes.NewFakeOllamaServer(t, turns)

	// 2. Setup a valid kubeconfig file
	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))

	// 3. Stub marshalJSON to fail, causing any emitted audit events to be counted as dropped
	audit.SetMarshalJSONForTest(func(v any) ([]byte, error) {
		return nil, errors.New("simulated JSON marshal failure")
	})
	defer audit.SetMarshalJSONForTest(nil)

	audit.OnWriterCreated = func(w *audit.Writer) {
		w.Emit(&audit.Event{
			Action: "test_action",
		})
	}
	defer func() { audit.OnWriterCreated = nil }()

	logFile := filepath.Join(dir, "run.log")

	v := viper.New()
	config.SetDefaults(v)
	v.Set("ollama-host", fakeSrv.URL)
	v.Set("kubeconfig", kf)
	v.Set("model", "test-model")
	v.Set("max-iterations", 1)
	v.Set("audit-file", filepath.Join(dir, "audit.jsonl"))
	v.Set("log-file", logFile)

	cmd := NewRootCmd()
	cmd.SetOut(io.Discard)

	err := runAsk(cmd, v, "Check cluster health")
	require.NoError(t, err)

	// Verify that the log contains the expected warning about dropped events
	logData, err := os.ReadFile(filepath.Clean(logFile)) //nolint:gosec
	require.NoError(t, err)
	logStr := string(logData)
	require.Contains(t, logStr, "run completed with dropped audit events")
	require.Contains(t, logStr, "dropped_count")
}
