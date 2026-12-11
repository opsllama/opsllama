<p align="center">
  <img src="docs/assets/logo.png" alt="opsllama" width="200">
</p>

# opsllama

**opsllama** is a Go CLI for SREs and platform engineers that investigates Kubernetes and AWS incidents with a local model served by Ollama. The model works only through typed, read-only API tools, and each run ends with a schema-validated report that ties its evidence to the tool calls that produced it.

<p align="center">
  <a href="https://github.com/opsllama/opsllama/actions/workflows/ci.yml"><img src="https://github.com/opsllama/opsllama/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://codecov.io/gh/opsllama/opsllama"><img src="https://codecov.io/gh/opsllama/opsllama/branch/main/graph/badge.svg" alt="Coverage" /></a>
  <a href="https://sonarcloud.io/dashboard?id=opsllama_opsllama"><img src="https://sonarcloud.io/api/project_badges/measure?project=opsllama_opsllama&metric=alert_status" alt="Quality Gate" /></a>
  <a href="https://securityscorecards.dev/viewer/?uri=github.com/opsllama/opsllama"><img src="https://api.securityscorecards.dev/projects/github.com/opsllama/opsllama/badge" alt="OpenSSF Scorecard" /></a>
  <a href="https://www.bestpractices.dev/projects/17723"><img src="https://www.bestpractices.dev/projects/17723/badge" alt="OpenSSF Best Practices" /></a>
  <a href="https://github.com/opsllama/opsllama/releases"><img src="https://img.shields.io/github/v/release/opsllama/opsllama" alt="Release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/opsllama/opsllama" alt="License" /></a>
</p>

It inspects cluster resources, events, metrics, and logs through typed API clients, and no cluster data is sent to a hosted LLM API. Shell commands (`os/exec`, `syscall`) are banned in agent and tool packages, and recovery actions such as rollout restarts or Helm rollbacks stay disabled unless explicitly enabled and scoped to target namespaces.

What each run does:
1. Checks cluster nodes, workloads, events, metrics, and logs across Kubernetes and optional AWS integrations.
2. Uses your local Ollama model to inspect failures and gather tool-backed evidence.
3. Executes gated recovery actions (rollout restart, rollout undo, or Helm rollback) only when explicitly enabled.
4. Writes JSONL audit events recording tool calls, target resources, and outcomes.

