# Air-gapped deployment

`opsllama` is built for a **local Ollama server** (`http://localhost:11434` by default). External LLM APIs (OpenAI, Anthropic, Gemini) are not supported. Any local Ollama model with tool calling works (`qwen3.8:27b` below is just an example; `--model` and `--num-ctx` are configurable).

The Ollama client makes HTTP calls to `--ollama-host` and needs no public internet access at runtime, though models must already exist on disk. Running `ollama pull` contacts `registry.ollama.ai` and requires outbound internet access on the build machine. If you later point `--ollama-host` outside `localhost`, keep it on a trusted private network (VPC, VPN, or localhost) with TLS and access control, since cluster diagnostics are sent to that endpoint.

This guide covers two air-gapped setups:

| Scenario | Connectivity | Model transfer | AWS / K8s access |
|----------|--------------|----------------|------------------|
| **Local machine with VPN** | AWS APIs via VPN; general internet blocked or restricted | Pre-pull models over the VPN on a build machine; run Ollama locally | `--cluster` + `--region` via VPN |
| **Inside-AWS private network** | VPC endpoints for AWS APIs; no internet gateway | Transfer models from a build machine via `scp`, USB, or S3 | `--cluster` + `--region` via VPC endpoints |

Neither setup assumes fixed infrastructure IDs or specific proxy software.

---

## Pre-pulling models

On a **build machine** with internet access (or VPN access to `registry.ollama.ai`):

```bash
# Install Ollama (https://ollama.com) if not already present
ollama pull qwen3.8:27b
```

Verify the model is available:

```bash
ollama list
```

You should see `qwen3.8:27b` (or your chosen model) in the output.

To automate pull, verify, and package in one step, use the bootstrap script:

```bash
./scripts/bootstrap-airgap.sh qwen3.8:27b ./models-export
```

---

## Transferring models

Where Ollama stores models depends on how it runs: `~/.ollama/models` when it runs as your user, and `/usr/share/ollama/.ollama/models` for the standard Linux service install. `OLLAMA_MODELS` overrides both. The commands below and `bootstrap-airgap.sh` read `~/.ollama/models` unless `OLLAMA_MODELS` is set, so on a build machine where Ollama runs as a Linux service, set `OLLAMA_MODELS` to the service's model store first (for example `export OLLAMA_MODELS=/usr/share/ollama/.ollama/models`).

Export the directory on the build machine:

```bash
OLLAMA_MODELS_DIR="${OLLAMA_MODELS:-${HOME}/.ollama/models}"
tar -C "$(dirname "$OLLAMA_MODELS_DIR")" -czf ollama-models.tar.gz "$(basename "$OLLAMA_MODELS_DIR")"
```

Transfer the archive to the air-gapped target using any available channel:

- `scp` over a bastion or VPN jump host
- Removable media (USB)
- Internal object storage (e.g. S3 in a shared-services account, then copy into the private VPC)

### Import on the target machine

1. Stop the Ollama service if it is running.
2. Extract the archive into the parent of the model directory that the Ollama service on the target uses. The archive holds one top-level directory, named after the build machine's model directory (normally `models`), so extracting into the model directory itself leaves you with `models/models`:

```bash
OLLAMA_MODELS_DIR="${OLLAMA_MODELS:-${HOME}/.ollama/models}"
mkdir -p "$(dirname "$OLLAMA_MODELS_DIR")"
tar -C "$(dirname "$OLLAMA_MODELS_DIR")" -xzf ollama-models.tar.gz
```

The destination does not have to match the build machine's path. Set `OLLAMA_MODELS` in the shell above to the target's model store before running the commands. If that is a custom location (for example `/data/ollama/models`), also add `OLLAMA_MODELS` to the Ollama service environment and make sure the service user can read the files.

3. Start Ollama and confirm the model is present:

```bash
ollama list
ollama run qwen3.8:27b "hello"   # quick smoke test
```

4. Run opsllama against the local Ollama server (default `http://localhost:11434`):

```bash
opsllama "Summarize pod health in namespace payments" --kubeconfig /path/to/kubeconfig
```

---

## Disabling external tools

All capability gates are **off by default**. In a fully air-gapped environment, leave external integrations disabled unless you have a path to reach them (VPN, VPC endpoints, or forward proxy).

### Tools that require outbound internet

These integrations call external SaaS APIs or the public internet. Do **not** enable them unless connectivity exists:

| Flag | Requires |
|------|----------|
| `--enable-datadog` | Datadog API (`--datadog-url`, default `https://api.datadoghq.com`) |
| `--enable-newrelic` | New Relic GraphQL API (`--newrelic-url`) |
| `--enable-prometheus` | Reachable Prometheus HTTP endpoint (`--prometheus-url`) — internet only if the endpoint is outside your network |

### AWS provider tools (require AWS API access, not public internet)

These call AWS APIs. They work in a private VPC **with VPC endpoints** (or via VPN to AWS) — they do not need `registry.ollama.ai` or SaaS APIs:

