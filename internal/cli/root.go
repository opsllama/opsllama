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
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	promapi "github.com/prometheus/client_golang/api"
	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	agentpkg "github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/audit"
	"github.com/opsllama/opsllama/internal/build"
	"github.com/opsllama/opsllama/internal/clients"
	mcpclient "github.com/opsllama/opsllama/internal/clients/mcp"
	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/httpproxy"
	"github.com/opsllama/opsllama/internal/instructions"
	"github.com/opsllama/opsllama/internal/jobs"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/prompt"
	"github.com/opsllama/opsllama/internal/registry"
	"github.com/opsllama/opsllama/internal/skills"
	"github.com/opsllama/opsllama/internal/telemetry"
	"github.com/opsllama/opsllama/internal/tools"
	mcptools "github.com/opsllama/opsllama/internal/tools/mcp"
	"github.com/opsllama/opsllama/internal/tools/preflight"

	"github.com/google/uuid"
)

const (
	flagPrometheusHeaders = "prometheus-headers"
	flagDatadogHeaders    = "datadog-headers"
	flagNewRelicHeaders   = "newrelic-headers"
	flagOTelHeaders       = "otel-headers"
)

// newConfigViper initializes viper with defaults, OPSLLAMA_* environment
// binding, and merged config files.
func newConfigViper() (*viper.Viper, error) {
	v := viper.New()
	config.SetDefaults(v)

	v.SetEnvPrefix("OPSLLAMA")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()

	// Home and working dir are resolved independently: if HOME cannot be
	// resolved we still load project-scoped files (CandidateFiles skips the
	// scope whose base directory is empty).
	home, _ := os.UserHomeDir()
	wd, _ := os.Getwd()
	return v, config.MergeFiles(v, config.DiscoverFiles(home, wd))
}

// NewRootCmd builds the root command.
func NewRootCmd() *cobra.Command {
	// cfgErr holds any config-file parse error so the task path can fail loudly
	// instead of silently running with defaults/lower-precedence settings.
	v, cfgErr := newConfigViper()

	root := &cobra.Command{
		Use:   "opsllama <task>",
		Short: "SRE diagnostic agent for Kubernetes and cloud infrastructure, running on local models",
		Version: fmt.Sprintf("%s (commit %s, built %s)",
			build.Version, build.Commit, build.Date),
		Long: `opsllama is a fully autonomous SRE CLI that uses Ollama tool calling
to diagnose EKS/Kubernetes issues without running arbitrary shell commands.

Example:
  opsllama "Why is checkout-api crashlooping?" --cluster prod --region us-east-1
  opsllama "Check all unhealthy pods" --kubeconfig ~/.kube/config --namespace sre-demo`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return fmt.Errorf("accepts at most 1 task argument, received %d", len(args))
			}
			return nil
		},
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			if cfgErr != nil {
				return cfgErr
			}
			return runAsk(cmd, v, args[0])
		},
	}

	root.CompletionOptions.DisableDefaultCmd = true
	registerFlags(root)
	_ = v.BindPFlags(root.Flags())
	root.AddCommand(newConfigCmd(v))
	root.AddCommand(newDoctorCmd())
	root.AddCommand(newPollCmd())
	return root
}

