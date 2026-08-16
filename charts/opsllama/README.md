# opsllama Helm chart

Installs the [opsllama](https://github.com/devops-thiago/opsllama) autonomous SRE
diagnostic agent into a Kubernetes cluster so it can self-assess the cluster it
runs in with minimal operator intervention.

The chart provisions:

- An **`opsllama-controller` Deployment** (the long-running operator; the
  Diagnosis-CR watch loop lands with #58/#59 — until then set
  `controller.command`/`controller.args` to your desired entrypoint).
- A **ServiceAccount** with a configurable workload identity:
  **IRSA**, **EKS Pod Identity**, **static credentials via Secret**, or **none**.
- A read-only **diagnostic `ClusterRole`** covering every current diagnostic
  tool (pods, events, logs, workloads, metrics).
- Optional namespace-scoped **recovery `Role`s** granting `patch` on
  Deployments/DaemonSets/StatefulSets (rollout-restart only), restricted to an
  explicit allow-list.
- An optional **bundled Ollama Deployment** with GPU node-selector/tolerations
  (off by default — point the controller at an external Ollama instead).
- An optional **`AGENTS.md` ConfigMap** mounted into the controller.

## Quick start

```bash
# From a local checkout:
helm install opsllama ./charts/opsllama --namespace opsllama --create-namespace

# OCI publishing is not yet wired in CI; track progress in the repo issues.
```

A default install grants **diagnostic (read-only) permissions only**. Recovery
requires an explicit opt-in (`rbac.recovery.enabled=true` plus a namespace
allow-list).

## Examples

### EKS with IRSA + external Ollama

```yaml
serviceAccount:
  identity: irsa
  roleArn: arn:aws:iam::111122223333:role/opsllama   # created by the Terraform iam module (#62)
ollama:
  mode: external
  url: http://ollama.ml.svc.cluster.local:11434
```

```bash
helm install opsllama ./charts/opsllama -n opsllama --create-namespace -f values-eks.yaml
```

### EKS Pod Identity

```yaml
serviceAccount:
  identity: podIdentity
```

Then create the association out of band (substitute `<sa-name>` with the rendered
ServiceAccount name — derive it with
`helm template <release-name> ./charts/opsllama | grep 'serviceAccountName'`):

```bash
aws eks create-pod-identity-association \
  --cluster-name my-cluster --namespace <namespace> \
  --service-account <sa-name> --role-arn arn:aws:iam::111122223333:role/opsllama
```

### Non-EKS with static credentials

```bash
kubectl create secret generic opsllama-aws \
  --from-literal=AWS_ACCESS_KEY_ID=AKIA... \
  --from-literal=AWS_SECRET_ACCESS_KEY=... \
  --from-literal=AWS_REGION=us-east-1
```

```yaml
serviceAccount:
  identity: secret
  awsCredentialsSecret: opsllama-aws
```

### Enable recovery in specific namespaces

```yaml
rbac:
  recovery:
    enabled: true
    namespaces: ["payments", "checkout"]
```

This grants `patch` on workloads (rollout-restart) **only** in `payments` and
`checkout`. Namespaces listed in `rbac.excludeNamespaces`, any `kube-*`
namespace, and the release namespace are rejected. To also allow rollout-undo
(adds `list` on ReplicaSets/ControllerRevisions), set
`rbac.recovery.allowRolloutUndo=true`.

### Bundled Ollama on GPU nodes

```yaml
ollama:
  mode: bundled
  bundled:
    image: ollama/ollama:0.32.14
    nodeSelector:
      nvidia.com/gpu.present: "true"
    tolerations:
      - key: nvidia.com/gpu
        operator: Exists
        effect: NoSchedule
    resources:
      limits:
        nvidia.com/gpu: 1
    persistence:
      enabled: true
      size: 50Gi
```

When `ollama.mode=bundled`, the controller's `OPSLLAMA_OLLAMA_HOST` is wired to
the in-cluster bundled Service automatically.

### Provide AGENTS.md

Reference an existing ConfigMap (must contain an `AGENTS.md` key):

```yaml
agentsConfigMap: my-agents
```

…or let the chart create one from inline content:

```yaml
agentsContent: |
  # Agent instructions
  Prefer the least disruptive remediation.
```

The file is mounted at `/etc/opsllama/AGENTS.md` and exposed via
`OPSLLAMA_INSTRUCTIONS`.

## Values

| Key | Default | Description |
| --- | --- | --- |
| `nameOverride` | `""` | Override the chart name used in resource names. |
| `fullnameOverride` | `""` | Override the fully qualified release name. |
| `image.repository` | `ghcr.io/devops-thiago/opsllama` | Controller image repository. |
| `image.pullPolicy` | `IfNotPresent` | Controller image pull policy. |
| `image.tag` | `""` | Image tag (defaults to the chart `appVersion`). |
| `imagePullSecrets` | `[]` | Existing pull secrets for private registries. |
| `controller.replicas` | `1` | Number of controller replicas. |
| `controller.command` | `[]` | Entrypoint override (empty = image default). |
| `controller.args` | `[]` | Arguments for the controller container. |
| `controller.extraEnv` | `[]` | Extra raw `env` entries. |
| `controller.extraEnvFrom` | `[]` | Extra `envFrom` sources (ConfigMap/Secret refs). |
| `controller.resources` | requests 100m/128Mi/100Mi ephemeral-storage, limits 500m/512Mi/500Mi ephemeral-storage | Controller compute resources. |
| `controller.nodeSelector` | `{}` | Controller node selector. |
| `controller.tolerations` | `[]` | Controller tolerations. |
| `controller.affinity` | `{}` | Controller affinity rules. |
| `controller.podAnnotations` | `{}` | Pod annotations. |
| `controller.podLabels` | `{}` | Pod labels. |
| `controller.podSecurityContext` | runAsNonRoot, uid 65532, RuntimeDefault | Pod security context. |
| `controller.securityContext` | no-priv-esc, read-only rootfs, drop ALL | Container security context. |
| `serviceAccount.create` | `true` | Create the ServiceAccount. |
| `serviceAccount.name` | `""` | ServiceAccount name (generated from release name when `create=true` and empty; required when `create=false`). |
| `serviceAccount.identity` | `none` | `irsa` \| `podIdentity` \| `secret` \| `none`. |
| `serviceAccount.roleArn` | `""` | IAM role ARN to annotate the SA with. Required when `identity=irsa` and `create=true`; ignored when `create=false` (pre-existing SA must already carry the annotation). |
| `serviceAccount.awsCredentialsSecret` | `""` | Existing AWS creds Secret (required when `identity=secret`). |
| `serviceAccount.annotations` | `{}` | Extra ServiceAccount annotations. |
| `rbac.create` | `true` | Create RBAC resources. |
| `rbac.diagnostic.enabled` | `true` | Create the read-only diagnostic ClusterRole + binding. |
| `rbac.recovery.enabled` | `false` | Create namespace-scoped recovery Roles. |
| `rbac.recovery.namespaces` | `[]` | Allow-list of namespaces for recovery grants. |
| `rbac.recovery.allowRolloutUndo` | `false` | Also grant `list` on ReplicaSets/ControllerRevisions (needed for rollout-undo). Off keeps the Role rollout-restart-only. |
| `rbac.excludeNamespaces` | `[kube-system, kube-public, kube-node-lease]` | Namespaces rejected from recovery grants. |
| `ollama.mode` | `external` | `external` \| `bundled`. |
| `ollama.url` | `http://ollama:11434` | External Ollama URL. Required (non-empty) when `mode=external`; ignored when `mode=bundled`. |
| `ollama.bundled.image` | `ollama/ollama:0.32.14` | Bundled Ollama image. Pinned to a released tag, not `latest`. |
| `ollama.bundled.pullPolicy` | `IfNotPresent` | Bundled Ollama pull policy. |
| `ollama.bundled.port` | `11434` | Bundled Ollama service port. |
| `ollama.bundled.nodeSelector` | `{nvidia.com/gpu.present: "true"}` | Bundled Ollama node selector. |
| `ollama.bundled.tolerations` | `[]` | Bundled Ollama tolerations. |
| `ollama.bundled.resources` | `{limits: {nvidia.com/gpu: 1}}` | Bundled Ollama resources. |
| `ollama.bundled.modelsPath` | `/models` | Model store directory, exported as `OLLAMA_MODELS`. Relocated off the image's `/root/.ollama` default so a non-root user can write to it. |
| `ollama.bundled.podSecurityContext` | non-root `65532`, `fsGroup: 65532`, `RuntimeDefault` | Pod security context for bundled Ollama. Set `runAsNonRoot: false` if you swap in an image that requires root. |
| `ollama.bundled.securityContext` | drops `ALL` caps, no privilege escalation | Container security context for bundled Ollama. |
| `ollama.bundled.persistence.enabled` | `false` | Persist models in a PVC (emptyDir when off). |
| `ollama.bundled.persistence.size` | `50Gi` | PVC size when persistence is enabled. |
| `ollama.bundled.persistence.storageClass` | `""` | PVC storage class (cluster default when empty). |
| `agentsConfigMap` | `""` | Name of an existing ConfigMap with an `AGENTS.md` key. |
| `agentsContent` | `""` | Inline `AGENTS.md` content (chart creates the ConfigMap). |

## Validation

```bash
helm lint charts/opsllama
helm template opsllama charts/opsllama | kubeconform -strict -summary
```

The chart fails fast (via `helm template`/`helm install`) when:

- `serviceAccount.identity` is not one of the four supported values,
- `identity=irsa` without `roleArn` when `serviceAccount.create=true`,
- `identity=secret` without `awsCredentialsSecret`,
- a `rbac.recovery.namespaces` entry is also in `rbac.excludeNamespaces`,
- `ollama.mode` is neither `external` nor `bundled`.
