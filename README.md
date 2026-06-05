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

### AWS — diagnostic (opt-in via `--enable-cloudwatch`, etc.)
- `cloudwatch_get_metric`: Fetch data points for any AWS service.
- `cloudwatch_logs_query`: Run CloudWatch Logs Insights queries.
- `rds_describe_instance` / `rds_describe_cluster`: Status, maintenance, and IO metrics.
- `ecs_describe_service`: Rollout state, event log, and task counts.
- `ec2_get_console_output`: Fetch instance boot logs for hardware/OS failures.
- `dynamodb_describe_table`: Fetch table schema, billing mode, and TTL status.
- `dynamodb_get_metrics`: Query read/write capacity, throttling, and system errors.
- `elbv2_describe_target_group_health`: Describe target group health and target states.
- `elbv2_get_5xx_metric` / `elbv2_get_latency_metric` / `elbv2_get_connection_metrics`: Retrieve latency, 5xx, and connection metrics for an ALB.
- `lambda_get_function` / `lambda_get_invocation_metrics` / `lambda_describe_event_source_mappings` / `lambda_query_error_logs`: Retrieve function configuration, invocation metrics, event source mappings, and query logs for Lambda functions.

### Recovery (opt-in via `--enable-rollout-restart`, `--enable-rollout-undo`)
- `k8s_rollout_restart`: Trigger a rolling restart by patching `restartedAt`.
- `k8s_watch_rollout_status`: Poll rollout progress until complete or timed out.
- `k8s_rollout_undo`: Roll back to a previous or specific revision.
- `helm_rollback`: Roll back a Helm release (requires `--enable-helm-rollback`).

---

## Capability gates

All gates are **off by default**.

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
| `--enable-cloudwatch` | `OPSLLAMA_ENABLE_CLOUDWATCH` | `false` | AWS CloudWatch and DynamoDB diagnostic tools: `cloudwatch_*` and `dynamodb_*` (requires `--region` + AWS credentials) |
| `--enable-rds` | `OPSLLAMA_ENABLE_RDS` | `false` | AWS RDS diagnostic tools: topology/events/maintenance/metrics (`rds_describe_instance`, `rds_describe_cluster`, `rds_describe_events`, `rds_describe_pending_maintenance`, `rds_get_connections_metric`, `rds_get_io_metrics`, `rds_get_capacity_metrics`) plus Performance Insights (`rds_pi_db_load`, `rds_pi_top_sql`, `rds_pi_sql_text`), slow-query log (`rds_query_slow_log`), and enhanced OS metrics (`rds_enhanced_os_metrics`) (requires `--region` + AWS credentials) |
| `--enable-sqs` | `OPSLLAMA_ENABLE_SQS` | `false` | AWS SQS diagnostic tools: `sqs_get_queue_depth`, `sqs_get_age_of_oldest_message`, `sqs_get_throughput_metrics`, `sqs_describe_dlq` (requires `--region` + AWS credentials) |
| `--enable-elasticache` | `OPSLLAMA_ENABLE_ELASTICACHE` | `false` | AWS ElastiCache diagnostics tools: `elasticache_describe_cluster`, `elasticache_get_evictions_metric`, `elasticache_get_replication_lag_metric`, `elasticache_get_capacity_metrics`, `elasticache_describe_events` (requires `--region` + AWS credentials) |
| `--enable-ec2` | `OPSLLAMA_ENABLE_EC2` | `false` | AWS EC2 diagnostics tools: `ec2_describe_instance`, `ec2_get_instance_status`, `ec2_get_console_output`, `ec2_get_metrics`, `ec2_describe_spot_interruptions` (requires `--region` + AWS credentials) |
| `--enable-ecs` | `OPSLLAMA_ENABLE_ECS` | `false` | AWS ECS diagnostic tools: `ecs_describe_service`, `ecs_list_stopped_tasks`, `ecs_describe_task`, `ecs_describe_task_definition`, `ecs_get_service_metrics` (requires `--region` + AWS credentials) |
| `--enable-opensearch` | `OPSLLAMA_ENABLE_OPENSEARCH` | `false` | AWS OpenSearch Service diagnostics tools: `opensearch_describe_domain`, `opensearch_get_cluster_health`, `opensearch_get_capacity_metrics` (requires `--region` + AWS credentials) |
| `--enable-msk` | `OPSLLAMA_ENABLE_MSK` | `false` | AWS MSK diagnostics tools: `msk_describe_cluster`, `msk_get_partition_lag_metric`, `msk_get_broker_metrics` (requires `--region` + AWS credentials) |
| `--enable-lambda` | `OPSLLAMA_ENABLE_LAMBDA` | `false` | AWS Lambda diagnostics tools: `lambda_get_function`, `lambda_get_invocation_metrics`, `lambda_describe_event_source_mappings`, `lambda_query_error_logs` (requires `--region` + AWS credentials) |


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
features (like PI or log exports) are disabled. Requires `--region` and AWS
credentials; works on both the EKS (`--cluster`) and kubeconfig paths. See the
AWS credentials / IAM permissions section above (RDS needs both the CloudWatch
and RDS read policies).

