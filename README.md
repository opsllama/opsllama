# sre-agent

An autonomous EKS/Kubernetes SRE diagnostic CLI powered by Ollama tool calling.
The agent uses only mapped Go tools — no shell commands, no `kubectl exec`, no arbitrary code execution.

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
    username: sre-agent
    groups:
      - sre-agent-readonly      # or sre-agent-recovery for rollout restart
```

### 5. Kubernetes RBAC

Apply the diagnostic ClusterRole and optionally the recovery Role.

**Diagnostic (read-only) — required for all runs:**

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: sre-agent-readonly
rules:
  - apiGroups: [""]
    resources: ["pods", "pods/log", "nodes", "namespaces", "events"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["apps"]
    resources: ["deployments", "daemonsets", "statefulsets", "replicasets"]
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
  name: sre-agent-readonly
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: sre-agent-readonly
subjects:
  - kind: Group
    name: sre-agent-readonly
    apiGroup: rbac.authorization.k8s.io
```

**Recovery (rollout restart) — optional, namespace-scoped:**

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: sre-agent-recovery
  namespace: <target-namespace>
rules:
  - apiGroups: ["apps"]
    resources: ["deployments", "daemonsets", "statefulsets"]
    verbs: ["patch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: sre-agent-recovery
  namespace: <target-namespace>
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: sre-agent-recovery
subjects:
  - kind: Group
    name: sre-agent-recovery
    apiGroup: rbac.authorization.k8s.io
```

Note: metrics require `metrics-server` or another `metrics.k8s.io` provider. If unavailable,
metric tools return a clear "unavailable" result and the agent continues with other evidence.

## Installation

```bash
go install github.com/thiago-gonzaga/sre-agent/cmd/sre-agent@latest
# or build from source:
git clone <repo> && cd sre-agent && go build -o sre-agent ./cmd/sre-agent
```

## Preflight checks

Run these before your first session to verify the required access is in place:

```bash
# 1. Ollama reachable and model available
ollama list | grep qwen3

# 2. AWS credentials and EKS access
aws sts get-caller-identity
aws eks list-clusters --region <region>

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
# Diagnose all workloads in a namespace
sre-agent "Are there any unhealthy pods or recent restarts in the payments namespace?" \
  --cluster my-cluster --region us-east-1 --namespace payments

# Diagnose a specific workload
sre-agent "Why is checkout-api crashing?" \
  --cluster my-cluster --region us-east-1 --namespace default --workload checkout-api

# Use a smaller model
sre-agent "Check for OOM kills in prod" \
  --cluster prod --region us-west-2 --model qwen3.6:27b

# JSON output for automation
sre-agent "Summarise the health of the monitoring namespace" \
  --cluster my-cluster --region eu-west-1 --namespace monitoring --json

# Write audit log to a file (also emitted to stderr)
sre-agent "Restart the api deployment if it is crashlooping" \
  --cluster my-cluster --region us-east-1 --namespace api \
  --enable-rollout-restart \
  --audit-file /var/log/sre-agent-audit.jsonl
```

## Configuration

All flags can be set via environment variables (prefix `SRE_AGENT_`, hyphens become underscores)
or via `~/.sre-agent.yaml` / `./sre-agent.yaml`.

Precedence: **CLI flag → env var → config file → compiled default**.

| Flag | Env | Default |
|------|-----|---------|
| `--model` | `SRE_AGENT_MODEL` | `qwen3.6:35b` |
| `--ollama-host` | `SRE_AGENT_OLLAMA_HOST` | `http://localhost:11434` |
| `--cluster` | `SRE_AGENT_CLUSTER` | — |
| `--region` | `SRE_AGENT_REGION` | — |
| `--profile` | `SRE_AGENT_PROFILE` | — |
| `--namespace` | `SRE_AGENT_NAMESPACE` | (all) |
| `--enable-rollout-restart` | `SRE_AGENT_ENABLE_ROLLOUT_RESTART` | `false` |
| `--max-iterations` | `SRE_AGENT_MAX_ITERATIONS` | `30` |
| `--max-tool-calls` | `SRE_AGENT_MAX_TOOL_CALLS` | `60` |
| `--max-duration` | `SRE_AGENT_MAX_DURATION` | `15m` |
| `--log-format` | `SRE_AGENT_LOG_FORMAT` | `json` |
| `--otel-endpoint` | `SRE_AGENT_OTEL_ENDPOINT` | — |

### Capability gates

`--enable-rollout-restart` — off by default. Opt in to register the
`k8s_rollout_restart` and `k8s_watch_rollout_status` tools and allow the
agent to trigger rolling restarts. Requires the recovery RBAC role described
above and should only be enabled when you have reviewed the RBAC and are
comfortable with the agent autonomously restarting workloads.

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
