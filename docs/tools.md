<!-- Generated from the opsllama.ai docs content. Edit the website data and regenerate. -->

# Tools reference

Every tool the agent can call, what it returns, and how to turn it on.

## What is on by default

A plain run registers the agent tools, 19 Kubernetes diagnostics, 4 Helm release readers and 2 EKS discovery tools. Everything else is registered only when you pass its flag, so the model never sees a tool you did not enable. All tools are read-only except the recovery group.

MCP servers add their own tools at runtime, named `mcp_<server>_<tool>`; see Skills and MCP.

## All tools

105 tools: 28 always on, 77 behind a flag.

### Agent control

Always on. Built-in tools the agent uses to orient itself, load runbooks, and finish a run.

| Tool | Description |
| --- | --- |
| `target_preflight` | Reports the resolved run context: cluster, region, namespace, Kubernetes API server version, whether metrics-server and Prometheus are reachable, and whether AWS credentials work. The agent calls it first to confirm it is looking at the right target. |
| `read_skill` | Loads the full text of a `SKILL.md` runbook whose name and description matched the incident. Called on the first turn, alongside `target_preflight`. |
| `final_report` | Ends the run with a schema- and grounding-validated report: status, scope, summary, evidence (observed findings with tool and finding), hypotheses (unconfirmed claims with `confirm_by`), actions taken, limitations, next action, and confidence. |

### Kubernetes diagnostics

Always on. Read-only checks against the Kubernetes API and metrics-server. Work on any distribution.

| Tool | Description |
| --- | --- |
| `k8s_check_endpoints` | Check Kubernetes service endpoint health. Without a service name, lists only services with zero ready endpoints (traffic blackholes). With a service name, returns full endpoint detail including ready and not-ready addresses. |
| `k8s_cluster_overview` | Get a high-level summary of the cluster health (or specific namespace): aggregate status counts and names of degraded nodes, workloads, and pods, plus warning event counts. |
| `k8s_describe_node` | Get full detail for a single node: conditions, labels (including GPU/NFD labels such as `nvidia.com/gpu.product` and driver/CUDA versions), capacity, allocatable resources, taints, OS image, architecture, kernel version, and kubelet version. |
| `k8s_get_node_events` | Get Warning-type Kubernetes events for a specific node. |
| `k8s_get_pod` | Get detailed status of a specific pod including container states, requests/limits, probes, `security_context`, `runtime_class_name`, `node_selector`, and tolerations. |
| `k8s_get_pod_events` | Get Kubernetes events for a specific pod. Prefers `events.k8s.io/v1`; falls back to core events. |
| `k8s_get_pod_logs` | Fetch bounded pod logs. Optionally set `tail_lines` (default 100) or `since_seconds`. Set previous=true to get logs from a restarted container. |
| `k8s_get_pod_restart_evidence` | Gather restart evidence for a pod: status, last termination state, events, and bounded previous logs. |
| `k8s_get_resource_quotas` | List ResourceQuotas in a namespace (or all namespaces if omitted). Shows hard limits and current usage for CPU, memory, pods, and other quota-controlled resources. |
| `k8s_get_workload_status` | Get replica/rollout status and conditions for a Deployment, DaemonSet, or StatefulSet. |
| `k8s_gpu_overview` | Inspect cluster GPU nodes (capacity, allocatable, requested, available, GPU/NFD labels, taints), pending or unhealthy GPU pods, and GPU device-plugin/operator DaemonSets. |
| `k8s_list_failing_workloads` | List Deployments, StatefulSets, and DaemonSets that are not at desired replica count or carry a failed condition. |
| `k8s_list_nodes` | List all cluster nodes with conditions (Ready, MemoryPressure, DiskPressure, PIDPressure, NetworkUnavailable), allocatable vs capacity, taints, and kubelet version. |
| `k8s_list_pending_pvcs` | List PersistentVolumeClaims in Pending or Lost phase. Helps diagnose pods stuck waiting for storage to be provisioned or attached. |
| `k8s_list_restarted_pods` | List pods/containers that have restarted, including restart count, last termination reason, exit code, and time. |
| `k8s_list_unhealthy_pods` | List pods that are not Running/Succeeded: CrashLoopBackOff, ImagePullBackOff, Pending, Failed, OOMKilled, etc. |
| `k8s_list_warning_events` | List Warning-type Kubernetes events in a namespace. |
| `k8s_top_nodes` | Get CPU and memory usage for all nodes (requires metrics-server). |
| `k8s_top_pods` | Get CPU and memory usage for pods in a namespace (requires metrics-server). |

