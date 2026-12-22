# Permissions

The exact Kubernetes RBAC and AWS IAM permissions opsllama needs for read-only diagnosis, and the extra ones for recovery actions.

## Kubernetes: read-only (required)

Bind this ClusterRole to the identity opsllama runs as. It covers every always-on Kubernetes tool. The Helm chart creates it for you.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: opsllama-readonly
rules:
  - apiGroups: [""]
    resources: ["pods", "pods/log", "nodes", "events", "services", "endpoints",
                "resourcequotas", "persistentvolumeclaims", "namespaces"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["apps"]
    resources: ["deployments", "daemonsets", "statefulsets", "replicasets",
                "controllerrevisions"]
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

The binding above targets a group named `opsllama-readonly`. Bind a user or a ServiceAccount instead if that is how your cluster maps identities.

## Kubernetes: optional read access

Helm release tools read release Secrets, so they need `get` and `list` on Secrets. That is off by default in the chart (`rbac.diagnostic.helm`) because it is a broad grant. Argo CD, Flux, KEDA and Karpenter tools need read access to their custom resources (`rbac.diagnostic.argocd`, `flux`, `keda`, `karpenter`).

## Kubernetes: recovery (optional)

Grant this Role only in the namespaces where you allow writes. It adds `patch` on workloads, plus `list` on ReplicaSets and ControllerRevisions for rollout undo. It does not grant `get` on workloads; that comes from the read-only ClusterRole, so an identity that uses `--enable-rollout-restart` or `--enable-rollout-undo` needs both.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: opsllama-recovery
  namespace: payments
rules:
  - apiGroups: ["apps"]
    resources: ["deployments", "daemonsets", "statefulsets"]
    verbs: ["patch"]
  - apiGroups: ["apps"]
    resources: ["replicasets", "controllerrevisions"]
    verbs: ["list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: opsllama-recovery
  namespace: payments
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: opsllama-recovery
subjects:
  - kind: Group
    name: opsllama-recovery
    apiGroup: rbac.authorization.k8s.io
```

opsllama also checks the namespace itself before any write: `k8s_rollout_restart`, `k8s_rollout_undo` and `helm_rollback` refuse to act outside the union of `--namespace` and `--write-namespaces`, and with neither flag set every write is refused. [Recovery actions](recovery-actions.md) covers that check.

`--enable-helm-rollback` is not covered by this Role. A Helm rollback rewrites whatever the release contains, so the identity needs write access to those resources, and `delete` on them if you add `--enable-helm-rollback-delete-stale`.

## AWS IAM

AWS access is needed in two cases: connecting to EKS with `--cluster`, and the AWS service tools behind `--enable-*` flags. Both need `--region` and credentials from the standard AWS chain (`--profile`, environment variables, SSO, IRSA or EKS Pod Identity). A run against a kubeconfig cluster with no AWS flags makes no AWS calls.

### EKS: find the cluster and log in

With `--cluster`, opsllama calls `eks:DescribeCluster` for the endpoint and CA, then signs a token for the Kubernetes API with your AWS identity. The always-on `eks_list_clusters` tool also uses `eks:ListClusters`.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    { "Effect": "Allow", "Resource": "*",
      "Action": ["eks:DescribeCluster", "eks:ListClusters"] }
  ]
}
```

The same AWS identity then needs Kubernetes permissions inside the cluster. Create an EKS access entry that puts it in the `opsllama-readonly` group, so the ClusterRole above applies. Use a `role/<role>` ARN if you sign in with a role:

```bash
aws eks create-access-entry \
  --cluster-name <cluster> \
  --principal-arn arn:aws:iam::<account>:user/<user> \
  --type STANDARD \
  --kubernetes-groups opsllama-readonly
```

You can attach the AWS-managed `AmazonEKSViewPolicy` instead, but it follows the Kubernetes `view` role, which leaves out cluster-scoped resources such as nodes. Node and metrics tools then come back `blocked`.

```bash
aws eks associate-access-policy \
  --cluster-name <cluster> \
  --principal-arn arn:aws:iam::<account>:user/<user> \
  --policy-arn arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy \
  --access-scope type=cluster
```

On clusters that still use the `aws-auth` ConfigMap, map the identity to the groups bound above:

```yaml
mapUsers:
  - userarn: arn:aws:iam::<account>:user/<user>
    username: opsllama
    groups:
      - opsllama-readonly      # required for all runs
      # - opsllama-recovery    # add when using rollout restart or rollout undo
```

### AWS service tools

Each service flag needs read-only access to that service. AWS managed read-only policies cover most of them:

| Flag | Managed policy | Not covered by it |
| --- | --- | --- |
| `--enable-cloudwatch` | `CloudWatchReadOnlyAccess`, `AmazonDynamoDBReadOnlyAccess`, `ElasticLoadBalancingReadOnly` | |
| `--enable-ec2` | `AmazonEC2ReadOnlyAccess`, `CloudWatchReadOnlyAccess` | `ec2:GetConsoleOutput`, used by `ec2_get_console_output` |
| `--enable-ecs` | None exists for ECS. Use the policy below. | |
| `--enable-lambda` | `AWSLambda_ReadOnlyAccess`, `CloudWatchReadOnlyAccess` | |
| `--enable-rds` | `AmazonRDSReadOnlyAccess`, `AmazonRDSPerformanceInsightsReadOnly`, `CloudWatchReadOnlyAccess` | |
| `--enable-sqs` | `AmazonSQSReadOnlyAccess`, `CloudWatchReadOnlyAccess` | |
| `--enable-elasticache` | `AmazonElastiCacheReadOnlyAccess`, `CloudWatchReadOnlyAccess` | |
| `--enable-opensearch` | `AmazonOpenSearchServiceReadOnlyAccess`, `CloudWatchReadOnlyAccess` | `es:ESHttpGet`, used by `opensearch_get_cluster_health` |
| `--enable-msk` | `AmazonMSKReadOnlyAccess`, `CloudWatchReadOnlyAccess` | |

Every service flag also needs CloudWatch read access, because each service's metric tools read CloudWatch (`cloudwatch:GetMetricData`) and the log tools run Logs Insights queries. `CloudWatchReadOnlyAccess` supplies it on every row except `--enable-ecs`, where the policy below includes it.

For a narrower grant, these are the actions the tools call.

`--enable-cloudwatch` (CloudWatch metrics, alarms and Logs Insights, DynamoDB, ALB target health). `DescribeTargetGroups` and `DescribeLoadBalancers` are there for the ALB name lookups:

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

`--enable-ecs`:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "ECSRead",
      "Effect": "Allow",
      "Action": [
        "ecs:DescribeServices",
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

`--enable-lambda`:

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
        "lambda:ListEventSourceMappings",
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

`--enable-opensearch`. `opensearch_get_cluster_health` sends one SigV4-signed `GET` to the domain's `_cluster/health` endpoint, which is what `es:ESHttpGet` is for. The endpoint comes from `DescribeDomain`, never from the model. The tools do not read or write indices or documents and do not call `_cat` or admin endpoints.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "OpenSearchRead",
      "Effect": "Allow",
      "Action": [
        "es:DescribeDomain",
        "es:ESHttpGet",
        "cloudwatch:GetMetricData"
      ],
      "Resource": "*"
    }
  ]
}
```

`--enable-msk`. The tools describe cluster topology and read metrics. They do not manage clusters or topics and do not produce or consume records. Broker and consumer-lag metrics exist only when the cluster has enhanced monitoring turned on; the tools say so when a metric is missing.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "MSKDiagnostics",
      "Effect": "Allow",
      "Action": [
        "kafka:DescribeCluster",
        "kafka:GetBootstrapBrokers",
        "cloudwatch:GetMetricData"
      ],
      "Resource": "*"
    }
  ]
}
```

