# Architecture

opsllama is a single Go binary. A run takes a question in plain language,
lets a local model investigate it by calling typed tools, and prints a
schema-validated report. This document describes the parts and how a run moves
through them. For the user-facing view, see [How a run works](how-it-works.md);
for the security properties, see [SECURITY_MODEL.md](SECURITY_MODEL.md).

## Components

```text
                    ┌──────────────── opsllama process ─────────────────┐
  question, flags   │  cli ─▶ config ─▶ registry ─▶ agent loop          │
  ───────────────▶  │                    (tools)      │   ▲             │
                    │                                  ▼   │             │
                    │                ┌─ guard (budgets, breakers)        │
                    │                ├─ sanitize (secret scrubbing)      │
                    │                ├─ audit (JSONL events)             │
                    │                └─ telemetry (OTel)                 │
                    └──────┬───────────────┬───────────────┬────────────┘
                           │               │               │
                    Ollama HTTP API   Kubernetes / AWS /   MCP servers
                    (local model)     Prometheus / … APIs  (opt-in)
```

| Component | Package | Responsibility |
|-----------|---------|----------------|
| CLI | `cmd/opsllama`, `internal/cli` | Parses flags, builds the AWS and Kubernetes clients, registers the enabled tools, starts the run and prints the report. |
| Configuration | `internal/config`, `internal/instructions` | Merges flags, environment variables, config files, instruction-file front-matter and the secrets file, and validates the result. |
| Agent loop | `internal/agent`, `internal/prompt` | Builds the system prompt, sends the conversation to the model, dispatches tool calls, enforces budgets and validates `final_report`. |
| Model client | `internal/ollama` | Streams chat completions from Ollama, reassembles streamed tool calls and manages the conversation history. |
| Tools | `internal/tools/...`, `internal/registry` | Typed tools: each has a name, a description for the model, a JSON schema, argument validation and an `Execute` method that calls an API client. `registry` decides which tools are registered from the capability flags. |
| Clients | `internal/clients`, `internal/clients/mcp`, `internal/httpproxy` | Kubernetes (kubeconfig, EKS or in-cluster), AWS SDK, MCP (Streamable HTTP and stdio) and outbound HTTP with optional proxy. |
| Guards | `internal/guard` | Run budgets (iterations, tool calls, wall clock, output bytes, context tokens) and per-call and per-service circuit breakers. |
| Sanitizer | `internal/sanitize` | Redacts secrets from text before it reaches the model, logs or reports. |
| Skills | `internal/skills` | Discovers `SKILL.md` runbooks and serves them through `read_skill`. |
| Audit and telemetry | `internal/audit`, `internal/telemetry` | JSONL audit events, structured logs, and OpenTelemetry traces and metrics. |
| Async jobs | `internal/jobs` | Tracks long-running operations, such as a rollout being watched, so the model can poll them. |

## A run, step by step

1. **Configure.** `cli` loads the configuration, refuses a secrets file that is
   not `0600`, resolves the Kubernetes and AWS targets, and warns if the Ollama
   host is not local.
2. **Register tools.** `registry` registers the always-on tools (agent control,
   Kubernetes diagnostics, Helm and EKS readers) and each opt-in group whose
   flag is set. Write tools are registered only behind their own flags. MCP
   tools are added from the configured servers, filtered to read-only unless
   writes are allowed.
3. **Prompt.** `prompt` builds the system prompt from the question, the run
   scope, any instruction file and the names and descriptions of the
   discovered skills.
4. **Loop.** `agent` sends the conversation to the model through `ollama`. For
   each tool call in the response it:
   - checks the budgets and circuit breakers in `guard`,
   - validates the arguments against the tool's schema and the tool's own
     checks,
   - for write tools, checks the target namespace against the write scope,
   - runs the tool, then scrubs and truncates its output before adding it to
     the conversation,
   - writes an audit event.
   Independent calls in one turn run in parallel. When the conversation nears
   the context limit, older turns are summarized.
5. **Report.** The model ends the run with `final_report`. `agent` validates it
   against the report schema and asks the model to correct it if needed, or
   forces a report when a budget or the breakers stop the run.

## Tools

Every tool implements the `Tool` interface in `internal/tools/tool.go`:
`Name`, `Description`, `Schema`, `Validate` and `Execute`. `Execute` receives a
`Deps` bundle (API clients, limits, clock, logger) and returns an `Envelope`
with an outcome, a one-line summary, the data and a truncation flag. Tools never
start processes; the linter forbids `os/exec` and `syscall.Exec` in the tool
and agent packages.

The complete list, with the flag that enables each group, is in
[tools.md](tools.md).

### Adding a tool

1. Add a type implementing `Tool` in the package for its service under
   `internal/tools/`, with a strict schema and a `Validate` that rejects
   anything outside it.
2. Return data through `tools.TruncateForModel` so output is scrubbed and
   bounded.
3. Register it in `internal/registry/standard.go`, behind a capability flag
   unless it belongs to the always-on set. Write tools must check the write
   scope.
4. Add tests with a fake client, and document the tool in the docs.

## Deployment shapes

- **CLI** on a workstation or bastion, against a local Ollama.
- **Container** (`ghcr.io/opsllama/opsllama`), distroless and non-root.
- **Helm chart** in a cluster: a ServiceAccount and the read-only ClusterRole,
  plus opt-in pieces: a CronJob for scheduled checks, namespace-scoped recovery
  Roles, and a bundled Ollama (external by default). A long-running controller
  Deployment exists in the chart but is off by default until the controller's
  watch loop ships. See [deploying.md](deploying.md).
