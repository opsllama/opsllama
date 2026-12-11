# Connecting data sources

Turn on Prometheus or Mimir, Datadog, New Relic, AWS services, and the GitOps and autoscaling tools, with the flags and credentials each one needs.

## Prometheus and Grafana Mimir

Enables 7 tools: instant and range PromQL queries, firing alerts, alerting and recording rules, and metric and label discovery. Authentication headers use `Name=value` pairs separated by commas, which also covers Mimir tenant headers. Pass secrets with `--secrets-file` so they do not appear on the command line.

```bash
opsllama "Is checkout latency up since the deploy?" \
  --namespace checkout \
  --enable-prometheus \
  --prometheus-url https://mimir.internal/prometheus \
  --secrets-file ~/.config/opsllama/secrets.env

# secrets.env (must be chmod 0600)
PROMETHEUS_HEADERS=Authorization=Bearer xxx,X-Scope-OrgID=monitoring
```

## Datadog and New Relic

Datadog adds monitor listing and metric queries; New Relic adds NRQL queries. Each needs its API URL and authentication headers, ideally from the secrets file.

```bash
opsllama "Why is the orders queue backing up?" \
  --enable-datadog --datadog-url https://api.datadoghq.com \
  --secrets-file ~/.config/opsllama/secrets.env

# secrets.env
DATADOG_HEADERS=DD-API-KEY=xxx,DD-APPLICATION-KEY=yyy
NEWRELIC_HEADERS=API-Key=zzz
```

## AWS services

Each AWS service has its own flag, so you grant the agent exactly the services you want it to read. All AWS tools need `--region` and credentials from the standard AWS chain (`--profile`, environment, IRSA or EKS Pod Identity). They work with both an EKS `--cluster` and a plain kubeconfig, and each service has its own circuit breaker. [Permissions](permissions.md#aws-service-tools) lists the IAM actions per flag.

Metric reads default to the last hour and are capped at 7 days and 1440 data points. Logs, SQL text and console output are size-capped and scrubbed before the model sees them.

- `--enable-cloudwatch`: CloudWatch metrics, alarms and Logs Insights; DynamoDB tables, capacity, throttling and latency; ALB target health, 5xx, latency and connections.
- `--enable-rds`: RDS and Aurora topology, events, pending maintenance, connection, I/O and capacity metrics, Performance Insights load and top SQL, slow-query logs, Enhanced Monitoring OS metrics.
- `--enable-ec2`: instance state, status checks, scheduled events, console output, metrics, spot interruptions.
- `--enable-ecs`: service rollouts and events, stopped tasks with exit codes, task definitions, service metrics.
- `--enable-sqs`: queue depth, age of the oldest message, throughput, dead-letter queues.
- `--enable-elasticache`: cluster status, failover and scaling events, evictions, replication lag, capacity.
- `--enable-opensearch`: domain configuration, cluster health and shard state, capacity.
- `--enable-msk`: cluster topology, consumer-group lag, broker metrics.
- `--enable-lambda`: function configuration, invocation metrics, event source mappings, error log queries.

```bash
opsllama "Why are checkout requests timing out?" \
  --cluster prod-eks --region us-east-1 \
  --enable-cloudwatch --enable-rds --enable-sqs
```

## GitOps and autoscaling

These read custom resources from the cluster, so they need the matching read access (the Helm chart has a switch for each under `rbac.diagnostic`).

- `--enable-argocd`: Argo CD Applications, with sync and health state and the resources that are out of sync.
- `--enable-flux`: Flux Kustomizations and HelmReleases and their ready conditions.
- `--enable-keda`: KEDA ScaledObjects and ScaledJobs, triggers and scaling state.
- `--enable-karpenter`: Karpenter NodePools (limits, disruption budgets) and NodeClaims.

## Proxies and restricted networks

`--proxy` (or `HTTPS_PROXY`) routes outbound HTTP from tools, the AWS SDK and OTLP over HTTP. It does not apply to the Ollama client, the Kubernetes API, or OTLP over gRPC. Behind a forward proxy, export telemetry with `--otel-protocol` `http/protobuf`.
