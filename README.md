# opsllama

[![CI](https://github.com/devops-thiago/opsllama/actions/workflows/ci.yml/badge.svg)](https://github.com/devops-thiago/opsllama/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/devops-thiago/opsllama)](https://goreportcard.com/report/github.com/devops-thiago/opsllama)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)

**opsllama** is an autonomous SRE CLI agent powered by Ollama. It correlates Kubernetes cluster state, AWS infrastructure metrics, and logs to diagnose production issues. By design, opsllama has **no generic shell or execution capabilities**; it operates exclusively via a typed set of allow-listed tool schemas. Any recovery actions (like restarts or rollbacks) are strictly opt-in and disabled by default, requiring explicit authorization via capability gate flags.

Unlike simple LLM wrappers, opsllama:
1.  **Observes:** Scans workloads, nodes, events, metrics, and logs across EKS and standard K8s.
2.  **Analyzes:** Uses localized intelligence to identify failing components and root causes.
3.  **Acts:** Can trigger rolling restarts or rollbacks when explicitly authorized.
4.  **Audits:** Records every observation and action for compliance and review.

---

## Quick start

```bash
# 1. Install the CLI binary
go install github.com/devops-thiago/opsllama/cmd/opsllama@latest

# 2. Install Ollama (https://ollama.com) and pull a supported model
ollama pull qwen3.6:35b

# 3. Run a diagnostic task
opsllama "Why are pods in the 'payments' namespace failing?" --cluster prod-east --region us-east-1
```

---

## Installation

### Homebrew (macOS)

```bash
brew install --cask devops-thiago/tap/opsllama
```

> **Linux users:** Homebrew Casks require macOS. Use the `.deb`/`.rpm` packages
> or prebuilt tar.gz archives below, or install via `go install`.

### Linux packages (deb / rpm)

Download the `.deb` or `.rpm` for your architecture from the
[latest release](https://github.com/devops-thiago/opsllama/releases/latest).

```bash
# Debian / Ubuntu
sudo dpkg -i opsllama_*_linux_amd64.deb

# RHEL / Fedora
sudo rpm -i opsllama_*_linux_amd64.rpm
```

### Prebuilt binaries

Download a binary for your platform from the
[latest release](https://github.com/devops-thiago/opsllama/releases/latest).
Archives are published for linux and macOS (amd64/arm64) and Windows (amd64),
along with `.deb`/`.rpm` packages for Linux and a `checksums.txt` for verification.

```bash
# Verify the version of an installed binary
opsllama --version
```

### From source

```bash
go install github.com/devops-thiago/opsllama/cmd/opsllama@latest
# or build from source:
git clone https://github.com/devops-thiago/opsllama && cd opsllama && go build -o opsllama ./cmd/opsllama

---

## Container image

Multi-arch (`linux/amd64`, `linux/arm64`) images are published to GitHub
Container Registry on every release tag. Docker Hub is additionally published
when `DOCKERHUB_USERNAME`/`DOCKERHUB_TOKEN` repository secrets are configured.
The `:edge` tag (ghcr.io only) tracks the latest `main` commit.

```bash
# GitHub Container Registry
docker pull ghcr.io/devops-thiago/opsllama:latest

# Docker Hub
docker pull docker.io/devopsthiago/opsllama:latest
```

The image is a distroless build that runs as a non-root user (uid `65532`).

### Verifying supply-chain provenance

Every **released** image — the `:vX.Y.Z`, `:vX.Y`, `:latest` and `:edge` tags —
is keyless-signed with [cosign](https://github.com/sigstore/cosign)
(GitHub OIDC, no stored keys) and ships an SPDX SBOM attestation per platform —
one for `linux/amd64` and one for `linux/arm64`, since a single document
generated from the multi-arch index would only describe the runner's own
architecture. On `ghcr.io`, signing and attestation both complete against the
build digest before any public tag is promoted, so a `ghcr.io` release tag never
points at an unsigned image.

> The pipeline also pushes an intermediate `:sha-<commit>` tag before the
> vulnerability gate runs. Those staging tags are **not** signed or attested, and
> one is left behind when a build fails the gate. They are never promoted to a
> release tag and nothing references them, but they remain pullable, so treat
> only the tags listed above as released artifacts. `cosign verify` fails on a
> staging tag by design.

Docker Hub cannot work that way — an image must
exist in the registry before it can be signed there — so the immutable
`vX.Y.Z` tag is copied first and signed immediately after; the floating tags
(`latest`, `vX.Y`) are created only once the signature and attestations are in
place. A run that fails between the copy and the signature therefore leaves
`docker.io/devopsthiago/opsllama:vX.Y.Z` published but unsigned until the job is
re-run. Tagged releases
on `ghcr.io/devops-thiago/opsllama` additionally carry [SLSA Build L3](https://slsa.dev/)
provenance — the `:edge` tag and the Docker Hub mirror do not, so
`verify-attestation --type slsaprovenance` only applies to `ghcr.io` release tags.

```sh
# Verify the cosign signature
cosign verify ghcr.io/devops-thiago/opsllama:vX.Y.Z \
  --certificate-identity-regexp 'https://github.com/devops-thiago/opsllama/.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# Verify the SBOM attestation
cosign verify-attestation ghcr.io/devops-thiago/opsllama:vX.Y.Z \
  --type spdxjson \
  --certificate-identity-regexp 'https://github.com/devops-thiago/opsllama/.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# Verify the SLSA provenance (ghcr.io release tags only)
cosign verify-attestation ghcr.io/devops-thiago/opsllama:vX.Y.Z \
  --type slsaprovenance \
  --certificate-identity-regexp 'https://github.com/slsa-framework/slsa-github-generator/.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

---

## In-cluster deployment (Helm)

To run opsllama inside a cluster so it can self-assess with minimal operator
intervention, use the Helm chart in [`charts/opsllama`](charts/opsllama).
It installs the controller Deployment, the diagnostic ClusterRole, an optional
namespace-scoped recovery Role, and a ServiceAccount with configurable workload
identity (IRSA, EKS Pod Identity, static Secret, or none):

```bash
helm install opsllama ./charts/opsllama \
  --namespace opsllama --create-namespace
```

See the [chart README](charts/opsllama/README.md) for every value and real
examples.

---
## Air-gapped deployment

opsllama talks to a **local Ollama server** by default (`http://localhost:11434`). The Ollama client needs no internet at runtime, but models must be present on disk before you run. Use a build machine with outbound access to run `ollama pull` (contacts `registry.ollama.ai`). On the air-gapped target, install the Ollama binary separately (internal package repo, copied installer, or USB) and import the transferred models.

For offline or restricted networks (VPN-only AWS, private VPC without an internet gateway):

1. **Pre-pull** models on a build machine with internet (or VPN) access.
2. **Transfer** the Ollama models directory (`~/.ollama/models`) via `scp`, USB, or internal storage.
3. **Disable** SaaS integrations (`--enable-datadog`, `--enable-newrelic`) unless you have a proxy path to them (via `--proxy` or `HTTPS_PROXY`).
4. Use **`--otel-protocol http/protobuf`** (not gRPC) when exporting OTLP through an HTTP forward proxy; set **`--proxy`** (or `HTTPS_PROXY`) so OTLP HTTP traffic routes correctly.

Automate packaging with:

```bash
./scripts/bootstrap-airgap.sh qwen3.6:35b ./models-export
```

Full guidance — both VPN and inside-AWS scenarios, tool flags, proxy configuration, and a validation checklist — is in **[docs/airgap.md](docs/airgap.md)**.

---

## Configuration

### 1. Model & Ollama
By default, opsllama connects to `http://localhost:11434` and uses `qwen3.6:35b`.

| Flag | Env | Default |
|------|-----|---------|
| `--model` | `OPSLLAMA_MODEL` | `qwen3.6:35b` |
| `--ollama-host` | `OPSLLAMA_OLLAMA_HOST` | `http://localhost:11434` |

### 2. Kubernetes access
opsllama needs a standard kubeconfig or EKS credentials.

| Flag | Env | Default |
|------|-----|---------|
| `--cluster` | `OPSLLAMA_CLUSTER` | — (required for EKS) |
| `--kubeconfig` | `OPSLLAMA_KUBECONFIG` | `~/.kube/config` |
| `--context` | `OPSLLAMA_CONTEXT` | current context |
| `--namespace` | `OPSLLAMA_NAMESPACE` | (all) |
| `--write-namespaces` | `OPSLLAMA_WRITE_NAMESPACES` | — (comma-separated; union with `--namespace`; required for gated write tools when `--namespace` is unset) |
| `--proxy` | `OPSLLAMA_PROXY` | — (HTTP/HTTPS/SOCKS5 URL for outbound HTTP — tools, AWS SDK, OTLP HTTP; **not** the Ollama client, K8s API, or OTLP gRPC; takes precedence over `HTTPS_PROXY`) |

### 3. AWS Credentials (for EKS/metrics/logs)
Required when using `--cluster` or enabling AWS-specific tools (CloudWatch, RDS, SQS, EC2, ECS, DynamoDB).

| Flag | Env | Default |
|------|-----|---------|
| `--region` | `OPSLLAMA_REGION` | — |
| `--profile` | `OPSLLAMA_PROFILE` | `default` |

### 4. IAM Permissions (EKS)
The identity running opsllama must have:
1.  **Kubernetes API access:** Configured via RBAC or EKS Access Entries.
2.  **AWS Read-Only access:** Required for EKS cluster discovery, CloudWatch, and Logs.

**Recommended Managed Policies:**
- `AmazonEKSClusterPolicy` (for discovery)
- `CloudWatchReadOnlyAccess`
- `AmazonEC2ReadOnlyAccess`
- `AmazonECSReadOnlyAccess` (Read-only subset used: `Describe*`, `List*`)
- `AWSLambda_ReadOnlyAccess` (if using Lambda tools; read-only subset used: `Get*`, `List*`)

**EKS Access Entry Example:**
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

When `--enable-cloudwatch` is set, the identity additionally needs read-only
CloudWatch and DynamoDB permissions. If utilizing ELBv2 diagnostic tools that query the ELBv2 API directly (e.g., target health), read-only Elastic Load Balancing permissions are also required. Note that DescribeTargetGroups and DescribeLoadBalancers are included in this policy for future-proofing and consistency with planned ELBv2 name resolution tools:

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
      "Sid": "ELBv2Read",
      "Effect": "Allow",
      "Action": [
        "elasticloadbalancing:DescribeTargetHealth",
        "elasticloadbalancing:DescribeTargetGroups",
        "elasticloadbalancing:DescribeLoadBalancers"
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

When `--enable-ecs` is set, the identity additionally needs minimal read-only ECS and CloudWatch permissions:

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
        "ecs:DescribeTaskDefinition"
      ],
      "Resource": "*"
    },
    {
      "Sid": "ECSMetricsRead",
      "Effect": "Allow",
      "Action": [
        "cloudwatch:GetMetricData"
      ],
      "Resource": "*"
    }
  ]
}
```

When `--enable-opensearch` is set, the identity additionally needs minimal read-only OpenSearch Service and CloudWatch permissions. `opensearch_get_cluster_health` issues a SigV4-signed `GET` to the domain's `_cluster/health` endpoint (`es:ESHttpGet`), and the capacity metric tool reads from CloudWatch:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "OpenSearchRead",
      "Effect": "Allow",
      "Action": [
        "es:DescribeDomain",
        "es:ESHttpGet"
      ],
      "Resource": "*"
    },
    {
      "Sid": "OpenSearchMetricsRead",
      "Effect": "Allow",
      "Action": [
        "cloudwatch:GetMetricData"
      ],
      "Resource": "*"
    }
  ]
}
```

When `--enable-lambda` is set, the identity additionally needs minimal read-only Lambda and CloudWatch/Logs permissions:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "LambdaRead",
      "Effect": "Allow",
      "Action": [
        "lambda:GetFunction",
        "lambda:GetFunctionConfiguration",
        "lambda:ListEventSourceMappings"
      ],
      "Resource": "*"
    },
    {
      "Sid": "LambdaMetricsAndLogs",
      "Effect": "Allow",
      "Action": [
        "cloudwatch:GetMetricData",
        "logs:StartQuery",
        "logs:GetQueryResults",
        "logs:StopQuery"
      ],
      "Resource": "*"
    }
  ]
}
```

The OpenSearch tools are strictly read-only: the only HTTP endpoint they touch is `_cluster/health`, reached through a domain endpoint resolved from `DescribeDomain` (never model-supplied). They never read or write index or document data, and never call any `_cat`/admin endpoint.

When `--enable-msk` is set, the identity additionally needs read-only MSK
(Amazon Managed Streaming for Apache Kafka) permissions. The lag and broker
metric tools read from CloudWatch, so `cloudwatch:GetMetricData` is required as
well (already granted by the CloudWatch policy above if both are enabled):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "MSKDiagnostics",
      "Effect": "Allow",
      "Action": [
        "kafka:DescribeCluster",
        "kafka:GetBootstrapBrokers"
      ],
      "Resource": "*"
    },
    {
      "Sid": "MSKMetricsRead",
      "Effect": "Allow",
      "Action": [
        "cloudwatch:GetMetricData"
      ],
      "Resource": "*"
    }
  ]
}
```

