# CLI parameters reference

Every CLI flag with its environment variable, type and default, grouped by area.

## Model

| Flag | Environment variable | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--backend` | `OPSLLAMA_BACKEND` | string | `ollama` | LLM backend runtime: `ollama`, `vllm`, or `llamacpp` |
| `--llm-host` | `OPSLLAMA_LLM_HOST` | string | `""` | LLM server base URL (defaults: `vllm` → `http://localhost:8000`, `llamacpp` → `http://localhost:8080`, `ollama` → `--ollama-host` / `OLLAMA_HOST` / `http://localhost:11434`). Cannot be combined with an explicit `--ollama-host` when `--backend ollama`. |
| `--llm-api-key` | `OPSLLAMA_LLM_API_KEY` | string | `""` | Optional Bearer token for vLLM and llama.cpp server authentication; the Ollama backend does not send it (prefer `--secrets-file` with `LLM_API_KEY=...` or `OPSLLAMA_LLM_API_KEY`) (secret) |
| `--model` | `OPSLLAMA_MODEL` | string | `qwen3.8:27b` | Model name served by the configured backend (must support tool calling) |
| `--ollama-host` | `OPSLLAMA_OLLAMA_HOST` | string | `http://localhost:11434` | Ollama server URL; remote hosts outside localhost emit a warning. Cannot be used with `--backend vllm` or `--backend llamacpp` (use `--llm-host` instead). |
| `--enable-thinking` | `OPSLLAMA_ENABLE_THINKING` | bool | `false` | Enable thinking for all turns (default: off on tool turns, on for final report) |
| `--instructions` | `OPSLLAMA_INSTRUCTIONS` | string | `""` | Path to agent instruction file (auto-discovers `OLLAMA.md`, `CLAUDE.md`, `GEMINI.md`, `AGENTS.md`, `AGENT.md`) |
| `--skills-dir` | `OPSLLAMA_SKILLS_DIR` | string | `""` | Comma-separated directories containing `<name>/SKILL.md` runbooks (auto-discovers `.opsllama/skills` and `~/.config/opsllama/skills`) |
| `--prewarm` | `OPSLLAMA_PREWARM` | bool | `false` | Pre-warm the Ollama model during startup to hide first-turn latency |

## Inference

| Flag | Environment variable | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--num-ctx` | `OPSLLAMA_NUM_CTX` | int | `131072` | Context window size in tokens. On Ollama it sets the loaded context (0 = server default). On vLLM and llama.cpp it does not resize the server; match the server context (`--max-model-len`, `-c`) |
| `--num-predict` | `OPSLLAMA_NUM_PREDICT` | int | `8192` | Maximum tokens generated per turn; sent as `max_tokens` on vLLM and llama.cpp (0 = server default) |
| `--temperature` | `OPSLLAMA_TEMPERATURE` | float | `0.4` | Sampling temperature from 0.0 to 2.0 (lower is more deterministic) |
| `--top-k` | `OPSLLAMA_TOP_K` | int | `40` | Top-K tokens to consider per decoding step (0 = disabled) |
| `--top-p` | `OPSLLAMA_TOP_P` | float | `0.9` | Top-P nucleus sampling probability cutoff |
| `--repeat-penalty` | `OPSLLAMA_REPEAT_PENALTY` | float | `1.1` | Penalty for repeated token sequences (1.0 = no penalty, 0 = server default); not sent by the vLLM backend |
| `--seed` | `OPSLLAMA_SEED` | int | `0` | Random seed for reproducible outputs (0 = random) |

## Target

| Flag | Environment variable | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--cluster` | `OPSLLAMA_CLUSTER` | string | `""` | EKS cluster name (comma-separated for multi-cluster checks) |
| `--region` | `OPSLLAMA_REGION` | string | `""` | AWS region |
| `--profile` | `OPSLLAMA_PROFILE` | string | `""` | AWS CLI/SDK profile name |
| `--kubeconfig` | `OPSLLAMA_KUBECONFIG` | string | `""` | Path to kubeconfig file (default: `~/.kube/config`) for non-EKS clusters |
| `--context` | `OPSLLAMA_CONTEXT` | string | `""` | Kubeconfig context name (default: current context) |
| `--namespace` | `OPSLLAMA_NAMESPACE` | string | `""` | Target Kubernetes namespace (empty queries all namespaces) |
| `--write-namespaces` | `OPSLLAMA_WRITE_NAMESPACES` | string | `""` | Comma-separated namespaces allowed for gated write tools (union with `--namespace`) |
| `--workload-kind` | `OPSLLAMA_WORKLOAD_KIND` | string | `""` | Target workload kind (Deployment, DaemonSet, StatefulSet) |
| `--workload` | `OPSLLAMA_WORKLOAD` | string | `""` | Target workload name |
| `--pod` | `OPSLLAMA_POD` | string | `""` | Target pod name |
| `--selector` | `OPSLLAMA_SELECTOR` | string | `""` | Kubernetes label selector filter |
| `--proxy` | `OPSLLAMA_PROXY` | string | `""` | HTTP/HTTPS/SOCKS5 proxy URL for outbound tool/HTTP calls (overrides HTTPS_PROXY) (secret) |

