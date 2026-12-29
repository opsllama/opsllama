<p align="center">
  <img src="docs/assets/logo.png" alt="opsllama" width="200">
</p>

# opsllama

**opsllama** is a Go CLI for SREs and platform engineers that investigates Kubernetes and AWS incidents with a local or self-hosted model served by Ollama, vLLM, or llama.cpp. The model works only through typed, read-only API tools, and each run ends with a schema-validated report that ties its evidence to the tool calls that produced it.

<p align="center">
  <a href="https://github.com/opsllama/opsllama/actions/workflows/ci.yml"><img src="https://github.com/opsllama/opsllama/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://codecov.io/gh/opsllama/opsllama"><img src="https://codecov.io/gh/opsllama/opsllama/branch/main/graph/badge.svg" alt="Coverage" /></a>
  <a href="https://sonarcloud.io/dashboard?id=opsllama_opsllama"><img src="https://sonarcloud.io/api/project_badges/measure?project=opsllama_opsllama&metric=alert_status" alt="Quality Gate" /></a>
  <a href="https://securityscorecards.dev/viewer/?uri=github.com/opsllama/opsllama"><img src="https://api.securityscorecards.dev/projects/github.com/opsllama/opsllama/badge" alt="OpenSSF Scorecard" /></a>
  <a href="https://www.bestpractices.dev/projects/17723"><img src="https://www.bestpractices.dev/projects/17723/badge" alt="OpenSSF Best Practices" /></a>
  <a href="https://github.com/opsllama/opsllama/releases"><img src="https://img.shields.io/github/v/release/opsllama/opsllama" alt="Release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/opsllama/opsllama" alt="License" /></a>
</p>

<p align="center">
  <a href="#before-you-start">Before you start</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#documentation">Documentation</a> ·
  <a href="docs/examples/oom-demo.md">Sample report</a> ·
  <a href="CONTRIBUTING.md">Contributing</a>
</p>

You ask a question such as "Why are pods failing in payments?". opsllama then:

1. Reads nodes, workloads, events, metrics and logs through typed API clients for Kubernetes and, if you enable them, AWS, Prometheus, Datadog and New Relic.
2. Lets a model on your own Ollama server choose which of those tools to call next and collect the evidence.
3. Prints a report in which every finding cites the tool call it came from.
4. Writes a JSONL audit event for each tool call to stderr, and to a file with `--audit-file`.

No cluster data goes to a hosted LLM API. The model cannot run shell commands: `os/exec` and `syscall` are banned in the agent and tool packages. Nothing in the cluster is changed unless you turn on a recovery action (rollout restart, rollout undo or Helm rollback) and name the namespaces it may touch.

<p align="center">
  <img src="docs/assets/demo.gif" alt="opsllama read-only investigation of an OOMKilled pod in sre-demo" width="840">
</p>

## Before you start

opsllama is a single binary. Run it from any directory on any machine that can reach your Kubernetes API server and an Ollama server: a laptop, a bastion host, a CI runner, or a pod in the cluster. It does not need to sit in a project folder, and it needs AWS credentials only to reach an EKS cluster or to use the AWS service tools (`--enable-cloudwatch`, `--enable-rds` and the rest).