### Amazon EKS

Always on. Cluster discovery for EKS. Used with `--cluster`; needs `--region` and AWS credentials.

| Tool | Description |
| --- | --- |
| `eks_describe_cluster` | Describe an EKS cluster: endpoint, version, status, and platform version. |
| `eks_list_clusters` | List all EKS cluster names visible in the resolved AWS account and region. |

### Helm releases

Always on. Read release state from Helm storage in the cluster.

| Tool | Description |
| --- | --- |
| `helm_get_manifest` | Return the rendered manifests for a release. |
| `helm_get_values` | Return the user-supplied values for a release. |
| `helm_list_releases` | List Helm releases in a namespace (name, chart, version, status, last deployed). |
| `helm_release_history` | Return the revision history for a Helm release. |

### Recovery actions

Enable: `--enable-rollout-restart`, `--enable-rollout-undo`, `--enable-helm-rollback`. Write actions. Each is off by default and confined to the write scope (`--namespace` and `--write-namespaces`).

| Tool | Description |
| --- | --- |
| `helm_rollback` (`--enable-helm-rollback`) | Roll back a Helm release to a specified or the previous revision. Use only after confirming the current release is degraded. |
| `k8s_poll_operation` (`--enable-rollout-restart`) | Poll an async operation started by a previous tool call. Returns the final result when done, or `next_poll_after` when still running. |
| `k8s_rollout_restart` (`--enable-rollout-restart`) | Trigger a rolling restart of a Deployment, DaemonSet, or StatefulSet by patching the restartedAt annotation. Non-destructive. |
| `k8s_rollout_undo` (`--enable-rollout-undo`) | Roll back a Deployment, DaemonSet, or StatefulSet to a previous or specific revision. Use only after confirming the current rollout is degraded. |
| `k8s_watch_rollout_status` (`--enable-rollout-restart`) | Poll rollout status for a Deployment, DaemonSet, or StatefulSet until ready or timeout. |

### Prometheus & Mimir

Enable: `--enable-prometheus` (with `--prometheus-url`). PromQL queries, alerts, rules, and metric discovery.

| Tool | Description |
| --- | --- |
| `prometheus_get_label_names` | Discover which label names are attached to a metric (e.g. namespace, pod, `status_code`). Use this after `prometheus_list_metrics` to learn the correct label names before building a PromQL filter. |
| `prometheus_get_label_values` | Fetch the actual values a label takes on a given metric (e.g. which namespaces or pods exist). Use this to ensure your PromQL filter uses correct label values. |
| `prometheus_list_alerts` | List active Prometheus alerts (firing and pending). Optionally filter by severity or state. Provides cross-service visibility into what is currently alerting. |
| `prometheus_list_metrics` | Discover available Prometheus metric names with their type (counter/gauge/histogram/summary) and help text. Use this before writing PromQL to find the correct metric name. |
| `prometheus_list_rules` | List alerting and recording rules currently loaded in Prometheus. Useful for understanding what is being monitored and discovering recording rule metric names. |
| `prometheus_query` | Execute a PromQL instant query against Prometheus and return the result. Use `prometheus_list_metrics` and `prometheus_get_label_names` first to discover correct metric names and labels. |
| `prometheus_query_range` | Execute a PromQL range query against Prometheus and return time-series results. Range is capped at 1 hour; step must be >= 30s. Use for trend analysis and rate queries over time. |

