# Getting started

Install the binary, point it at a cluster and an Ollama model, and run a first read-only investigation.

## What you need

opsllama is one binary. Run it from any directory, on any machine that can reach both your Kubernetes API server and an Ollama server: a laptop, a bastion host, a CI runner, or a pod in the cluster. It is not tied to a project folder. The working directory only matters for the optional per-project files described in [Configuration](configuration.md).

| You need | Details |
| --- | --- |
| A cluster it can log in to | See the table below. If `kubectl get pods` works with a certificate or token kubeconfig, opsllama uses the same file and context, as long as that file is `~/.kube/config` or you pass it with `--kubeconfig`. |
| Read-only RBAC | The identity needs `get`, `list` and `watch` on pods, logs, events, nodes and workloads. [Permissions](permissions.md) has the ClusterRole. A cluster-admin kubeconfig on a test cluster already covers it. |
| Ollama, vLLM, or llama.cpp and a model | A self-hosted inference server on the same machine or a GPU host you control, with a model that supports tool calling. Select the runtime with `--backend` (`ollama` default, `vllm`, or `llamacpp`). For vLLM, start the server with `--enable-auto-tool-choice --tool-call-parser <parser>`. For llama.cpp, start `llama-server` with `--jinja`. [Models and hardware](models-and-hardware.md) lists tested models and memory needs. |
| AWS credentials (optional) | Only for EKS (`--cluster`) and the AWS service tools (`--enable-cloudwatch`, `--enable-rds` and the rest). [Permissions](permissions.md#aws-iam) lists the IAM actions. |

### How opsllama connects to the cluster

| Your cluster | What to pass |
| --- | --- |
| kind, minikube, k3s, kubeadm, or any kubeconfig with a client certificate or token | Nothing. opsllama reads `~/.kube/config` and uses the current context. Choose another file or context with `--kubeconfig` and `--context`. |
| Amazon EKS | Use the kubeconfig written by `aws eks update-kubeconfig` (`aws eks get-token` or `aws-iam-authenticator token`), or pass `--cluster <name> --region <region>`, with AWS credentials from the usual chain (`--profile`, environment, SSO). opsllama generates and refreshes presigned STS tokens in-process without running the binary. |
| Google GKE | Use the kubeconfig written by `gcloud container clusters get-credentials` with Google Application Default Credentials (`gcloud auth application-default login`, `GOOGLE_APPLICATION_CREDENTIALS`, or GCE/GKE metadata). opsllama recognises `gke-gcloud-auth-plugin` and fetches the token in-process without running the binary. |
| AKS, or other `exec`-plugin kubeconfigs | Other `exec` plugins are rejected (AKS `kubelogin` is planned for a later release). Use a token kubeconfig or run in the cluster. See [exec-based kubeconfigs](permissions.md#gke-aks-and-exec-based-kubeconfigs). |
| Running in a pod | Nothing. With no `--cluster`, `--kubeconfig` or `--context`, the pod's ServiceAccount is used. The [Helm chart](deploying.md) sets this up. |

Two things differ from `kubectl`:

- The `KUBECONFIG` environment variable is not read. Use `--kubeconfig` or `OPSLLAMA_KUBECONFIG`, and pick a context with `--context`.
- Only the selected context's user and cluster entries are checked, so unused `exec` or `auth-provider` entries in the same kubeconfig file are ignored.

## Check access first

Before starting an investigation, run `opsllama doctor` with the same flags you plan to pass to `opsllama`:

```bash
opsllama doctor --namespace payments

# Amazon EKS
opsllama doctor --cluster prod-east --region us-east-1 --namespace payments

# Machine-readable output
opsllama doctor --namespace payments --json

# Self-hosted vLLM or llama.cpp, started as in "Prepare a model" below
opsllama doctor --backend vllm --llm-host http://localhost:8000 \
  --model Qwen/Qwen3-8B --num-ctx 32768 --namespace payments
opsllama doctor --backend llamacpp --llm-host http://localhost:8080 \
  --model qwen3.5 --num-ctx 32768 --namespace payments
```

`opsllama doctor` never calls the model. It prints a pass/warn/fail/skip table with fix hints for:

- **LLM backend (`ollama` / `vllm` / `llamacpp`)**: server reachability, version string, model availability and tool-calling support (warns with required startup flags when unverified by runtime), and whether `--num-ctx` fits within the model's context length.
- **Kubernetes**: API server reachability, authentication (distinguishing HTTP 401 from 403), and read access for the always-on tools via `SelfSubjectAccessReview` (scoped to `--namespace` when set).
- **AWS**: region and credential resolution via `sts:GetCallerIdentity`, plus `eks:DescribeCluster` when `--cluster` is set (skipped in kubeconfig mode without `--region`).
- **Enabled integrations**: Prometheus reachability/authentication and MCP server initialization/tool discovery.

It exits non-zero when any required check fails. You can also verify Kubernetes and Ollama independently:

```bash
kubectl get pods -n payments   # the cluster answers and you can read pods
ollama list                    # Ollama is installed and running
```

If `kubectl` works only through a cloud login plugin (`gcloud`, `az`), see the connection table above.

## Install

Release builds are published for Linux and macOS (amd64 and arm64) and Windows (amd64), with `.deb` and `.rpm` packages and a `checksums.txt`. The Homebrew cask is macOS only; on Linux use a package, an archive, `go install`, or the container.

Pick one method.

macOS:

```bash
brew install --cask opsllama/tap/opsllama
```

Debian or Ubuntu, after downloading the `.deb` from the [latest release](https://github.com/opsllama/opsllama/releases/latest) (replace `amd64` with `arm64` on ARM):

```bash
sudo dpkg -i opsllama_*_linux_amd64.deb
```

RHEL or Fedora, after downloading the `.rpm` from the same page:

```bash
sudo rpm -i opsllama_*_linux_amd64.rpm
```

Any platform with the Go toolchain:

```bash
go install github.com/opsllama/opsllama/cmd/opsllama@latest
```

From source:

```bash
git clone https://github.com/opsllama/opsllama && cd opsllama && go build -o opsllama ./cmd/opsllama
```

Prebuilt archives for each platform are on the release page too. Confirm the install with:

```bash
opsllama --version
```

### Container image

Multi-arch images (`linux/amd64`, `linux/arm64`) are pushed to GitHub Container Registry for every release tag. `:latest` is the newest release and `:edge` follows `main`. The image is distroless and runs as uid `65532`.

```bash
docker pull ghcr.io/opsllama/opsllama:latest
```

Images, archives and the Helm chart are signed. [Releasing](RELEASING.md#verifying-a-release) has the `cosign` and `gh attestation` commands to check them.

## Prepare a model

### Ollama

Any Ollama model with tool calling works. The default is `qwen3.8:27b` with a 131072-token context (`--num-ctx`). Lower `--num-ctx` if the model spills out of GPU memory, or pass `--num-ctx 0` to use the Ollama server default. [Models and hardware](models-and-hardware.md) lists the tested models. On an 8 GB GPU, pull `qwen3.5:4b-q4_K_M` and run with `--model qwen3.5:4b-q4_K_M --num-ctx 32768`.

```bash
ollama pull qwen3.8:27b
```

### vLLM and llama.cpp

Start the server with tool calling enabled. Set `--model` to an ID that the server lists at `/v1/models`: vLLM lists the model name it was started with, and llama.cpp lists the model file path unless you start it with `--alias`. These examples assume `--alias qwen3.5`.

Set `--num-ctx` to the context the server was started with. On these backends `--num-ctx` does not resize the server's context or GPU memory, and the `131072` default is larger than many models allow. `Qwen/Qwen3-8B`, for example, supports 40,960 tokens without RoPE scaling, so `opsllama doctor` fails at the default.

```bash
# vLLM (hermes is the tool-call parser Qwen documents for Qwen3)
vllm serve Qwen/Qwen3-8B --host 127.0.0.1 --port 8000 \
  --max-model-len 32768 --enable-auto-tool-choice --tool-call-parser hermes

# llama.cpp (--jinja enables tool calling, --alias sets the model ID)
llama-server -m /path/to/model.gguf --alias qwen3.5 --jinja -c 32768 --port 8080
```

## Run a first investigation

Ask a question in plain language. The run goes against the cluster from the connection table above, so with no flags that is your current kubeconfig context. Scope it with `--namespace` so the agent spends its time on the right workloads. Everything in this run is read-only: no write tool is registered unless you enable one.

```bash
opsllama "Why are pods failing in payments?" --namespace payments

# Same run, machine-readable report on stdout
opsllama "Why are pods failing in payments?" --namespace payments --json

# Amazon EKS: no kubeconfig needed
opsllama "Why are pods failing in payments?" --namespace payments \
  --cluster prod-east --region us-east-1

# Self-hosted vLLM, started as in "Prepare a model"
opsllama "Why are pods failing in payments?" --namespace payments \
  --backend vllm --llm-host http://localhost:8000 \
  --model Qwen/Qwen3-8B --num-ctx 32768

# Self-hosted llama.cpp, started with --alias qwen3.5 --jinja -c 32768
opsllama "Why are pods failing in payments?" --namespace payments \
  --backend llamacpp --llm-host http://localhost:8080 \
  --model qwen3.5 --num-ctx 32768
```

[The sample investigation](examples/oom-demo.md) shows a full run and its report.

## Read the report

Every run ends with a final report that opsllama validates against both its JSON schema and session tool history before printing it. Observed facts go under `evidence` (each item citing the executed tool call that produced it), while unconfirmed candidate explanations go separately under `hypotheses` (each with a concrete `confirm_by` check so you know what would verify it).

- `findings_only`: problems found, nothing changed. The normal result of a read-only run.
- `no_findings`: the resources it checked look healthy.
- `resolved`: a recovery action you enabled ran and the issue was confirmed fixed.
- `inconclusive`: it could not determine a root cause.
- `blocked`: access or a dependency prevented the investigation (for example missing RBAC).
- `action_not_supported`: you asked for a change whose write tool is not enabled.
- `budget_exhausted`: a time, call or byte budget ran out before it finished.

## What to ask

The [example skills](../examples/skills) give the model a step-by-step runbook for common incidents. They live in the repository, not in the binary, so clone it first. Then pass them with `--skills-dir ./examples/skills` or copy them to `~/.config/opsllama/skills`.

| Ask something like | Runbook used |
| --- | --- |
| "Why is `checkout` in CrashLoopBackOff?" or "Why was this container OOMKilled?" | `crashloop-oom-triage` |
| "Why are these pods stuck in Pending?" | `pending-pod-scheduling` |
| "Why is this service returning 503s?" | `service-5xx-endpoints` |
| "Why are pods being evicted from node X?" | `node-pressure-evictions` |
| "Why can't my GPU pods schedule?" or "Why did training hit CUDA OOM?" | `gpu-triage` |
| "Did the last rollout or Helm upgrade break `payments`?" | `rollout-gitops-regression` |
| "Why is the orders RDS database slow?" (needs `--enable-rds`) | `rds-latency-saturation` |

## Next steps

- Turn on the data sources you use (Prometheus, Datadog, New Relic, AWS) in [Connecting data sources](data-sources.md).
- Add your team runbooks as `SKILL.md` files, or connect Grafana over MCP, in [Skills and MCP](skills-and-mcp.md).
- Run it on a schedule inside the cluster with the Helm chart in [Deploying in a cluster](deploying.md).
