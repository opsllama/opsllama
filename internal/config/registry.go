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

	"github.com/devops-thiago/opsllama/internal/guard"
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
}

// secretKeys are config keys whose values may carry credentials (auth headers)
// and must be redacted when the resolved config is displayed.
var secretKeys = map[string]bool{
	"datadog-headers":  true,
	"newrelic-headers": true,
	"otel-headers":     true,
	"proxy":            true,
}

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
	{"model", KindString, DefaultModel, groupModel, "Ollama model name"},
	{"ollama-host", KindString, "http://localhost:11434", groupModel, "Ollama server URL"},
	{"enable-thinking", KindBool, false, groupModel, "Enable thinking for all turns (default: off for tool turns, on for final)"},
	{"instructions", KindString, "", groupModel, "Path to an agent instruction file (default: auto-discover OLLAMA.md, CLAUDE.md, GEMINI.md, AGENTS.md, AGENT.md)"},

	// Inference
	{"num-ctx", KindInt, DefaultNumCtx, groupInference, "Context window size in tokens (0 = server default)"},
	{"temperature", KindFloat, DefaultTemperature, groupInference, "Sampling temperature 0.0-2.0 (lower = more deterministic)"},
	{"top-k", KindInt, DefaultTopK, groupInference, "Top-K sampling: tokens to consider per step (0 = disabled)"},
	{"top-p", KindFloat, DefaultTopP, groupInference, "Top-P nucleus sampling: cumulative probability cutoff"},
	{"repeat-penalty", KindFloat, DefaultRepeatPenalty, groupInference, "Penalty for repeated token sequences (1.0 = no penalty, 0 = server default)"},
	{"seed", KindInt, 0, groupInference, "Random seed for reproducible output (0 = random)"},

	// Target
	{"cluster", KindString, "", groupTarget, "EKS cluster name (comma-separated for multi-cluster)"},
	{"region", KindString, "", groupTarget, "AWS region"},
	{"profile", KindString, "", groupTarget, "AWS profile"},
	{"kubeconfig", KindString, "", groupTarget, "Path to kubeconfig file (default: ~/.kube/config); use instead of --cluster for non-EKS clusters"},
	{"context", KindString, "", groupTarget, "Kubeconfig context to use (default: current context)"},
	{"namespace", KindString, "", groupTarget, "Kubernetes namespace (empty = all)"},
	{"write-namespaces", KindString, "", groupTarget, "Comma-separated namespaces allowed for gated write tools (union with --namespace; empty with no --namespace refuses all writes)"},
	{"workload-kind", KindString, "", groupTarget, "Workload kind (Deployment, DaemonSet, StatefulSet)"},
	{"workload", KindString, "", groupTarget, "Workload name"},
	{"pod", KindString, "", groupTarget, "Pod name"},
	{"selector", KindString, "", groupTarget, "Label selector"},
	{"proxy", KindString, "", groupTarget, "HTTP/HTTPS/SOCKS5 proxy URL for all outbound connections; takes precedence over HTTPS_PROXY"},

	// Capabilities
	{"enable-rollout-restart", KindBool, false, groupCapabilities, "Enable the k8s_rollout_restart and k8s_watch_rollout_status tools (off by default)"},
	{"enable-rollout-undo", KindBool, false, groupCapabilities, "Enable the k8s_rollout_undo tool (off by default)"},
	{"enable-helm-rollback", KindBool, false, groupCapabilities, "Enable the helm_rollback tool (off by default)"},
	{"enable-helm-rollback-delete-stale", KindBool, false, groupCapabilities, "Delete resources absent from the target revision during helm_rollback; destructive, requires --enable-helm-rollback (off by default)"},
	{"enable-argocd", KindBool, false, groupCapabilities, "Enable argo_list_apps and argo_get_app tools (off by default)"},
	{"enable-flux", KindBool, false, groupCapabilities, "Enable flux_list_kustomizations and flux_list_helmreleases tools (off by default)"},
	{"enable-keda", KindBool, false, groupCapabilities, "Enable keda_list_scaledobjects, keda_list_scaledjobs, and keda_get_scaledobject tools (off by default)"},
	{"enable-karpenter", KindBool, false, groupCapabilities, "Enable karpenter_list_nodepools, karpenter_list_nodeclaims and karpenter_get_nodepool tools (off by default)"},

	// Observability
	{"enable-prometheus", KindBool, false, groupObservability, "Enable Prometheus tools (off by default)"},
	{"prometheus-url", KindString, "", groupObservability, "Prometheus base URL, e.g. http://prometheus.monitoring.svc:9090 (required with --enable-prometheus)"},
	{"enable-datadog", KindBool, false, groupObservability, "Enable Datadog tools: datadog_query_metrics, datadog_list_monitors (off by default)"},
	{"datadog-url", KindString, "https://api.datadoghq.com", groupObservability, "Datadog API base URL"},
	{"datadog-headers", KindString, "", groupObservability, "Comma-separated key=value headers for Datadog API authentication"},
	{"enable-newrelic", KindBool, false, groupObservability, "Enable NewRelic tools: newrelic_nrql_query (off by default)"},
	{"newrelic-url", KindString, "https://api.newrelic.com/graphql", groupObservability, "NewRelic GraphQL API URL"},
	{"newrelic-headers", KindString, "", groupObservability, "Comma-separated key=value headers for NewRelic API authentication"},
	{"enable-cloudwatch", KindBool, false, groupObservability, "Enable AWS CloudWatch and DynamoDB diagnostic tools: cloudwatch_*, dynamodb_*; requires --region and AWS credentials (off by default)"},
	{"enable-rds", KindBool, false, groupObservability, "Enable AWS RDS diagnostic tools: instance/cluster topology, events, pending maintenance, connection/IO/capacity metrics, plus Performance Insights (rds_pi_db_load, rds_pi_top_sql, rds_pi_sql_text), slow-query log, and enhanced OS metrics; requires --region and AWS credentials (off by default)"},
	{"enable-sqs", KindBool, false, groupObservability, "Enable AWS SQS diagnostic tools: sqs_get_queue_depth, sqs_get_age_of_oldest_message, sqs_get_throughput_metrics, sqs_describe_dlq; requires --region and AWS credentials (off by default)"},
	{"enable-ec2", KindBool, false, groupObservability, "Enable AWS EC2 diagnostics tools: ec2_describe_instance, ec2_get_instance_status, ec2_get_console_output, ec2_get_metrics, ec2_describe_spot_interruptions; requires --region and AWS credentials (off by default)"},
	{"enable-elasticache", KindBool, false, groupObservability, "Enable AWS ElastiCache diagnostics tools: elasticache_describe_cluster, elasticache_get_evictions_metric, elasticache_get_replication_lag_metric, elasticache_get_capacity_metrics, elasticache_describe_events; requires --region and AWS credentials (off by default)"},
	{"enable-ecs", KindBool, false, groupObservability, "Enable AWS ECS tools: ecs_describe_service, ecs_list_stopped_tasks, ecs_describe_task, ecs_describe_task_definition, ecs_get_service_metrics; requires --region and AWS credentials (off by default)"},
	{"enable-opensearch", KindBool, false, groupObservability, "Enable AWS OpenSearch Service diagnostics tools: opensearch_describe_domain, opensearch_get_cluster_health, opensearch_get_capacity_metrics; requires --region and AWS credentials (off by default)"},
	{"enable-msk", KindBool, false, groupObservability, "Enable AWS MSK diagnostics tools: msk_describe_cluster, msk_get_partition_lag_metric, msk_get_broker_metrics; requires --region and AWS credentials (off by default)"},
	{"enable-lambda", KindBool, false, groupObservability, "Enable AWS Lambda diagnostics tools: lambda_get_function, lambda_get_invocation_metrics, lambda_describe_event_source_mappings, lambda_query_error_logs; requires --region and AWS credentials (off by default)"},
	{"proxy", KindString, "", groupObservability, "Outbound HTTP/SOCKS proxy URL for OTLP and other outbound connections (http://, https://, or socks5://); takes precedence over HTTPS_PROXY"},
	{"secrets-file", KindString, "", groupObservability, "Path to a 0600-restricted file containing KEY=VALUE secrets"},

	// Logging
	{"json", KindBool, false, groupLogging, "Output final report as JSON"},
	{"audit-file", KindString, "", groupLogging, "Optional JSONL audit file path (also written to stderr)"},
	{"log-format", KindString, "json", groupLogging, "Log format: json or text"},
	{"log-level", KindString, "info", groupLogging, "Log verbosity: debug, info, warn, error"},
	{"log-file", KindString, "", groupLogging, "Duplicate stderr logs to this file"},
	{"log-tool-bodies", KindBool, false, groupLogging, "Log raw tool arguments and results at debug level"},

	// OTel
	{"otel-endpoint", KindString, "", groupOTel, "OTLP endpoint for traces and metrics (e.g. localhost:4317 for gRPC, localhost:4318 for HTTP)"},
	{"otel-insecure", KindBool, false, groupOTel, "Disable TLS for the OTLP connection (for local/dev collectors)"},
	{"otel-protocol", KindString, "grpc", groupOTel, `OTLP export protocol: "grpc" (default) or "http/protobuf"`},
	{"otel-headers", KindString, "", groupOTel, "Comma-separated key=value headers sent with every OTLP request"},
	{"otel-sample-ratio", KindFloat, 1.0, groupOTel, "Fraction of traces to sample (0.0 = never, 1.0 = always; default 1.0)"},

	// Static Budget fields (placed at the end to match original Fields() order)
	{"context-summarization-threshold", KindFloat, 0.8, groupBudget, "Threshold ratio of MaxContextTokens to trigger history summarisation"},
	{"no-context-summarization", KindBool, false, groupBudget, "Disable dynamic conversation history summarisation"},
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
		Field{"max-iterations", KindInt, def.MaxIterations, groupBudget, "Max agent loop iterations"},
		Field{"max-tool-calls", KindInt, def.MaxToolCalls, groupBudget, "Max total tool calls"},
		Field{"max-repeated-calls", KindInt, def.MaxRepeatedKey, groupBudget, "Max repeated equivalent calls before breaker opens"},
		Field{"max-duration", KindDuration, def.MaxWallClock / time.Second * time.Second, groupBudget, "Max wall-clock run duration"},
		Field{"max-tool-bytes", KindInt, def.MaxToolBytes, groupBudget, "Max cumulative tool output bytes"},
		Field{"max-context-tokens", KindInt, def.MaxContextTokens, groupBudget, "Max context tokens before summarisation"},
	)

	// Append static Budget fields (placed at the end)
	fields = append(fields, baseFields[splitIdx:]...)

	return fields
}