### Datadog

Enable: `--enable-datadog` (with `--datadog-url` and `--datadog-headers`). Monitors and metric queries through the Datadog API.

| Tool | Description |
| --- | --- |
| `datadog_list_monitors` | List currently triggered monitors in Datadog (overall state Alert, Warn, or No Data). Optionally filter by monitor tags or scope. |
| `datadog_query_metrics` | Query timeseries metrics from Datadog API v1. Start and end times must be RFC3339 timestamps. Enforces read-only access. |

### New Relic

Enable: `--enable-newrelic` (with `--newrelic-url` and `--newrelic-headers`). NRQL queries through the New Relic GraphQL API.

| Tool | Description |
| --- | --- |
| `newrelic_nrql_query` | Execute a read-only NRQL query against the NewRelic GraphQL API. Start and end times can be specified using standard NRQL SINCE/UNTIL clauses. |

### Argo CD

Enable: `--enable-argocd`. Argo CD Application sync and health state, read from the cluster.

| Tool | Description |
| --- | --- |
| `argo_get_app` | Get detailed sync status, resource health, and recent sync history for an Argo CD application. |
| `argo_list_apps` | List Argo CD applications and their sync/health status. |

### Flux

Enable: `--enable-flux`. Flux Kustomization and HelmRelease state, read from the cluster.

| Tool | Description |
| --- | --- |
| `flux_list_helmreleases` | List Flux HelmRelease resources and their ready/suspended status. |
| `flux_list_kustomizations` | List Flux Kustomization resources and their ready/suspended status. |

### KEDA

Enable: `--enable-keda`. ScaledObject and ScaledJob status and triggers.

| Tool | Description |
| --- | --- |
| `keda_get_scaledobject` | Get full detail for a KEDA ScaledObject: triggers, replica bounds, conditions, and fallback config. |
| `keda_list_scaledjobs` | List KEDA ScaledJobs and their conditions and last active time. |
| `keda_list_scaledobjects` | List KEDA ScaledObjects and their conditions, replica counts, and scaling status. |

### Karpenter

Enable: `--enable-karpenter`. NodePool limits and NodeClaim lifecycle.

| Tool | Description |
| --- | --- |
| `karpenter_get_nodepool` | Get full detail for a single Karpenter NodePool: disruption budgets, expiry TTL, weight, limits, and conditions. |
| `karpenter_list_nodeclaims` | List Karpenter NodeClaims with their phase, bound node name, and failure conditions. Use `node_pool` to filter by owning NodePool. |
| `karpenter_list_nodepools` | List Karpenter NodePools with their scheduling constraints, resource limits, and ready status. |

### CloudWatch, DynamoDB & ELBv2

Enable: `--enable-cloudwatch`. CloudWatch metrics, alarms and Logs Insights, plus DynamoDB tables and Application Load Balancer health.

| Tool | Description |
| --- | --- |
| `cloudwatch_describe_alarms` | List current CloudWatch metric alarm states (OK / ALARM / INSUFFICIENT_DATA) with state reason and last state-change time. Optionally filter by alarm name prefix or state. |
| `cloudwatch_get_metric` | Read a bounded CloudWatch metric timeseries via GetMetricData. Requires namespace, `metric_name`, dimensions, statistic, and period (seconds). Time range defaults to the last 1h and is hard-capped at 7d; the number of datapoints (range/period) is capped at 1440. |
| `cloudwatch_logs_query` | Run a bounded CloudWatch Logs Insights query over one or more log groups and return scrubbed results. Time range defaults to the last 1h and is hard-capped at 7d; results are capped (default 100, max 1000 rows). |
| `dynamodb_describe_table` | Describe a DynamoDB table's status, key schema, GSIs (+ status, capacity mode, provisioned throughput), billing mode, provisioned capacity, and TTL status. |
| `dynamodb_get_capacity_metrics` | Retrieve DynamoDB timeseries capacity metrics (Consumed/Provisioned capacity units, SystemErrors) for a table. |
| `dynamodb_get_latency_metrics` | Retrieve DynamoDB timeseries latency metrics (SuccessfulRequestLatency p50/p95/p99) grouped by operation. |
| `dynamodb_get_throttle_metrics` | Retrieve DynamoDB timeseries throttle metrics (ReadThrottleEvents, WriteThrottleEvents, ThrottledRequests) for a table. |
| `elbv2_describe_target_group_health` | Describe target group health details including target states and reasons for unhealthy targets. |
| `elbv2_get_5xx_metric` | Retrieve CloudWatch 5xx count metrics (target and load balancer level) for an Application Load Balancer (ALB). |
| `elbv2_get_connection_metrics` | Retrieve CloudWatch connection metrics (ActiveConnectionCount, RejectedConnectionCount, TargetConnectionErrorCount) for an Application Load Balancer (ALB). |
| `elbv2_get_latency_metric` | Retrieve TargetResponseTime latency percentiles (p50, p95, p99) for an Application Load Balancer (ALB). |

