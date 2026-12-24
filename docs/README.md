# opsllama documentation

These files are the source for the documentation. The same content is published at [opsllama.ai/docs](https://opsllama.ai/docs/).

- [Getting started](getting-started.md): Install the binary, point it at a cluster and an Ollama model, and run a first read-only investigation.
- [How a run works](how-it-works.md): What happens between your question and the report: preflight, runbook loading, tool calls, the guards that keep a run bounded, and the final report.
- [Tools reference](tools.md): Every tool the agent can call, what it returns, and how to turn it on.
- [Connecting data sources](data-sources.md): Turn on Prometheus or Mimir, Datadog, New Relic, AWS services, and the GitOps and autoscaling tools, with the flags and credentials each one needs.
- [Recovery actions](recovery-actions.md): The only tools that change anything: rollout restart, rollout undo and Helm rollback. Each is off by default and can only touch namespaces you name.
- [Permissions](permissions.md): The exact Kubernetes RBAC and AWS IAM permissions opsllama needs for read-only diagnosis, and the extra ones for recovery actions.
- [Skills and MCP](skills-and-mcp.md): Teach the agent your runbooks with `SKILL.md` files, and give it extra tools by connecting MCP servers such as Grafana.
- [Configuration](configuration.md): Where settings come from: flags, environment variables, config files, per-project instruction files and the secrets file, and which one wins.
- [CLI parameters reference](parameters.md): Every CLI flag with its environment variable, type and default. Filter by name or group.
- [Models and hardware](models-and-hardware.md): Which Ollama models work, how much memory they need at a given context size, and what to expect from smaller models.
- [Security model](security.md): Why the model cannot run commands, where your data goes, what gets redacted, and how releases are signed.
- [Deploying in a cluster](deploying.md): Run opsllama inside Kubernetes on a schedule with the Helm chart, use a bundled or existing Ollama, and install in networks without internet access.
- [Observability](observability.md): Export traces, metrics and logs from every run to your own collector, and see model latency, tool outcomes and budget use in Grafana.
- [Air-gapped deployment](airgap.md): pre-pull models, transfer them, and run without internet access.

## Project

- [Architecture](ARCHITECTURE.md): the components, how a run moves through them, and how to add a tool.
- [Sample demo investigation](examples/oom-demo.md): real captured `final_report` output and tool trace from [`scripts/demo.sh`](../scripts/demo.sh).
- [Model benchmark (2026-12-11)](benchmarks/2026-12-11.md): reproducible multi-trial Ollama benchmark methodology and report-accuracy scoring from [`scripts/bench-models.sh`](../scripts/bench-models.sh).
- [Small-model benchmark (2026-12-11)](benchmarks/2026-12-11-small-models.md): the same scenarios at a 32768-token context for models that fit an 8 GB GPU, with measured memory.
- [Model benchmark (2026-12-23)](benchmarks/2026-12-23.md): 4-bit `muse-glimmer-1.5`, `nemotron-3.5-lightning`, `nemotron-3-nano` and `gemma4:12b` at a 131072-token context, plus [`inkling-2-mini` at 32768](benchmarks/2026-12-23-32k.md) and the [small models](benchmarks/2026-12-23-small-models.md) `nemotron-3.5-bolt:e4b` and `nemotron-3-nano:4b`.
- [Security model](SECURITY_MODEL.md): the assurance case: threat model, trust boundaries, design principles and weaknesses countered.
- [Releasing](RELEASING.md): cutting, signing and verifying a release.
- [Roadmap](ROADMAP.md): what is planned for the next year, and what is not.
- [Governance](../GOVERNANCE.md): how decisions are made, roles and continuity.