func registerFlags(root *cobra.Command) {
	f := root.Flags()

	f.String("model", config.DefaultModel, "Ollama model name")
	f.String("ollama-host", "http://localhost:11434", "Ollama server URL")
	f.Bool("enable-thinking", false, "Enable thinking for all turns (default: off for tool turns, on for final)")
	f.Bool("prewarm", false, "Pre-warm Ollama model during startup to hide first-turn latency")
	f.Int("num-ctx", config.DefaultNumCtx, "Context window size in tokens (0 = server default)")
	f.Int("num-predict", config.DefaultNumPredict, "Max tokens to generate per turn (0 = server default)")
	f.Float64("temperature", config.DefaultTemperature, "Sampling temperature 0.0–2.0 (lower = more deterministic)")
	f.Int("top-k", config.DefaultTopK, "Top-K sampling: tokens to consider per step (0 = disabled)")
	f.Float64("top-p", config.DefaultTopP, "Top-P nucleus sampling: cumulative probability cutoff")
	f.Float64("repeat-penalty", config.DefaultRepeatPenalty, "Penalty for repeated token sequences (1.0 = no penalty, 0 = server default)")
	f.Int("seed", 0, "Random seed for reproducible output (0 = random)")

	for _, sf := range []struct{ name, def, usage string }{
		{"cluster", "", "EKS cluster name"},
		{"region", "", "AWS region"},
		{"profile", "", "AWS profile"},
		{"kubeconfig", "", "Path to kubeconfig file (default: ~/.kube/config); use instead of --cluster for non-EKS clusters"},
		{"context", "", "Kubeconfig context to use (default: current context)"},
		{"namespace", "", "Kubernetes namespace (empty = all)"},
		{"write-namespaces", "", "Comma-separated namespaces allowed for gated write tools (union with --namespace; empty with no --namespace refuses all writes)"},
		{"workload-kind", "", "Workload kind (Deployment, DaemonSet, StatefulSet)"},
		{"workload", "", "Workload name"},
		{"pod", "", "Pod name"},
		{"selector", "", "Label selector"},
		{"proxy", "", "HTTP/HTTPS/SOCKS5 proxy URL for outbound HTTP (tool APIs, AWS SDK, OTLP HTTP); does NOT apply to the Ollama client, the Kubernetes API, or OTLP gRPC; takes precedence over HTTPS_PROXY"},
		{"prometheus-url", "", "Prometheus base URL, e.g. http://prometheus.monitoring.svc:9090 (required with --enable-prometheus)"},
		{flagPrometheusHeaders, "", "Comma-separated key=value headers for Prometheus API authentication (e.g. \"Authorization=Bearer xxx,X-Scope-OrgID=tenant\")"},
		{"datadog-url", "https://api.datadoghq.com", "Datadog API base URL"},
		{flagDatadogHeaders, "", "Comma-separated key=value headers for Datadog API authentication (e.g. \"DD-API-KEY=xxx,DD-APPLICATION-KEY=yyy\")"},
		{"newrelic-url", "https://api.newrelic.com/graphql", "NewRelic GraphQL API URL"},
		{flagNewRelicHeaders, "", "Comma-separated key=value headers for NewRelic API authentication (e.g. \"API-Key=zzz\")"},
	} {
		f.String(sf.name, sf.def, sf.usage)
	}

	for _, bf := range []struct{ name, usage string }{
		{"enable-rollout-restart", "Enable the k8s_rollout_restart and k8s_watch_rollout_status tools (off by default)"},
		{"enable-rollout-undo", "Enable the k8s_rollout_undo tool (off by default)"},
		{"enable-helm-rollback", "Enable the helm_rollback tool (off by default)"},
		{"enable-helm-rollback-delete-stale", "Delete resources absent from the target revision during helm_rollback; destructive, requires --enable-helm-rollback (off by default)"},
		{"enable-argocd", "Enable argo_list_apps and argo_get_app tools (off by default)"},
		{"enable-flux", "Enable flux_list_kustomizations and flux_list_helmreleases tools (off by default)"},
		{"enable-keda", "Enable keda_list_scaledobjects, keda_list_scaledjobs, and keda_get_scaledobject tools (off by default)"},
		{"enable-karpenter", "Enable karpenter_list_nodepools, karpenter_list_nodeclaims and karpenter_get_nodepool tools (off by default)"},
		{"enable-prometheus", "Enable Prometheus tools: list_metrics, get_label_names, get_label_values, list_alerts, list_rules, query, query_range (off by default)"},
		{"enable-mcp", "Enable external MCP servers defined in --mcp-config (off by default)"},
		{"mcp-allow-mutating", "Allow registering MCP tools not annotated read-only (off by default; requires --enable-mcp)"},
		{"enable-datadog", "Enable Datadog tools: datadog_query_metrics, datadog_list_monitors (off by default)"},
		{"enable-newrelic", "Enable NewRelic tools: newrelic_nrql_query (off by default)"},
		{"enable-cloudwatch", "Enable AWS CloudWatch and DynamoDB diagnostic tools: cloudwatch_*, dynamodb_*; requires --region and AWS credentials (off by default)"},
		{"enable-rds", "Enable AWS RDS diagnostic tools: instance/cluster topology, events, pending maintenance, connection/IO/capacity metrics, plus Performance Insights (rds_pi_db_load, rds_pi_top_sql, rds_pi_sql_text), slow-query log, and enhanced OS metrics; requires --region and AWS credentials (off by default)"},
		{"enable-sqs", "Enable AWS SQS diagnostic tools: sqs_get_queue_depth, sqs_get_age_of_oldest_message, sqs_get_throughput_metrics, sqs_describe_dlq; requires --region and AWS credentials (off by default)"},
		{"enable-elasticache", "Enable AWS ElastiCache diagnostics tools: elasticache_describe_cluster, elasticache_get_evictions_metric, elasticache_get_replication_lag_metric, elasticache_get_capacity_metrics, elasticache_describe_events; requires --region and AWS credentials (off by default)"},
		{"enable-ec2", "Enable AWS EC2 diagnostics tools: ec2_describe_instance, ec2_get_instance_status, ec2_get_console_output, ec2_get_metrics, ec2_describe_spot_interruptions; requires --region and AWS credentials (off by default)"},
		{"enable-ecs", "Enable AWS ECS tools: ecs_describe_service, ecs_list_stopped_tasks, ecs_describe_task, ecs_describe_task_definition, ecs_get_service_metrics; requires --region and AWS credentials (off by default)"},
		{"enable-opensearch", "Enable AWS OpenSearch Service diagnostics tools: opensearch_describe_domain, opensearch_get_cluster_health, opensearch_get_capacity_metrics; requires --region and AWS credentials (off by default)"},
		{"enable-msk", "Enable AWS MSK diagnostics tools: msk_describe_cluster, msk_get_partition_lag_metric, msk_get_broker_metrics; requires --region and AWS credentials (off by default)"},
		{"enable-lambda", "Enable AWS Lambda diagnostics tools: lambda_get_function, lambda_get_invocation_metrics, lambda_describe_event_source_mappings, lambda_query_error_logs; requires --region and AWS credentials (off by default)"},
	} {
		f.Bool(bf.name, false, bf.usage)
	}

	f.String("instructions", "", "Path to an agent instruction file (default: auto-discover OLLAMA.md, CLAUDE.md, GEMINI.md, AGENTS.md, AGENT.md)")
	f.String("skills-dir", "", "Comma-separated directories containing <name>/SKILL.md runbook skills (auto-discovers .opsllama/skills and ~/.config/opsllama/skills)")
	f.String("mcp-config", "", "Path to MCP servers JSON/YAML config (default: auto-discover .opsllama/mcp.json and ~/.config/opsllama/mcp.json)")

	f.Bool("json", false, "Output final report as JSON")
	f.String("audit-file", "", "Optional JSONL audit file path (also written to stderr)")
	f.String("log-format", "json", "Log format: json or text")
	f.String("log-level", "info", "Log verbosity: debug, info, warn, error")
	f.String("log-file", "", "Duplicate stderr logs to this file")
	f.Bool("log-tool-bodies", false, "Log raw tool arguments and results at debug level")

	f.String("otel-endpoint", "", "OTLP endpoint for traces and metrics (e.g. localhost:4317 for gRPC, localhost:4318 for HTTP)")
	f.Bool("otel-insecure", false, "Disable TLS for the OTLP connection (for local/dev collectors)")
	f.String("otel-protocol", "grpc", `OTLP export protocol: "grpc" (default) or "http/protobuf"`)
	f.String(flagOTelHeaders, "", `Comma-separated key=value headers sent with every OTLP request (e.g. "x-api-key=abc,x-dataset=prod")`)
	f.Float64("otel-sample-ratio", 1.0, "Fraction of traces to sample (0.0 = never, 1.0 = always; default 1.0)")
	f.String("secrets-file", "", "Path to a 0600-restricted file containing KEY=VALUE secrets")

	f.Int("max-iterations", 0, "Max agent loop iterations (0 = default)")
	f.Int("max-tool-calls", 0, "Max total tool calls (0 = default)")
	f.Int("max-repeated-calls", 0, "Max repeated equivalent calls before breaker opens (0 = default)")
	f.Duration("max-duration", 0, "Max wall-clock run duration (0 = default)")
	f.Int("max-tool-bytes", 0, "Max cumulative tool output bytes (0 = default)")
	f.Int("max-context-tokens", 0, "Max context tokens before summarisation (0 = default)")
	f.Float64("context-summarization-threshold", 0.8, "Threshold of max context tokens to trigger summarisation")
	f.Bool("no-context-summarization", false, "Disable automatic context summarisation when reaching token limit")
}

