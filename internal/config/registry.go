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

package config

import (
	"time"

	"github.com/opsllama/opsllama/internal/guard"
)

// Kind is the value type of a configuration field. It drives how defaults are
// registered with viper and how values are scaffolded into the JSON config.
type Kind int

// Field value kinds.
const (
	KindString Kind = iota
	KindBool
	KindInt
	KindFloat
	KindDuration
)

// Field is one configuration key. It is the single source of truth used by
// SetDefaults, `config init`, and `config show` so the supported keys, their
// defaults, and their documentation never drift apart.
type Field struct {
	Key     string // kebab-case key, e.g. "ollama-host"
	Kind    Kind
	Default any    // typed default value
	Group   string // human-readable section, used for grouped output
	Desc    string // one-line description
	Secret  bool   // true when the value may carry credentials and must be redacted on display
}

// secretKeys is derived from Field.Secret so secret status lives on the field
// definition itself rather than a separate manual denylist.
var secretKeys = func() map[string]bool {
	m := make(map[string]bool)
	for _, f := range Fields() {
		if f.Secret {
			m[f.Key] = true
		}
	}
	return m
}()

// IsSecret reports whether a config key's value should be redacted on display.
func IsSecret(key string) bool {
	return secretKeys[key]
}

// Config group names, ordered as they should appear in scaffolds and listings.
const (
	groupModel         = "Model"
	groupInference     = "Inference"
	groupTarget        = "Target"
	groupCapabilities  = "Capabilities"
	groupObservability = "Observability"
	groupLogging       = "Logging"
	groupOTel          = "OTel"
	groupBudget        = "Budget"
)

