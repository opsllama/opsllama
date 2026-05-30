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

### Capability gates

| Flag | Env | Default |
|------|-----|---------|
| `--enable-rollout-restart` | `OPSLLAMA_ENABLE_ROLLOUT_RESTART` | `false` |
| `--enable-rollout-undo` | `OPSLLAMA_ENABLE_ROLLOUT_UNDO` | `false` |

`--enable-rollout-restart` — off by default. Opt in to register the
`k8s_rollout_restart` and `k8s_watch_rollout_status` tools and allow the
agent to trigger rolling restarts. Requires the recovery RBAC role described
above and should only be enabled when you have reviewed the RBAC and are
comfortable with the agent autonomously restarting workloads.

`--enable-rollout-undo` — off by default. Opt in to register the
`k8s_rollout_undo` tool and allow the agent to roll back a Deployment,
DaemonSet, or StatefulSet to a previous revision. Requires the recovery
RBAC role described above (including `list` on `replicasets` and
`list` on `controllerrevisions`). Only enable after confirming the current
rollout is degraded.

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
| `k8s_list_unhealthy_pods` | List pods not in Running/Succeeded: CrashLoopBackOff, ImagePullBackOff, Pending, Failed, OOMKilled, etc. |
| `k8s_list_restarted_pods` | List pods with high restart counts, with last exit reason and owner |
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

### Kubernetes — recovery (opt-in via `--enable-rollout-restart`)

| Tool | Description |
|------|-------------|
| `k8s_rollout_restart` | Trigger a rolling restart by patching the `restartedAt` annotation. Non-destructive. |
| `k8s_watch_rollout_status` | Poll rollout progress until complete or timed out |

### Kubernetes — rollback (opt-in via `--enable-rollout-undo`)

| Tool | Description |
|------|-------------|
| `k8s_rollout_undo` | Roll back a Deployment, DaemonSet, or StatefulSet to a previous or specific revision. |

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

The [no-exec safety constraint](#adding-a-new-tool) is non-negotiable — any PR that introduces
`os/exec`, shell invocation, kubeconfig exec plugins, or a free-form command/URL/path field
accepted from the model will be rejected.

## License

Apache 2.0 — see [LICENSE](LICENSE).