`--enable-sqs` — opt in to register the read-only AWS SQS diagnostic tools:
`sqs_get_queue_depth` (ApproximateNumberOfMessages metrics),
`sqs_get_age_of_oldest_message` (ApproximateAgeOfOldestMessage metrics),
`sqs_get_throughput_metrics` (NumberOfMessagesSent/Received/Deleted), and
`sqs_describe_dlq` (finds the configured Dead Letter Queue and returns its
queue depth and oldest message age). Metric reads default to the last hour
(hard-capped at 7 days) and route through the shared CloudWatch circuit breaker;
control-plane calls (GetQueueAttributes) use a dedicated SQS breaker. There is
no message read/receive capability; all tools are purely metric/metadata-driven.
Requires `--region` and AWS credentials; works on both the EKS (`--cluster`) and
kubeconfig paths. See the AWS credentials / IAM permissions section above (SQS
needs both the CloudWatch and SQS read policies).

`--enable-elasticache` — opt in to register the read-only AWS ElastiCache
(Redis/Memcached) diagnostic tools: `elasticache_describe_cluster` (node status,
engine/version, cluster topology), `elasticache_get_evictions_metric` (Evictions),
`elasticache_get_replication_lag_metric` (ReplicationLag),
`elasticache_get_capacity_metrics` (EngineCPUUtilization, CurrConnections,
DatabaseMemoryUsagePercentage, SwapUsage), and `elasticache_describe_events`
(recent failovers, node replacements, scaling events). Metric reads default to
the last hour (hard-capped at 7 days) and route through the shared CloudWatch
circuit breaker; control-plane calls use a dedicated ElastiCache breaker. There
is no data-plane access capability. Requires `--region` and AWS credentials;
works on both the EKS (`--cluster`) and kubeconfig paths. See the AWS
credentials / IAM permissions section above (ElastiCache needs both the
CloudWatch and ElastiCache read policies).

`--enable-ec2` — opt in to register the read-only AWS EC2 diagnostic tools:
`ec2_describe_instance` (state, lifecycle, AZ, AMI), `ec2_get_instance_status`
(System/Instance/EBS status checks, scheduled maintenance),
`ec2_get_console_output` (boot logs, scrubbed and hard-capped), CloudWatch metrics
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

`--enable-ecs` — opt in to register the read-only AWS ECS diagnostic tools: `ecs_describe_service` (desired/running/pending counts, deployments, events), `ecs_list_stopped_tasks` (recently stopped task ARNs/reasons), `ecs_describe_task` (container exit codes, health, category mapping), `ecs_describe_task_definition` (cpu/memory, log configuration), and `ecs_get_service_metrics` (CPU/memory utilization and running/pending task count metrics via CloudWatch). Requires `--region` and AWS credentials; works on both the EKS (`--cluster`) and kubeconfig paths. See the AWS credentials / IAM permissions section above for the recommended managed policies.