### RDS & Aurora

Enable: `--enable-rds`. Topology, events, metrics, Performance Insights, slow-query logs and Enhanced Monitoring.

| Tool | Description |
| --- | --- |
| `rds_describe_cluster` | Describe an Aurora / RDS DB cluster topology: status, engine, engine mode and version, writer and reader members with promotion tiers, and the cluster and reader endpoints. |
| `rds_describe_events` | List recent RDS events for a DB instance or cluster (default last 24h, max 14d): failovers, restarts, storage autoscaling, configuration and maintenance changes. |
| `rds_describe_instance` | Describe a single RDS DB instance: status, engine and version, instance class, storage (size/type/IOPS), Multi-AZ, parameter groups, and endpoint. |
| `rds_describe_pending_maintenance` | List pending RDS maintenance actions (e.g. engine upgrades, OS patches) with their auto-apply and forced-apply dates and opt-in status. Optionally scope to a single resource ARN. |
| `rds_enhanced_os_metrics` | Read OS-level CPU / memory / swap / per-process metrics for an RDS instance from the Enhanced Monitoring RDSOSMetrics CloudWatch Logs group. Requires Enhanced Monitoring enabled on the instance; degrades clearly when it is off. Returns the most recent samples (default 5, max 60). Time range defaults to the last 1h and is hard-capped at 7d. |
| `rds_get_capacity_metrics` | Read RDS instance capacity metrics (average): CPUUtilization, FreeableMemory, FreeStorageSpace, and ReplicaLag. Time range defaults to the last 1h, hard-capped at 7d.; reads via CloudWatch. |
| `rds_get_connections_metric` | Read the DatabaseConnections (average) time series for an RDS DB instance. Time range defaults to the last 1h, hard-capped at 7d.; reads via CloudWatch. |
| `rds_get_io_metrics` | Read RDS instance IO metrics (average): ReadIOPS, WriteIOPS, ReadLatency, WriteLatency, and DiskQueueDepth. Time range defaults to the last 1h, hard-capped at 7d.; reads via CloudWatch. |
| `rds_pi_db_load` | Read RDS Performance Insights DB load (Average Active Sessions) for a DB instance over a bounded window via GetResourceMetrics, optionally decomposed by sql, `wait_event`, user, or host. Time range defaults to the last 1h and is hard-capped at 7d (PI retention). |
| `rds_pi_sql_text` | Retrieve the full SQL statement text for a Performance Insights SQL ID via GetDimensionKeyDetails (`rds_pi_top_sql` and `rds_pi_db_load` truncate it). Pass the db.sql.id value from those tools. |
| `rds_pi_top_sql` | List the top-N RDS Performance Insights dimension keys by DB load (Average Active Sessions) via DescribeDimensionKeys — tokenized SQL digests by default, or `wait_event` / user / host. This is the long-running / hot-query signal. Time range defaults to the last 1h and is hard-capped at 7d. |
| `rds_query_slow_log` | Run a bounded CloudWatch Logs Insights query over an RDS instance's exported slow-query / error log and return scrubbed results. Requires the instance to export those logs to CloudWatch Logs; degrades clearly when log exports are disabled. Time range defaults to the last 1h and is hard-capped at 7d; results capped (default 100, max 1000). |