The MSK tools are strictly read-only: they describe cluster topology and read
metrics only. They never create, update, or delete clusters, manage topics, or
produce/consume records. Broker- and consumer-lag metrics require the cluster's
enhanced monitoring (Open Monitoring / CloudWatch) to be enabled; the tools
report clearly when a metric is unavailable.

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

**Diagnostic (read-only) — required:**
```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: opsllama-readonly
rules:
  - apiGroups: [""]
    resources: ["pods", "pods/log", "nodes", "events", "services", "endpoints", "resourcequotas", "persistentvolumeclaims", "namespaces"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["apps"]
    resources: ["deployments", "daemonsets", "statefulsets", "replicasets", "controllerrevisions"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["metrics.k8s.io"]
    resources: ["pods", "nodes"]
    verbs: ["get", "list"]
  - apiGroups: ["discovery.k8s.io"]
    resources: ["endpointslices"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["events.k8s.io"]
    resources: ["events"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["apiextensions.k8s.io"]
    resources: ["customresourcedefinitions"]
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

**Recovery (rollout restart / rollout undo) — optional, namespace-scoped by opsllama and RBAC:**

opsllama enforces write confinement in-process: gated write tools (`k8s_rollout_restart`, `k8s_rollout_undo`, `helm_rollback`) refuse to mutate any namespace outside the resolved allow-list built from `--namespace` and/or `--write-namespaces`. With neither flag set, all writes are refused (fail closed). Pair this with the namespace-scoped Kubernetes Role below for defense in depth.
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

### 6. Secrets file (Secure Authentication)
To prevent exposing credentials like `--datadog-headers`, `--newrelic-headers`, or `--otel-headers` in the process list (visible via `ps` on macOS/Linux or `/proc/<pid>/cmdline` on Linux), you can load them from a secure file.

| Flag | Env | Default |
|------|-----|---------|
| `--secrets-file` | `OPSLLAMA_SECRETS_FILE` | — |

The secrets file must have **exactly `0600` permissions** (owner read/write only), or `opsllama` will refuse to start.

Example file (`/path/to/secrets.env`):
```env
# Datadog API authentication headers
DATADOG_HEADERS=DD-API-KEY=xxx,DD-APPLICATION-KEY=yyy

