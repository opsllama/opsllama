<!-- Generated from the opsllama.ai docs content. Edit the website data and regenerate. -->

# How a run works

What happens between your question and the report: preflight, runbook loading, tool calls, the guards that keep a run bounded, and the final report.

## The loop

opsllama builds a system prompt from your question, the run scope, any instruction file (such as `AGENTS.md` or `OLLAMA.md`) and the names of the available runbooks, then lets the model call tools until it files a report.

- Turn 1: `target_preflight` confirms the cluster, namespace, Kubernetes version, metrics-server and Prometheus availability, and AWS access. If a runbook matches the incident, `read_skill` loads it in the same turn.
- Investigation: the model calls typed tools, several per turn when they are independent. Each result is scrubbed for secrets and truncated to its byte budget before the model sees it.
- Report: the model calls `final_report`. opsllama validates it against the JSON schema and session grounding rules (checking that `evidence` cites executed tools and keeps unconfirmed or causal speculation separate); if validation fails, it returns the error and the model retries.

## Guards that keep a run bounded

There is no fixed turn limit by default (`--max-iterations 0` and `--max-tool-calls 0`), because local inference has no per-token bill and a hard cap tends to cut off good investigations. These guards stop runaway runs:

- Repeated-call breaker: the same call with equivalent arguments is refused after `--max-repeated-calls` (default 3).
- Wall-clock budget: the run stops at `--max-duration` (default 15m), including turns already in flight.
- Output budget: total tool output is capped by `--max-tool-bytes` (default 524288 bytes).
- Context summarization: when the conversation passes `--context-summarization-threshold` (0.8) of `--max-context-tokens`, older turns are summarized so the model keeps working.
- Circuit breakers: a failing backend (an AWS service, an MCP server) is short-circuited instead of retried in a loop.
- Thinking is off on tool turns and on for the final report (`--enable-thinking` keeps it on for every turn).
- If breakers keep firing turn after turn, opsllama forces a final report.

## Final report fields

Required: `status`, `summary`, `next_action` and `confidence` (`high`, `medium` or `low`). `findings_only` and `resolved` runs also require at least one `evidence` entry backed by a tool that succeeded during the run. Optional fields carry the detail: `scope`, `evidence` (direct tool observations with `tool` and `finding`), `hypotheses` (unconfirmed candidate causes, each with `claim` and `confirm_by`), `actions_taken`, and `limitations`. Repeated evidence entries with the same tool and finding — for example a tool result replayed after a cache hit — are removed before the report is rendered, keeping the first entry and preserving order; findings are matched ignoring surrounding whitespace, collapsed internal whitespace and case, while the report keeps the original first-seen text. Different findings from the same tool are all kept. With `--json` the report is printed as JSON on stdout; logs go to stderr.

```json
{
  "status": "findings_only",
  "summary": "checkout-api is OOMKilled under a 512Mi limit during cache warmup.",
  "evidence": [
    { "tool": "k8s_get_pod",
      "finding": "limits.memory=512Mi, last state OOMKilled, exit 137" },
    { "tool": "k8s_get_pod_logs",
      "finding": "previous container: \"fatal error: runtime: out of memory\"" }
  ],
  "hypotheses": [
    { "claim": "Recent cache configuration increase raised baseline heap usage during warmup",
      "confirm_by": "Inspect recent ConfigMap or Helm value changes for cache size limits" }
  ],
  "actions_taken": [],
  "next_action": "Raise the memory limit or cap cache warmup concurrency.",
  "confidence": "high"
}
```

## Audit trail

Every tool call is recorded as a JSONL audit event on stderr, and in `--audit-file` if you set it. Each one has `action: "tool_call"`, the `tool` name, the `cluster`, `namespace`, `kind` and `name` the call targeted, its `outcome`, `cached` when it was served from the run's tool cache, and the run and trace IDs. Write tools add a second event describing the change they made. Events hold operational metadata only: identity, tool, target resource, correlation IDs and outcome. Log payloads and raw tool output are never written to the audit file. To debug a run, enable `--log-tool-bodies` with `--log-level` debug, which writes full tool input and output to the normal logs instead.