// resolveRunConfig parses config, applies instruction-file front-matter, and runs
// the single merged validation pass. The returned instruction may be nil.
//
// Front-matter is applied before validation so a valid override can supersede an
// invalid lower-precedence env/config value (effective precedence: CLI flag >
// front-matter > env/config > default). Applying overrides here — before the
// OLLAMA_HOST export and Ollama client construction that read cfg — also ensures
// model, ollama-host, num-ctx, and sampling params take effect.
func resolveRunConfig(cmd *cobra.Command, v *viper.Viper) (*config.Config, *instructions.File, error) {
	cfg := config.Parse(v)

	instr, err := instructions.Load(v.GetString("instructions"))
	if err != nil {
		return nil, nil, fmt.Errorf("instructions: %w", err)
	}
	if instr != nil {
		if err := applyFrontMatter(cmd, cfg, instr.FrontMatter); err != nil {
			return nil, nil, fmt.Errorf("instructions %s: %w", instr.Path, err)
		}
		// Re-resolve any budget field reset to 0 by front-matter back to its
		// compiled default, consistent with the CLI "0 = default" convention.
		cfg.ApplyBudgetDefaults()
	}

	// Validate the merged config once. The error is returned as-is rather than
	// attributed to the instruction file, since Validate checks values from all
	// sources (CLI/env/config/front-matter) and cannot tell which one is at fault.
	if err := cfg.Validate(); err != nil {
		return nil, nil, err
	}
	return cfg, instr, nil
}

// runContext holds all resources initialised for a single agent run.
type runContext struct {
	ollamaClient llm.Client
	registry     *tools.Registry
	deps         tools.Deps
	auditWriter  *audit.Writer
	jobStore     tools.AsyncJobStore // may be nil
	mcpManager   *mcpclient.Manager  // may be nil
	systemPrompt string
}

