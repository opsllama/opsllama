# Security model

This is opsllama's assurance case: what it protects, what it trusts, the design
principles it follows and the weaknesses it counters, with pointers to the code.
To report a vulnerability, see [SECURITY.md](../SECURITY.md).

## What you can expect

- **No shell from the model.** The model can only call typed tools. Process
  execution (`os/exec`, `syscall.Exec`) is forbidden in the tool and agent
  packages by `forbidigo` in [`.golangci.yml`](../.golangci.yml), which CI
  enforces. Kubeconfig `exec` plugins are never executed: only the exact
  `gke-gcloud-auth-plugin` entry (no extra arguments or custom `env`) and
  strictly validated forms of `aws eks get-token --cluster-name <name>` and
  `aws-iam-authenticator token -i <name>` (optional `--region`, `--profile`,
  `--output json`, and `AWS_PROFILE` / `AWS_REGION` / `AWS_DEFAULT_REGION` in
  `env`; `--role-arn` / `-r` / `--role` are explicitly rejected) are recognised
  and replaced in-process with token sources backed by Google Application
  Default Credentials or presigned AWS STS `GetCallerIdentity` tokens. Every
  other `exec` block, unknown flag, `auth-provider` block, and `proxy-url`
  entry on the selected context is rejected
  ([`internal/clients/kubeconfig.go`](../internal/clients/kubeconfig.go),
  [`internal/clients/gke_token.go`](../internal/clients/gke_token.go),
  [`internal/clients/eks_exec.go`](../internal/clients/eks_exec.go)). Entries
  for other contexts in the file are not used or checked.
- **Read-only by default.** Write tools (rollout restart, rollout undo, Helm
  rollback) are not registered unless their flag is set
  ([`internal/registry/standard.go`](../internal/registry/standard.go)). When
  enabled, they act only in namespaces named by `--namespace` or
  `--write-namespaces`, and refuse every write when neither is set
  ([`internal/tools/write_scope.go`](../internal/tools/write_scope.go)).
