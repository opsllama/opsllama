# Roadmap

This is what opsllama plans to work on over the next year, and what it will not
do. Individual items are tracked as issues in the
[v1.1+ milestone](https://github.com/opsllama/opsllama/milestone/2); the
maintainer moves them into a release milestone when work starts. Priorities can
change, and the reason is recorded on the issue. See
[GOVERNANCE.md](../GOVERNANCE.md) for how those decisions are made.

## Planned

- **More local model runtimes.** Support runtimes besides Ollama that serve
  models on your own hardware: llama.cpp, vLLM, LM Studio and MLX
  ([#129](https://github.com/opsllama/opsllama/issues/129),
  [#113](https://github.com/opsllama/opsllama/issues/113),
  [#112](https://github.com/opsllama/opsllama/issues/112),
  [#114](https://github.com/opsllama/opsllama/issues/114)).
- **Running inside the cluster on events.** A `Diagnosis` custom resource and a
  controller that runs an investigation for each one, an Alertmanager webhook
  that creates them from firing alerts, and controller-managed scheduled sweeps
  ([#58](https://github.com/opsllama/opsllama/issues/58),
  [#59](https://github.com/opsllama/opsllama/issues/59),
  [#60](https://github.com/opsllama/opsllama/issues/60),
  [#61](https://github.com/opsllama/opsllama/issues/61)).
- **Resuming and remembering runs.** Checkpoint transcripts so a run can resume
  after interruption, and keep reviewed lessons from past runs for later ones
  ([#70](https://github.com/opsllama/opsllama/issues/70),
  [#71](https://github.com/opsllama/opsllama/issues/71),
  [#75](https://github.com/opsllama/opsllama/issues/75)–[#79](https://github.com/opsllama/opsllama/issues/79)).
- **Sending reports where teams work.** Pluggable report sinks such as Slack,
  Jira, PagerDuty, webhooks and S3, each with its own redaction profile
  ([#72](https://github.com/opsllama/opsllama/issues/72),
  [#73](https://github.com/opsllama/opsllama/issues/73)).
- **Deeper diagnostics.** CloudTrail correlation, cost data, Istio, workload
  dependency mapping, and gated node remediation
  ([#277](https://github.com/opsllama/opsllama/issues/277),
  [#289](https://github.com/opsllama/opsllama/issues/289),
  [#290](https://github.com/opsllama/opsllama/issues/290),
  [#81](https://github.com/opsllama/opsllama/issues/81),
  [#278](https://github.com/opsllama/opsllama/issues/278)).
- **Smarter use of the model.** Investigation depth that follows the question,
  hypothesis tracking, a real tokenizer for context sizing, and a smaller model
  for summarization
  ([#131](https://github.com/opsllama/opsllama/issues/131),
  [#80](https://github.com/opsllama/opsllama/issues/80),
  [#285](https://github.com/opsllama/opsllama/issues/285),
  [#286](https://github.com/opsllama/opsllama/issues/286)).
- **Code and test health.** The refactoring, performance and test issues in
  the milestone, such as parallel tests and shared test fakes.

## Not planned

These follow from the project's security model ([docs/SECURITY_MODEL.md](SECURITY_MODEL.md))
and will not change without a public discussion first:

- Running shell commands from the agent or its tools. Diagnostics use typed
  API clients only.
- Sending cluster data to a hosted model by default. Any future support for a
  remote model API will be off unless explicitly configured.
- Usage analytics or telemetry sent to the project. OpenTelemetry data goes
  only to an endpoint you configure.
- Write actions that are on by default or not limited to namespaces you name.
