package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/thiago-gonzaga/sre-agent/internal/agent"
	agentpkg "github.com/thiago-gonzaga/sre-agent/internal/agent"
	"github.com/thiago-gonzaga/sre-agent/internal/audit"
	"github.com/thiago-gonzaga/sre-agent/internal/clients"
	"github.com/thiago-gonzaga/sre-agent/internal/config"
	"github.com/thiago-gonzaga/sre-agent/internal/ollama"
	"github.com/thiago-gonzaga/sre-agent/internal/prompt"
	"github.com/thiago-gonzaga/sre-agent/internal/tools"
	k8stools "github.com/thiago-gonzaga/sre-agent/internal/tools/k8s"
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

	// Output
	f.Bool("json", false, "Output final report as JSON")
	f.String("audit-file", "", "Optional JSONL audit file path (also written to stderr)")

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

	// --- Ollama preflight ---
	ollamaClient, err := ollama.New(cfg.Model, ollama.Options{EnableThinkingAllTurns: cfg.EnableThinking})
	if err != nil {
		return fmt.Errorf("ollama: %w", err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), "Checking Ollama server…")
	if err := ollamaClient.Ping(ctx); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Checking model %q tool capability…\n", cfg.Model)
	if err := ollamaClient.CheckToolCapability(ctx); err != nil {
		return err
	}

	// --- Kubernetes client ---
	// Prefer kubeconfig path if provided, otherwise use default loader.
	// EKS cluster flag is handled separately; for now use kubeconfig for local/minikube.
	kubeconfigPath := v.GetString("kubeconfig")
	if kubeconfigPath == "" {
		kubeconfigPath = clientcmd.RecommendedHomeFile // ~/.kube/config
	}
	kubeCtx := v.GetString("context")

	fmt.Fprintf(cmd.OutOrStdout(), "Connecting to Kubernetes (kubeconfig: %s)…\n", kubeconfigPath)
	kubeClients, err := clients.NewKubeClientsFromKubeconfig(kubeconfigPath, kubeCtx)
	if err != nil {
		return fmt.Errorf("kubernetes: %w", err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), "Kubernetes connected.")

	// --- Audit writer ---
	auditWriter, err := audit.NewWriter(cfg.AuditFile)
	if err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	defer auditWriter.Close()

	// --- Tool registry ---
	reg := tools.NewRegistry()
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
	reg.Register(k8stools.RolloutRestartTool{})
	reg.Register(k8stools.WatchRolloutStatusTool{})
	reg.Register(agentpkg.FinalReportTool{})

	// --- Deps ---
	deps := tools.Deps{
		Kube:    kubeClients.Kube,
		Metrics: kubeClients.Metrics,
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
		Clock: tools.RealClock{},
	}

	runCfg := agent.RunConfig{
		Task:           task,
		SystemPrompt:   prompt.SystemPrompt,
		Budget:         cfg.Budget,
		JSONOutput:     cfg.JSONOutput,
		Out:            cmd.OutOrStdout(),
		EnableThinking: cfg.EnableThinking,
	}

	report, err := agent.Run(ctx, runCfg, ollamaClient, reg, deps)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(cmd.OutOrStdout(), "\nCancelled.")
			return nil
		}
		return err
	}

	_ = auditWriter // used by rollout tools via deps in future wire-up
	agent.Render(cmd.OutOrStdout(), report, cfg.JSONOutput)
	return nil
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
