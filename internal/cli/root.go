package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"k8s.io/client-go/tools/clientcmd"

	agentpkg "github.com/thiago-gonzaga/sre-agent/internal/agent"
	"github.com/thiago-gonzaga/sre-agent/internal/audit"
	"github.com/thiago-gonzaga/sre-agent/internal/clients"
	"github.com/thiago-gonzaga/sre-agent/internal/config"
	"github.com/thiago-gonzaga/sre-agent/internal/guard"
	"github.com/thiago-gonzaga/sre-agent/internal/ollama"
	"github.com/thiago-gonzaga/sre-agent/internal/prompt"
	"github.com/thiago-gonzaga/sre-agent/internal/telemetry"
	"github.com/thiago-gonzaga/sre-agent/internal/tools"
	ekstools "github.com/thiago-gonzaga/sre-agent/internal/tools/eks"
	k8stools "github.com/thiago-gonzaga/sre-agent/internal/tools/k8s"
	"github.com/thiago-gonzaga/sre-agent/internal/tools/preflight"

	"github.com/google/uuid"
)

// NewRootCmd builds the root command.
// Usage: sre-agent "<task>" [flags]
func NewRootCmd() *cobra.Command {
	v := viper.New()
	config.SetDefaults(v)

	v.SetEnvPrefix("SRE_AGENT")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()

	v.SetConfigName("sre-agent")
	v.SetConfigType("yaml")
	v.AddConfigPath("$HOME")
	v.AddConfigPath(".")
	_ = v.ReadInConfig()

	root := &cobra.Command{
		Use:   "sre-agent <task>",
		Short: "EKS/Kubernetes SRE diagnostic agent powered by Ollama",
		Long: `sre-agent is a fully autonomous SRE CLI that uses Ollama tool calling
to diagnose EKS/Kubernetes issues without running arbitrary shell commands.

Example:
  sre-agent "Why is checkout-api crashlooping?" --cluster prod --region us-east-1
  sre-agent "Check all unhealthy pods" --kubeconfig ~/.kube/config --namespace sre-demo`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAsk(cmd, v, args[0])
		},
	}

	root.CompletionOptions.DisableDefaultCmd = true

	f := root.Flags()

	// Ollama
	f.String("model", config.DefaultModel, "Ollama model name")
	f.String("ollama-host", "http://localhost:11434", "Ollama server URL")
	f.Bool("enable-thinking", false, "Enable thinking for all turns (default: off for tool turns, on for final)")

	// Target — EKS or kubeconfig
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

	// Capability gates
	f.Bool("enable-rollout-restart", false, "Enable the k8s_rollout_restart and k8s_watch_rollout_status tools (off by default)")

	// Output
	f.Bool("json", false, "Output final report as JSON")
	f.String("audit-file", "", "Optional JSONL audit file path (also written to stderr)")
	f.String("log-format", "json", "Log format: json or text")

	// Telemetry
	f.String("otel-endpoint", "", "OTLP gRPC endpoint for traces and metrics (e.g. localhost:4317)")

	// Budget overrides
	f.Int("max-iterations", 0, "Max agent loop iterations (0 = default)")
	f.Int("max-tool-calls", 0, "Max total tool calls (0 = default)")
	f.Int("max-repeated-calls", 0, "Max repeated equivalent calls before breaker opens (0 = default)")
	f.Duration("max-duration", 0, "Max wall-clock run duration (0 = default)")
	f.Int("max-tool-bytes", 0, "Max cumulative tool output bytes (0 = default)")
	f.Int("max-context-tokens", 0, "Max context tokens before summarisation (0 = default)")

	_ = v.BindPFlags(f)
	return root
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

	// --- Telemetry ---
	runID := uuid.New().String()
	tel := telemetry.Setup(ctx, telemetry.Config{
		LogFormat:    cfg.LogFormat,
		OTelEndpoint: v.GetString("otel-endpoint"),
	})
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tel.Shutdown(shutCtx)
	}()
	logger := tel.Logger.With("run_id", runID)

	// --- Ollama preflight ---
	ollamaClient, err := ollama.New(cfg.Model, ollama.Options{EnableThinkingAllTurns: cfg.EnableThinking})
	if err != nil {
		return fmt.Errorf("ollama: %w", err)
	}
	logger.Info("checking Ollama server")
	if err := ollamaClient.Ping(ctx); err != nil {
		return err
	}
	logger.Info("checking model tool capability", "model", cfg.Model)
	if err := ollamaClient.CheckToolCapability(ctx); err != nil {
		return err
	}

	// --- Circuit breakers ---
	breakers := guard.NewBreakers()

	// --- AWS / Kubernetes client ---
	// Prefer EKS path when --cluster is given.  Reject ambiguous combinations.
	var (
		kubeClients *clients.KubeClients
		awsClients  *clients.AWSClients
	)

	hasEKS := cfg.Cluster != ""
	hasKubeconfig := v.GetString("kubeconfig") != "" || v.GetString("context") != ""

	if hasEKS && hasKubeconfig {
		return fmt.Errorf("ambiguous target: --cluster and --kubeconfig/--context are mutually exclusive; use one or the other")
	}

	if hasEKS {
		logger.Info("connecting via EKS", "cluster", cfg.Cluster, "region", cfg.Region)
		awsClients, err = clients.NewAWSClients(ctx, cfg.Profile, cfg.Region)
		if err != nil {
			return fmt.Errorf("aws: %w", err)
		}
		eksCluster, err := awsClients.DescribeCluster(ctx, cfg.Cluster)
		if err != nil {
			return fmt.Errorf("eks describe cluster: %w", err)
		}
		kubeClients, err = clients.NewKubeClientsFromEKS(ctx, eksCluster, awsClients)
		if err != nil {
			return fmt.Errorf("kubernetes via eks: %w", err)
		}
		logger.Info("Kubernetes connected via EKS", "cluster", cfg.Cluster)
	} else {
		kubeconfigPath := v.GetString("kubeconfig")
		if kubeconfigPath == "" {
			kubeconfigPath = clientcmd.RecommendedHomeFile
		}
		kubeCtx := v.GetString("context")
		logger.Info("connecting via kubeconfig", "path", kubeconfigPath)
		kubeClients, err = clients.NewKubeClientsFromKubeconfig(kubeconfigPath, kubeCtx)
		if err != nil {
			return fmt.Errorf("kubernetes: %w", err)
		}
		logger.Info("Kubernetes connected via kubeconfig")
	}

	// --- Audit writer ---
	auditWriter, err := audit.NewWriter(cfg.AuditFile)
	if err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	defer func() {
		if cerr := auditWriter.Close(); cerr != nil {
			logger.Error("audit close", "error", cerr)
		}
	}()

	// --- Tool registry ---
	reg := tools.NewRegistry()

	// Always-registered diagnostic tools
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

	// Capability-gated recovery tools (off by default)
	if cfg.EnableRolloutRestart {
		reg.Register(k8stools.RolloutRestartTool{})
		reg.Register(k8stools.WatchRolloutStatusTool{})
		logger.Info("rollout-restart capability enabled")
	}

	reg.Register(agentpkg.FinalReportTool{})

	// --- Shared mutable state ---
	state := &tools.ToolState{}

	// --- Deps ---
	deps := tools.Deps{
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
		Logger:   logger,
	}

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