### EC2

Enable: `--enable-ec2`. Instance state, status checks, console output, metrics and spot interruptions.

| Tool | Description |
| --- | --- |
| `ec2_describe_instance` | Describe a single EC2 instance: lifecycle state (pending/running/stopping/...), instance type, Availability Zone, launch time, AMI, lifecycle (spot/on-demand), and tags. Requires `--enable-ec2`. |
| `ec2_describe_spot_interruptions` | Inspect the spot instance request behind an EC2 instance for interruption / rebalance-recommendation signals (status code, fault, interruption behavior). Returns `not_found` when the instance is not a spot instance. Requires `--enable-ec2`. |
| `ec2_get_console_output` | Get the latest console/system-log output for an EC2 instance: useful for kernel panics, OOM kills, filesystem corruption, and cloud-init failures. Output is scrubbed of secrets and hard-capped (the most recent ~16KB are kept). Requires `--enable-ec2`. |
| `ec2_get_instance_status` | Get the three EC2 status checks for an instance — System reachability, Instance reachability, and Attached-EBS reachability — plus any scheduled maintenance events (reboot/retirement/stop). Requires `--enable-ec2`. |
| `ec2_get_metrics` | Read EC2 host metrics for an instance via CloudWatch: CPUUtilization, NetworkIn, NetworkOut, StatusCheckFailed_System, and StatusCheckFailed_Instance. Time range defaults to the last 1h and is hard-capped at 7d. Requires `--enable-ec2`. |

### ECS

Enable: `--enable-ecs`. Service rollouts, stopped tasks, task definitions and service metrics.

| Tool | Description |
| --- | --- |
| `ecs_describe_service` | Describe an ECS service: desired/running/pending task counts, deployments, circuit-breaker state, and recent service events. |
| `ecs_describe_task` | Describe one or more ECS tasks: per-container exit codes, lastStatus, health status, stoppedReason details, and failure category mappings. |
| `ecs_describe_task_definition` | Describe an ECS Task Definition: cpu/memory limits, logging configuration, container definitions, and secret references (names/ARNs only). |
| `ecs_get_service_metrics` | Retrieve CPU and memory utilization, plus task count metrics, for an ECS service over the last 1 hour using a 5-minute period. |
| `ecs_list_stopped_tasks` | List recently stopped tasks for an ECS service or cluster, returning task ARNs along with stopCodes and stoppedReasons. |

### SQS

Enable: `--enable-sqs`. Queue depth, oldest-message age, throughput and dead-letter queues.

| Tool | Description |
| --- | --- |
| `sqs_describe_dlq` | Describe the dead-letter configuration of an SQS queue: its own RedrivePolicy (configured DLQ + maxReceiveCount), its current message depth, and — when the queue is itself a DLQ — the source queues that redrive into it (ListDeadLetterSourceQueues). Flags messages accumulating in a DLQ. Identify the queue by `queue_url` or `queue_name`. |
| `sqs_get_age_of_oldest_message` | Read the CloudWatch ApproximateAgeOfOldestMessage (Maximum, in seconds) timeseries for an SQS queue — a backlog / stuck-consumer signal. Identify the queue by `queue_url` or `queue_name`. Time range defaults to the last 1h, hard-capped at 7d. |
| `sqs_get_queue_depth` | Read the current depth of an SQS queue via GetQueueAttributes: visible messages (ApproximateNumberOfMessages), in-flight messages (NotVisible), and delayed messages (Delayed). Identify the queue by `queue_url` or `queue_name`.; never receives or deletes messages. |
| `sqs_get_throughput_metrics` | Read CloudWatch throughput metrics (Sum) for an SQS queue: NumberOfMessagesSent, NumberOfMessagesReceived, and NumberOfMessagesDeleted per period. Identify the queue by `queue_url` or `queue_name`. Time range defaults to the last 1h, hard-capped at 7d. |