// initRunContext creates the Ollama client, connects to Kubernetes, sets up the
// audit writer, builds the tool registry, optionally creates the async job
// store, and assembles the tool dependencies. The caller is responsible for
// closing ollamaClient, auditWriter, jobStore, and mcpManager when the run finishes.
func initRunContext(
	ctx context.Context, cfg *config.Config, runID string,
	instr *instructions.File, tel telemetry.Providers, logger *slog.Logger,
) (*runContext, error) {
	if err := tools.ConfigureHTTPProxy(cfg.ProxyURL); err != nil {
		return nil, fmt.Errorf("proxy: %w", err)
	}

	ollamaClient, err := newOllamaClient(ctx, cfg, logger)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			ollamaClient.Close()
		}
	}()

	allClusters, awsClients, err := connectKubernetes(ctx, cfg, logger)
	if err != nil {
		return nil, err
	}

	// The AWS provider tools (CloudWatch, RDS, SQS, ElastiCache, EC2, ECS,
	// OpenSearch, MSK, Lambda) need AWS clients even on the kubeconfig path (which does not
	// build them). Construct a standalone AWS client from the resolved
	// region/profile when any of them is enabled and the EKS path didn't already
	// provide one. newAWSClients builds the full client set, so all AWS provider
	// tools get the clients they share.
	if (cfg.EnableCloudWatch || cfg.EnableRDS || cfg.EnableSQS || cfg.EnableElastiCache || cfg.EnableEC2 || cfg.EnableECS || cfg.EnableOpenSearch || cfg.EnableMSK || cfg.EnableLambda) && awsClients == nil {
		awsClients, err = newAWSClients(ctx, cfg.Profile, cfg.Region, cfg.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("aws: %w", err)
		}
	}
	logAWSStatus(cfg, awsClients, logger)

	auditWriter, err := audit.NewWriter(cfg.AuditFile)
	if err != nil {
		return nil, err
	}

	reg := buildToolRegistry(cfg, logger)

	skillDirs := append(skills.ParseDirs(cfg.SkillsDir), skills.DefaultDirs()...)
	skillCatalog, skillErr := skills.Discover(skillDirs)
	if skillErr != nil {
		logger.Warn("failed to load skills; skipping", "error", skillErr)
	} else if skillCatalog.Len() > 0 {
		reg.Register(skills.NewReadSkillTool(skillCatalog))
		logger.Info("skills loaded", "count", skillCatalog.Len())
	}

	var mcpMgr *mcpclient.Manager
	if cfg.EnableMCP {
		var merr error
		mcpMgr, merr = connectMCPServers(ctx, cfg, reg, logger)
		if merr != nil {
			_ = auditWriter.Close()
			return nil, merr
		}
	}

	// Only create the async job store when an async-capable tool is enabled.
	// initJobStore is non-fatal: errors are logged and nil is returned so the
	// run continues in synchronous mode.
	var jobStore tools.AsyncJobStore
	if cfg.EnableRolloutRestart {
		jobStore = initJobStore(ctx, logger)
	}

	deps, err := buildDeps(cfg, runID, allClusters, awsClients, auditWriter, tel, jobStore)
	if err != nil {
		if auditWriter != nil {
			// This path aborts during initialization — the run never started, so
			// "run completed" would mislead an operator reading the log during
			// incident triage.
			if dropped := auditWriter.DroppedEvents(); dropped > 0 {
				logger.Warn("initialization aborted with dropped audit events", "dropped_count", dropped)
			}
			if cerr := auditWriter.Close(); cerr != nil {
				logger.Error("audit close during initialization failure", "error", cerr)
			}
		}
		if jobStore != nil {
			jobStore.Close()
		}
		if mcpMgr != nil {
			_ = mcpMgr.Close()
		}
		return nil, err
	}

	committed = true
	return &runContext{
		ollamaClient: ollamaClient,
		registry:     reg,
		deps:         deps,
		auditWriter:  auditWriter,
		jobStore:     jobStore,
		mcpManager:   mcpMgr,
		systemPrompt: appendSkillsPrompt(buildSystemPrompt(prompt.SystemPrompt, instr), skillCatalog),
	}, nil
}

func runAsk(cmd *cobra.Command, v *viper.Viper, task string) error {
	var warnBuf bytes.Buffer
	prevWarnWriter := config.WarningWriter()
	config.SetWarningWriter(&warnBuf)
	cfg, instr, err := resolveRunConfig(cmd, v)
	config.SetWarningWriter(prevWarnWriter)
	if err != nil {
		if warnBuf.Len() > 0 && prevWarnWriter != nil {
			_, _ = io.Copy(prevWarnWriter, &warnBuf)
		}
		return err
	}

	if cfg.OllamaHost != "" {
		_ = os.Setenv("OLLAMA_HOST", cfg.OllamaHost)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runID := uuid.New().String()
	sampleRatio := v.GetFloat64("otel-sample-ratio")
	tel := telemetry.Setup(ctx, telemetry.Config{
		ServiceInstanceID: runID,
		LogFormat:         cfg.LogFormat,
		LogLevel:          cfg.LogLevel,
		LogFile:           cfg.LogFile,
		OTelEndpoint:      v.GetString("otel-endpoint"),
		Insecure:          v.GetBool("otel-insecure"),
		Protocol:          cfg.OTelProtocol,
		Headers:           telemetry.ParseHeaders(v.GetString(flagOTelHeaders)),
		ProxyURL:          cfg.ProxyURL,
		SampleRatio:       &sampleRatio,
	})
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tel.Shutdown(shutCtx)
	}()
	logger := tel.Logger.With("run_id", runID)
	for _, line := range strings.Split(strings.TrimSpace(warnBuf.String()), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			logger.Warn(strings.TrimPrefix(line, "WARNING: "))
		}
	}
	if instr != nil {
		logger.Info("loaded instruction file", "path", instr.Path)
	}
	if cfg.SecretsFile != "" {
		logger.Info("loaded secrets file", "path", cfg.SecretsFile)
	}
	warnSensitiveFlags(cmd, logger)
	warnIfExternalOllamaHost(cfg.OllamaHost, logger)

	rc, err := initRunContext(ctx, cfg, runID, instr, tel, logger)
	if err != nil {
		return err
	}
	defer rc.ollamaClient.Close()
	defer func() {
		if rc != nil && rc.auditWriter != nil {
			if dropped := rc.auditWriter.DroppedEvents(); dropped > 0 {
				logger.Warn("run completed with dropped audit events", "dropped_count", dropped)
			}
			if cerr := rc.auditWriter.Close(); cerr != nil {
				logger.Error("audit close", "error", cerr)
			}
		}
	}()
	if rc.jobStore != nil {
		defer rc.jobStore.Close()
	}
	if rc.mcpManager != nil {
		defer func() {
			if cerr := rc.mcpManager.Close(); cerr != nil {
				logger.Error("mcp close", "error", cerr)
			}
		}()
	}

	runCfg := agentpkg.RunConfig{
		Task:                          task,
		SystemPrompt:                  rc.systemPrompt,
		Budget:                        cfg.Budget,
		JSONOutput:                    cfg.JSONOutput,
		Out:                           cmd.ErrOrStderr(),
		EnableThinking:                cfg.EnableThinking,
		LogToolBodies:                 cfg.LogToolBodies,
		RunID:                         runID,
		Logger:                        logger,
		ContextSummarizationThreshold: cfg.ContextSummarizationThreshold,
		NoContextSummarization:        cfg.NoContextSummarization,
		Prewarm:                       cfg.Prewarm,
	}

	report, err := agentpkg.Run(ctx, runCfg, rc.ollamaClient, rc.registry, rc.deps)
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

