# opsllama

An autonomous SRE diagnostic agent that runs locally hosted models via [Ollama](https://ollama.com).

The model can only act through a small, explicitly mapped set of typed Go tools — there is no shell, no `exec`, no kubeconfig exec plugins, and no free-form command, URL, or path field accepted from the model. This guard rail is the primary defence against destructive hallucinations: the agent physically cannot run a command, write a file, or call an API that has not been pre-approved as a Go tool with a closed JSON schema.

## Prerequisites

### 1. Ollama

Install Ollama and pull the default model:

```bash
# Install Ollama: https://ollama.com
ollama pull qwen3.6:35b   # default model (~24 GB at Q4_K_M)
# Smaller alternative if VRAM is limited (~17 GB):
ollama pull qwen3.6:27b
```

**Hardware:** `qwen3.6:35b` requires roughly **24 GB+** for quantized weights and needs
about **32 GB+ VRAM or unified-memory headroom** for the 256K context. Use `--model qwen3.6:27b`
or another tool-capable model if your hardware is more limited.

### 2. Go 1.26+

```bash
go version   # must be 1.26.x or later
```

### 3. AWS credentials

The agent uses the AWS SDK default credential chain (env vars, shared credentials, EC2 IMDS).
No credential is written to disk or logged.

Required IAM permissions:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "EKSDiscovery",
      "Effect": "Allow",
      "Action": ["eks:ListClusters", "eks:DescribeCluster"],
      "Resource": "*"
    }
  ]
}
```

When `--enable-cloudwatch` is set, the identity additionally needs read-only
CloudWatch and DynamoDB permissions:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "CloudWatchRead",
      "Effect": "Allow",
      "Action": [
        "cloudwatch:GetMetricData",
        "cloudwatch:DescribeAlarms",
        "logs:StartQuery",
        "logs:GetQueryResults",
        "logs:StopQuery"
      ],
      "Resource": "*"
    },
    {
      "Sid": "DynamoDBRead",
      "Effect": "Allow",
      "Action": [
        "dynamodb:DescribeTable",
        "dynamodb:DescribeTimeToLive"
      ],
      "Resource": "*"
    }
  ]
}
```

When `--enable-rds` is set, the identity additionally needs read-only RDS
permissions, plus Performance Insights and (for the slow-query log and enhanced
OS metrics tools) CloudWatch Logs permissions. The RDS metric tools read through
CloudWatch, so the identity also needs `cloudwatch:GetMetricData` (shown above) —
this is a permission requirement independent of whether `--enable-cloudwatch` is
set. Performance Insights and Enhanced Monitoring / log exports must be enabled
on the DB instance; the tools report clearly when they are not:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "RDSRead",
      "Effect": "Allow",
      "Action": [
        "rds:DescribeDBInstances",
        "rds:DescribeDBClusters",
        "rds:DescribeEvents",
        "rds:DescribePendingMaintenanceActions",
        "pi:GetResourceMetrics",
        "pi:DescribeDimensionKeys",
        "pi:GetDimensionKeyDetails",
        "logs:StartQuery",
        "logs:GetQueryResults",
        "logs:StopQuery"
      ],
      "Resource": "*"
    }
  ]
}
```

When `--enable-sqs` is set, the identity additionally needs read-only SQS
permissions. The SQS metric tools (age of oldest message, throughput) also read
from CloudWatch, so `cloudwatch:GetMetricData` is required as well (already
granted by the CloudWatch policy above when both are enabled):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "SQSDiagnostics",
      "Effect": "Allow",
      "Action": [
        "sqs:GetQueueAttributes",
        "sqs:GetQueueUrl",
        "sqs:ListDeadLetterSourceQueues",
        "cloudwatch:GetMetricData"
      ],
      "Resource": "*"
    }
  ]
}
```

The SQS tools are strictly read-only: they never call `ReceiveMessage`,
`SendMessage`, `DeleteMessage`, or any redrive operation, so they cannot read,
consume, or mutate queue contents.

When `--enable-elasticache` is set, the identity additionally needs read-only
ElastiCache permissions (metric reads use the CloudWatch permissions above):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "ElastiCacheRead",
      "Effect": "Allow",
      "Action": [
        "elasticache:DescribeCacheClusters",
        "elasticache:DescribeEvents"
      ],
      "Resource": "*"
    }
  ]
}
```

When `--enable-ec2` is set, the identity additionally needs read-only EC2
permissions. The EC2 metric tool also reads from CloudWatch, so
`cloudwatch:GetMetricData` is required as well (already granted by the CloudWatch
policy above when both are enabled):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "EC2Diagnostics",
      "Effect": "Allow",
      "Action": [
        "ec2:DescribeInstances",
        "ec2:DescribeInstanceStatus",
        "ec2:GetConsoleOutput",
        "ec2:DescribeSpotInstanceRequests",
        "cloudwatch:GetMetricData"
      ],
      "Resource": "*"
    }
  ]
}
```

The EC2 tools are strictly read-only: they never start, stop, reboot, terminate,
or launch instances, touch volumes, or run SSM commands. Console output is
scrubbed of secrets and hard-capped in size before it is returned.

When `--enable-ecs` is set, the identity additionally needs read-only ECS
permissions, plus CloudWatch permissions to retrieve service metrics. The SQS/ECS
metric tools read through CloudWatch, so the identity also needs `cloudwatch:GetMetricData`
(already granted by the CloudWatch policy above if enabled):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "ECSRead",
      "Effect": "Allow",
      "Action": [
        "ecs:DescribeServices",
        "ecs:ListServices",
        "ecs:ListTasks",
        "ecs:DescribeTasks",
        "ecs:DescribeTaskDefinition",
        "cloudwatch:GetMetricData"
      ],
      "Resource": "*"
    }
  ]
}
```

If using a role-based profile, the source identity also needs `sts:AssumeRole` on that role.

### 4. EKS identity mapping

The AWS principal must be mapped to a Kubernetes group bound to the RBAC below.

**EKS Access Entries (preferred):**

```bash
aws eks create-access-entry \
  --cluster-name <cluster> \
  --principal-arn arn:aws:iam::<account>:user/<user> \
  --type STANDARD

aws eks associate-access-policy \
  --cluster-name <cluster> \
  --principal-arn arn:aws:iam::<account>:user/<user> \
  --policy-arn arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy \
  --access-scope type=cluster
```

**Legacy aws-auth ConfigMap:**

```yaml
mapUsers:
  - userarn: arn:aws:iam::<account>:user/<user>
    username: opsllama
    groups:
      - opsllama-readonly      # required for all runs
      # - opsllama-recovery    # uncomment when using recovery tools (rollout-restart, rollout-undo)