# NewRelic GraphQL API authentication
NEWRELIC_HEADERS=API-Key=zzz

# OpenTelemetry OTLP request headers
OTEL_HEADERS=x-api-key=abc
```

When keys are defined in the secrets file, they automatically override the corresponding CLI flags or environment variables, allowing you to run `opsllama` safely without passing secrets as flags.

---

## Available tools

### Kubernetes — diagnostic
- `k8s_cluster_overview`: Summary of node/pod health and warning events.
- `k8s_list_unhealthy_pods`: Find pods that are not Ready or have high restart counts.
- `k8s_get_pod`: Detailed status, conditions, and container states for a pod.
- `k8s_get_pod_events`: Recent events filtered for a specific pod.
- `k8s_get_pod_logs`: Fetch logs with automatic truncation and scrubbing.
- `k8s_top_pods` / `k8s_top_nodes`: Current CPU/Memory utilization.
- `k8s_get_workload_status`: Health and rollout status for Deployments/DaemonSets/StatefulSets.
- `k8s_check_endpoints`: Verify service backend health.

### AWS — diagnostic (opt-in per service; see capability gates below)

**CloudWatch & DynamoDB** (`--enable-cloudwatch`)
- `cloudwatch_get_metric`: Fetch data points for any AWS service.
- `cloudwatch_describe_alarms`: Inspect alarm state and configuration.
- `cloudwatch_logs_query`: Run CloudWatch Logs Insights queries.
- `dynamodb_describe_table`: Fetch table schema, billing mode, and TTL status.
- `dynamodb_get_capacity_metrics` / `dynamodb_get_throttle_metrics` / `dynamodb_get_latency_metrics`: Read/write capacity, throttling/system errors, and latency.

**RDS / Aurora** (`--enable-rds`)
- `rds_describe_instance` / `rds_describe_cluster` / `rds_describe_events` / `rds_describe_pending_maintenance`: Topology, recent events, and maintenance.
- `rds_get_connections_metric` / `rds_get_io_metrics` / `rds_get_capacity_metrics`: CloudWatch metrics for the instance.
- `rds_pi_db_load` / `rds_pi_top_sql` / `rds_pi_sql_text`: Performance Insights load, top SQL/waits, and full statement text.
- `rds_query_slow_log` / `rds_enhanced_os_metrics`: Exported slow-query log and Enhanced Monitoring OS metrics.

**ECS** (`--enable-ecs`)
- `ecs_describe_service`: Rollout state, event log, and task counts.
- `ecs_list_stopped_tasks` / `ecs_describe_task` / `ecs_describe_task_definition`: Stopped-task reasons, container exit codes, and task config.
- `ecs_get_service_metrics`: CPU/memory utilization and running/pending task counts.

**EC2** (`--enable-ec2`)
- `ec2_describe_instance` / `ec2_get_instance_status`: Lifecycle state and the three status checks plus scheduled maintenance.
- `ec2_get_console_output`: Fetch instance boot logs for hardware/OS failures.
- `ec2_get_metrics` / `ec2_describe_spot_interruptions`: Host metrics and spot interruption/rebalance signals.

**SQS** (`--enable-sqs`)
- `sqs_get_queue_depth` / `sqs_get_age_of_oldest_message` / `sqs_get_throughput_metrics` / `sqs_describe_dlq`: Queue depth, oldest-message age, throughput, and DLQ status.

**ElastiCache** (`--enable-elasticache`)
- `elasticache_describe_cluster` / `elasticache_describe_events`: Node status, topology, and recent failover/scaling events.
- `elasticache_get_evictions_metric` / `elasticache_get_replication_lag_metric` / `elasticache_get_capacity_metrics`: Evictions, replication lag, and CPU/memory/connection capacity.

**OpenSearch Service** (`--enable-opensearch`)
- `opensearch_describe_domain` / `opensearch_get_cluster_health` / `opensearch_get_capacity_metrics`: Domain config, cluster health (green/yellow/red, shards), and capacity metrics.

**MSK (Kafka)** (`--enable-msk`)
- `msk_describe_cluster` / `msk_get_partition_lag_metric` / `msk_get_broker_metrics`: Cluster topology, consumer-group lag, and broker metrics.

**ELBv2 (ALB)** (`--enable-cloudwatch`)
- `elbv2_describe_target_group_health`: Describe target group health and target states.
- `elbv2_get_5xx_metric` / `elbv2_get_latency_metric` / `elbv2_get_connection_metrics`: Retrieve 5xx, latency, and connection metrics for an ALB.

**Lambda** (`--enable-lambda`)
- `lambda_get_function`: Runtime, memory, timeout, handler, state/reason, layers, and VPC config.
- `lambda_get_invocation_metrics`: Invocations, errors, throttles, duration, and concurrency metrics.
- `lambda_describe_event_source_mappings`: List poll-based event sources (SQS/DynamoDB/Kinesis).
- `lambda_query_error_logs`: Query the function's CloudWatch log group (`/aws/lambda/<function>`) for errors/timeouts.

### Recovery (opt-in via `--enable-rollout-restart`, `--enable-rollout-undo`)
- `k8s_rollout_restart`: Trigger a rolling restart by patching `restartedAt`.
- `k8s_watch_rollout_status`: Poll rollout progress until complete or timed out.
- `k8s_rollout_undo`: Roll back to a previous or specific revision.
- `helm_rollback`: Roll back a Helm release (requires `--enable-helm-rollback`).

Gated write tools are confined to the resolved write scope: the union of `--namespace` and `--write-namespaces` (`OPSLLAMA_WRITE_NAMESPACES`, comma-separated). Example: `--namespace payments --enable-rollout-restart` allows restarts only in `payments`; `--write-namespaces billing,staging --enable-helm-rollback` allows rollbacks in those two namespaces. With no write scope configured, mutations are refused before any API call is issued.

---

## Capability gates

All gates are **off by default**. The AWS service gates (`--enable-cloudwatch` through `--enable-lambda`) additionally require `--region` and AWS credentials.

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
| `--enable-datadog` | `OPSLLAMA_ENABLE_DATADOG` | `false` | Datadog tools (requires `--datadog-url` and `--datadog-headers`) |
| `--enable-newrelic` | `OPSLLAMA_ENABLE_NEWRELIC` | `false` | NewRelic tools (requires `--newrelic-url` and `--newrelic-headers`) |
| `--enable-cloudwatch` | `OPSLLAMA_ENABLE_CLOUDWATCH` | `false` | CloudWatch metrics/alarms/logs, DynamoDB, and ELBv2 tools (`cloudwatch_*`, `dynamodb_*`, `elbv2_*`) |
| `--enable-rds` | `OPSLLAMA_ENABLE_RDS` | `false` | RDS/Aurora topology, metrics, Performance Insights, slow-query log, and OS metrics (`rds_*`) |
| `--enable-sqs` | `OPSLLAMA_ENABLE_SQS` | `false` | SQS queue depth, message age, throughput, and DLQ tools (`sqs_*`) |
| `--enable-elasticache` | `OPSLLAMA_ENABLE_ELASTICACHE` | `false` | ElastiCache cluster status, events, evictions, replication lag, and capacity tools (`elasticache_*`) |
| `--enable-ec2` | `OPSLLAMA_ENABLE_EC2` | `false` | EC2 instance/status, console output, metrics, and spot interruption tools (`ec2_*`) |
| `--enable-ecs` | `OPSLLAMA_ENABLE_ECS` | `false` | ECS service/task status, task definitions, and service metrics (`ecs_*`) |
| `--enable-opensearch` | `OPSLLAMA_ENABLE_OPENSEARCH` | `false` | OpenSearch Service domain, cluster health, and capacity tools (`opensearch_*`) |
| `--enable-msk` | `OPSLLAMA_ENABLE_MSK` | `false` | MSK (Kafka) cluster topology, consumer-group lag, and broker metrics (`msk_*`) |
| `--enable-lambda` | `OPSLLAMA_ENABLE_LAMBDA` | `false` | Lambda function config, invocation metrics, event source mappings, and error-log queries (`lambda_*`) |

**Notes (apply uniformly):**
- All listed tools are **read-only** — they observe and report; none mutate AWS, Kubernetes, or data-plane state. The recovery gates are the only exception: `--enable-rollout-restart` and `--enable-rollout-undo` require the recovery RBAC role described above, while `--enable-helm-rollback` (and `--enable-helm-rollback-delete-stale`) need write — and, with delete-stale, `delete` — permissions on the release's resources.
- **AWS service gates** (`--enable-cloudwatch` … `--enable-lambda`) require `--region` and AWS credentials, work on both the EKS (`--cluster`) and kubeconfig paths, and route calls through per-service circuit breakers. Metric reads default to the last hour and are hard-capped at 7 days (≤1440 datapoints); logs/SQL/console output are result-capped and scrubbed before return. See the AWS credentials / IAM permissions section above for the required policies.
- **Integration gates** (`--enable-prometheus`, `--enable-datadog`, `--enable-newrelic`) require their endpoint/header flags (shown in the table); each tool family verifies its dependency before executing.

---

## Releases

Releases are automated and use [Conventional Commits](https://www.conventionalcommits.org/).

### Version PRs

[release-please](https://github.com/googleapis/release-please) runs on every push to `main`
(`.github/workflows/release-please.yaml`) and maintains a single **release PR**:

- The next semantic version is computed from commits since the last tag
  (`fix:` → patch, `feat:` → minor, `feat!:`/`BREAKING CHANGE:` → major).
- `CHANGELOG.md`, `internal/build.Version`, and the Helm chart `version`/`appVersion`
  are updated in the PR.
- The PR is labelled `release` and assigned to the maintainer.
- Merging it creates the `vX.Y.Z` tag, which drives the binary and image publish jobs.

```text
feat: add karpenter drift detection   →  release PR titled "chore: release 0.4.0"
fix: handle empty event list          →  release PR titled "chore: release 0.3.1"
```

### Manual override

For an emergency major bump, a hotfix, or a pre-release line, the
**release-override** workflow (`.github/workflows/release-override.yaml`) opens the
same kind of release PR on demand, without waiting for the next push to `main`:

```bash
gh workflow run release-override.yaml -f bump=major
gh workflow run release-override.yaml -f bump=patch -f prerelease=true
```

| Input | Values | Default | Effect |
| --- | --- | --- | --- |
| `bump` | `patch` \| `minor` \| `major` | `patch` | Semver component to bump from the baseline in `.release-please-manifest.json` |
| `prerelease` | `true` \| `false` | `false` | Produce `vX.Y.Z-rc.N` instead of a stable release, picking the next free `rc` number |

It computes the next version from the baseline recorded in
`.release-please-manifest.json` — the pipeline's own source of truth, which
release-please maintains and this workflow rewrites. Tags are consulted only to
pick the next free `rc` number. A baseline that is already a release candidate
continues its line (`prerelease: true`) or is finalised to its stable core
(`prerelease: false`); in that state `bump` does not apply, and the run says so.
A computed version that is not strictly greater than the baseline aborts the
workflow rather than renumbering the tree downwards.

It then rewrites the same annotated lines release-please owns
(`internal/build.Version`, the chart `version`/`appVersion`, and
`.release-please-manifest.json`), prepends a CHANGELOG section built from the
conventional commits since the previous release, and opens a PR carrying
**both** `release` and `autorelease: pending`.

Those two labels must stay in sync with the `label` value in
`release-please-config.json` (a single comma-separated string — release-please
reads `config["label"]`, not a `labels` array): release-please identifies merged
release PRs *by their labels*. `internal/build/release_labels_test.go` asserts
the two stay in sync. Merging the override PR pushes to `main`, release-please runs,
recognises the PR, and cuts the tag and GitHub release from the manifest the
override updated. Drop `autorelease: pending` and the PR merges silently
without ever producing a tag, leaving the manifest ahead of the real tags.

### Release token

`release-please.yaml` uses `secrets.RELEASE_PLEASE_TOKEN` (a PAT or GitHub App
token) and falls back to `GITHUB_TOKEN` with a warning.

The fallback is degraded on purpose: GitHub does not start new workflow runs for
events created with `GITHUB_TOKEN`, so a tag release-please cuts with it exists
but never triggers `goreleaser.yaml` or `release.yml`. A release would then
publish no binaries and no container image. Configure `RELEASE_PLEASE_TOKEN`
with `contents: write` and `pull-requests: write` for tag-driven publishing to
work.

### What a tag publishes

| Workflow | Produces |
| --- | --- |
| `.github/workflows/goreleaser.yaml` | Cross-platform binaries, `.deb`/`.rpm`, Homebrew tap |
| `.github/workflows/release.yml` | Multi-arch container image, SBOM, cosign signatures, SLSA provenance |

### Helm chart publishing

When `charts/opsllama/Chart.yaml`'s `version` changes on `main`, the **chart-release**
workflow (`.github/workflows/chart-release.yaml`) packages the chart, pushes it to
`oci://ghcr.io/devops-thiago/charts`, and signs it with [cosign](https://docs.sigstore.dev/):

```bash
helm pull oci://ghcr.io/devops-thiago/charts/opsllama --version X.Y.Z

cosign verify \
  --certificate-identity-regexp '^https://github.com/devops-thiago/opsllama/\.github/workflows/chart-release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/devops-thiago/charts/opsllama:X.Y.Z
```

A version is skipped only when it is already published **and** carries a valid
signature. If signing fails after the push succeeded, the next run republishes
and re-signs that version rather than treating it as done. `force` is a boolean
`workflow_dispatch` input defaulting to `false`; dispatching with `force: true`
re-signs even a version that already verifies.


## Audit & Compliance
Every action is captured in audit logs. Audit events are logged as JSON Lines (JSONL) to `stderr` and optionally to a file (`--audit-file`). To prevent compliance leaks, **log payloads and raw tool bodies are never stored in the audit file**; the audit logs record only operational metadata (identity, action/tool called, target resource details, correlation IDs, and outcome status).

For troubleshooting, full tool input/output payloads can be written to standard logs (configurable via `--log-file`, `--log-level=debug`, and `--log-tool-bodies`).

---

## License
Apache License 2.0. See [LICENSE](LICENSE) for details.