| Flag | AWS services used |
|------|-------------------|
| `--enable-cloudwatch` | CloudWatch, CloudWatch Logs, DynamoDB, ELBv2 |
| `--enable-rds` | RDS, Performance Insights, CloudWatch |
| `--enable-ec2` | EC2, CloudWatch |
| `--enable-ecs` | ECS, CloudWatch |
| `--enable-sqs` | SQS, CloudWatch |
| `--enable-elasticache` | ElastiCache, CloudWatch |
| `--enable-opensearch` | OpenSearch Service, CloudWatch |
| `--enable-msk` | MSK, CloudWatch |
| `--enable-lambda` | Lambda, CloudWatch Logs |

All AWS gates require `--region` and valid AWS credentials (instance role, IRSA, or static keys).

### Baseline registry (no `--enable-*` flags)

These tools are always registered. They do not require SaaS APIs or `registry.ollama.ai` at runtime:

| Category | Tools | Connectivity |
|----------|-------|--------------|
| Kubernetes | All `k8s_*` diagnostic tools | Kubernetes API |
| Helm (read-only) | `helm_list_releases`, `helm_get_values`, `helm_get_manifest`, `helm_release_history` | Kubernetes API |
| EKS metadata | `eks_list_clusters`, `eks_describe_cluster` | AWS EKS API (requires `--cluster` or an AWS `--enable-*` gate; `--region` + credentials; VPC endpoints suffice — no public internet) |

On the kubeconfig path without any AWS provider gate, `eks_*` tools return a missing-AWS-client message. AWS clients are built for `--cluster` (EKS mode) or when any AWS provider gate is enabled (e.g. `--enable-cloudwatch`); in the latter case `eks_*` works on kubeconfig runs too. Setting `--region` and credentials alone does not build AWS clients.

### Opt-in gates (Kubernetes API only)

These require their `--enable-*` flag and talk to the Kubernetes API — no internet beyond cluster access:

| Flag | Tools |
|------|-------|
| `--enable-argocd` | `argo_list_apps`, `argo_get_app` (Argo CD CRDs in-cluster) |
| `--enable-flux` | `flux_list_kustomizations`, `flux_list_helmreleases` |
| `--enable-keda` | KEDA ScaledObject / ScaledJob tools |
| `--enable-karpenter` | Karpenter NodePool / NodeClaim tools |
| `--enable-rollout-restart` | `k8s_rollout_restart`, `k8s_watch_rollout_status` |
| `--enable-rollout-undo` | `k8s_rollout_undo` |
| `--enable-helm-rollback` | `helm_rollback` |

**Prometheus** (`--enable-prometheus`) is offline-capable when `--prometheus-url` points to an in-cluster or on-prem endpoint (e.g. `http://prometheus.monitoring.svc:9090`). It does not require public internet by itself.

### Minimal air-gapped example

```bash
opsllama "Why are pods crashing in namespace payments?" \
  --kubeconfig /path/to/kubeconfig \
  --context prod \
  --namespace payments
```

No `--enable-*` flags — the baseline registry (`k8s_*`, Helm read-only, and `eks_*`) is active. For kubeconfig-only runs, rely on `k8s_*` and Helm tools; use `--cluster` (EKS mode) if you need `eks_*` metadata tools.

---

## Proxy configuration

When **limited** outbound connectivity exists (e.g. a corporate forward proxy or jump host), you can route external HTTP traffic through a proxy.

### `--proxy` flag (recommended)

Use **`--proxy`** / `OPSLLAMA_PROXY` to set a proxy URL for outbound HTTP clients. It takes precedence over `HTTPS_PROXY` and applies to Datadog, New Relic, Prometheus, OTLP over HTTP (`http/protobuf`), AWS SDK calls (including EKS kubeconfig auth), and Google OAuth2 token requests for GKE kubeconfigs (`gke-gcloud-auth-plugin`). It does **not** affect Kubernetes API traffic or OTLP over gRPC.

Supported schemes: `http`, `https`, and `socks5`.

```bash
opsllama "diagnose failing pods" \
  --kubeconfig /path/to/kubeconfig \
  --proxy http://proxy.corp.example:8080 \
  --enable-datadog \
  --datadog-headers "DD-API-KEY=...,DD-APPLICATION-KEY=..."
```

If the proxy intercepts TLS, point the AWS SDK at your CA certificates with `AWS_CA_BUNDLE` or `ca_bundle` in your AWS profile. AWS calls then go through `--proxy` and trust those certificates.

### Environment variables (fallback)

When `--proxy` is not set, outbound HTTP clients honor standard proxy environment variables:

```bash
export HTTPS_PROXY=http://proxy.corp.example:8080
export HTTP_PROXY=http://proxy.corp.example:8080
export NO_PROXY=localhost,127.0.0.1,.svc,.cluster.local
```

`NO_PROXY` ensures local services (Ollama at `localhost:11434`, in-cluster Prometheus) bypass the proxy when you rely on `HTTPS_PROXY` / `HTTP_PROXY`. **`--proxy` does not honor `NO_PROXY`** — it routes all outbound HTTP through the configured proxy URL.

