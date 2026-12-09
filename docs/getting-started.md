<!-- Generated from the opsllama.ai docs content. Edit the website data and regenerate. -->

# Getting started

Install the binary, point it at a cluster and an Ollama model, and run a first read-only investigation.

## What you need

opsllama is a single Go binary. To run it you need three things:

- Kubernetes access: a kubeconfig, an in-cluster ServiceAccount, or EKS credentials with `--cluster`. Any distribution works (EKS, GKE, AKS, bare metal).
- Ollama with a model that supports tool calling. It can run on the same machine or on a GPU host you control.
- Read-only RBAC for the identity opsllama runs as. See Permissions for the exact ClusterRole.

## Install

Release builds are published for Linux and macOS (amd64 and arm64) and Windows (amd64), with `.deb` and `.rpm` packages, a `checksums.txt`, and signed multi-arch container images. The Homebrew cask is macOS only; on Linux use the packages, an archive, `go install`, or the container.

```bash
# macOS
brew install --cask opsllama/tap/opsllama

# Debian / Ubuntu, RHEL / Fedora (download from the latest release)
sudo dpkg -i opsllama_*_linux_amd64.deb
sudo rpm -i opsllama_*_linux_amd64.rpm

# Go toolchain
go install github.com/opsllama/opsllama/cmd/opsllama@latest

# Container (distroless, runs as uid 65532)
docker pull ghcr.io/opsllama/opsllama:latest

opsllama --version
```

## Pull a model

Any Ollama model with tool calling works. The default is qwen3.8:27b with a 131072-token context (`--num-ctx`). Lower `--num-ctx` if the model spills out of GPU memory, or pass `--num-ctx 0` to use the Ollama server default. Models and hardware lists the models tested for 1.0.

```bash
ollama pull qwen3.8:27b
```

## Run a first investigation

Ask a question in plain language. Scope it with `--namespace` so the agent spends its time on the right workloads. Everything in this run is read-only: no write tool is registered unless you enable one.

```bash
opsllama "Why are pods failing in payments?" --namespace payments

# Same run, machine-readable report on stdout
opsllama "Why are pods failing in payments?" --namespace payments --json
```

## Read the report

Every run ends with a final report that opsllama validates against both its JSON schema and session tool history before printing it. Observed facts go under `evidence` (each item citing the executed tool call that produced it), while unconfirmed candidate explanations go separately under `hypotheses` (each with a concrete `confirm_by` check so you know what would verify it).

- `findings_only`: problems found, nothing changed. The normal result of a read-only run.
- `no_findings`: the resources it checked look healthy.
- `resolved`: a recovery action you enabled ran and the issue was confirmed fixed.
- `inconclusive`: it could not determine a root cause.
- `blocked`: access or a dependency prevented the investigation (for example missing RBAC).
- `action_not_supported`: you asked for a change whose write tool is not enabled.
- `budget_exhausted`: a time, call or byte budget ran out before it finished.

## Next steps

- Turn on the data sources you use (Prometheus, Datadog, New Relic, AWS) in Connecting data sources.
- Add your team runbooks as `SKILL.md` files, or connect Grafana over MCP, in Skills and MCP.
- Run it on a schedule inside the cluster with the Helm chart in Deploying in a cluster.