// baseFields contains all static configuration fields. They are defined as a
// package-level variable to keep the declarative registry readable in a single
// table while keeping the dynamic Fields() generator under the function length threshold.
var baseFields = []Field{
	// Model
	{Key: "backend", Kind: KindString, Default: BackendOllama, Group: groupModel, Desc: "LLM backend runtime: ollama, vllm, or llamacpp"},
	{Key: "llm-host", Kind: KindString, Default: "", Group: groupModel, Desc: "LLM server base URL (defaults: vllm=http://localhost:8000, llamacpp=http://localhost:8080, ollama=--ollama-host/OLLAMA_HOST/http://localhost:11434)"},
	{Key: "llm-api-key", Kind: KindString, Default: "", Group: groupModel, Desc: "Optional Bearer token for LLM server authentication (prefer --secrets-file or OPSLLAMA_LLM_API_KEY)", Secret: true},
	{Key: "model", Kind: KindString, Default: DefaultModel, Group: groupModel, Desc: "Ollama model name"},
	{Key: "ollama-host", Kind: KindString, Default: "http://localhost:11434", Group: groupModel, Desc: "Ollama server URL"},
	{Key: "enable-thinking", Kind: KindBool, Default: false, Group: groupModel, Desc: "Enable thinking for all turns (default: off for tool turns, on for final)"},
	{Key: "instructions", Kind: KindString, Default: "", Group: groupModel, Desc: "Path to an agent instruction file (default: auto-discover OLLAMA.md, CLAUDE.md, GEMINI.md, AGENTS.md, AGENT.md)"},
	{Key: "skills-dir", Kind: KindString, Default: "", Group: groupModel, Desc: "Comma-separated directories containing <name>/SKILL.md runbook skills (auto-discovers .opsllama/skills and ~/.config/opsllama/skills)"},
	{Key: "prewarm", Kind: KindBool, Default: false, Group: groupModel, Desc: "Pre-warm Ollama model during startup to hide first-turn latency"},

	// Inference
	{Key: "num-ctx", Kind: KindInt, Default: DefaultNumCtx, Group: groupInference, Desc: "Context window size in tokens (0 = server default)"},
	{Key: "num-predict", Kind: KindInt, Default: DefaultNumPredict, Group: groupInference, Desc: "Max tokens to generate per turn (0 = server default)"},
	{Key: "temperature", Kind: KindFloat, Default: DefaultTemperature, Group: groupInference, Desc: "Sampling temperature 0.0-2.0 (lower = more deterministic)"},
	{Key: "top-k", Kind: KindInt, Default: DefaultTopK, Group: groupInference, Desc: "Top-K sampling: tokens to consider per step (0 = disabled)"},
	{Key: "top-p", Kind: KindFloat, Default: DefaultTopP, Group: groupInference, Desc: "Top-P nucleus sampling: cumulative probability cutoff"},
	{Key: "repeat-penalty", Kind: KindFloat, Default: DefaultRepeatPenalty, Group: groupInference, Desc: "Penalty for repeated token sequences (1.0 = no penalty, 0 = server default)"},
	{Key: "seed", Kind: KindInt, Default: 0, Group: groupInference, Desc: "Random seed for reproducible output (0 = random)"},

	// Target
	{Key: "cluster", Kind: KindString, Default: "", Group: groupTarget, Desc: "EKS cluster name (comma-separated for multi-cluster)"},
	{Key: "region", Kind: KindString, Default: "", Group: groupTarget, Desc: "AWS region"},
	{Key: "profile", Kind: KindString, Default: "", Group: groupTarget, Desc: "AWS profile"},
	{Key: "kubeconfig", Kind: KindString, Default: "", Group: groupTarget, Desc: "Path to kubeconfig file (default: ~/.kube/config); use instead of --cluster for non-EKS clusters"},
	{Key: "context", Kind: KindString, Default: "", Group: groupTarget, Desc: "Kubeconfig context to use (default: current context)"},
	{Key: "namespace", Kind: KindString, Default: "", Group: groupTarget, Desc: "Kubernetes namespace (empty = all)"},
	{Key: "write-namespaces", Kind: KindString, Default: "", Group: groupTarget, Desc: "Comma-separated namespaces allowed for gated write tools (union with --namespace; empty with no --namespace refuses all writes)"},
	{Key: "workload-kind", Kind: KindString, Default: "", Group: groupTarget, Desc: "Workload kind (Deployment, DaemonSet, StatefulSet)"},
	{Key: "workload", Kind: KindString, Default: "", Group: groupTarget, Desc: "Workload name"},
	{Key: "pod", Kind: KindString, Default: "", Group: groupTarget, Desc: "Pod name"},
	{Key: "selector", Kind: KindString, Default: "", Group: groupTarget, Desc: "Label selector"},
	{Key: "proxy", Kind: KindString, Default: "", Group: groupTarget, Desc: "HTTP/HTTPS/SOCKS5 proxy URL for all outbound connections; takes precedence over HTTPS_PROXY", Secret: true},

	// Capabilities
	{Key: "enable-rollout-restart", Kind: KindBool, Default: false, Group: groupCapabilities, Desc: "Enable the k8s_rollout_restart and k8s_watch_rollout_status tools (off by default)"},
	{Key: "enable-rollout-undo", Kind: KindBool, Default: false, Group: groupCapabilities, Desc: "Enable the k8s_rollout_undo tool (off by default)"},
	{Key: "enable-helm-rollback", Kind: KindBool, Default: false, Group: groupCapabilities, Desc: "Enable the helm_rollback tool (off by default)"},
	{Key: "enable-helm-rollback-delete-stale", Kind: KindBool, Default: false, Group: groupCapabilities, Desc: "Delete resources absent from the target revision during helm_rollback; destructive, requires --enable-helm-rollback (off by default)"},
	{Key: "enable-argocd", Kind: KindBool, Default: false, Group: groupCapabilities, Desc: "Enable argo_list_apps and argo_get_app tools (off by default)"},
	{Key: "enable-flux", Kind: KindBool, Default: false, Group: groupCapabilities, Desc: "Enable flux_list_kustomizations and flux_list_helmreleases tools (off by default)"},
	{Key: "enable-keda", Kind: KindBool, Default: false, Group: groupCapabilities, Desc: "Enable keda_list_scaledobjects, keda_list_scaledjobs, and keda_get_scaledobject tools (off by default)"},
	{Key: "enable-karpenter", Kind: KindBool, Default: false, Group: groupCapabilities, Desc: "Enable karpenter_list_nodepools, karpenter_list_nodeclaims and karpenter_get_nodepool tools (off by default)"},

	// Observability
	{Key: "enable-prometheus", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable Prometheus tools (off by default)"},
	{Key: "prometheus-url", Kind: KindString, Default: "", Group: groupObservability, Desc: "Prometheus base URL, e.g. http://prometheus.monitoring.svc:9090 (required with --enable-prometheus)"},
	{Key: "prometheus-headers", Kind: KindString, Default: "", Group: groupObservability, Desc: "Comma-separated key=value headers for Prometheus API authentication", Secret: true},
	{Key: "enable-mcp", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable external MCP servers defined in --mcp-config (off by default)"},
	{Key: "mcp-config", Kind: KindString, Default: "", Group: groupObservability, Desc: "Path to MCP servers JSON/YAML config (default: auto-discover .opsllama/mcp.json and ~/.config/opsllama/mcp.json)"},
	{Key: "mcp-allow-mutating", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Allow registering MCP tools not annotated read-only (off by default; requires --enable-mcp)"},
	{Key: "enable-datadog", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable Datadog tools: datadog_query_metrics, datadog_list_monitors (off by default)"},
	{Key: "datadog-url", Kind: KindString, Default: "https://api.datadoghq.com", Group: groupObservability, Desc: "Datadog API base URL"},
	{Key: "datadog-headers", Kind: KindString, Default: "", Group: groupObservability, Desc: "Comma-separated key=value headers for Datadog API authentication", Secret: true},
	{Key: "enable-newrelic", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable NewRelic tools: newrelic_nrql_query (off by default)"},
	{Key: "newrelic-url", Kind: KindString, Default: "https://api.newrelic.com/graphql", Group: groupObservability, Desc: "NewRelic GraphQL API URL"},
	{Key: "newrelic-headers", Kind: KindString, Default: "", Group: groupObservability, Desc: "Comma-separated key=value headers for NewRelic API authentication", Secret: true},
	{Key: "enable-cloudwatch", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS CloudWatch and DynamoDB diagnostic tools: cloudwatch_*, dynamodb_*; requires --region and AWS credentials (off by default)"},
	{Key: "enable-rds", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS RDS diagnostic tools: instance/cluster topology, events, pending maintenance, connection/IO/capacity metrics, plus Performance Insights (rds_pi_db_load, rds_pi_top_sql, rds_pi_sql_text), slow-query log, and enhanced OS metrics; requires --region and AWS credentials (off by default)"},
	{Key: "enable-sqs", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS SQS diagnostic tools: sqs_get_queue_depth, sqs_get_age_of_oldest_message, sqs_get_throughput_metrics, sqs_describe_dlq; requires --region and AWS credentials (off by default)"},
	{Key: "enable-ec2", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS EC2 diagnostics tools: ec2_describe_instance, ec2_get_instance_status, ec2_get_console_output, ec2_get_metrics, ec2_describe_spot_interruptions; requires --region and AWS credentials (off by default)"},
	{Key: "enable-elasticache", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS ElastiCache diagnostics tools: elasticache_describe_cluster, elasticache_get_evictions_metric, elasticache_get_replication_lag_metric, elasticache_get_capacity_metrics, elasticache_describe_events; requires --region and AWS credentials (off by default)"},
	{Key: "enable-ecs", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS ECS tools: ecs_describe_service, ecs_list_stopped_tasks, ecs_describe_task, ecs_describe_task_definition, ecs_get_service_metrics; requires --region and AWS credentials (off by default)"},
	{Key: "enable-opensearch", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS OpenSearch Service diagnostics tools: opensearch_describe_domain, opensearch_get_cluster_health, opensearch_get_capacity_metrics; requires --region and AWS credentials (off by default)"},
	{Key: "enable-msk", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS MSK diagnostics tools: msk_describe_cluster, msk_get_partition_lag_metric, msk_get_broker_metrics; requires --region and AWS credentials (off by default)"},
	{Key: "enable-lambda", Kind: KindBool, Default: false, Group: groupObservability, Desc: "Enable AWS Lambda diagnostics tools: lambda_get_function, lambda_get_invocation_metrics, lambda_describe_event_source_mappings, lambda_query_error_logs; requires --region and AWS credentials (off by default)"},
	{Key: "secrets-file", Kind: KindString, Default: "", Group: groupObservability, Desc: "Path to a 0600-restricted file containing KEY=VALUE secrets"},

	// Logging
	{Key: "json", Kind: KindBool, Default: false, Group: groupLogging, Desc: "Output final report as JSON"},
	{Key: "audit-file", Kind: KindString, Default: "", Group: groupLogging, Desc: "Optional JSONL audit file path (also written to stderr)"},
	{Key: "log-format", Kind: KindString, Default: "json", Group: groupLogging, Desc: "Log format: json or text"},
	{Key: "log-level", Kind: KindString, Default: "info", Group: groupLogging, Desc: "Log verbosity: debug, info, warn, error"},
	{Key: "log-file", Kind: KindString, Default: "", Group: groupLogging, Desc: "Duplicate stderr logs to this file"},
	{Key: "log-tool-bodies", Kind: KindBool, Default: false, Group: groupLogging, Desc: "Log raw tool arguments and results at debug level"},

	// OTel
	{Key: "otel-endpoint", Kind: KindString, Default: "", Group: groupOTel, Desc: "OTLP endpoint for traces and metrics (e.g. localhost:4317 for gRPC, localhost:4318 for HTTP)"},
	{Key: "otel-insecure", Kind: KindBool, Default: false, Group: groupOTel, Desc: "Disable TLS for the OTLP connection (for local/dev collectors)"},
	{Key: "otel-protocol", Kind: KindString, Default: "grpc", Group: groupOTel, Desc: `OTLP export protocol: "grpc" (default) or "http/protobuf"`},
	{Key: "otel-headers", Kind: KindString, Default: "", Group: groupOTel, Desc: "Comma-separated key=value headers sent with every OTLP request", Secret: true},
	{Key: "otel-sample-ratio", Kind: KindFloat, Default: 1.0, Group: groupOTel, Desc: "Fraction of traces to sample (0.0 = never, 1.0 = always; default 1.0)"},

	// Static Budget fields (placed at the end to match original Fields() order)
	{Key: "context-summarization-threshold", Kind: KindFloat, Default: 0.8, Group: groupBudget, Desc: "Threshold ratio of MaxContextTokens to trigger history summarisation"},
	{Key: "no-context-summarization", Kind: KindBool, Default: false, Group: groupBudget, Desc: "Disable dynamic conversation history summarisation"},
}

// Fields returns the canonical ordered list of configuration fields. Budget
// defaults are read from guard.DefaultBudget at call time so they stay in sync.
func Fields() []Field {
	def := guard.DefaultBudget()
	fields := make([]Field, 0, len(baseFields)+6)

	// Dynamically find the split point where the Budget group starts
	splitIdx := len(baseFields)
	for i, f := range baseFields {
		if f.Group == groupBudget {
			splitIdx = i
			break
		}
	}

	// Append non-Budget groups (Model through OTel)
	fields = append(fields, baseFields[:splitIdx]...)

	// Append dynamic Budget fields
	fields = append(
		fields,
		Field{Key: "max-iterations", Kind: KindInt, Default: def.MaxIterations, Group: groupBudget, Desc: "Max agent loop iterations (0 = unlimited)"},
		Field{Key: "max-tool-calls", Kind: KindInt, Default: def.MaxToolCalls, Group: groupBudget, Desc: "Max total tool calls (0 = unlimited)"},
		Field{Key: "max-repeated-calls", Kind: KindInt, Default: def.MaxRepeatedKey, Group: groupBudget, Desc: "Max repeated equivalent calls before breaker opens"},
		Field{Key: "max-duration", Kind: KindDuration, Default: def.MaxWallClock / time.Second * time.Second, Group: groupBudget, Desc: "Max wall-clock run duration"},
		Field{Key: "max-tool-bytes", Kind: KindInt, Default: def.MaxToolBytes, Group: groupBudget, Desc: "Max cumulative tool output bytes"},
		Field{Key: "max-context-tokens", Kind: KindInt, Default: def.MaxContextTokens, Group: groupBudget, Desc: "Max context tokens before summarisation"},
	)

	// Append static Budget fields (placed at the end)
	fields = append(fields, baseFields[splitIdx:]...)

	return fields
}