---

## OTLP protocol choice

When exporting traces and metrics to an OTLP collector behind an HTTP forward proxy, use **`http/protobuf`** — not gRPC (the default).

| Protocol | Proxy support |
|----------|---------------|
| `grpc` (default) | Does **not** honor `HTTPS_PROXY` or `--proxy`; requires a separate gRPC proxy setup |
| `http/protobuf` | Honors `--proxy`, `HTTPS_PROXY`, and forward HTTP proxies |

```bash
opsllama "diagnose failing pods" \
  --kubeconfig /path/to/kubeconfig \
  --proxy http://proxy.corp.example:8080 \
  --otel-endpoint otel-collector.monitoring.svc:4318 \
  --otel-protocol http/protobuf \
  --otel-insecure
```

Set `--proxy` (or `HTTPS_PROXY` as a fallback) before starting opsllama so OTLP HTTP exporters route through the proxy. Use port `4318` for HTTP OTLP (gRPC typically uses `4317`).

---

## Component connectivity summary

| Component | Internet required? | Notes |
|-----------|-------------------|-------|
| Ollama client (opsllama → Ollama) | No | Local HTTP to `--ollama-host` (default `http://localhost:11434`) |
| Ollama server (model pull) | Yes, at install time | Pre-pull or transfer models; no pull needed at runtime |
| Kubernetes API | No | Requires network path to API server (VPN, bastion, or in-VPC) |
| Google OAuth2 (GKE kubeconfig auth) | No* | *When using a `gke-gcloud-auth-plugin` kubeconfig, tokens are fetched in-process from `oauth2.googleapis.com` (requires Private Google Access or a forward proxy via `--proxy` / `HTTPS_PROXY`), or from the GCE/GKE metadata server on GCP hosts |
| `AWS APIs` | No* | *Requires AWS network path (VPC endpoints or VPN), not public internet |
| Datadog / New Relic | Yes | SaaS APIs on the public internet |
| Prometheus | Depends | Offline if endpoint is in-cluster or on-prem |
| OTLP collector | Depends | Offline if collector is in-cluster; use `http/protobuf` behind HTTP proxies |

---

## Validation checklist

Run these steps on the air-gapped target before relying on opsllama in production:

1. **Ollama**
   - [ ] `ollama list` shows the expected model
   - [ ] `curl -s http://localhost:11434/api/tags` returns JSON with the model
   - [ ] `ollama run <model> "ping"` returns a response

2. **opsllama binary**
   - [ ] `opsllama --help` runs without error
   - [ ] `opsllama "list namespaces"` (or a simple K8s query) completes with `--kubeconfig` / `--cluster`

3. **Kubernetes access**
   - [ ] `kubectl --kubeconfig <path> get nodes` succeeds
   - [ ] RBAC: identity is in the `opsllama-readonly` group (see [Permissions](permissions.md))

4. **AWS access** (if using `--cluster` or AWS tools)
   - [ ] `aws sts get-caller-identity` succeeds
   - [ ] `aws eks describe-cluster --name <cluster> --region <region>` succeeds
   - [ ] VPC endpoints or VPN path verified for required services

5. **Disabled external tools**
   - [ ] Confirm `--enable-datadog`, `--enable-newrelic` are **not** set unless SaaS connectivity exists
   - [ ] Only enable AWS gates (`--enable-cloudwatch`, etc.) that match available VPC endpoints

6. **OTLP** (if configured)
   - [ ] `--otel-protocol http/protobuf` set when using an HTTP forward proxy
   - [ ] Traces appear in the collector (check collector logs or backend)

7. **Proxy** (if used)
   - [ ] `--proxy` set, or `HTTPS_PROXY` exported with `NO_PROXY` for local/in-cluster endpoints
   - [ ] External API test succeeds through the proxy
   - [ ] When using env-var proxying (`HTTPS_PROXY`), confirm Ollama (`localhost:11434`) and in-cluster endpoints are listed in `NO_PROXY`
   - [ ] When using `--proxy`, confirm external HTTP APIs route correctly; `--proxy` does not affect the Ollama client (local `localhost:11434` calls are unchanged)

8. **Cold start**
   - [ ] Reboot the target with outbound internet still blocked, without exporting anything in a shell first
   - [ ] Ollama starts on its own and `ollama list` shows the model (this catches `OLLAMA_MODELS` or `OLLAMA_HOST` set in your shell during the restore but not in the Ollama service)
   - [ ] One real query, with the same flags and `--enable-*` options your scheduled job uses, completes
   - [ ] On Helm installs: delete the opsllama and Ollama pods instead, and repeat the two checks above

---

## Related

- [README — Quick start](../README.md#quick-start)
- [CLI parameters — Capabilities](parameters.md#capabilities)
- [scripts/bootstrap-airgap.sh](../scripts/bootstrap-airgap.sh) — automate model pull and packaging