func newOllamaClient(ctx context.Context, cfg *config.Config, logger *slog.Logger) (llm.Client, error) {
	c, err := ollama.New(cfg.Model, llm.Options{
		EnableThinkingAllTurns: cfg.EnableThinking,
		NumCtx:                 cfg.NumCtx,
		NumPredict:             cfg.NumPredict,
		Temperature:            &cfg.Temperature,
		TopK:                   &cfg.TopK,
		TopP:                   &cfg.TopP,
		RepeatPenalty:          nonZeroFloat64Ptr(cfg.RepeatPenalty),
		Seed:                   cfg.Seed,
	})
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	logger.Info("checking Ollama server")
	if err := c.Ping(ctx); err != nil {
		c.Close()
		return nil, err
	}
	logger.Info("checking model tool capability", "model", cfg.Model)
	if err := c.CheckToolCapability(ctx); err != nil {
		c.Close()
		return nil, err
	}
	logger.Info(
		"model inference params",
		"num_ctx", cfg.NumCtx, "num_ctx_overridden", cfg.NumCtx != 0,
		"num_predict", cfg.NumPredict,
		"temperature", cfg.Temperature,
		"top_k", cfg.TopK,
		"top_p", cfg.TopP,
		"repeat_penalty", cfg.RepeatPenalty, "repeat_penalty_overridden", cfg.RepeatPenalty != 0,
		"seed", cfg.Seed, "seed_overridden", cfg.Seed != 0,
	)
	return c, nil
}

func buildToolRegistry(cfg *config.Config, logger *slog.Logger) *tools.Registry {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{
		EnableRolloutRestart:          cfg.EnableRolloutRestart,
		EnableRolloutUndo:             cfg.EnableRolloutUndo,
		EnableHelmRollback:            cfg.EnableHelmRollback,
		EnableHelmRollbackDeleteStale: cfg.EnableHelmRollbackDeleteStale,
		EnableArgoCD:                  cfg.EnableArgoCD,
		EnableFlux:                    cfg.EnableFlux,
		EnableKEDA:                    cfg.EnableKEDA,
		EnableKarpenter:               cfg.EnableKarpenter,
		EnablePrometheus:              cfg.EnablePrometheus,
		EnableDatadog:                 cfg.EnableDatadog,
		EnableNewRelic:                cfg.EnableNewRelic,
		EnableCloudWatch:              cfg.EnableCloudWatch,
		EnableRDS:                     cfg.EnableRDS,
		EnableSQS:                     cfg.EnableSQS,
		EnableElastiCache:             cfg.EnableElastiCache,
		EnableEC2:                     cfg.EnableEC2,
		EnableECS:                     cfg.EnableECS,
		EnableOpenSearch:              cfg.EnableOpenSearch,
		EnableMSK:                     cfg.EnableMSK,
		EnableLambda:                  cfg.EnableLambda,
	})
	logEnabledCapabilities(cfg, logger)
	return reg
}

type capEntry struct {
	enabled func(*config.Config) bool
	msg     string
	attrs   func(*config.Config) []any
}

func regionAttrs(c *config.Config) []any { return []any{"region", c.Region} }

func urlAttrs(field func(*config.Config) string) func(*config.Config) []any {
	return func(c *config.Config) []any { return []any{"url", scrubURL(field(c))} }
}

var k8sCapabilitiesBeforeHelm = []capEntry{
	{func(c *config.Config) bool { return c.EnableRolloutRestart }, "rollout-restart capability enabled", nil},
	{func(c *config.Config) bool { return c.EnableRolloutUndo }, "rollout-undo capability enabled", nil},
}

var k8sCapabilitiesAfterHelm = []capEntry{
	{func(c *config.Config) bool { return c.EnableArgoCD }, "argocd capability enabled", nil},
	{func(c *config.Config) bool { return c.EnableFlux }, "flux capability enabled", nil},
	{func(c *config.Config) bool { return c.EnableKEDA }, "keda capability enabled", nil},
	{func(c *config.Config) bool { return c.EnableKarpenter }, "karpenter capability enabled", nil},
}

var providerCapabilities = []capEntry{
	{func(c *config.Config) bool { return c.EnablePrometheus }, "prometheus capability enabled", urlAttrs(func(c *config.Config) string { return c.PrometheusURL })},
	{func(c *config.Config) bool { return c.EnableDatadog }, "datadog capability enabled", urlAttrs(func(c *config.Config) string { return c.DatadogURL })},
	{func(c *config.Config) bool { return c.EnableNewRelic }, "newrelic capability enabled", urlAttrs(func(c *config.Config) string { return c.NewRelicURL })},
	{func(c *config.Config) bool { return c.EnableCloudWatch }, "cloudwatch capability enabled", regionAttrs},
	{func(c *config.Config) bool { return c.EnableRDS }, "rds capability enabled", regionAttrs},
	{func(c *config.Config) bool { return c.EnableSQS }, "sqs capability enabled", regionAttrs},
	{func(c *config.Config) bool { return c.EnableECS }, "ecs capability enabled", regionAttrs},
	{func(c *config.Config) bool { return c.EnableMSK }, "msk capability enabled", regionAttrs},
	{func(c *config.Config) bool { return c.EnableElastiCache }, "elasticache capability enabled", regionAttrs},
	{func(c *config.Config) bool { return c.EnableEC2 }, "ec2 capability enabled", regionAttrs},
	{func(c *config.Config) bool { return c.EnableOpenSearch }, "opensearch capability enabled", regionAttrs},
	{func(c *config.Config) bool { return c.EnableLambda }, "lambda capability enabled", regionAttrs},
}