`--enable-opensearch` — opt in to register the read-only Amazon OpenSearch Service diagnostics tools: `opensearch_describe_domain` (processing/upgrade state, engine version, instance count/type, dedicated-master and zone-awareness config, EBS settings), `opensearch_get_cluster_health` (green/yellow/red, node counts, active/relocating/initializing/unassigned shards, pending tasks via a SigV4-signed `GET` to the domain's `_cluster/health` endpoint), and `opensearch_get_capacity_metrics` (`ClusterIndexWritesBlocked`, `FreeStorageSpace`, `JVMMemoryPressure`, `CPUUtilization` via CloudWatch). The domain endpoint used for the signed call is always resolved from `DescribeDomain` and never supplied by the model, and the signed request uses the run's AWS credential chain. Metric reads default to the last hour (hard-capped at 7 days) and route through the shared CloudWatch circuit breaker; the `DescribeDomain` control-plane call and the `_cluster/health` GET use a dedicated OpenSearch breaker. The tools never read or write index/document data and never touch any `_cat`/admin endpoint beyond `_cluster/health`. Requires `--region` and AWS credentials; works on both the EKS (`--cluster`) and kubeconfig paths. See the AWS credentials / IAM permissions section above (OpenSearch needs both the CloudWatch and OpenSearch read policies).

`--enable-msk` — opt in to register the read-only AWS MSK (Amazon Managed Streaming for Apache Kafka) diagnostic tools: `msk_describe_cluster` (broker count/state, Kafka version, instance type, storage, enhanced-monitoring level, bootstrap brokers), `msk_get_partition_lag_metric` (consumer-group lag `SumOffsetLag`/`MaxOffsetLag`/`EstimatedMaxTimeLag` via CloudWatch, optionally per topic), and `msk_get_broker_metrics` (`CpuUser`/`KafkaDataLogsDiskUsed`/`UnderReplicatedPartitions`/`ActiveControllerCount` via CloudWatch, optionally per broker). Control-plane calls route through a dedicated MSK circuit breaker; metric reads reuse the shared CloudWatch breaker. Requires `--region` and AWS credentials. See the AWS credentials / IAM permissions section above for the required `kafka:*` permissions.

`--enable-lambda` — opt in to register the read-only AWS Lambda diagnostic tools: `lambda_get_function` (runtime, memory, timeout, handler, state/reason, layers, and VPC configuration), `lambda_get_invocation_metrics` (retrieves CloudWatch metrics: invocations, errors, throttles, duration, concurrency), `lambda_describe_event_source_mappings` (lists poll-based event sources like SQS/DynamoDB), and `lambda_query_error_logs` (Queries function CloudWatch log groups for errors/timeouts). Metric and log queries route through the shared CloudWatch circuit breaker; control-plane calls use a dedicated Lambda breaker. Requires `--region` and AWS credentials; works on both the EKS (`--cluster`) and kubeconfig paths. See the AWS credentials / IAM permissions section above.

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
provisioning status), and Prometheus/Datadog/NewRelic (metrics and alerts). Each
tool family verifies its respective dependency (e.g. `--prometheus-url` or a
valid `KUBECONFIG` context) before executing.

---

## Audit & Compliance
Every action is captured in audit logs. Audit events are logged as JSON Lines (JSONL) to `stderr` and optionally to a file (`--audit-file`). To prevent compliance leaks, **log payloads and raw tool bodies are never stored in the audit file**; the audit logs record only operational metadata (identity, action/tool called, target resource details, correlation IDs, and outcome status).

For troubleshooting, full tool input/output payloads can be written to standard logs (configurable via `--log-file`, `--log-level=debug`, and `--log-tool-bodies`).

---

## License
Apache License 2.0. See [LICENSE](LICENSE) for details.