```

### 5. Kubernetes RBAC

Apply the diagnostic ClusterRole and optionally the recovery Role.

**Diagnostic (read-only) — required for all runs:**

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: opsllama-readonly
rules:
  - apiGroups: [""]
    resources: ["pods", "pods/log", "nodes", "namespaces", "events", "services", "persistentvolumeclaims", "resourcequotas"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["apps"]
    resources: ["deployments", "daemonsets", "statefulsets", "replicasets"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["discovery.k8s.io"]
    resources: ["endpointslices"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["events.k8s.io"]
    resources: ["events"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["metrics.k8s.io"]
    resources: ["pods", "nodes"]
    verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: opsllama-readonly
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: opsllama-readonly
subjects:
  - kind: Group
    name: opsllama-readonly
    apiGroup: rbac.authorization.k8s.io
```

**Recovery (rollout restart / rollout undo) — optional, namespace-scoped:**

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: opsllama-recovery
  namespace: <target-namespace>
rules:
  - apiGroups: ["apps"]
    resources: ["deployments", "daemonsets", "statefulsets"]
    verbs: ["patch"]
  - apiGroups: ["apps"]
    resources: ["replicasets"]
    verbs: ["list"]
  - apiGroups: ["apps"]
    resources: ["controllerrevisions"]
    verbs: ["list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: opsllama-recovery
  namespace: <target-namespace>
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: opsllama-recovery
subjects:
  - kind: Group
    name: opsllama-recovery
    apiGroup: rbac.authorization.k8s.io
```

> **Note:** The recovery Role grants `patch` on workloads and `list` on ReplicaSets/ControllerRevisions.
> It does **not** grant `get` on workloads — that is provided by the `opsllama-readonly` ClusterRole.
> When using recovery tools (`--enable-rollout-restart`, `--enable-rollout-undo`), the identity must
> belong to **both** `opsllama-readonly` and `opsllama-recovery` groups.

Note: metrics require `metrics-server` or another `metrics.k8s.io` provider. If unavailable,
metric tools return a clear "unavailable" result and the agent continues with other evidence.

## Installation

```bash
go install github.com/devops-thiago/opsllama/cmd/opsllama@latest
# or build from source:
git clone https://github.com/devops-thiago/opsllama && cd opsllama && go build -o opsllama ./cmd/opsllama
```

## Preflight checks

Run these before your first session to verify the required access is in place:

```bash
# 1. Ollama reachable and model available
ollama list | grep qwen3

# 2a. AWS credentials and EKS access (EKS path)
aws sts get-caller-identity
aws eks list-clusters --region <region>

# 2b. kubeconfig access (non-EKS path)
kubectl cluster-info

# 3. Kubernetes RBAC (diagnostic)
kubectl auth can-i list pods --all-namespaces
kubectl auth can-i get pods/log -n <namespace>
kubectl auth can-i list events --all-namespaces

# 4. Optional: recovery RBAC
kubectl auth can-i patch deployments -n <namespace>

# 5. Optional: metrics
kubectl top nodes
```

## Usage

```bash
# --- EKS (resolves cluster via AWS SDK) ---

# Diagnose all workloads in a namespace
opsllama "Are there any unhealthy pods or recent restarts in the payments namespace?" \
  --cluster my-cluster --region us-east-1 --namespace payments

# Diagnose a specific workload
opsllama "Why is checkout-api crashing?" \
  --cluster my-cluster --region us-east-1 --namespace default --workload checkout-api

# Recovery: rolling restart if crashlooping (explicit opt-in required)
opsllama "Restart the api deployment if it is crashlooping" \
  --cluster my-cluster --region us-east-1 --namespace api \
  --enable-rollout-restart \
  --audit-file /var/log/opsllama-audit.jsonl

# --- Local kubeconfig (any cluster: kind, GKE, AKS, on-prem, ...) ---

opsllama "Check for OOM kills in the staging namespace" \
  --namespace staging

opsllama "What is wrong with the worker deployment?" \
  --kubeconfig ~/.kube/my-cluster.yaml --context prod-west --namespace default --workload worker

# --- Common options ---

# Use a smaller model
opsllama "Check for OOM kills in prod" \
  --cluster prod --region us-west-2 --model qwen3.6:27b

# JSON output for automation / CI
opsllama "Summarise the health of the monitoring namespace" \
  --cluster my-cluster --region eu-west-1 --namespace monitoring --json
```

## Configuration

All flags can be set via environment variables (prefix `OPSLLAMA_`, hyphens become underscores)
or via a config file.

Precedence: **CLI flag → env var → config file → compiled default**.

### Instruction file (`OLLAMA.md`)

opsllama looks for a project instruction file in the working directory at startup and injects its contents into the agent's system prompt — similar to how Claude Code reads `CLAUDE.md`. This lets a team commit shared, human-readable guidance (and optional config overrides) alongside their code.

Files are auto-discovered in this order; the **first one found wins**:

1. `OLLAMA.md`
2. `CLAUDE.md`
3. `GEMINI.md`
4. `AGENTS.md`
5. `AGENT.md`

Use `--instructions <path>` (`OPSLLAMA_INSTRUCTIONS`) to point at a specific file instead of auto-discovering. If no file is found, behaviour is unchanged.

The file is plain Markdown with an **optional YAML front-matter block** for config overrides:

```markdown
---
model: qwen3:30b-a3b
ollama-host: http://gpu-box.local:11434
max-iterations: 30
---

## Context
This cluster runs a multi-tenant SaaS platform. Prefer checking the `payments`
namespace first. Focus on OOMKilled pods and pending PVCs before networking.
```

The Markdown body (everything after the front-matter) is appended to the system prompt under a `## Project Instructions` heading. The instructions are injected once at startup and persist for every turn of the run.

**Front-matter precedence:** a key is applied only when the matching flag is **not** passed explicitly on the command line. An explicit CLI flag always overrides the file, but front-matter **does** take precedence over the same value supplied via an `OPSLLAMA_*` env var or `opsllama.yaml` (only explicit command-line flags are treated as higher priority). The effective order for keys present in an instruction file is therefore: **CLI flag → front-matter → env var → config file → compiled default**. Supported keys (matching the CLI flag names):

| Key | Maps to |
|-----|---------|
| `model` | `--model` |
| `ollama-host` | `--ollama-host` |
| `num-ctx` | `--num-ctx` |
| `temperature` | `--temperature` |
| `top-k` | `--top-k` |
| `top-p` | `--top-p` |
| `repeat-penalty` | `--repeat-penalty` |
| `max-iterations` | `--max-iterations` |
| `max-tool-calls` | `--max-tool-calls` |
| `max-repeated-calls` | `--max-repeated-calls` |
| `max-duration` | `--max-duration` (Go duration string, e.g. `20m`) |
| `max-tool-bytes` | `--max-tool-bytes` |
| `max-context-tokens` | `--max-context-tokens` |

Unknown front-matter keys are ignored.

### Config file

opsllama uses a Claude-Code-style JSON config file. Config files are discovered and
merged in the following order — **later files override earlier ones**, and env vars
and CLI flags override all files:

| # | Path | Scope | Notes |
|---|------|-------|-------|
| 1 | `~/opsllama.yaml` | user | legacy YAML (still read) |
| 2 | `~/.opsllama/config.json` | user | primary user config |
| 3 | `./opsllama.yaml` | project | legacy YAML (still read) |
| 4 | `./.opsllama/config.json` | project | per-project overrides |

Keys are the kebab-case flag names without the leading `--` (e.g. `ollama-host`,
`enable-prometheus`, `max-iterations`). Example `~/.opsllama/config.json`:

```json
{
  "model": "qwen3.6:35b",
  "ollama-host": "http://localhost:11434",
  "log-level": "info",
  "max-duration": "15m0s"
}
```

> Note: JSON has no comments, so per-key documentation lives in the flag tables
> below (each key is the corresponding `--flag` without the leading `--`); run
> `opsllama --help` for the one-line description of every key. `opsllama config
> show` prints the resolved key/value/source, not descriptions. The file is
> written with `0600` permissions because it may hold secret auth headers
> (`datadog-headers`, `newrelic-headers`, `otel-headers`), which `config show`
> redacts.

### `config` subcommands

| Command | Description |
|---------|-------------|
| `opsllama config init` | Write a default `~/.opsllama/config.json` with every supported key. Use `--force` to overwrite an existing file. |
| `opsllama config show` | Print the resolved configuration with the source of each value (`env` / `file` / `default`). Secret-bearing header values are redacted. Add `--json` for machine-readable output. (The per-run agent flags are not parsed by this subcommand, so values are not reported as coming from a flag here.) |
| `opsllama config path` | List candidate config files in precedence order and show which exist. Add `--json` for machine-readable output. |

### Model & connectivity

| Flag | Env | Default |
|------|-----|---------|
| `--model` | `OPSLLAMA_MODEL` | `qwen3.6:35b` |
| `--ollama-host` | `OPSLLAMA_OLLAMA_HOST` | `http://localhost:11434` |
| `--enable-thinking` | `OPSLLAMA_ENABLE_THINKING` | `false` |

#### `--enable-thinking` trade-offs

By default, `<think>` blocks are enabled only on the **final synthesis turn** and stripped from the message history for tool-driven turns. This keeps context usage low while still giving the model a reasoning pass when composing the report.

When `--enable-thinking` is set, thinking blocks are preserved on **every turn**. This improves multi-step reasoning quality with capable models but has a cost:

- **~2× context usage** — thinking tokens accumulate in the message history. Long investigations are more likely to hit `--max-context-tokens`.
- **Compatible models** — any Ollama model that exposes the `think` option (e.g. `qwen3.6:35b`, DeepSeek-R1 variants). Verify with `ollama show <model>`.

Use `--enable-thinking` when investigation depth matters more than context budget.

### Model inference parameters

| Flag | Env | Default | Description |
|------|-----|---------|-------------|
| `--num-ctx` | `OPSLLAMA_NUM_CTX` | `32768` | Context window in tokens (0 = server default) |
| `--temperature` | `OPSLLAMA_TEMPERATURE` | `0.4` | Sampling temperature (0.0 = greedy, higher = more creative) |
| `--top-k` | `OPSLLAMA_TOP_K` | `40` | Top-K tokens to consider per step (0 = disabled) |
| `--top-p` | `OPSLLAMA_TOP_P` | `0.9` | Nucleus sampling cutoff |
| `--repeat-penalty` | `OPSLLAMA_REPEAT_PENALTY` | `1.1` | Penalty for repeated token sequences (1.0 = no penalty, 0 = server default) |
| `--seed` | `OPSLLAMA_SEED` | `0` | Random seed for reproducible output (0 = random) |

#### `--num-ctx` and context budget

The default context size for most Ollama models is very small (2048–4096 tokens). A single `k8s_get_pod` tool result can consume 500+ tokens. With several pods and multiple tools each, the agent easily needs 15k–30k tokens of context. Without a sufficient `--num-ctx`, the model silently loses earlier context and produces lower quality reports.

The default of `32768` is a safe middle ground — large enough for typical SRE investigations, small enough for most hardware. Increase it with `--num-ctx 65536` or `--num-ctx 131072` if you have the VRAM and the model supports it.

**Note:** `--num-ctx` and `--max-context-tokens` are independent limits that operate at different layers. `--num-ctx` is the context window Ollama allocates per call — if the conversation grows beyond this the model silently drops older messages. `--max-context-tokens` is a cumulative run-level safety budget that ends the run with `budget_exhausted` once the total tokens consumed across all turns exceeds the limit; it does not correspond to a single call's window size.

### Target

| Flag | Env | Default |
|------|-----|---------|
| `--cluster` | `OPSLLAMA_CLUSTER` | — |
| `--region` | `OPSLLAMA_REGION` | — |
| `--profile` | `OPSLLAMA_PROFILE` | — |
| `--kubeconfig` | `OPSLLAMA_KUBECONFIG` | `~/.kube/config` |
| `--context` | `OPSLLAMA_CONTEXT` | current context |
| `--namespace` | `OPSLLAMA_NAMESPACE` | (all) |
| `--workload-kind` | `OPSLLAMA_WORKLOAD_KIND` | — |
| `--workload` | `OPSLLAMA_WORKLOAD` | — |
| `--pod` | `OPSLLAMA_POD` | — |
| `--selector` | `OPSLLAMA_SELECTOR` | — |

`--cluster` and `--kubeconfig`/`--context` are mutually exclusive. Use `--cluster` for EKS and `--kubeconfig` for any other cluster accessible via a kubeconfig file.

**Multi-cluster:** `--cluster` accepts a comma-separated list (e.g. `--cluster prod-east,prod-west`). The first entry is the primary target; the agent can route individual tool calls to any of the named clusters, so a single run can correlate findings across several EKS clusters. The first cluster is used wherever a tool does not specify one explicitly.

### Capability gates

All gates are **off by default**. Each one registers an additional set of tools
(see [Available tools](#available-tools)); the integration gates also require the
matching endpoint flag.

| Flag | Env | Default | Registers |
|------|-----|---------|-----------|
| `--enable-rollout-restart` | `OPSLLAMA_ENABLE_ROLLOUT_RESTART` | `false` | `k8s_rollout_restart`, `k8s_watch_rollout_status`, `k8s_poll_operation` |
| `--enable-rollout-undo` | `OPSLLAMA_ENABLE_ROLLOUT_UNDO` | `false` | `k8s_rollout_undo` |
| `--enable-helm-rollback` | `OPSLLAMA_ENABLE_HELM_ROLLBACK` | `false` | `helm_rollback` |
| `--enable-helm-rollback-delete-stale` | `OPSLLAMA_ENABLE_HELM_ROLLBACK_DELETE_STALE` | `false` | (modifies `helm_rollback`; requires `--enable-helm-rollback`) |
| `--enable-argocd` | `OPSLLAMA_ENABLE_ARGOCD` | `false` | `argo_list_apps`, `argo_get_app` |
| `--enable-flux` | `OPSLLAMA_ENABLE_FLUX` | `false` | `flux_list_kustomizations`, `flux_list_helmreleases` |
| `--enable-keda` | `OPSLLAMA_ENABLE_KEDA` | `false` | KEDA ScaledObject/ScaledJob tools |
| `--enable-karpenter` | `OPSLLAMA_ENABLE_KARPENTER` | `false` | Karpenter NodePool/NodeClaim tools |
| `--enable-prometheus` | `OPSLLAMA_ENABLE_PROMETHEUS` | `false` | 7 Prometheus tools (requires `--prometheus-url`) |
| `--enable-datadog` | `OPSLLAMA_ENABLE_DATADOG` | `false` | Datadog tools (requires `--datadog-url`) |
| `--enable-newrelic` | `OPSLLAMA_ENABLE_NEWRELIC` | `false` | NewRelic tool (requires `--newrelic-url`) |
| `--enable-cloudwatch` | `OPSLLAMA_ENABLE_CLOUDWATCH` | `false` | AWS CloudWatch and DynamoDB diagnostic tools: `cloudwatch_*` and `dynamodb_*` (requires `--region` + AWS credentials) |
| `--enable-rds` | `OPSLLAMA_ENABLE_RDS` | `false` | AWS RDS diagnostic tools: topology/events/maintenance/metrics (`rds_describe_instance`, `rds_describe_cluster`, `rds_describe_events`, `rds_describe_pending_maintenance`, `rds_get_connections_metric`, `rds_get_io_metrics`, `rds_get_capacity_metrics`) plus Performance Insights (`rds_pi_db_load`, `rds_pi_top_sql`, `rds_pi_sql_text`), slow-query log (`rds_query_slow_log`), and enhanced OS metrics (`rds_enhanced_os_metrics`) (requires `--region` + AWS credentials) |
| `--enable-sqs` | `OPSLLAMA_ENABLE_SQS` | `false` | AWS SQS diagnostic tools: `sqs_get_queue_depth`, `sqs_get_age_of_oldest_message`, `sqs_get_throughput_metrics`, `sqs_describe_dlq` (requires `--region` + AWS credentials) |
| `--enable-elasticache` | `OPSLLAMA_ENABLE_ELASTICACHE` | `false` | AWS ElastiCache diagnostics tools: `elasticache_describe_cluster`, `elasticache_get_evictions_metric`, `elasticache_get_replication_lag_metric`, `elasticache_get_capacity_metrics`, `elasticache_describe_events` (requires `--region` + AWS credentials) |
| `--enable-ec2` | `OPSLLAMA_ENABLE_EC2` | `false` | AWS EC2 diagnostics tools: `ec2_describe_instance`, `ec2_get_instance_status`, `ec2_get_console_output`, `ec2_get_metrics`, `ec2_describe_spot_interruptions` (requires `--region` + AWS credentials) |
| `--enable-ecs` | `OPSLLAMA_ENABLE_ECS` | `false` | AWS ECS diagnostic tools: `ecs_describe_service`, `ecs_list_stopped_tasks`, `ecs_describe_task`, `ecs_describe_task_definition`, `ecs_get_service_metrics` (requires `--region` + AWS credentials) |


`--enable-cloudwatch` — opt in to register the read-only AWS CloudWatch and DynamoDB diagnostic tools.
The CloudWatch tools are bounded: metric reads default to the last hour (hard-capped at 7
days, ≤1440 datapoints), Logs Insights queries are result-capped and scrubbed
before return, and every call routes through a single shared CloudWatch circuit
breaker. The DynamoDB tools expose table schema details (via a dedicated breaker) and retrieve metrics via internal CloudWatch queries. Requires `--region` and AWS credentials; works on both the EKS
(`--cluster`) and kubeconfig paths. See the AWS credentials / IAM permissions section above.

`--enable-rds` — opt in to register the read-only AWS RDS / Aurora diagnostic
tools. The four `rds_describe_*` tools read the RDS control plane (instance and
cluster topology, recent events, pending maintenance) through a shared RDS
circuit breaker. The three metric tools (`rds_get_connections_metric`,
`rds_get_io_metrics`, `rds_get_capacity_metrics`) read `AWS/RDS` CloudWatch
metrics through the shared CloudWatch breaker, with the same bounded windows as
`--enable-cloudwatch` (last hour by default, hard-capped at 7 days, ≤1440
datapoints). The same flag also enables the Performance Insights root-cause
tools: `rds_pi_db_load`, `rds_pi_top_sql`, and `rds_pi_sql_text` read the PI API
(DB load as Average Active Sessions, top SQL / wait events by load, and full SQL
statement text) through a dedicated PI circuit breaker, while
`rds_query_slow_log` and `rds_enhanced_os_metrics` query the instance's exported
slow-query log and Enhanced Monitoring OS metrics via CloudWatch Logs. These are
bounded the same way (windows default to the last hour, hard-capped at 7 days to
match PI retention; results capped) and all SQL text / log lines are scrubbed
before return. Each resolves the DB instance identifier to its PI resource ID —
using the cluster-scoped log group for Aurora — and reports clearly when
Performance Insights, Enhanced Monitoring, or log exports are disabled on the
instance rather than guessing. Requires `--region` and AWS credentials; works on
both the EKS (`--cluster`) and kubeconfig paths. See the AWS credentials / IAM
permissions section above for the explicit read-only actions required
(`rds:DescribeDBInstances`, `rds:DescribeDBClusters`, `rds:DescribeEvents`,
`rds:DescribePendingMaintenanceActions`, `pi:GetResourceMetrics`,
`pi:DescribeDimensionKeys`, `pi:GetDimensionKeyDetails`, the `logs:StartQuery` /
`logs:GetQueryResults` / `logs:StopQuery` trio, and `cloudwatch:GetMetricData`).

`--enable-sqs` — opt in to register the read-only AWS SQS diagnostic tools:
`sqs_get_queue_depth` (visible / in-flight / delayed message counts via
`GetQueueAttributes`), `sqs_get_age_of_oldest_message` and
`sqs_get_throughput_metrics` (CloudWatch metrics over the `AWS/SQS` namespace,
bounded to the last hour by default and hard-capped at 7 days), and
`sqs_describe_dlq` (dead-letter configuration, depth, and redrive source
queues — flags messages accumulating in a DLQ). Identify a queue by `queue_url`
or `queue_name`. The tools never receive, send, delete, or redrive messages;
SQS control-plane calls route through a shared SQS circuit breaker and metric
reads through the shared CloudWatch breaker. Requires `--region` and AWS
credentials; works on both the EKS (`--cluster`) and kubeconfig paths. See the
AWS credentials / IAM permissions section above.

`--enable-elasticache` — opt in to register the read-only AWS ElastiCache
(Redis + Memcached) diagnostics tools: cluster/node status, evictions (memory
pressure), Redis replica lag, capacity metrics (CPU, memory, connections, swap),
and recent events (failovers, node replacements, scaling). Metric tools default
to the last hour (hard-capped at 7 days) and route through the shared CloudWatch
circuit breaker; control-plane calls use a dedicated ElastiCache breaker. All
output is scrubbed before return. Requires `--region` and AWS credentials; works
on both the EKS (`--cluster`) and kubeconfig paths. See the AWS credentials / IAM
permissions section above (ElastiCache needs both the CloudWatch and ElastiCache
read policies).

`--enable-ec2` — opt in to register the read-only AWS EC2 instance diagnostics
tools: instance state and placement (`ec2_describe_instance`), the three status
checks plus scheduled maintenance events (`ec2_get_instance_status`), bounded
last-boot console output for kernel panics / OOM / cloud-init failures
(`ec2_get_console_output`), host metrics — CPU, network, status-check failures —
(`ec2_get_metrics`), and spot interruption / rebalance signals
(`ec2_describe_spot_interruptions`). Useful when a Kubernetes node, ECS EC2 host,
or standalone instance is impaired at the infrastructure layer. Metric reads
default to the last hour (hard-capped at 7 days) and route through the shared
CloudWatch circuit breaker; control-plane calls use a dedicated EC2 breaker.
There is no exec, stop/start/reboot/terminate, volume, or SSM operation; console
output is scrubbed and hard-capped before return. Requires `--region` and AWS
credentials; works on both the EKS (`--cluster`) and kubeconfig paths. See the
AWS credentials / IAM permissions section above (EC2 needs both the CloudWatch
and EC2 read policies).

`--enable-ecs` — opt in to register the read-only AWS ECS diagnostic tools: `ecs_describe_service` (desired/running/pending counts, deployments, events), `ecs_list_stopped_tasks` (recently stopped task ARNs/reasons), `ecs_describe_task` (container exit codes, health, category mapping), `ecs_describe_task_definition` (cpu/memory, log configuration), and `ecs_get_service_metrics` (CPU/memory utilization and running/pending task count metrics via CloudWatch). Requires `--region` and AWS credentials; works on both the EKS (`--cluster`) and kubeconfig paths. See the AWS credentials / IAM permissions section above for the explicit read-only actions required.

`--enable-rollout-restart` — opt in to register the `k8s_rollout_restart`,
`k8s_watch_rollout_status`, and `k8s_poll_operation` tools and allow the
agent to trigger rolling restarts. Requires the recovery RBAC role described
above and should only be enabled when you have reviewed the RBAC and are
comfortable with the agent autonomously restarting workloads.

`--enable-rollout-undo` — opt in to register the
`k8s_rollout_undo` tool and allow the agent to roll back a Deployment,
DaemonSet, or StatefulSet to a previous revision. Requires the recovery
RBAC role described above (including `list` on `replicasets` and
`list` on `controllerrevisions`). Only enable after confirming the current
rollout is degraded.

`--enable-helm-rollback` — opt in to register the `helm_rollback` tool, which
rolls a Helm release back to a previous or specific revision. Only enable after
confirming the current release is degraded.

`--enable-helm-rollback-delete-stale` — extends `helm_rollback` with true Helm
rollback semantics: in addition to re-applying the target revision's resources,
it **deletes** resources that exist in the current revision but are absent from
the target revision (matched by Group+Kind + namespace + name — apiVersion is
intentionally excluded so a chart upgrading an API version across releases does
not misclassify the same resource as stale). This is
destructive and off by default; it requires `--enable-helm-rollback`. Without it,
rollback only re-applies the target manifest and leaves newer resources in place.

The remaining gates register **read-only** integrations: Argo CD and Flux
(GitOps reconciliation status), KEDA (autoscaler health), Karpenter (node
provisioning), and the Prometheus / Datadog / NewRelic observability tools. The
observability integrations require an endpoint flag (and optional auth headers),
configured under [Integration endpoints](#integration-endpoints) below.

### Integration endpoints

Supplied alongside the matching `--enable-*` gate. Header flags hold secrets and
are redacted by `config show`.

| Flag | Env | Default | Description |
|------|-----|---------|-------------|
| `--prometheus-url` | `OPSLLAMA_PROMETHEUS_URL` | — | Prometheus base URL, e.g. `http://prometheus.monitoring.svc:9090` (required with `--enable-prometheus`) |
| `--datadog-url` | `OPSLLAMA_DATADOG_URL` | — | Datadog API base URL (required with `--enable-datadog`) |
| `--datadog-headers` | `OPSLLAMA_DATADOG_HEADERS` | — | Comma-separated `key=value` auth headers (e.g. `DD-API-KEY=…,DD-APPLICATION-KEY=…`) |
| `--newrelic-url` | `OPSLLAMA_NEWRELIC_URL` | — | NewRelic GraphQL endpoint (required with `--enable-newrelic`) |
| `--newrelic-headers` | `OPSLLAMA_NEWRELIC_HEADERS` | — | Comma-separated `key=value` auth headers (e.g. `API-Key=…`) |

### Output

| Flag | Env | Default |
|------|-----|---------|
| `--json` | `OPSLLAMA_JSON` | `false` |
| `--audit-file` | `OPSLLAMA_AUDIT_FILE` | — |
| `--log-format` | `OPSLLAMA_LOG_FORMAT` | `json` |
| `--log-level` | `OPSLLAMA_LOG_LEVEL` | `info` |
| `--log-file` | `OPSLLAMA_LOG_FILE` | — |
| `--log-tool-bodies` | `OPSLLAMA_LOG_TOOL_BODIES` | `false` |

### Run budgets

All budgets default to safe values for an interactive run. Override only when you have a
specific need (e.g. `--max-duration 30m` for very large namespaces).

| Flag | Env | Default |
|------|-----|---------|
| `--max-iterations` | `OPSLLAMA_MAX_ITERATIONS` | `30` |
| `--max-tool-calls` | `OPSLLAMA_MAX_TOOL_CALLS` | `60` |
| `--max-repeated-calls` | `OPSLLAMA_MAX_REPEATED_CALLS` | `3` |
| `--max-duration` | `OPSLLAMA_MAX_DURATION` | `15m` |
| `--max-tool-bytes` | `OPSLLAMA_MAX_TOOL_BYTES` | `524288` (512 KB) |
| `--max-context-tokens` | `OPSLLAMA_MAX_CONTEXT_TOKENS` | `180000` |

### Observability

| Flag | Env | Default | Description |
|------|-----|---------|-------------|
| `--otel-endpoint` | `OPSLLAMA_OTEL_ENDPOINT` | — | OTLP endpoint (e.g. `localhost:4317` for gRPC, `localhost:4318` for HTTP) |
| `--otel-insecure` | `OPSLLAMA_OTEL_INSECURE` | `false` | Disable TLS for the OTLP connection |
| `--otel-protocol` | `OPSLLAMA_OTEL_PROTOCOL` | `grpc` | OTLP wire protocol: `grpc` or `http/protobuf` |
| `--otel-headers` | `OPSLLAMA_OTEL_HEADERS` | — | Comma-separated `key=value` headers sent with every OTLP request (e.g. vendor API keys) |
| `--otel-sample-ratio` | `OPSLLAMA_OTEL_SAMPLE_RATIO` | `1.0` | Fraction of traces to sample (`0.0` = never, `1.0` = always) |

Telemetry is **off by default**. Set `--otel-endpoint` to enable traces and metrics. A local
OpenTelemetry Collector, Grafana Alloy, or any OTLP-compatible backend works.

Use `--otel-protocol grpc` (default, port 4317) or `--otel-protocol http/protobuf` (port 4318)
depending on your collector's configured receiver. Pass `--otel-insecure` for local/dev
collectors that do not require TLS.

Pass `--otel-headers` to authenticate with hosted OTLP backends:

```bash
opsllama "why is checkout-api down?" \
  --otel-endpoint api.honeycomb.io:443 \
  --otel-headers "x-honeycomb-team=YOUR_API_KEY,x-honeycomb-dataset=opsllama"
```

The OTel trace and metric providers are initialised at startup and flushed on exit.

## Available tools

All tools below are registered at startup. Recovery tools are **off by default** and require an explicit opt-in flag.

### EKS

| Tool | Description |
|------|-------------|
| `eks_list_clusters` | List all EKS cluster names visible in the resolved AWS account and region |
| `eks_describe_cluster` | Describe an EKS cluster (status, version, endpoint, OIDC, logging config) |

### Kubernetes — diagnostics (always on)

| Tool | Description |
|------|-------------|
| `k8s_cluster_overview` | High-level cluster (or namespace) health summary: aggregate status counts plus names of degraded nodes, workloads, and pods, and warning event counts |
| `k8s_list_unhealthy_pods` | List pods not in Running/Succeeded: CrashLoopBackOff, ImagePullBackOff, Pending, Failed, OOMKilled, etc. |
| `k8s_list_restarted_pods` | List pods with high restart counts, with last exit reason and owner |
| `k8s_list_failing_workloads` | List Deployments, StatefulSets, and DaemonSets not at desired replica count or carrying a failed condition |
| `k8s_get_pod` | Fetch full pod spec and status |
| `k8s_get_pod_logs` | Fetch bounded container logs (supports `previous`, `tail_lines`, `since_seconds`) |
| `k8s_get_pod_events` | Get Kubernetes events for a specific pod |
| `k8s_list_warning_events` | List all Warning-severity events in a namespace |
| `k8s_get_pod_restart_evidence` | Correlate restart count, exit code, log snippet, and events for a pod |
| `k8s_get_workload_status` | Replica and rollout status for a Deployment, DaemonSet, or StatefulSet |
| `k8s_top_nodes` | CPU and memory usage for all nodes (requires `metrics-server`) |
| `k8s_top_pods` | CPU and memory usage for pods in a namespace (requires `metrics-server`) |
| `k8s_list_nodes` | List all cluster nodes with conditions (Ready, MemoryPressure, DiskPressure, PIDPressure, NetworkUnavailable), allocatable vs capacity, taints, and kubelet version |
| `k8s_describe_node` | Get full detail for a single node: all conditions, capacity, allocatable resources, taints, OS image, architecture, kernel version, and kubelet version |
| `k8s_get_node_events` | Get Warning-type Kubernetes events for a specific node |
| `k8s_get_resource_quotas` | List ResourceQuotas in a namespace (or all namespaces): hard limits and current usage for CPU, memory, pods, and other quota-controlled resources |
| `k8s_list_pending_pvcs` | List PersistentVolumeClaims in Pending or Lost phase — pods stuck waiting for storage to be provisioned or attached |
| `k8s_check_endpoints` | Check service endpoint health: without a service name, lists services with zero ready endpoints (traffic blackholes); with one, returns ready/not-ready address detail |

### Helm — inspection (read-only, always on)

| Tool | Description |
|------|-------------|
| `helm_list_releases` | List Helm releases in a namespace (name, chart, version, status, last deployed) |
| `helm_get_values` | Return the user-supplied values for a release |
| `helm_get_manifest` | Return the rendered manifests for a release |
| `helm_release_history` | Return the revision history for a Helm release |

### Kubernetes — recovery (opt-in via `--enable-rollout-restart`)

| Tool | Description |
|------|-------------|
| `k8s_rollout_restart` | Trigger a rolling restart by patching the `restartedAt` annotation. Non-destructive. |
| `k8s_watch_rollout_status` | Poll rollout progress until complete or timed out |
| `k8s_poll_operation` | Poll an async operation started by a previous tool call; returns the final result when done, or `next_poll_after` while still running |

### Kubernetes — rollback (opt-in via `--enable-rollout-undo`)

| Tool | Description |
|------|-------------|
| `k8s_rollout_undo` | Roll back a Deployment, DaemonSet, or StatefulSet to a previous or specific revision. |

### Helm — rollback (opt-in via `--enable-helm-rollback`)

| Tool | Description |
|------|-------------|
| `helm_rollback` | Roll back a Helm release to a previous or specific revision. Use only after confirming the current release is degraded. With `--enable-helm-rollback-delete-stale`, also deletes resources absent from the target revision (true rollback semantics). |

### Argo CD (opt-in via `--enable-argocd`)

| Tool | Description |
|------|-------------|
| `argo_list_apps` | List Argo CD applications and their sync/health status |
| `argo_get_app` | Get detailed sync status, resource health, and recent sync history for an application |

### Flux (opt-in via `--enable-flux`)

| Tool | Description |
|------|-------------|
| `flux_list_kustomizations` | List Flux Kustomization resources and their ready/suspended status |
| `flux_list_helmreleases` | List Flux HelmRelease resources and their ready/suspended status |

### KEDA (opt-in via `--enable-keda`)

| Tool | Description |
|------|-------------|
| `keda_list_scaledobjects` | List KEDA ScaledObjects and their conditions, replica counts, and scaling status |
| `keda_list_scaledjobs` | List KEDA ScaledJobs and their conditions and last active time |
| `keda_get_scaledobject` | Get full detail for a ScaledObject: triggers, replica bounds, conditions, and fallback config |

### Karpenter (opt-in via `--enable-karpenter`)

| Tool | Description |
|------|-------------|
| `karpenter_list_nodepools` | List NodePools with scheduling constraints, resource limits, and ready status |
| `karpenter_list_nodeclaims` | List NodeClaims with phase, bound node name, and failure conditions (filterable by NodePool) |
| `karpenter_get_nodepool` | Get full detail for a single NodePool: disruption budgets, expiry TTL, weight, limits, and conditions |

### Prometheus (opt-in via `--enable-prometheus`, requires `--prometheus-url`)

Discovery-first workflow: use `prometheus_list_metrics` → `prometheus_get_label_names` → `prometheus_get_label_values` before writing PromQL.

| Tool | Description |
|------|-------------|
| `prometheus_list_metrics` | Discover metric names with type (counter/gauge/histogram/summary) and help text |
| `prometheus_get_label_names` | Discover which label names are attached to a metric |
| `prometheus_get_label_values` | Fetch the values a label takes on a given metric |
| `prometheus_list_alerts` | List active alerts (firing and pending), optionally filtered by severity or state |
| `prometheus_list_rules` | List alerting and recording rules currently loaded |
| `prometheus_query` | Execute a PromQL instant query |
| `prometheus_query_range` | Execute a PromQL range query (range capped at 1 hour, step ≥ 30s) |

### Datadog (opt-in via `--enable-datadog`, requires `--datadog-url`)

| Tool | Description |
|------|-------------|
| `datadog_query_metrics` | Query timeseries metrics from Datadog API v1 (RFC3339 start/end). Read-only. |
| `datadog_list_monitors` | List currently triggered monitors (Alert, Warn, or No Data), optionally filtered by tags or scope |

### NewRelic (opt-in via `--enable-newrelic`, requires `--newrelic-url`)

| Tool | Description |
|------|-------------|
| `newrelic_nrql_query` | Execute a read-only NRQL query against the NewRelic GraphQL API |

### AWS CloudWatch (opt-in via `--enable-cloudwatch`, requires `--region` + AWS credentials)

| Tool | Description |
|------|-------------|
| `cloudwatch_get_metric` | Read a bounded CloudWatch metric timeseries via GetMetricData (range defaults to 1h, capped at 7d / 1440 datapoints). Read-only. |
| `cloudwatch_describe_alarms` | List current metric alarm states (OK / ALARM / INSUFFICIENT_DATA) with reason and last state change. Read-only. |
| `cloudwatch_logs_query` | Run a bounded CloudWatch Logs Insights query over one or more log groups; results are capped and scrubbed. Read-only. |

### DynamoDB (opt-in via `--enable-cloudwatch`)

| Tool | Description |
|------|-------------|
| `dynamodb_describe_table` | Describe a DynamoDB table's status, key schema, GSIs (+ status, capacity mode, provisioned throughput), billing mode, provisioned capacity, and TTL status. Read-only. |
| `dynamodb_get_throttle_metrics` | Retrieve DynamoDB timeseries throttle metrics (ReadThrottleEvents, WriteThrottleEvents, ThrottledRequests) for a table. |
| `dynamodb_get_capacity_metrics` | Retrieve DynamoDB timeseries capacity metrics (Consumed/Provisioned capacity units, SystemErrors) for a table. |
| `dynamodb_get_latency_metrics` | Retrieve DynamoDB timeseries latency metrics (SuccessfulRequestLatency p50/p95/p99) grouped by operation. |

### AWS RDS (opt-in via `--enable-rds`, requires `--region` + AWS credentials)

| Tool | Description |
|------|-------------|
| `rds_describe_instance` | Describe a DB instance: status, engine and version, instance class, storage, Multi-AZ, parameter groups, endpoint. Read-only. |
| `rds_describe_cluster` | Describe an Aurora / RDS cluster topology: status, engine mode, writer/reader members with promotion tiers, endpoints. Read-only. |
| `rds_describe_events` | List recent RDS events for an instance or cluster (default last 24h, max 14d): failovers, restarts, storage and config changes. Read-only. |
| `rds_describe_pending_maintenance` | List pending maintenance actions with auto/forced apply dates and opt-in status. Read-only. |
| `rds_get_connections_metric` | Read the `DatabaseConnections` timeseries for an instance via CloudWatch. Read-only. |
| `rds_get_io_metrics` | Read instance IO metrics (`ReadIOPS`, `WriteIOPS`, `ReadLatency`, `WriteLatency`, `DiskQueueDepth`) via CloudWatch. Read-only. |
| `rds_get_capacity_metrics` | Read instance capacity metrics (`CPUUtilization`, `FreeableMemory`, `FreeStorageSpace`, `ReplicaLag`) via CloudWatch. Read-only. |
| `rds_pi_db_load` | Read Performance Insights DB load (Average Active Sessions) over a bounded window, optionally decomposed by sql / wait_event / user / host. Read-only. |
| `rds_pi_top_sql` | List the top-N Performance Insights dimension keys by DB load (tokenized SQL by default, or wait_event / user / host). Read-only. |
| `rds_pi_sql_text` | Retrieve the full SQL statement text for a Performance Insights SQL ID. Read-only. |
| `rds_query_slow_log` | Run a bounded CloudWatch Logs Insights query over the instance's exported slow-query / error log; degrades clearly when log exports are off. Read-only. |
| `rds_enhanced_os_metrics` | Read OS-level CPU / memory / swap / per-process metrics from the Enhanced Monitoring `RDSOSMetrics` log group; degrades clearly when it is off. Read-only. |

### AWS EC2 (opt-in via `--enable-ec2`, requires `--region` + AWS credentials)

| Tool | Description |
|------|-------------|
| `ec2_describe_instance` | Describe an instance: state, instance type, AZ, launch time, AMI, lifecycle (spot/on-demand), and tags. Read-only. |
| `ec2_get_instance_status` | Get the three status checks (System, Instance, Attached-EBS reachability) plus scheduled maintenance events. Read-only. |
| `ec2_get_console_output` | Get the latest console/system log (kernel panics, OOM, fs corruption, cloud-init failures); scrubbed and hard-capped. Read-only. |
| `ec2_get_metrics` | Read host metrics (`CPUUtilization`, `NetworkIn`, `NetworkOut`, `StatusCheckFailed_System`, `StatusCheckFailed_Instance`) via CloudWatch. Read-only. |
| `ec2_describe_spot_interruptions` | Inspect the spot request behind an instance for interruption / rebalance-recommendation signals. Read-only. |

### AWS ECS (opt-in via `--enable-ecs`, requires `--region` + AWS credentials)

| Tool | Description |
|------|-------------|
| `ecs_describe_service` | Describe desired/running/pending counts, active deployment status, and service events. Read-only. |
| `ecs_list_stopped_tasks` | List recently stopped tasks in the cluster, optionally filtered by service. Read-only. |
| `ecs_describe_task` | Describe tasks in detail: container status/exit codes and SRE category mapping. Read-only. |
| `ecs_describe_task_definition` | Describe task CPU/memory allocations, container images, and log configurations. Read-only. |
| `ecs_get_service_metrics` | Retrieve service CPU/memory utilization and ContainerInsights task counts via CloudWatch. Read-only. |

### Internal

| Tool | Description |
|------|-------------|
| `target_preflight` | Verify that the requested namespace/workload/pod exists before starting the investigation |
| `final_report` | Structured JSON report the model calls to terminate the session |

---

## Output statuses

| Status | Meaning |
|--------|---------|
| `resolved` | Issue found and a safe mapped action was taken successfully |
| `findings_only` | Issue found but no mapped safe action can fix it |
| `no_findings` | No supported failure pattern detected in the inspected scope |
| `inconclusive` | Partial evidence exists but key data is missing or expired |
| `blocked` | Permissions, target ambiguity, or unavailable APIs stopped progress |
| `budget_exhausted` | A run budget limit was reached |
| `action_not_supported` | The model identified an action outside the mapped tool surface |

`no_findings` does **not** mean the application is healthy — it means no evidence of
known failure patterns was found within the inspected scope and time window.

## Async operations

Long-running tools (e.g. `k8s_watch_rollout_status`) return immediately with an
`operation_id` and a `next_poll_after` hint instead of blocking. The agent calls
`k8s_poll_operation` with that `operation_id` after the suggested delay, and
keeps polling until the operation reports a terminal result. This keeps the
agent loop responsive and within its iteration budget while a rollout converges
in the background. The polling tool is registered together with the recovery
tools under `--enable-rollout-restart`.

## Known limitations

- Kubernetes events expire; restarts older than the event TTL may show no events.
- Previous container logs are only available for the most recent terminated instance.
- Metrics require metrics-server. If unavailable, metric tools return a clear unavailable result.
- RBAC `Forbidden` responses map to `blocked` or `inconclusive` — the agent will not guess.
- Diagnostic logs are scrubbed for secrets/tokens before being sent to the model or written to audit.
- kubeconfig `exec` plugins, `auth-provider` entries, and unknown `proxy-url` values are rejected.
- Out-of-scope actions (scale, delete pod, image patch, config patch, HPA, cordon, drain) are
  explicitly not implemented. The agent will say so rather than hallucinate a capability.

## Development

### Prerequisites

```bash
go version   # 1.26+ required
```

### Build & test

```bash
# Build
go build -o opsllama ./cmd/opsllama

# Run all checks (fmt, vet, test, lint, govulncheck)
bash scripts/check.sh

# Run tests only
go test ./...

# Run tests with race detector (agent/guard/audit)
go test -race ./internal/agent/... ./internal/guard/... ./internal/audit/...

# Run formatter
go fmt ./...

# Run vet
go vet ./...
```

### Integration tests (kind)

A `kind`-based suite in `internal/integration/` exercises the agent's tools
against a **real** Kubernetes API server via client-go (no AWS/EKS required).
It is **skipped by default** and only runs when explicitly enabled.

The test harness itself contains no `os/exec`/shell-outs — it talks to the
cluster purely through client-go and applies `deploy/scenarios/*` via
server-side apply. Cluster lifecycle is handled by a helper script:

```bash
# Requires `kind`, `kubectl`, and a running Docker daemon on PATH.
eval "$(scripts/integration-cluster.sh up)"   # create cluster, set KUBECONFIG
INTEGRATION=1 go test ./internal/integration/... -timeout 30m
scripts/integration-cluster.sh down           # tear the cluster down
```

If `KUBECONFIG` already points at a reachable cluster you can skip the helper
and just run the `go test` line.

What it covers:

- Each scenario under `deploy/scenarios/` (crashloop, ImagePullBackOff,
  init-fail, OOMKilled, pending) has a corresponding test case asserting the
  expected unhealthy state and supporting evidence (events, logs).
- RBAC-denied service accounts return `OutcomeBlocked`.
- The metrics path degrades gracefully when metrics-server is not installed.

Useful environment variables:

- `KUBECONFIG` — the cluster the harness connects to (set by the helper script).
- `OPSLLAMA_KIND_CLUSTER` — override the kind cluster name
  (default `opsllama-integration`).
- `OPSLLAMA_KEEP_FIXTURES=1` — keep the `sre-demo` fixture namespace after the
  run for debugging instead of deleting it.
- `OPSLLAMA_KEEP_CLUSTER=1` — when running `scripts/integration-cluster.sh down`,
  preserve the kind cluster (only the temporary kubeconfig is removed) so you can
  inspect it before tearing it down manually.

This suite is **not** part of the standard CI run. It executes only via the
manually-triggered **Integration (kind)** GitHub Actions workflow
(`workflow_dispatch`), never on push or merge to `main`.

### Adding a new tool

1. Create `internal/tools/<provider>/<tool>.go` implementing the `tools.Tool` interface.
   New providers (e.g. `internal/tools/sqs/`, `internal/tools/rds/`) follow the same layout as `k8s` and `eks`.
2. Add a circuit breaker entry in `internal/guard/breakers.go`
3. Add the SDK client interface to `tools.Deps` and wire up in `internal/clients/`
4. Register the tool in `internal/cli/root.go` (`buildToolRegistry`)
5. Write unit tests using fake clients covering: invalid args, not found, permission denied,
   transient error, breaker open, truncation, and happy path
6. Update the system prompt in `internal/prompt/prompt.go` if needed
7. Add the tool to the **Available tools** table in this README

**Safety constraint**: all tools must use typed Go SDK clients. No `os/exec`, no shell, no
exec plugins, no free-form command/script/URL/path fields accepted from the model.
The CI `forbidigo` and grep gates enforce this automatically.

## Contributing

Contributions are welcome. Please open an issue before starting significant work so the approach
can be discussed. All PRs must pass `bash scripts/check.sh` (or `pwsh scripts/check.ps1` on
Windows) and maintain test coverage above 80% on agent/tools/guard packages.

To run the checks automatically before every `git push`, activate the included hook once after cloning:

```bash
git config core.hooksPath .githooks
```

The [no-exec safety constraint](#adding-a-new-tool) is non-negotiable — any PR that introduces
`os/exec`, shell invocation, kubeconfig exec plugins, or a free-form command/URL/path field
accepted from the model will be rejected.

## License

Apache 2.0 — see [LICENSE](LICENSE).