func logCapabilityEntries(cfg *config.Config, logger *slog.Logger, entries []capEntry) {
	for _, e := range entries {
		if !e.enabled(cfg) {
			continue
		}
		if e.attrs == nil {
			logger.Info(e.msg)
		} else {
			logger.Info(e.msg, e.attrs(cfg)...)
		}
	}
}

func logEnabledCapabilities(cfg *config.Config, logger *slog.Logger) {
	logWriteScope(cfg, logger)
	logCapabilityEntries(cfg, logger, k8sCapabilitiesBeforeHelm)
	logHelmCapabilities(cfg, logger)
	logCapabilityEntries(cfg, logger, k8sCapabilitiesAfterHelm)
	logCapabilityEntries(cfg, logger, providerCapabilities)
}

func logWriteScope(cfg *config.Config, logger *slog.Logger) {
	if len(cfg.WriteScope) == 0 {
		logger.Info("write scope: none configured (gated write tools will refuse mutations)")
		return
	}
	logger.Info("write scope configured", "namespaces", cfg.WriteScope)
}

func logAWSStatus(cfg *config.Config, awsClients *clients.AWSClients, logger *slog.Logger) {
	if awsClients != nil {
		return
	}
	if strings.TrimSpace(cfg.Region) == "" {
		logger.Info("AWS tools not configured", "hint", preflight.AWSNoRegionHint)
		return
	}
	logger.Info("AWS tools not configured", "hint", preflight.AWSNoClientHint)
}

// logHelmCapabilities logs the Helm rollback capability and its nested
// delete-stale sub-flag. It is split out of logEnabledCapabilities so the only
// nested conditional lives in its own function, keeping the parent a flat chain.
func logHelmCapabilities(cfg *config.Config, logger *slog.Logger) {
	if cfg.EnableHelmRollback {
		logger.Info("helm-rollback capability enabled")
		if cfg.EnableHelmRollbackDeleteStale {
			logger.Info("helm-rollback delete-stale enabled")
		}
	}
}

func scrubURL(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		return u.Scheme + "://" + u.Host
	}
	return rawURL
}

func buildDeps(
	cfg *config.Config, runID string,
	allClusters map[string]*clients.KubeClients, awsClients *clients.AWSClients,
	auditWriter audit.Emitter, tel telemetry.Providers,
	jobStore tools.AsyncJobStore,
) (tools.Deps, error) {
	breakers := guard.NewBreakers()
	state := &tools.ToolState{}

	var promAPI prometheusv1.API
	if cfg.EnablePrometheus && cfg.PrometheusURL != "" {
		var err error
		promAPI, err = newPrometheusAPI(cfg)
		if err != nil {
			return tools.Deps{}, err
		}
	}

	// Resolve the primary cluster clients. For EKS runs the primary is the first
	// registered cluster; for kubeconfig runs the map has a single "" key.
	primaryName := cfg.Cluster
	if len(cfg.Clusters) > 0 {
		primaryName = cfg.Clusters[0]
	}
	primary, ok := allClusters[primaryName]
	if !ok {
		// kubeconfig path always uses "" key
		primary = allClusters[""]
	}
	if primaryName == "" && primary != nil && primary.ClusterName != "" {
		primaryName = primary.ClusterName
	}

	return tools.Deps{
		Kube:        primary.Kube,
		Metrics:     primary.Metrics,
		Dynamic:     primary.Dynamic,
		RESTConfig:  primary.RESTConfig,
		AWS:         awsClients,
		AllClusters: allClusters,
		Target: tools.Target{
			Cluster:         primaryName,
			Clusters:        cfg.Clusters,
			Region:          cfg.Region,
			Profile:         cfg.Profile,
			Namespace:       cfg.Namespace,
			WriteNamespaces: cfg.WriteScope,
		},
		Limits: tools.Limits{
			MaxToolBytes: max(cfg.Budget.MaxToolBytes/10, 64*1024),
			MaxLogBytes:  256 * 1024,
			MaxItems:     100,
		},
		Clock:           tools.RealClocker{},
		RunID:           runID,
		State:           state,
		Audit:           auditWriter,
		Breakers:        breakers,
		Prometheus:      promAPI,
		DatadogURL:      cfg.DatadogURL,
		DatadogHeaders:  telemetry.ParseHeaders(cfg.DatadogHeaders),
		NewRelicURL:     cfg.NewRelicURL,
		NewRelicHeaders: telemetry.ParseHeaders(cfg.NewRelicHeaders),
		Jobs:            jobStore,
		Tracer:          tel.Tracer,
		Meter:           tel.Meter,
		Logger:          tel.Logger.With("run_id", runID),
	}, nil
}

// buildSystemPrompt appends an instruction file's Markdown body to the base
// system prompt under a dedicated heading. The base is returned unchanged when
// no instruction file was loaded or its body is empty.
func buildSystemPrompt(base string, instr *instructions.File) string {
	if instr == nil {
		return base
	}
	body := strings.TrimSpace(instr.Body)
	if body == "" {
		return base
	}
	return base + "\n\n## Project Instructions\n\n" + body
}