### ElastiCache

Enable: `--enable-elasticache`. Cluster status, events, evictions, replication lag and capacity.

| Tool | Description |
| --- | --- |
| `elasticache_describe_cluster` | Describe an ElastiCache cluster: node status, engine and version, node type, number of nodes, and replication group membership. |
| `elasticache_describe_events` | List recent ElastiCache events (failovers, node replacements, scaling, maintenance) with timestamps. Optionally filter by source identifier/type and time window. Time range defaults to the last 1h and is hard-capped at 7d. |
| `elasticache_get_capacity_metrics` | Read ElastiCache capacity metrics for a cache cluster: EngineCPUUtilization, DatabaseMemoryUsagePercentage, CurrConnections, and SwapUsage. Time range defaults to the last 1h and is hard-capped at 7d. |
| `elasticache_get_evictions_metric` | Read the ElastiCache Evictions timeseries (keys evicted due to memory pressure) for a cache cluster. Time range defaults to the last 1h and is hard-capped at 7d. |
| `elasticache_get_replication_lag_metric` | Read the ElastiCache (Redis) ReplicationLag timeseries (seconds a replica trails its primary) for a cache cluster. Time range defaults to the last 1h and is hard-capped at 7d. |

### OpenSearch Service

Enable: `--enable-opensearch`. Domain configuration, cluster health and capacity.

| Tool | Description |
| --- | --- |
| `opensearch_describe_domain` | Describe an Amazon OpenSearch Service domain: processing/upgrade state, engine version, instance count/type, dedicated master and zone-awareness config, and EBS storage settings. |
| `opensearch_get_capacity_metrics` | Read OpenSearch domain capacity metrics from CloudWatch: ClusterIndexWritesBlocked, FreeStorageSpace, JVMMemoryPressure, and CPUUtilization. Time range defaults to the last 1h and is hard-capped at 7d. |
| `opensearch_get_cluster_health` | Read an OpenSearch domain's cluster health (green/yellow/red, node count, active/relocating/initializing/unassigned shards, pending tasks) via a SigV4-signed GET to the domain's _cluster/health endpoint. The endpoint is resolved from the domain, never supplied directly. |

### MSK (Kafka)

Enable: `--enable-msk`. Cluster topology, consumer-group lag and broker metrics.

| Tool | Description |
| --- | --- |
| `msk_describe_cluster` | Describe an Amazon MSK cluster: retrieves broker count, instance type, state, version, and bootstrap brokers. |
| `msk_get_broker_metrics` | Retrieve MSK broker-level metrics (CpuUser, KafkaDataLogsDiskUsed, UnderReplicatedPartitions) when `broker_id` is provided, and ActiveControllerCount for the cluster, from CloudWatch. |
| `msk_get_partition_lag_metric` | Retrieve MSK consumer group lag metrics (SumOffsetLag, MaxOffsetLag, EstimatedMaxTimeLag) from CloudWatch. |

### Lambda

Enable: `--enable-lambda`. Function configuration, invocation metrics, event sources and error logs.

| Tool | Description |
| --- | --- |
| `lambda_describe_event_source_mappings` | List and describe the event source mappings (poll-based triggers like SQS, Kinesis, DynamoDB streams) for a Lambda function. |
| `lambda_get_function` | Get configuration details for an AWS Lambda function, version, or alias. Returns runtime, memory, timeout, handler, state/reason, layers, and VPC configuration. |
| `lambda_get_invocation_metrics` | Retrieve CloudWatch invocation, error, throttle, duration (p50/p95/p99/avg), and concurrent execution metrics for a Lambda function. |
| `lambda_query_error_logs` | Query the CloudWatch log group for a Lambda function using Logs Insights to find recent error or timeout lines. A default query pattern is used if `query_string` is omitted. |
