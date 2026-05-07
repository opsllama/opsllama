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
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"k8s.io/client-go/tools/clientcmd"

	agentpkg "github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/config"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/prompt"
	"github.com/devops-thiago/opsllama/internal/telemetry"
	"github.com/devops-thiago/opsllama/internal/tools"
	ekstools "github.com/devops-thiago/opsllama/internal/tools/eks"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
	"github.com/devops-thiago/opsllama/internal/tools/preflight"

	"github.com/google/uuid"
)

// NewRootCmd builds the root command.
// Usage: opsllama "<task>" [flags]
func NewRootCmd() *cobra.Command {
	v := viper.New()
	config.SetDefaults(v)

	v.SetEnvPrefix("OPSLLAMA")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()

	v.SetConfigName("opsllama")
	v.SetConfigType("yaml")
	if home, err := os.UserHomeDir(); err == nil {
		v.AddConfigPath(home)
	}
	v.AddConfigPath(".")
	_ = v.ReadInConfig()

	root := &cobra.Command{
		Use:   "opsllama <task>",
		Short: "EKS/Kubernetes SRE diagnostic agent powered by Ollama",
		Long: `opsllama is a fully autonomous SRE CLI that uses Ollama tool calling
to diagnose EKS/Kubernetes issues without running arbitrary shell commands.

Example:
  opsllama "Why is checkout-api crashlooping?" --cluster prod --region us-east-1
  opsllama "Check all unhealthy pods" --kubeconfig ~/.kube/config --namespace sre-demo`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAsk(cmd, v, args[0])
		},
	}

	root.CompletionOptions.DisableDefaultCmd = true
	registerFlags(root)
	_ = v.BindPFlags(root.Flags())
	return root
}

// registerFlags wires every CLI flag onto the root command.
// Extracted from NewRootCmd so the latter stays focused on cobra wiring.
func registerFlags(root *cobra.Command) {
	f := root.Flags()

	f.String("model", config.DefaultModel, "Ollama model name")
	f.String("ollama-host", "http://localhost:11434", "Ollama server URL")
	f.Bool("enable-thinking", false, "Enable thinking for all turns (default: off for tool turns, on for final)")

	f.String("cluster", "", "EKS cluster name")
	f.String("region", "", "AWS region")
	f.String("profile", "", "AWS profile")
	f.String("kubeconfig", "", "Path to kubeconfig file (default: ~/.kube/config); use instead of --cluster for non-EKS clusters")
	f.String("context", "", "Kubeconfig context to use (default: current context)")
	f.String("namespace", "", "Kubernetes namespace (empty = all)")
	f.String("workload-kind", "", "Workload kind (Deployment, DaemonSet, StatefulSet)")
	f.String("workload", "", "Workload name")
	f.String("pod", "", "Pod name")
	f.String("selector", "", "Label selector")

	f.Bool("enable-rollout-restart", false, "Enable the k8s_rollout_restart and k8s_watch_rollout_status tools (off by default)")

	f.Bool("json", false, "Output final report as JSON")
	f.String("audit-file", "", "Optional JSONL audit file path (also written to stderr)")
	f.String("log-format", "json", "Log format: json or text")

	f.String("otel-endpoint", "", "OTLP gRPC endpoint for traces and metrics (e.g. localhost:4317)")
	f.Bool("otel-insecure", false, "Disable TLS for the OTLP gRPC connection (for local/dev collectors)")

	f.Int("max-iterations", 0, "Max agent loop iterations (0 = default)")
	f.Int("max-tool-calls", 0, "Max total tool calls (0 = default)")
	f.Int("max-repeated-calls", 0, "Max repeated equivalent calls before breaker opens (0 = default)")
	f.Duration("max-duration", 0, "Max wall-clock run duration (0 = default)")
	f.Int("max-tool-bytes", 0, "Max cumulative tool output bytes (0 = default)")
	f.Int("max-context-tokens", 0, "Max context tokens before summarisation (0 = default)")
}

func runAsk(cmd *cobra.Command, v *viper.Viper, task string) error {
	cfg, err := config.Load(v)
	if err != nil {
		return err
	}
	if cfg.OllamaHost != "" {
		_ = os.Setenv("OLLAMA_HOST", cfg.OllamaHost)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runID := uuid.New().String()
	tel := telemetry.Setup(ctx, telemetry.Config{
		LogFormat:    cfg.LogFormat,
		OTelEndpoint: v.GetString("otel-endpoint"),
		Insecure:     v.GetBool("otel-insecure"),
	})
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tel.Shutdown(shutCtx)
	}()
	logger := tel.Logger.With("run_id", runID)

	ollamaClient, err := newOllamaClient(ctx, cfg, logger)
	if err != nil {
		return err
	}

	kubeClients, awsClients, err := connectKubernetes(ctx, cfg, v, logger)
	if err != nil {
		return err
	}

	auditWriter, err := audit.NewWriter(cfg.AuditFile)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := auditWriter.Close(); cerr != nil {
			logger.Error("audit close", "error", cerr)
		}
	}()

	reg := buildToolRegistry(cfg, logger)
	deps := buildDeps(cfg, runID, kubeClients, awsClients, auditWriter, tel, logger)

	runCfg := agentpkg.RunConfig{
		Task:           task,
		SystemPrompt:   prompt.SystemPrompt,
		Budget:         cfg.Budget,
		JSONOutput:     cfg.JSONOutput,
		Out:            cmd.OutOrStdout(),
		EnableThinking: cfg.EnableThinking,
		RunID:          runID,
		Logger:         logger,
	}

	report, err := agentpkg.Run(ctx, runCfg, ollamaClient, reg, deps)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			logger.Info("run cancelled")
			return nil
		}
		return err
	}

	if err := agentpkg.Render(cmd.OutOrStdout(), report, cfg.JSONOutput); err != nil {
		return fmt.Errorf("render: %w", err)
	}
	return nil
}