func connectMCPServers(
	ctx context.Context,
	cfg *config.Config,
	reg *tools.Registry,
	logger *slog.Logger,
) (*mcpclient.Manager, error) {
	path, err := mcpclient.ResolveConfigPath(cfg.MCPConfig)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, fmt.Errorf("mcp: --enable-mcp set but no config found at %s (pass --mcp-config <path>)",
			strings.Join(mcpclient.DefaultConfigPaths(), ", "))
	}
	servers, err := mcpclient.LoadConfig(path)
	if err != nil {
		return nil, err
	}
	mgr, err := mcpclient.Connect(ctx, servers, cfg.ProxyURL, logger)
	if err != nil {
		return nil, err
	}
	registered := mcptools.RegisterTools(reg, mgr, mgr.Tools(), cfg.MCPAllowMutating, logger)
	logger.Info("mcp tools registered", "count", registered, "config", path)
	return mgr, nil
}

func appendSkillsPrompt(base string, catalog *skills.Catalog) string {
	section := catalog.PromptSection()
	if section == "" {
		return base
	}
	return base + section
}

// applyFrontMatter applies instruction file front-matter overrides to cfg.
//
// A value is applied only when its flag was not passed explicitly on the
// command line (cmd.Flags().Changed). An explicit CLI flag therefore always
// wins over front-matter. Note that values supplied via OPSLLAMA_* env vars or
// a config file do NOT set Changed, so front-matter takes precedence over them:
// effective precedence is CLI flag > front-matter > env var / config file >
// compiled default. cobra/viper offer no reliable signal to distinguish an
// env/config value from a compiled default once bound, so Changed is the only
// dependable discriminator here.
func applyFrontMatter(cmd *cobra.Command, cfg *config.Config, fm instructions.FrontMatter) error {
	changed := func(name string) bool { return cmd.Flags().Changed(name) }
	applyModelFrontMatter(changed, cfg, fm)
	applySamplingFrontMatter(changed, cfg, fm)
	return applyBudgetFrontMatter(changed, cfg, fm)
}

// applyModelFrontMatter applies the model/host front-matter overrides that are
// not explicitly set on the command line.
func applyModelFrontMatter(changed func(string) bool, cfg *config.Config, fm instructions.FrontMatter) {
	if fm.Model != "" && !changed("model") {
		cfg.Model = fm.Model
	}
	if fm.OllamaHost != "" && !changed("ollama-host") {
		cfg.OllamaHost = fm.OllamaHost
	}
}

// applySamplingFrontMatter applies the inference sampling front-matter overrides
// that are not explicitly set on the command line.
func applySamplingFrontMatter(changed func(string) bool, cfg *config.Config, fm instructions.FrontMatter) {
	if fm.NumCtx != nil && !changed("num-ctx") {
		cfg.NumCtx = *fm.NumCtx
	}
	if fm.Temperature != nil && !changed("temperature") {
		cfg.Temperature = *fm.Temperature
	}
	if fm.TopK != nil && !changed("top-k") {
		cfg.TopK = *fm.TopK
	}
	if fm.TopP != nil && !changed("top-p") {
		cfg.TopP = *fm.TopP
	}
	if fm.RepeatPenalty != nil && !changed("repeat-penalty") {
		cfg.RepeatPenalty = *fm.RepeatPenalty
	}
}

// applyBudgetFrontMatter applies the run-budget front-matter overrides that are
// not explicitly set on the command line. Budget fields follow the CLI
// "0 = default" convention: the explicit value (including 0) is written here and
// cfg.ApplyBudgetDefaults later resolves any 0 back to the compiled default, so
// `max-iterations: 0` in an instruction file overrides env/config like the flag.
func applyBudgetFrontMatter(changed func(string) bool, cfg *config.Config, fm instructions.FrontMatter) error {
	if fm.MaxIterations != nil && !changed("max-iterations") {
		cfg.Budget.MaxIterations = *fm.MaxIterations
	}
	if fm.MaxToolCalls != nil && !changed("max-tool-calls") {
		cfg.Budget.MaxToolCalls = *fm.MaxToolCalls
	}
	if fm.MaxRepeated != nil && !changed("max-repeated-calls") {
		cfg.Budget.MaxRepeatedKey = *fm.MaxRepeated
	}
	if fm.MaxDuration != "" && !changed("max-duration") {
		d, err := time.ParseDuration(fm.MaxDuration)
		if err != nil {
			return fmt.Errorf("invalid max-duration %q: %w", fm.MaxDuration, err)
		}
		cfg.Budget.MaxWallClock = d
	}
	if fm.MaxToolBytes != nil && !changed("max-tool-bytes") {
		cfg.Budget.MaxToolBytes = *fm.MaxToolBytes
	}
	if fm.MaxCtxTokens != nil && !changed("max-context-tokens") {
		cfg.Budget.MaxContextTokens = *fm.MaxCtxTokens
	}
	return nil
}

// nonZeroFloat64Ptr returns a pointer to v when v != 0, and nil otherwise.
// Used to map "0 = server default / unset" to the nil-pointer convention in
// ollama.Options, ensuring zero is never inadvertently sent to the Ollama API.
func nonZeroFloat64Ptr(v float64) *float64 {
	if v == 0 {
		return nil
	}
	return &v
}

// initJobStore creates a job store under the default dir. Errors are non-fatal:
// a warning is logged and nil is returned so callers fall back to sync mode.
func initJobStore(ctx context.Context, logger *slog.Logger) tools.AsyncJobStore {
	jobsDir, dirErr := defaultJobsDir()
	if dirErr != nil {
		logger.WarnContext(ctx, "async operations disabled; cannot determine jobs dir", "error", dirErr)
		return nil
	}
	store, storeErr := jobs.NewStore(jobs.Options{Dir: jobsDir, TTL: time.Hour})
	if storeErr != nil {
		logger.WarnContext(ctx, "async operations disabled; job store init failed", "error", storeErr)
		return nil
	}
	return store
}