Actions for the remaining flags:

| Flag | Actions (each also needs `cloudwatch:GetMetricData`) |
| --- | --- |
| `--enable-rds` | `rds:DescribeDBInstances`, `rds:DescribeDBClusters`, `rds:DescribeEvents`, `rds:DescribePendingMaintenanceActions`, `pi:GetResourceMetrics`, `pi:DescribeDimensionKeys`, `pi:GetDimensionKeyDetails`, `logs:StartQuery`, `logs:GetQueryResults`, `logs:StopQuery` |
| `--enable-ec2` | `ec2:DescribeInstances`, `ec2:DescribeInstanceStatus`, `ec2:GetConsoleOutput`, `ec2:DescribeSpotInstanceRequests` |
| `--enable-sqs` | `sqs:GetQueueUrl`, `sqs:GetQueueAttributes`, `sqs:ListDeadLetterSourceQueues` |
| `--enable-elasticache` | `elasticache:DescribeCacheClusters`, `elasticache:DescribeEvents` |

## GKE, AKS and exec-based kubeconfigs

opsllama never executes kubeconfig `exec` plugins or legacy `auth-provider` blocks. Only three exact plugin forms are recognised and replaced in-process:

- **`gke-gcloud-auth-plugin`** (exact command name, no extra `args` or custom `env`): opsllama ignores the binary and fetches bearer tokens in-process from Google Application Default Credentials (`GOOGLE_APPLICATION_CREDENTIALS`, `gcloud auth application-default login`, or the GCE/GKE metadata server).
- **`aws eks get-token --cluster-name <name>`** (bare command or absolute path, including `.exe`; both `--flag value` and `--flag=value`): optional `--region`, `--profile`, and `--output json` (before or after `eks get-token`), and `AWS_PROFILE`, `AWS_REGION`, or `AWS_DEFAULT_REGION` in `env`. Tokens are generated and refreshed in-process via presigned AWS STS `GetCallerIdentity` requests. `--role-arn` is rejected with an actionable error (configure `role_arn` and `source_profile` in your AWS profile instead).
- **`aws-iam-authenticator token -i <name>`** (or `--cluster-id <name>`; bare command or absolute path, including `.exe`; both flag forms): optional `--region`, and `AWS_PROFILE`, `AWS_REGION`, or `AWS_DEFAULT_REGION` in `env`. `-r` / `--role` is rejected with an actionable error.

