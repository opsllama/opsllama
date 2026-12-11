# Deploying in a cluster

Run opsllama inside Kubernetes on a schedule with the Helm chart, use a bundled or existing Ollama, and install in networks without internet access.

## Install the chart

The chart always installs a ServiceAccount and the read-only diagnostic ClusterRole. A CronJob, a bundled Ollama, namespace-scoped recovery Roles and a long-running Deployment are each opt-in. The [chart README](../charts/opsllama/README.md) documents every value.

```bash
helm install opsllama oci://ghcr.io/opsllama/charts/opsllama \
  --namespace opsllama --create-namespace \
  --set cronjob.enabled=true \
  --set cronjob.schedule="*/30 * * * *" \
  --set cronjob.task="Check cluster health and report unhealthy workloads" \
  --set 'cronjob.args={--json,--enable-prometheus}'
```

## Key values

- `cronjob`: schedule, task prompt, extra args, concurrency policy (Forbid by default) and a 900-second deadline per run. Trigger one run by hand with `kubectl -n opsllama create job manual-check-1 --from=cronjob/opsllama-check` (the CronJob is named `<release>-check`).
- `ollama.mode`: `external` (default; set `ollama.url`) or `bundled` (deploys a pinned Ollama in the release namespace).
- `model`: the Ollama model tag to use.
- `serviceAccount.identity`: `irsa` (with `roleArn`), `podIdentity`, `secret` (static AWS credentials from a Secret) or `none`.
- `rbac.diagnostic`: extra read access for Helm, Argo CD, Flux, KEDA and Karpenter tools.
- `rbac.recovery`: namespace allow-list for recovery Roles; system namespaces and the release namespace are rejected.
- `skills`, `mcp`, `agentsContent`: mount runbooks, an `mcp.json` (prefer `mcp.secretName` when it holds tokens) and an `AGENTS.md`.
- `otel`: OTLP endpoint, protocol and TLS setting.
- `controller.enabled`: a long-running Deployment. Leave it off; the controller's watch loop has not shipped yet.

To install from a checkout instead of the registry, replace the OCI URL with `./charts/opsllama`.

## Air-gapped networks

opsllama needs no internet at runtime, but the model files must already be on disk. Pull the model on a connected machine, copy the Ollama models directory across, and import it on the target. Leave Datadog and New Relic off unless a proxy can reach them, and export telemetry over HTTP when going through a forward proxy.

```bash
# On a connected machine
./scripts/bootstrap-airgap.sh qwen3.8:27b ./models-export

# Copy ./models-export to the target, then restore it into ~/.ollama/models
```

For the full air-gap procedure, see [Air-gapped deployment](airgap.md).