Full documentation is in [`docs/`](docs/README.md) and at [opsllama.ai/docs](https://opsllama.ai/docs/), including the [tools reference](docs/tools.md), [permissions](docs/permissions.md) and [CLI parameters](docs/parameters.md).

---

## Quick start

**Minimum requirements:** an 8 GB GPU running `qwen3.5:4b-q4_K_M` at `--num-ctx 32768`. In the [small-model benchmark](docs/benchmarks/2026-12-11-small-models.md) it found the cause in 14 of 15 core runs and used about 4 to 5 GB of GPU memory. With 24 GB or more, use the default `qwen3.8:27b` at the full context, which found the cause in all 15. We haven't benchmarked CPU-only machines or Apple Silicon yet.

```bash
# 1. Install the CLI binary
go install github.com/opsllama/opsllama/cmd/opsllama@latest

# 2. Install Ollama (https://ollama.com) and pull a supported model
ollama pull qwen3.8:27b
#    On an 8 GB GPU: ollama pull qwen3.5:4b-q4_K_M, then add
#    --model qwen3.5:4b-q4_K_M --num-ctx 32768 to the commands below

# 3. Run a read-only investigation against your current kubeconfig context
#    (kind, minikube, or any cluster kubectl can reach; no AWS account needed)
opsllama "Why are pods in the 'payments' namespace failing?" --namespace payments
```

Pick a different cluster with `--kubeconfig` and `--context`. For EKS, opsllama
can fetch the cluster endpoint and token through AWS instead of a kubeconfig:

```bash
opsllama "Why are pods in the 'payments' namespace failing?" \
  --namespace payments --cluster prod-east --region us-east-1
```

AWS service tools (RDS, SQS, CloudWatch and others) stay off until you turn
them on with their `--enable-*` flag; see [Capability gates](#capability-gates).

### Sample run and report

Below is a real read-only investigation captured with [`scripts/demo.sh`](scripts/demo.sh) on a disposable `kind` cluster (`oomkilled` + `crashloop` scenarios) using `qwen3.8:27b` (`--num-ctx 131072`):

<p align="center">
  <img src="docs/assets/demo.gif" alt="opsllama read-only investigation of an OOMKilled pod in sre-demo" width="840">
</p>

Trimmed `final_report` output (`--json`; see [`docs/examples/oom-demo.md`](docs/examples/oom-demo.md) for the run metadata, executed tool calls, and full JSON in [`docs/examples/oom-demo-report.json`](docs/examples/oom-demo-report.json)):

```json
{
  "status": "findings_only",
  "summary": "oom-app (pod sre-demo/oom-app-55f64b45f7-whk5j, container \"app\", image polinux/stress:latest) is restarting because the kernel OOM-killed it: last termination reason \"OOMKilled\" with exit code 137 at 2026-12-10T13:36:22Z, and the kubelet is now in CrashLoopBackOff (\"Back-off restarting failed container app\").",
  "evidence": [
    {
      "tool": "k8s_list_restarted_pods",
      "finding": "oom-app-55f64b45f7-whk5j container app: restart_count=1, last_reason=\"OOMKilled\", exit_code=137, last_finished 2026-12-10T13:36:22Z"
    },
    {
      "tool": "k8s_get_pod",
      "finding": "Pod phase=Running, container app state=waiting reason=\"CrashLoopBackOff\", image polinux/stress:latest, memory request and limit both 50Mi, cpu request/limit 100m"
    },
    {
      "tool": "k8s_get_pod_restart_evidence",
      "finding": "Warning event \"Back-off restarting failed container app in pod oom-app-55f64b45f7-whk5j_sre-demo\"; previous logs show 'stress: info: [1] dispatching hogs: 0 cpu, 0 io, 1 vm, 0 hdd'"
    },
    {
      "tool": "k8s_list_nodes",
      "finding": "Node opsllama-demo-control-plane Ready=True, MemoryPressure=False (\"kubelet has sufficient memory available\"), DiskPressure=False, PIDPressure=False"
    }
  ],
  "hypotheses": [
    {
      "claim": "The exact memory amount needed is unknown because metrics-server/Prometheus are unavailable in this cluster",
      "confirm_by": "Enable metrics or run a bounded stress VM hog (e.g., --vm-bytes) and observe container_memory_working_set_bytes to size the limit appropriately"
    }
  ],
  "next_action": "Raise the oom-app container memory limit/request above its actual working-set usage (e.g., to 256Mi–1Gi) or reduce/remove the stress VM hog so usage stays under the limit; then verify the pod stops OOMKilling.",
  "confidence": "high"
}
```

### Example investigations

Ask in plain language. The shipped [example skills](examples/skills) give the
model a step-by-step runbook for common incidents:

| Ask something like | Runbook used |
|--------------------|--------------|
| "Why is `checkout` in CrashLoopBackOff?" or "Why was this container OOMKilled?" | `crashloop-oom-triage` |
| "Why are these pods stuck in Pending?" | `pending-pod-scheduling` |
| "Why is this service returning 503s?" | `service-5xx-endpoints` |
| "Why are pods being evicted from node X?" | `node-pressure-evictions` |
| "Why can't my GPU pods schedule?" or "Why did training hit CUDA OOM?" | `gpu-triage` |
| "Did the last rollout or Helm upgrade break `payments`?" | `rollout-gitops-regression` |
| "Why is the orders RDS database slow?" (needs `--enable-rds`) | `rds-latency-saturation` |

### How it differs from other AI diagnostic tools

- **The model drives the investigation.** Analyzer-first tools (such as
  [k8sgpt](https://github.com/k8sgpt-ai/k8sgpt)) scan the cluster with built-in
  checks and ask a model to explain what they found. In opsllama the model
  decides which typed tools to call next, within run budgets.
- **Local models only.** There is no OpenAI, Anthropic or Gemini client to
  misconfigure; inference runs on an Ollama server you control.
- **No shell.** `os/exec` and `syscall.Exec` are banned in the agent and tool
  packages, so the model cannot run commands, only schema-validated tools.
- **Writes are opt-in and scoped.** Rollout restart, rollout undo and Helm
  rollback are each off by default and limited to namespaces you name.
- **Every tool call is audited** to a JSONL trail.

---

## Installation

### Homebrew (macOS)

```bash
brew install --cask opsllama/tap/opsllama
```

> **Linux users:** Homebrew Casks require macOS. Use the `.deb`/`.rpm` packages
> or prebuilt tar.gz archives below, or install via `go install`.

### Linux packages (deb / rpm)

Download the `.deb` or `.rpm` for your architecture from the
[latest release](https://github.com/opsllama/opsllama/releases/latest).

```bash
# Debian / Ubuntu
sudo dpkg -i opsllama_*_linux_amd64.deb

# RHEL / Fedora
sudo rpm -i opsllama_*_linux_amd64.rpm
```

### Prebuilt binaries

Download a binary for your platform from the
[latest release](https://github.com/opsllama/opsllama/releases/latest).
Archives are published for linux and macOS (amd64/arm64) and Windows (amd64),
along with `.deb`/`.rpm` packages for Linux and a `checksums.txt` for verification.

```bash
# Verify the version of an installed binary
opsllama --version
```

### From source

```bash
go install github.com/opsllama/opsllama/cmd/opsllama@latest
# or build from source:
git clone https://github.com/opsllama/opsllama && cd opsllama && go build -o opsllama ./cmd/opsllama
```

---

## Container image

Multi-arch (`linux/amd64`, `linux/arm64`) images are published to GitHub
Container Registry on every release tag. The `:edge` tag tracks the latest
`main` commit.

```bash
docker pull ghcr.io/opsllama/opsllama:latest
```

The image is a distroless build that runs as a non-root user (uid `65532`).

### Verifying supply-chain provenance

Every **released** image — the `:vX.Y.Z`, `:vX.Y`, `:latest` and `:edge` tags —
is keyless-signed with [cosign](https://github.com/sigstore/cosign)
(GitHub OIDC, no stored keys) and ships an SPDX SBOM attestation per platform —
one for `linux/amd64` and one for `linux/arm64`, since a single document
generated from the multi-arch index would only describe the runner's own
architecture. Signing and attestation both complete against the build digest
before any public tag is promoted, so a `ghcr.io` release tag never points at
an unsigned image.

> The pipeline also pushes an intermediate `:sha-<commit>` tag before the
> vulnerability gate runs. Those staging tags are **not** signed or attested, and
> one is left behind when a build fails the gate. They are never promoted to a
> release tag and nothing references them, but they remain pullable, so treat
> only the tags listed above as released artifacts. `cosign verify` fails on a
> staging tag by design.

Tagged releases on `ghcr.io/opsllama/opsllama` also carry
[SLSA v1.0 build provenance](https://slsa.dev/spec/v1.0/provenance), generated by
`actions/attest-build-provenance` and pushed to the registry beside the image.
The `:edge` tag omits this attestation, so provenance verification applies only to release tags.

Provenance is attested from within this repository's release workflow, not by an
isolated builder, so it is not the SLSA **Build L3** guarantee an external
generator provides. It records what built the image and from which commit; it
does not by itself prove the build environment was non-forgeable.

```sh
# Verify the cosign signature
cosign verify ghcr.io/opsllama/opsllama:vX.Y.Z \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# Verify the SBOM attestation
cosign verify-attestation ghcr.io/opsllama/opsllama:vX.Y.Z \
  --type spdxjson \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# Verify the build provenance (ghcr.io release tags only)
gh attestation verify oci://ghcr.io/opsllama/opsllama:vX.Y.Z \
  --repo opsllama/opsllama
```

Use Cosign 3 or newer for these commands: signatures use the Sigstore bundle
format, and image signatures are stored as OCI 1.1 referrers.

Release archives and packages are covered too. Every GitHub release carries
`checksums.txt`, a keyless cosign signature over it
(`checksums.txt.sigstore.json`), and SLSA build provenance for every file in it
(`opsllama_X.Y.Z.intoto.jsonl`, also recorded as a GitHub attestation):

```sh
# Verify the checksums signature, then the downloaded file against it
cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/goreleaser\.yaml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c checksums.txt

# Verify the build provenance of a downloaded file
gh attestation verify opsllama_X.Y.Z_linux_amd64.tar.gz --repo opsllama/opsllama
```

---

## In-cluster deployment (Helm)

To run opsllama inside a cluster so it can self-assess with minimal operator
intervention, use the Helm chart in [`charts/opsllama`](charts/opsllama).
It always installs a ServiceAccount with configurable workload identity (IRSA,
EKS Pod Identity, static Secret, or none) and the read-only diagnostic
ClusterRole. Everything else is opt-in:

- `cronjob.enabled`: a CronJob that runs a diagnostic task on a schedule.
- `ollama.mode=bundled`: an in-cluster Ollama instead of an external one.
- `rbac.recovery.enabled`: namespace-scoped recovery Roles for the write tools.
- `controller.enabled`: a long-running Deployment. It is off by default and
  only useful with an explicit `controller.args`, because the controller's
  watch loop has not shipped yet.

For scheduled checks, enable the CronJob:

```bash
helm install opsllama ./charts/opsllama \
  --namespace opsllama --create-namespace \
  --set cronjob.enabled=true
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
./scripts/bootstrap-airgap.sh qwen3.8:27b ./models-export
```

Full guidance for both VPN and inside-AWS setups, tool flags, proxy settings, and a validation checklist is in **[docs/airgap.md](docs/airgap.md)**.

---

## Configuration

### 1. Model & Ollama

`opsllama` works **only with Ollama**. External hosted LLM APIs (such as OpenAI, Anthropic, or Gemini) are not supported.

Any local Ollama model that supports tool calling works via `--model`, and `--num-ctx` can be tuned to fit your hardware (`0` uses Ollama's own server default). The default values (`qwen3.8:27b` and `131072`) are suggestions, not fixed limits.

| Flag | Env | Default |
|------|-----|---------|
| `--model` | `OPSLLAMA_MODEL` | `qwen3.8:27b` (any tool-capable Ollama model works) |
| `--ollama-host` | `OPSLLAMA_OLLAMA_HOST` | `http://localhost:11434` |
| `--num-ctx` | `OPSLLAMA_NUM_CTX` | `131072` (configurable; `0` = Ollama server default) |
| `--num-predict` | `OPSLLAMA_NUM_PREDICT` | `8192` (max tokens generated per turn; `0` = server default) |
| `--enable-thinking` | `OPSLLAMA_ENABLE_THINKING` | `false` (off for tool turns, on for the final summary; set true to keep thinking on for all turns) |

> **Local-only & remote Ollama host warning:** By default, `opsllama` connects to `http://localhost:11434`. If you set `--ollama-host` or `OLLAMA_HOST` to another host, cluster metadata, pod specs, and redacted logs leave your workstation over the network (`opsllama` logs a warning at startup). Only point `--ollama-host` at hosts you control over a trusted network (TLS, VPN, or private VPC) and keep the Ollama port restricted.

**Tested models matrix (`N=3` trials per scenario)**

Measured across five core Kubernetes diagnostic scenarios (`crashloop-oom-triage`, `pending-pod-scheduling`, `service-5xx-endpoints`, `node-pressure-evictions`, `gpu-triage`) plus three paired zero-endpoint evidence-sufficiency runs (`24` total runs per model) using `--num-ctx 131072`. Run on `AMD Ryzen 9 9950X3D` (32 vCPUs), `2x NVIDIA GeForce RTX 5060 Ti` (`31.9 GiB` VRAM), `93 GiB` RAM, Linux/WSL2, Ollama `0.40.21`; reproduce with `./scripts/bench-models.sh`. Full methodology, model digests, per-scenario distributions, and raw JSON output are published in [`docs/benchmarks/2026-12-11.md`](docs/benchmarks/2026-12-11.md) ([JSON](docs/benchmarks/2026-12-11.json)).

| Model | Cause accuracy (5 scenarios × 3) | Skills loaded | Unsupported claims (all 24 runs) | Zero-endpoint sufficiency (open / missing) | 5-case runtime (median [min–max]) | Notes |
|-------|----------------------------------|---------------|--------------------|--------------------------------------------|-----------------------------------|-------|
| `qwen4:35b-a3b-q4_K_M` | `15/15` | `14/15` | `0` | `6/6` open · `3/3` missing | `110.67s [103.31–148.59s]` | Passed every cause check including Helm-backed missing workload; requires Ollama >= 0.40.21 |
| `qwen3.8:27b` | `15/15` | `14/15` | `1` | `5/6` open · `3/3` missing | `194.93s [168.77–196.40s]` | Current `--model` default; uses Helm values/manifest checks on sufficient zero-endpoint cases |
| `gemma4:26b` | `15/15` | `15/15` | `0` | `6/6` open · `0/3` missing | `59.34s [55.94–98.62s]` | Fastest on core checks; on the sufficient missing-workload case it stayed `inconclusive` in 2 of 3 runs and named a different cause in the third, without calling Helm tools |
| `gemma4:12b-it-q8_0` | `10/15` | `15/15` | `0` | `6/6` open · `0/3` missing | `373.03s [306.04–382.53s]` | Smaller 12B footprint; 5 schema-invalid `inconclusive` reports across core runs and slower on this host |
| `o11y-1-flash:q8_0` | `12/15` | `14/15` | `0` | `5/6` open · `3/3` missing | `1060.43s [946.92–1135.51s]` | Grafana's SRE fine-tune of Qwen3.8-27B ([official Q8_0 GGUF](https://huggingface.co/grafanalabs/o11y-1-flash-gguf), imported with the `qwen3.8` renderer). Three of its 24 trials hit the 5-minute limit, two of them core: Q8 weights plus a 131072 context exceed 32 GB VRAM here, so turns ran about 5x slower. The third core miss finished and ended `inconclusive` (`pending-pod-scheduling`). Of the trials that finished, 20/21 passed, finding the cause where the evidence allowed it and keeping it open where it did not |

Results vary with hardware. Models are not limited to Qwen or Gemma: any Ollama model with tool calling support can be passed to `--model`.

**Smaller models for 8 GB GPUs (`N=3`, `--num-ctx 32768`)**

Same scenarios at a 32768-token context, which is what fits next to the weights on an 8 GB card. Memory is the GPU memory the loaded model took at that context: measured with `nvidia-smi` where marked, otherwise Ollama's `/api/ps` figure, which ran about 0.7 GB low in the `nvidia-smi` cross-check. Full results: [docs/benchmarks/2026-12-11-small-models.md](docs/benchmarks/2026-12-11-small-models.md).

| Model | Memory at 32k | Cause accuracy (5 scenarios × 3) | Skills loaded | Unsupported claims (all 24 runs) | Zero-endpoint sufficiency (open / missing) | 5-case runtime (median [min–max]) | Fits 8 GB? |
|-------|---------------|----------------------------------|---------------|-----------------------------------|--------------------------------------------|-----------------------------------|------------|
| `qwen3.5:9b-q4_K_M` | `7.4 GB` (nvidia-smi) | `14/15` | `9/15` | `0` | `3/6` open · `2/3` missing | `147.47s [138.21–154.24s]` | Barely: no room left once the desktop takes its share |
| `gemma4:e4b-it-q4_K_M` | `5.3 GB` (nvidia-smi) | `13/15` | `8/15` | `1` | `5/6` open · `0/3` missing | `47.36s [46.91–52.30s]` | Yes |
| `qwen3.5:4b-q4_K_M` | `4.2 GB` (Ollama) | `14/15` | `15/15` | `0` | `5/6` open · `1/3` missing | `111.71s [89.35–131.94s]` | Yes: best accuracy for its size |
| `gemma4:e2b-it-q4_K_M` | `3.3 GB` (nvidia-smi) | `10/15` | `12/15` | `0` | `2/6` open · `0/3` missing | `31.31s [23.64–37.63s]` | Yes; 4 of 24 runs produced an invalid tool call |
| `qwen3.5:2b-q4_K_M` | `2.1 GB` (Ollama) | `4/15` | `2/15` | `0` | `4/6` open · `0/3` missing | `83.11s [69.12–101.60s]` | Fits, but too weak for triage |

**Hardware sizing & accuracy notes**

- **VRAM / RAM sizing:** Plan roughly `16 GB`–`24 GB` VRAM (or unified RAM) for `12B`–`27B` 4-bit quantized models (`~24 GB`–`32 GB+` when allocating a `131072` context window cleanly in GPU/unified memory). If context exceeds VRAM and spills to system RAM, set `--num-ctx` lower (e.g. `32768` or `65536`, or `0` for Ollama's server default).
- **Apple Silicon Macs:** MLX-quantized Ollama models often achieve higher token throughput in unified memory on M-series Macs.
- **Unlimited turns with loop guards:** `--max-iterations` and `--max-tool-calls` default to `0` (unlimited) so local models can complete thorough checks, while `--enable-thinking` stays `false` on tool turns and `--max-repeated-calls` (`3`), `--max-duration` (`15m`), byte caps, and context summarization prevent runaway loops.
- **Model accuracy caveat:** Local models can misread logs or jump to wrong conclusions, and smaller models (`<= 12B`) have weaker multi-step reasoning than larger models. The final report separates direct tool observations (`evidence`, validated against tools that actually ran) from unconfirmed `hypotheses` (each paired with a `confirm_by` check) and rejects speculative or unsupported causal assertions in `evidence`. Still, always review the cited evidence and confirm open hypotheses before enabling mutating recovery flags.

### 2. Kubernetes access
opsllama needs an in-cluster ServiceAccount, a kubeconfig file, or EKS credentials.

| Flag | Env | Default |
|------|-----|---------|
| `--cluster` | `OPSLLAMA_CLUSTER` | — (required for EKS) |
| `--kubeconfig` | `OPSLLAMA_KUBECONFIG` | `~/.kube/config` |
| `--context` | `OPSLLAMA_CONTEXT` | current context |
| `--namespace` | `OPSLLAMA_NAMESPACE` | (all) |
| `--write-namespaces` | `OPSLLAMA_WRITE_NAMESPACES` | — (comma-separated; union with `--namespace`; required for gated write tools when `--namespace` is unset) |
| `--proxy` | `OPSLLAMA_PROXY` | — (HTTP/HTTPS/SOCKS5 URL for outbound HTTP — tools, AWS SDK, OTLP HTTP; **not** the Ollama client, K8s API, or OTLP gRPC; takes precedence over `HTTPS_PROXY`) |

> **GKE & cloud kubeconfig note:** For security, opsllama rejects kubeconfig `exec` plugins (such as `gke-gcloud-auth-plugin`) and deprecated `auth-provider` blocks. On GKE/AKS/other clusters, either deploy opsllama in-cluster (ServiceAccount auth is detected automatically) or use a short-lived static bearer-token / client-cert kubeconfig.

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

When `--enable-cloudwatch` is set, the identity needs read-only
CloudWatch and DynamoDB permissions. If you use ELBv2 diagnostic tools that query the ELBv2 API directly (such as target health), read-only Elastic Load Balancing permissions are also required. `DescribeTargetGroups` and `DescribeLoadBalancers` are included in this policy for consistency with ELBv2 name-resolution helpers:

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

When `--enable-ecs` is set, the identity also needs read-only ECS and CloudWatch permissions:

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

When `--enable-opensearch` is set, the identity also needs read-only OpenSearch Service and CloudWatch permissions. `opensearch_get_cluster_health` issues a SigV4-signed `GET` to the domain's `_cluster/health` endpoint (`es:ESHttpGet`), and the capacity metric tool reads from CloudWatch:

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

When `--enable-lambda` is set, the identity also needs read-only Lambda and CloudWatch/Logs permissions:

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

When `--enable-msk` is set, the identity also needs read-only MSK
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
To prevent exposing credentials like `--prometheus-headers`, `--datadog-headers`, `--newrelic-headers`, or `--otel-headers` in the process list (visible via `ps` on macOS/Linux or `/proc/<pid>/cmdline` on Linux), you can load them from a secure file.

| Flag | Env | Default |
|------|-----|---------|
| `--secrets-file` | `OPSLLAMA_SECRETS_FILE` | — |

The secrets file must have **exactly `0600` permissions** (owner read/write only), or `opsllama` will refuse to start.

Example file (`/path/to/secrets.env`):
```env
# Prometheus / Grafana Mimir proxy authentication headers
PROMETHEUS_HEADERS=Authorization=Bearer xxx,X-Scope-OrgID=monitoring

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
- `k8s_gpu_overview`: Summarize GPU node capacity/allocatable/requested/available, GPU/NFD labels, pending or unhealthy GPU pods, and device-plugin/operator DaemonSets.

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
| `--enable-prometheus` | `OPSLLAMA_ENABLE_PROMETHEUS` | `false` | 7 Prometheus tools (requires `--prometheus-url`; optional `--prometheus-headers` / `OPSLLAMA_PROMETHEUS_HEADERS`) |
| `--enable-mcp` | `OPSLLAMA_ENABLE_MCP` | `false` | External MCP server tools from `--mcp-config` (`mcp_<server>_<tool>`) |
| `--mcp-allow-mutating` | `OPSLLAMA_MCP_ALLOW_MUTATING` | `false` | Allow non-read-only MCP tools (requires `--enable-mcp`) |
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

### Release GitHub App

Release workflows authenticate as a GitHub App owned by the `opsllama`
organization instead of a personal access token. Each job mints a token that
expires within an hour and is limited to what it needs:

| Workflow | Token scope |
|----------|-------------|
| `release-please.yaml`, `release-override.yaml` | `opsllama/opsllama`: contents and pull requests (write) |
| `goreleaser.yaml` | `opsllama/homebrew-tap`: contents (write), to publish the cask |

The app needs **Contents** and **Pull requests** (read and write) repository
permissions and must be installed on `opsllama` and `homebrew-tap`. Configure
it in this repository with:

- the `RELEASE_APP_CLIENT_ID` Actions **variable** (the app's client ID), and
- the `RELEASE_APP_PRIVATE_KEY` Actions **secret** (a private key generated for the app).

Without the app, release-please falls back to `GITHUB_TOKEN` with a warning.
That fallback is degraded on purpose: GitHub does not start new workflow runs
for events created with `GITHUB_TOKEN`, so a tag cut with it never triggers
`goreleaser.yaml` or `release.yml` (no binaries, no container image), and
release pull requests opened with it do not run CI.

### What a tag publishes

| Workflow | Produces |
| --- | --- |
| `.github/workflows/goreleaser.yaml` | Cross-platform binaries, `.deb`/`.rpm`, Homebrew tap |
| `.github/workflows/release.yml` | Multi-arch container image, SBOM, cosign signatures, build provenance |

### Helm chart publishing

When `charts/opsllama/Chart.yaml`'s `version` changes on `main`, the **chart-release**
workflow (`.github/workflows/chart-release.yaml`) packages the chart, pushes it to
`oci://ghcr.io/opsllama/charts`, and signs it with [cosign](https://docs.sigstore.dev/):

```bash
helm pull oci://ghcr.io/opsllama/charts/opsllama --version X.Y.Z

cosign verify \
  --certificate-identity-regexp '^https://github.com/opsllama/opsllama/\.github/workflows/chart-release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/opsllama/charts/opsllama:X.Y.Z
```

A version is skipped only when it is already published **and** carries a valid
signature. If signing fails after the push succeeded, the next run republishes
and re-signs that version rather than treating it as done. `force` is a boolean
`workflow_dispatch` input defaulting to `false`; dispatching with `force: true`
re-signs even a version that already verifies.


## Skills (`SKILL.md` runbooks)

`opsllama` discovers `<name>/SKILL.md` runbooks under `.opsllama/skills` and `~/.config/opsllama/skills` (plus any comma-separated directories passed via `--skills-dir` or `OPSLLAMA_SKILLS_DIR`). Discovered skill names and descriptions are added to the system prompt, and the agent loads a matching runbook on Turn 1 using `read_skill`.

> **Skills cannot run scripts.** `SKILL.md` files are read as Markdown guidance only. Script execution inside skills is blocked, and `os/exec` and `syscall` are banned in the codebase by lint rules.

Example runbooks in [`examples/skills/`](examples/skills):
- `crashloop-oom-triage` — CrashLoopBackOff, OOMKilled (exit `137`), probe kills, and Prometheus memory saturation
- `gpu-triage` — GPU capacity vs. requests, Pending GPU pods, CUDA OOMs, and DCGM metrics
- `node-pressure-evictions` — NotReady nodes, `MemoryPressure`/`DiskPressure`/`PIDPressure`, pod evictions, and historical queries
- `pending-pod-scheduling` — `FailedScheduling`, `ResourceQuota`, Pending PVCs, taints, and Karpenter/KEDA bottlenecks
- `rds-latency-saturation` — RDS/Aurora topology, CloudWatch/OS metrics, and Performance Insights slow-SQL analysis
- `rollout-gitops-regression` — Failed rollouts, Helm revision history/values drift, and Argo CD/Flux sync state
- `service-5xx-endpoints` — Service 502/503/504 errors, empty `EndpointSlices`, readiness probes, and AWS ELB checks

---

## MCP Servers (Model Context Protocol)

opsllama can connect to external MCP servers over **Streamable HTTP** or local **stdio** subprocesses when explicitly enabled with `--enable-mcp`. By default, MCP tools not annotated `readOnlyHint: true` are skipped unless allowed per server (`"allowMutating": true`) or globally (`--mcp-allow-mutating`).

Create `.opsllama/mcp.json` (or `~/.config/opsllama/mcp.json`, or pass `--mcp-config <path>`):

```json
{
  "mcpServers": {
    "grafana": {
      "url": "http://localhost:8000/mcp",
      "headers": {
        "Authorization": "Bearer ${GRAFANA_MCP_TOKEN}"
      }
    },
    "custom-runbook": {
      "command": "/usr/local/bin/my-mcp-server",
      "args": ["--readonly"],
      "env": {
        "API_TOKEN": "${MY_MCP_TOKEN}"
      }
    }
  }
}
```

`${ENV_VAR}` placeholders inside `headers`, `env`, and `args` are expanded from the process environment at startup (failing with a clear error if a referenced variable is unset).

> **Choose MCP servers carefully.** MCP servers run outside opsllama's typed tools, and read-only filtering depends on each server labelling its tools correctly. Connect only servers you trust, and avoid servers that expose destructive actions. Leave `--mcp-allow-mutating` off unless you have reviewed every tool the server offers.

Then run opsllama with `--enable-mcp`:

```bash
opsllama "Correlate pod failures with Grafana logs" --namespace payments --enable-mcp
```

All MCP tool responses pass through opsllama's secret scrubber, byte-budget truncation, and per-server circuit breakers.

---

## Observability (OpenTelemetry & Grafana)

opsllama exports OpenTelemetry **traces**, **metrics** (`opsllama_*`), and structured **logs** (correlated via `trace_id`, `span_id`, and `run_id`). Each CLI invocation sets `service.instance.id` to its `run_id`, so consecutive short-lived runs remain isolated per run (`instance` label) in Prometheus instead of overwriting each other.

Spin up a local Grafana LGTM stack (Loki, Grafana, Tempo, Prometheus/Mimir) in one command:

```bash
docker run -d --name opsllama-lgtm \
  -p 3000:3000 -p 4317:4317 -p 4318:4318 \
  grafana/otel-lgtm:latest
```

Then point opsllama at the HTTP or gRPC OTLP receiver:

```bash
opsllama "Why are pods in sre-demo unhealthy?" \
  --namespace sre-demo \
  --otel-endpoint localhost:4318 \
  --otel-protocol http/protobuf \
  --otel-insecure \
  --log-format json
```

Open Grafana at `http://localhost:3000` (`admin` / `admin`) and import [`deploy/grafana/opsllama-dashboard.json`](deploy/grafana/opsllama-dashboard.json) to inspect LLM call duration, token generation, context budget usage, tool call outcomes, and audit drop health, or jump from logs in Loki directly to the corresponding Tempo trace.

---

## Audit & Compliance
Every action is captured in audit logs. Audit events are logged as JSON Lines (JSONL) to `stderr` and optionally to a file (`--audit-file`). To prevent compliance leaks, **log payloads and raw tool bodies are never stored in the audit file**; the audit logs record only operational metadata (identity, action/tool called, target resource details, correlation IDs, and outcome status).

For troubleshooting, full tool input/output payloads can be written to standard logs (configurable via `--log-file`, `--log-level=debug`, and `--log-tool-bodies`).

---

## Contributing & Security

- Contributions are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md) and our [Code of Conduct](CODE_OF_CONDUCT.md).
- To report a security vulnerability privately, see [SECURITY.md](SECURITY.md).

## License
Apache License 2.0. See [LICENSE](LICENSE) for details.