Every other `exec` plugin (including AKS `kubelogin`, planned for a later release), unknown flags, disallowed `env` variables, every `auth-provider` block, and any `proxy-url` on the selected cluster entry are rejected. Only the selected context's user and cluster entries are checked; other contexts in the same file are ignored.

That leaves these ways to connect:

- Google GKE: use the kubeconfig written by `gcloud container clusters get-credentials` with Google Application Default Credentials configured. No `gke-gcloud-auth-plugin` binary is needed or executed.
- Amazon EKS: use the kubeconfig written by `aws eks update-kubeconfig` (or `aws-iam-authenticator token -i <name>`), or skip the kubeconfig and pass `--cluster <name> --region <region>`. No `aws` or `aws-iam-authenticator` binary is needed or executed.
- Any platform (including AKS until `kubelogin` support lands): run opsllama in the cluster with the [Helm chart](deploying.md). The pod's ServiceAccount is used automatically.
- Any platform, from your workstation: make a kubeconfig that holds a short-lived ServiceAccount token.

For the third option, with `kubectl` already logged in to the cluster and the read-only ClusterRole applied:

```bash
kubectl create serviceaccount opsllama -n default
kubectl create clusterrolebinding opsllama-readonly-sa \
  --clusterrole=opsllama-readonly --serviceaccount=default:opsllama

# Copy the current cluster entry into its own file, without the exec user
kubectl config view --minify --flatten > opsllama.kubeconfig
kubectl --kubeconfig opsllama.kubeconfig config unset users
kubectl --kubeconfig opsllama.kubeconfig config set-credentials opsllama \
  --token="$(kubectl create token opsllama -n default --duration 1h)"
kubectl --kubeconfig opsllama.kubeconfig config set-context --current --user=opsllama

opsllama "Why are pods failing in payments?" --namespace payments \
  --kubeconfig opsllama.kubeconfig
```

The token expires after an hour. To clean up:

```bash
rm opsllama.kubeconfig
kubectl delete clusterrolebinding opsllama-readonly-sa
kubectl delete serviceaccount opsllama -n default
```