## Capabilities

| Flag | Environment variable | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--enable-rollout-restart` | `OPSLLAMA_ENABLE_ROLLOUT_RESTART` | bool | `false` | Enable `k8s_rollout_restart` and `k8s_watch_rollout_status` tools |
| `--enable-rollout-undo` | `OPSLLAMA_ENABLE_ROLLOUT_UNDO` | bool | `false` | Enable `k8s_rollout_undo` tool |
| `--enable-helm-rollback` | `OPSLLAMA_ENABLE_HELM_ROLLBACK` | bool | `false` | Enable `helm_rollback` tool |
| `--enable-helm-rollback-delete-stale` | `OPSLLAMA_ENABLE_HELM_ROLLBACK_DELETE_STALE` | bool | `false` | Allow `helm_rollback` to delete resources absent in the target revision (requires `--enable-helm-rollback`) |
| `--enable-argocd` | `OPSLLAMA_ENABLE_ARGOCD` | bool | `false` | Enable `argo_list_apps` and `argo_get_app` tools |
| `--enable-flux` | `OPSLLAMA_ENABLE_FLUX` | bool | `false` | Enable `flux_list_kustomizations` and `flux_list_helmreleases` tools |
| `--enable-keda` | `OPSLLAMA_ENABLE_KEDA` | bool | `false` | Enable KEDA ScaledObject and ScaledJob tools |
| `--enable-karpenter` | `OPSLLAMA_ENABLE_KARPENTER` | bool | `false` | Enable Karpenter NodePool and NodeClaim tools |

## Observability

| Flag | Environment variable | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--enable-prometheus` | `OPSLLAMA_ENABLE_PROMETHEUS` | bool | `false` | Enable Prometheus tools (requires `--prometheus-url`) |
| `--prometheus-url` | `OPSLLAMA_PROMETHEUS_URL` | string | `""` | Prometheus or Mimir base URL (for example http://prometheus.monitoring.svc:9090) |
| `--prometheus-headers` | `OPSLLAMA_PROMETHEUS_HEADERS` | string | `""` | Comma-separated key=value HTTP headers for Prometheus auth (secret) |
| `--enable-mcp` | `OPSLLAMA_ENABLE_MCP` | bool | `false` | Enable external MCP servers defined in `--mcp-config` |
| `--mcp-config` | `OPSLLAMA_MCP_CONFIG` | string | `""` | Path to MCP servers JSON/YAML config (auto-discovers `.opsllama/mcp.json` and `~/.config/opsllama/mcp.json`) |
| `--mcp-allow-mutating` | `OPSLLAMA_MCP_ALLOW_MUTATING` | bool | `false` | Allow MCP tools without readOnlyHint: true (requires `--enable-mcp`) |
| `--enable-datadog` | `OPSLLAMA_ENABLE_DATADOG` | bool | `false` | Enable Datadog metrics and monitor tools |
| `--datadog-url` | `OPSLLAMA_DATADOG_URL` | string | `https://api.datadoghq.com` | Datadog API base URL |
| `--datadog-headers` | `OPSLLAMA_DATADOG_HEADERS` | string | `""` | Comma-separated key=value HTTP headers for Datadog auth (secret) |
| `--enable-newrelic` | `OPSLLAMA_ENABLE_NEWRELIC` | bool | `false` | Enable NewRelic NRQL query tool |
| `--newrelic-url` | `OPSLLAMA_NEWRELIC_URL` | string | `https://api.newrelic.com/graphql` | NewRelic GraphQL API URL |
| `--newrelic-headers` | `OPSLLAMA_NEWRELIC_HEADERS` | string | `""` | Comma-separated key=value HTTP headers for NewRelic auth (secret) |
| `--enable-cloudwatch` | `OPSLLAMA_ENABLE_CLOUDWATCH` | bool | `false` | Enable AWS CloudWatch, DynamoDB, and ELBv2 diagnostic tools (requires `--region` and AWS credentials) |
| `--enable-rds` | `OPSLLAMA_ENABLE_RDS` | bool | `false` | Enable AWS RDS/Aurora topology, CloudWatch metrics, Performance Insights, and slow-log tools |
| `--enable-sqs` | `OPSLLAMA_ENABLE_SQS` | bool | `false` | Enable AWS SQS queue depth, age, throughput, and DLQ tools |
| `--enable-ec2` | `OPSLLAMA_ENABLE_EC2` | bool | `false` | Enable AWS EC2 instance status, console output, metrics, and spot interruption tools |
| `--enable-elasticache` | `OPSLLAMA_ENABLE_ELASTICACHE` | bool | `false` | Enable AWS ElastiCache cluster, events, eviction, and replication lag tools |
| `--enable-ecs` | `OPSLLAMA_ENABLE_ECS` | bool | `false` | Enable AWS ECS service, task, task definition, and service metric tools |
| `--enable-opensearch` | `OPSLLAMA_ENABLE_OPENSEARCH` | bool | `false` | Enable AWS OpenSearch domain, cluster health, and capacity metric tools |
| `--enable-msk` | `OPSLLAMA_ENABLE_MSK` | bool | `false` | Enable AWS MSK Kafka topology, broker, and partition lag tools |
| `--enable-lambda` | `OPSLLAMA_ENABLE_LAMBDA` | bool | `false` | Enable AWS Lambda config, invocation metrics, event source mappings, and error logs |
| `--secrets-file` | `OPSLLAMA_SECRETS_FILE` | string | `""` | Path to 0600-permissioned KEY=VALUE env file holding API header secrets |

## Logging

| Flag | Environment variable | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--json` | `OPSLLAMA_JSON` | bool | `false` | Print the final report as raw JSON on stdout |
| `--audit-file` | `OPSLLAMA_AUDIT_FILE` | string | `""` | Write JSONL audit events to this file in addition to stderr |
| `--log-format` | `OPSLLAMA_LOG_FORMAT` | string | `json` | Structured log format: json or text |
| `--log-level` | `OPSLLAMA_LOG_LEVEL` | string | `info` | Log verbosity: debug, info, warn, or error |
| `--log-file` | `OPSLLAMA_LOG_FILE` | string | `""` | Duplicate stderr logs to this file path |
| `--log-tool-bodies` | `OPSLLAMA_LOG_TOOL_BODIES` | bool | `false` | Include raw tool arguments and outputs in debug logs |

## OTel

| Flag | Environment variable | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--otel-endpoint` | `OPSLLAMA_OTEL_ENDPOINT` | string | `""` | OTLP collector endpoint (for example localhost:4317 for gRPC or localhost:4318 for HTTP) |
| `--otel-insecure` | `OPSLLAMA_OTEL_INSECURE` | bool | `false` | Disable TLS for the OTLP exporter (local/dev collectors) |
| `--otel-protocol` | `OPSLLAMA_OTEL_PROTOCOL` | string | `grpc` | OTLP export protocol: grpc or http/protobuf |
| `--otel-headers` | `OPSLLAMA_OTEL_HEADERS` | string | `""` | Comma-separated key=value headers sent on OTLP requests (secret) |
| `--otel-sample-ratio` | `OPSLLAMA_OTEL_SAMPLE_RATIO` | float | `1.0` | Fraction of traces to sample from 0.0 (none) to 1.0 (all) |

## Budget

| Flag | Environment variable | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--max-iterations` | `OPSLLAMA_MAX_ITERATIONS` | int | `0 (unlimited)` | Max agent turns before stopping (0 allows unlimited turns while loop/duration guards stay active) |
| `--max-tool-calls` | `OPSLLAMA_MAX_TOOL_CALLS` | int | `0 (unlimited)` | Max total tool invocations per run (0 allows unlimited calls while breakers/byte caps stay active) |
| `--max-repeated-calls` | `OPSLLAMA_MAX_REPEATED_CALLS` | int | `3` | Repeated identical tool+arg calls allowed before opening the loop circuit breaker |
| `--max-duration` | `OPSLLAMA_MAX_DURATION` | duration | `15m0s` | Max wall-clock runtime budget per run (always bounded unless explicitly raised) |
| `--max-tool-bytes` | `OPSLLAMA_MAX_TOOL_BYTES` | int | `524288` | Max cumulative tool output bytes retained across a run (512 KiB) |
| `--max-context-tokens` | `OPSLLAMA_MAX_CONTEXT_TOKENS` | int | `131072` | Context token threshold tracked for automatic history summarization |
| `--context-summarization-threshold` | `OPSLLAMA_CONTEXT_SUMMARIZATION_THRESHOLD` | float | `0.8` | Fraction of max-context-tokens that triggers history compression |
| `--no-context-summarization` | `OPSLLAMA_NO_CONTEXT_SUMMARIZATION` | bool | `false` | Disable automatic conversation history summarization |