// defaultJobsDir returns ~/.opsllama/jobs as the directory for async job files.
func defaultJobsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".opsllama", "jobs"), nil
}

// newPollCmd returns the "poll" subcommand that reads a completed async job
// result from disk without requiring Kubernetes connectivity or Ollama.
func newPollCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "poll <operation-id>",
		Short:        "Retrieve the result of a completed async operation",
		SilenceUsage: true,
		Args:         cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPoll(cmd, args[0])
		},
	}
}

func runPoll(cmd *cobra.Command, id string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return fmt.Errorf("invalid operation id %q: must be a UUID", id)
	}
	// Canonicalize to the lowercase-hyphenated form used when writing job files so
	// that non-canonical input (uppercase, URN, no-hyphen) still resolves correctly.
	id = parsed.String()
	jobsDir, err := defaultJobsDir()
	if err != nil {
		return err
	}
	path := filepath.Join(jobsDir, id+".json")
	data, err := os.ReadFile(path) //nolint:gosec // G304: id is a validated UUID; path is under ~/.opsllama/jobs
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("operation %s not found (may have expired or never existed)", id)
	}
	if err != nil {
		return err
	}
	var jf jobs.JobFile
	if err := json.Unmarshal(data, &jf); err != nil {
		return fmt.Errorf("corrupt job file: %w", err)
	}
	// Validate that the stored ID matches what was requested. The normal flow
	// always matches, but a tampered file could contain a different ID.
	if jf.ID != id {
		return fmt.Errorf("job file ID mismatch: file contains %q but %q was requested", jf.ID, id)
	}
	// Check TTL expiry. jobs.Store evicts on load/poll, but opsllama poll reads
	// the file directly, bypassing the in-process eviction logic.
	if !jf.ExpiresAt.IsZero() && time.Now().After(jf.ExpiresAt) {
		return fmt.Errorf("operation %s has expired", id)
	}
	// A cross-invocation poll cannot distinguish a genuinely running job from one
	// that was interrupted by a process crash (ExpiresAt is zero while running so
	// the TTL check above won't fire). Apply the same stale-running repair as
	// jobs.Store.loadOneJob: rewrite the file to "failed" with a fresh TTL so
	// subsequent polls return a terminal state rather than looping forever.
	if jf.State == "running" {
		now := time.Now()
		jf.State = "failed"
		jf.Error = "job interrupted by process restart"
		jf.ExpiresAt = now.Add(time.Hour)
		if repaired, merr := json.Marshal(jf); merr == nil {
			_ = os.WriteFile(path, repaired, 0o600)
		}
		return fmt.Errorf("operation %s was interrupted before completing", id)
	}
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(jf)
}

func newPrometheusAPI(cfg *config.Config) (prometheusv1.API, error) {
	promCfg := promapi.Config{Address: cfg.PrometheusURL}
	if cfg.ProxyURL != "" {
		client, err := httpproxy.NewClient(cfg.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("prometheus: proxy client: %w", err)
		}
		promCfg.Client = client
	}
	if promHeaders := telemetry.ParseHeaders(cfg.PrometheusHeaders); len(promHeaders) > 0 {
		baseClient := promCfg.Client
		if baseClient == nil {
			baseClient = &http.Client{}
		}
		baseRT := baseClient.Transport
		if baseRT == nil {
			baseRT = http.DefaultTransport
		}
		promCfg.Client = &http.Client{
			Transport:     &promHeaderTransport{base: baseRT, headers: promHeaders},
			CheckRedirect: baseClient.CheckRedirect,
			Jar:           baseClient.Jar,
			Timeout:       baseClient.Timeout,
		}
	}
	pc, err := promapi.NewClient(promCfg)
	if err != nil {
		return nil, fmt.Errorf("prometheus: failed to build client: %w", err)
	}
	return prometheusv1.NewAPI(pc), nil
}

type promHeaderTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t *promHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	for k, v := range t.headers {
		cloned.Header.Set(k, v)
	}
	return t.base.RoundTrip(cloned)
}

func warnSensitiveFlags(cmd *cobra.Command, logger *slog.Logger) {
	for _, flagName := range []string{flagPrometheusHeaders, flagDatadogHeaders, flagNewRelicHeaders, flagOTelHeaders} {
		if cmd.Flags().Changed(flagName) {
			if val, err := cmd.Flags().GetString(flagName); err == nil && val != "" {
				logger.Warn("sensitive flag passed directly on CLI (risk of process-table exposure); use --secrets-file instead", "flag", flagName)
			}
		}
	}
	if cmd.Flags().Changed("ollama-host") {
		if val, err := cmd.Flags().GetString("ollama-host"); err == nil && val != "" {
			if u, perr := url.Parse(val); perr == nil && u.User != nil {
				logger.Warn("sensitive flag passed directly on CLI (ollama-host contains embedded credentials; risk of process-table and environment exposure)", "flag", "ollama-host")
			}
		}
	}
}

func warnIfExternalOllamaHost(raw string, logger *slog.Logger) {
	if logger == nil {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	toParse := trimmed
	if !strings.Contains(toParse, "://") {
		// A bare host[:port] has no scheme; parse it as a scheme-relative URL so
		// Hostname() works. Only the host is inspected; nothing is requested.
		toParse = "//" + toParse
	}
	u, err := url.Parse(toParse)
	if err != nil {
		return
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" {
		return
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return
	}
	isCloud := host == "ollama.com" || strings.HasSuffix(host, ".ollama.com")
	logger.Warn("using non-local Ollama host; cluster diagnostics and tool outputs leave the local machine",
		"host", u.Host, "cloud", isCloud)
}