// newOllamaClient initialises the Ollama HTTP client and runs both server-
// reachability and tool-capability preflights.
func newOllamaClient(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*ollama.Client, error) {
	c, err := ollama.New(cfg.Model, ollama.Options{EnableThinkingAllTurns: cfg.EnableThinking})
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	logger.Info("checking Ollama server")
	if err := c.Ping(ctx); err != nil {
		return nil, err
	}
	logger.Info("checking model tool capability", "model", cfg.Model)
	if err := c.CheckToolCapability(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// connectKubernetes resolves the target Kubernetes API client according to the
// flags: --cluster picks the EKS path; --kubeconfig/--context picks the local
// path. Specifying both is rejected as ambiguous.
func connectKubernetes(ctx context.Context, cfg *config.Config, v *viper.Viper, logger *slog.Logger) (*clients.KubeClients, *clients.AWSClients, error) {
	hasEKS := cfg.Cluster != ""
	hasKubeconfig := v.GetString("kubeconfig") != "" || v.GetString("context") != ""

	if hasEKS && hasKubeconfig {
		return nil, nil, fmt.Errorf("ambiguous target: --cluster and --kubeconfig/--context are mutually exclusive; use one or the other")
	}
	if hasEKS {
		return connectViaEKS(ctx, cfg, logger)
	}
	kc, err := connectViaKubeconfig(v, logger)
	return kc, nil, err
}

func connectViaEKS(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*clients.KubeClients, *clients.AWSClients, error) {
	logger.Info("connecting via EKS", "cluster", cfg.Cluster, "region", cfg.Region)
	awsClients, err := clients.NewAWSClients(ctx, cfg.Profile, cfg.Region)
	if err != nil {
		return nil, nil, err
	}
	eksCluster, err := awsClients.DescribeCluster(ctx, cfg.Cluster)
	if err != nil {
		return nil, nil, err
	}
	kubeClients, err := clients.NewKubeClientsFromEKS(ctx, eksCluster, awsClients)
	if err != nil {
		return nil, nil, fmt.Errorf("kubernetes via eks: %w", err)
	}
	logger.Info("Kubernetes connected via EKS", "cluster", cfg.Cluster)
	return kubeClients, awsClients, nil
}

func connectViaKubeconfig(v *viper.Viper, logger *slog.Logger) (*clients.KubeClients, error) {
	kubeconfigPath := v.GetString("kubeconfig")
	if kubeconfigPath == "" {
		kubeconfigPath = clientcmd.RecommendedHomeFile
	}
	kubeCtx := v.GetString("context")
	logger.Info("connecting via kubeconfig", "path", kubeconfigPath)
	kubeClients, err := clients.NewKubeClientsFromKubeconfig(kubeconfigPath, kubeCtx)
	if err != nil {
		return nil, fmt.Errorf("kubernetes: %w", err)
	}
	logger.Info("Kubernetes connected via kubeconfig")
	return kubeClients, nil
}

// buildToolRegistry wires every diagnostic tool the agent can call. Recovery
// tools (k8s_rollout_restart and friends) are gated by --enable-rollout-restart.
func buildToolRegistry(cfg *config.Config, logger *slog.Logger) *tools.Registry {
	reg := tools.NewRegistry()
	reg.Register(preflight.Tool{})
	reg.Register(k8stools.ListUnhealthyPodsTool{})
	reg.Register(k8stools.ListRestartedPodsTool{})
	reg.Register(k8stools.GetWorkloadStatusTool{})
	reg.Register(k8stools.GetPodTool{})
	reg.Register(k8stools.GetPodEventsTool{})
	reg.Register(k8stools.GetPodRestartEvidenceTool{})
	reg.Register(k8stools.GetPodLogsTool{})
	reg.Register(k8stools.TopNodesTool{})
	reg.Register(k8stools.TopPodsTool{})
	reg.Register(k8stools.ListWarningEventsTool{})
	reg.Register(ekstools.ListClustersTool{})
	reg.Register(ekstools.DescribeClusterTool{})

	if cfg.EnableRolloutRestart {
		reg.Register(k8stools.RolloutRestartTool{})
		reg.Register(k8stools.WatchRolloutStatusTool{})
		logger.Info("rollout-restart capability enabled")
	}
	reg.Register(agentpkg.FinalReportTool{})
	return reg
}

// buildDeps constructs the dependency bundle handed to every tool's Execute.
func buildDeps(
	cfg *config.Config, runID string,
	kubeClients *clients.KubeClients, awsClients *clients.AWSClients,
	auditWriter audit.Emitter, tel telemetry.Providers,
	logger *slog.Logger,
) tools.Deps {
	_ = logger // tel.Logger is the canonical run-scoped logger; arg kept for symmetry.
	breakers := guard.NewBreakers()
	state := &tools.ToolState{}
	return tools.Deps{
		Kube:    kubeClients.Kube,
		Metrics: kubeClients.Metrics,
		AWS:     awsClients,
		Target: tools.Target{
			Cluster:   cfg.Cluster,
			Region:    cfg.Region,
			Profile:   cfg.Profile,
			Namespace: cfg.Namespace,
		},
		Limits: tools.Limits{
			MaxToolBytes: max(cfg.Budget.MaxToolBytes/10, 64*1024),
			MaxLogBytes:  256 * 1024,
			MaxItems:     100,
		},
		Clock:    tools.RealClock{},
		RunID:    runID,
		State:    state,
		Audit:    auditWriter,
		Breakers: breakers,
		Tracer:   tel.Tracer,
		Meter:    tel.Meter,
		Logger:   tel.Logger.With("run_id", runID),
	}
}