| You need | Details |
| --- | --- |
| A cluster opsllama can log in to | With no flags it reads `~/.kube/config` and uses the current context. Unlike `kubectl`, it ignores the `KUBECONFIG` variable; pass `--kubeconfig` if your file is elsewhere. This works for kind, minikube, k3s and any kubeconfig that holds a client certificate or token. |
| Read-only access in that cluster | `get`, `list` and `watch` on pods, logs, events, nodes and workloads. The [ClusterRole is in the permissions doc](docs/permissions.md). Admin access on a test cluster already covers it. |
| [Ollama](https://ollama.com) with a tool-calling model | On the same machine or a GPU host you control. The minimum we tested is an 8 GB GPU running `qwen3.5:4b-q4_K_M` at `--num-ctx 32768`, which found the cause in 14 of 15 core runs of the [small-model benchmark](docs/benchmarks/2026-12-11-small-models.md). For the default model, `qwen3.8:27b`, plan for 24 to 32 GB of GPU or unified memory at the default 131072-token context. [Models and hardware](docs/models-and-hardware.md) has every tested model. |

Cloud clusters need one more step, because opsllama refuses to run the login plugins their kubeconfigs rely on:

| Cluster | How to connect |
| --- | --- |
| Amazon EKS | Use the kubeconfig from `aws eks update-kubeconfig` (`aws eks get-token` or `aws-iam-authenticator`), or pass `--cluster <name> --region <region>` with AWS credentials. opsllama signs and refreshes STS tokens in-process without running the binary. [Details](docs/permissions.md#gke-aks-and-exec-based-kubeconfigs) · [IAM actions needed](docs/permissions.md#aws-iam). |
| Google GKE | Use the kubeconfig from `gcloud container clusters get-credentials` with Google Application Default Credentials. opsllama handles `gke-gcloud-auth-plugin` in-process without running it. [Details](docs/permissions.md#gke-aks-and-exec-based-kubeconfigs). |
| AKS, other `exec`-plugin kubeconfigs | Use a short-lived token kubeconfig, or run opsllama in the cluster with the [Helm chart](docs/deploying.md). AKS `kubelogin` is planned for a later release. [Steps](docs/permissions.md#gke-aks-and-exec-based-kubeconfigs). |

## Quick start

These steps run on your workstation against the cluster in your current kubeconfig context. Replace `payments` with a namespace you want to look at.

**1. Check that you can reach the cluster and Ollama**

```bash
kubectl get pods -n payments
ollama list
```

`kubectl` should list pods or say "No resources found", not print an auth error. `ollama list` should print a table, which stays empty until step 3. Install [Ollama](https://ollama.com) first if the command is missing.

**2. Install opsllama**

On macOS:

```bash
brew install --cask opsllama/tap/opsllama
```

On any platform with Go:

```bash
go install github.com/opsllama/opsllama/cmd/opsllama@latest
```

Linux packages, prebuilt binaries and the container image are in [Getting started](docs/getting-started.md#install).

**3. Pull a model**

```bash
ollama pull qwen3.8:27b
```

On an 8 GB GPU, pull `qwen3.5:4b-q4_K_M` instead and add `--model qwen3.5:4b-q4_K_M --num-ctx 32768` to the command in step 4.

**4. Check the setup with `opsllama doctor`**

```bash
opsllama doctor --namespace payments
```

`doctor` accepts the same flags as a normal run, never calls the model, and checks Ollama reachability, model tool-calling support, `--num-ctx`, Kubernetes connectivity/auth/RBAC (via `SelfSubjectAccessReview`), AWS credentials (when `--cluster` or `--region` is set), and any enabled integrations (Prometheus, MCP). Add `--json` for machine-readable output. It exits non-zero if any required check fails.

**5. Ask a question**

```bash
opsllama "Why are pods in the 'payments' namespace failing?" --namespace payments
```

This run is read-only. For EKS, add `--cluster prod-east --region us-east-1`. For another kubeconfig or context, add `--kubeconfig` and `--context`. If Ollama runs on another host, add `--ollama-host http://<host>:11434`.

To use a self-hosted **vLLM** or **llama.cpp** server instead of Ollama:

```bash
# vLLM: start the server, then run opsllama with the same context size
vllm serve Qwen/Qwen3-8B --max-model-len 32768 \
  --enable-auto-tool-choice --tool-call-parser hermes
opsllama "Why are pods in 'payments' failing?" --namespace payments \
  --backend vllm --llm-host http://localhost:8000 \
  --model Qwen/Qwen3-8B --num-ctx 32768

# llama.cpp: --alias sets the model ID that --model must match
llama-server -m /path/to/model.gguf --alias qwen3.5 --jinja -c 32768
opsllama "Why are pods in 'payments' failing?" --namespace payments \
  --backend llamacpp --llm-host http://localhost:8080 \
  --model qwen3.5 --num-ctx 32768
```

`--model` must match an ID from the server's `/v1/models`, and `--num-ctx` should match the server's context: on these backends it does not resize the server. [Getting started](docs/getting-started.md#vllm-and-llamacpp) has the details.

For these two backends, opsllama rejects configured URLs that match a built-in list of commercial LLM API hostnames (OpenAI, Anthropic, Azure OpenAI, Gemini, Mistral, Cohere, Bedrock and others).

**6. Read the report**

The run ends with a report: a status, a summary, the evidence with the tool that produced each item, open hypotheses with a way to confirm each, and a suggested next action. Add `--json` for the machine-readable form.

<details>
<summary>Sample report from an OOMKilled pod on a kind cluster (<code>--json</code>, trimmed)</summary>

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

</details>

The run metadata, tool calls and full JSON for this sample are in [`docs/examples/oom-demo.md`](docs/examples/oom-demo.md). It was captured with [`scripts/demo.sh`](scripts/demo.sh) using `qwen3.8:27b`.

## Documentation

The same pages are published at [opsllama.ai/docs](https://opsllama.ai/docs/).

| Start here | |
| --- | --- |
| [Getting started](docs/getting-started.md) | Requirements, every install method, first run, how to read the report |
| [How a run works](docs/how-it-works.md) | The agent loop, the guards that bound a run, the audit trail |
| [Models and hardware](docs/models-and-hardware.md) | Minimum requirements, tested models, memory sizing, model flags |
| Benchmarks: [2026-12-23](docs/benchmarks/2026-12-23.md) · [2026-12-11](docs/benchmarks/2026-12-11.md) · [small models](docs/benchmarks/2026-12-11-small-models.md) | Per-scenario results, methodology and how to reproduce them |
| [Permissions](docs/permissions.md) | Kubernetes RBAC, AWS IAM per flag, EKS access entries, GKE and AKS |

| Use it | |
| --- | --- |
| [Tools reference](docs/tools.md) | Every tool and the flag that enables it |
| [Connecting data sources](docs/data-sources.md) | Prometheus, Datadog, New Relic, AWS services, Argo CD, Flux, KEDA, Karpenter |
| [Recovery actions](docs/recovery-actions.md) | Rollout restart, rollout undo and Helm rollback, and how writes are scoped |
| [Skills and MCP](docs/skills-and-mcp.md) | `SKILL.md` runbooks and external MCP servers |
| [Configuration](docs/configuration.md) | Flags, environment variables, config files, instruction files, the secrets file |
| [CLI parameters](docs/parameters.md) | Every flag with its environment variable and default |

| Run it in production | |
| --- | --- |
| [Deploying in a cluster](docs/deploying.md) | Helm chart, CronJob, bundled or external Ollama |
| [Air-gapped deployment](docs/airgap.md) | Pre-pulling models, proxies, a validation checklist |
| [Observability](docs/observability.md) | OpenTelemetry traces, metrics and logs, Grafana dashboard |
| [Security model](docs/security.md) | Where data goes, secret redaction, release signing |

| Project | |
| --- | --- |
| [Architecture](docs/ARCHITECTURE.md) | Components and how to add a tool |
| [Releasing](docs/RELEASING.md) | Release process and how to verify signatures and provenance |
| [Roadmap](docs/ROADMAP.md) · [Governance](GOVERNANCE.md) · [Changelog](CHANGELOG.md) | |

## How it differs from other AI diagnostic tools

- The model drives the investigation. Analyzer-first tools such as [k8sgpt](https://github.com/k8sgpt-ai/k8sgpt) scan the cluster with built-in checks and ask a model to explain the results. In opsllama the model decides which typed tool to call next, within run budgets.
- Inference is local. There is no OpenAI, Anthropic or Gemini client in the binary, and CI fails if one is added.

## Contributing and security

Contributions are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) and the [Code of Conduct](CODE_OF_CONDUCT.md). To report a vulnerability privately, see [SECURITY.md](SECURITY.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