- **MCP tools are read-only unless allowed.** A tool from an MCP server is
  registered without `--mcp-allow-mutating` (or the server's `allowMutating`)
  only if it declares `readOnlyHint: true`
  ([`internal/clients/mcp/client.go`](../internal/clients/mcp/client.go)).
- **Secrets are scrubbed.** Tool output, MCP responses, kubeconfig errors and
  logs pass through the redactor in
  [`internal/sanitize`](../internal/sanitize/sanitize.go) before reaching the
  model, logs or reports. Fuzz tests check that planted AWS keys, GitHub tokens
  and bearer tokens never survive.
- **Local / self-hosted model only.** opsllama talks only to operator-configured
  Ollama, vLLM, or llama.cpp endpoints. Ollama uses the Ollama client library;
  vLLM and llama.cpp use a Go standard-library OpenAI-compatible client
  ([`internal/llm/openaicompat`](../internal/llm/openaicompat/)). It has
  no client or SDK for hosted commercial LLM APIs; a build test fails if one is
  added to `go.mod`
  ([`internal/build/outbound_llm_policy_test.go`](../internal/build/outbound_llm_policy_test.go)).
  For the vLLM and llama.cpp backends, `openaicompat.New` rejects configured
  hostnames on a built-in commercial cloud LLM host deny list
  ([`internal/llm/openaicompat/host_policy.go`](../internal/llm/openaicompat/host_policy.go))
  covering OpenAI, Azure OpenAI, Anthropic, Gemini, Mistral, Cohere, OpenRouter,
  Together, Groq, Fireworks, DeepSeek, and AWS Bedrock Runtime. The check
  matches hostnames only; it does not establish that an endpoint is
  operator-owned or private. Optional Bearer API keys for those two backends (`--llm-api-key` / `OPSLLAMA_LLM_API_KEY` / `--secrets-file`) are
  marked secret (redacted in `config show`) and scrubbed from every error
  returned by the client. opsllama warns at startup when the configured LLM host
  is not local.
- **Bounded runs.** Repeated-call and per-service circuit breakers, a
  wall-clock budget, an output byte budget and context summarization stop
  runaway runs ([`internal/guard`](../internal/guard/)).
- **Protected credentials on disk.** The secrets file must be exactly `0600`
  and the audit file `0600` or stricter, or opsllama refuses to start.
- **An audit trail without payloads.** Every tool call is recorded as a JSONL
  event with identity, tool, target and outcome, never the raw output
  ([`internal/audit`](../internal/audit/)).
- **Signed, attested releases.** Container images and the Helm chart are signed
  with keyless cosign; release checksums carry a cosign signature and every
  archive has SLSA build provenance. See [RELEASING.md](RELEASING.md).

## What you cannot expect

- **The model can be wrong or misled.** Logs, events, annotations and metrics
  the agent reads are written by others and can contain prompt injection.
  opsllama limits what a misled model can do (read-only tools, write scope,
  MCP filtering) but cannot make its conclusions correct. Check the cited
  evidence before acting.
- **Redaction is pattern-based.** It catches common secret formats, not every
  secret. Do not rely on it to make sensitive logs safe to share widely.
- **A remote Ollama host sees your data.** If `--ollama-host` points elsewhere,
  cluster metadata and scrubbed tool output travel to it. Use hosts you
  control, over TLS or a private network.
- **MCP servers are outside the typed tool model.** The read-only filter
  trusts each server to label its tools honestly, and a stdio server is a
  process you configured. Connect only servers you trust.
- **Permissions you grant are permissions it has.** opsllama does not narrow
  RBAC or IAM beyond what the identity it runs as already holds; grant the
  read-only roles in [permissions.md](permissions.md).

## Threat model

| Threat | Example | Mitigation |
|--------|---------|------------|
| Prompt injection through observed data | A pod log tells the model to delete a deployment | No delete tools exist; write tools are opt-in and scoped to named namespaces; MCP write tools need explicit opt-in |
| Credential leakage to the model or logs | A token printed in a container log | Scrubbing before model input and logging; secrets file instead of command-line flags |
| Code execution via configuration | A kubeconfig `exec` plugin, a skill with a script | Exec plugins never executed (only recognised GKE/EKS forms are replaced in-process; all others rejected); skills are Markdown only; no process execution in tools |
| Data exfiltration to a third party | Cluster data sent to a hosted model | No hosted model clients; warning for a non-local Ollama host; OTLP only to a configured endpoint |
| Runaway or costly runs | A model looping on the same call | Breakers, budgets and forced final report |
| Path traversal through tool arguments | `read_skill` asked for `../../etc/passwd` | Skill names must match a strict pattern and are looked up in memory; skill files resolved through symlinks must stay inside their root ([`internal/skills`](../internal/skills/)) |
| Supply-chain tampering | A modified release binary or action | SHA-pinned actions from allowed owners, signed artifacts, SLSA provenance, Dependabot and govulncheck |

## Trust boundaries

1. **The operator** (flags, environment, config, secrets and instruction files)
   is trusted. These choose what the agent can reach.
2. **The model** is not trusted to be correct or benign. Every tool call it
   makes is validated, budgeted, scoped and audited.
3. **Observed data** (logs, events, metrics, resource fields, MCP responses) is
   untrusted. It is scrubbed and truncated, and it can only influence the
   model, not run code.
4. **External services** (Kubernetes, AWS, Prometheus, MCP servers, Ollama) are
   reached with the credentials the operator configured. HTTPS endpoints use
   Go's standard TLS certificate verification, which opsllama never turns off.
   Two connections can be plain HTTP by the operator's choice: the default
   Ollama host on `localhost`, and OTLP export when `--otel-insecure` is set for
   a local collector.

## Secure design principles

- **Least privilege.** Tools are registered per capability flag, so the model
  never sees a tool that was not enabled. The Helm chart's ClusterRole is
  read-only, and optional grants (Helm secrets, Argo CD, Flux, KEDA, Karpenter,
  recovery) are separate switches. Release workflows mint short-lived GitHub App
  tokens scoped to one repository each.
- **Fail-safe defaults.** Writes are off; with writes on and no write scope,
  every write is refused. MCP tools without `readOnlyHint: true` are dropped.
  Loose permissions on the secrets or audit file stop the run.
- **Complete mediation.** Every tool call goes through the same path in the
  agent loop: budget and breaker checks, argument validation, write-scope
  check, scrubbing, truncation and audit.
- **Economy of mechanism.** Diagnostics are plain typed API calls; there is no
  plugin runtime, scripting layer or shell.
- **Separation of credentials.** Each integration uses its own credentials
  (kubeconfig or ServiceAccount, AWS identity, header values from the secrets
  file), and none of them is passed to the model.

## Common weaknesses countered

| Weakness | Where it is countered |
|----------|-----------------------|
| CWE-78 OS command injection | No process execution in tools or the agent (`forbidigo`); kubeconfig exec plugins never executed (unrecognised forms rejected) |
| CWE-22 Path traversal | Skill name pattern and root containment in [`internal/skills`](../internal/skills/) |
| CWE-200, CWE-532 Information exposure, secrets in logs | [`internal/sanitize`](../internal/sanitize/) on model input, logs and audit; audit events omit payloads |
| CWE-732 Incorrect permission assignment | `0600` checks on the secrets and audit files |
| CWE-20 Improper input validation | Per-tool JSON schemas and `Validate` methods; `final_report` schema validation |
| CWE-284, CWE-862 Improper access control | Capability flags, write scope, MCP read-only filter |
| CWE-400 Uncontrolled resource consumption | Budgets, breakers, output truncation and capped metric ranges |
| CWE-295 Improper certificate validation | Standard Go TLS verification for every HTTPS client; no code path sets `InsecureSkipVerify` |
| CWE-829 Untrusted functionality | SHA-pinned actions from allowed owners, verified by [`internal/build/actions_policy_test.go`](../internal/build/actions_policy_test.go) |
