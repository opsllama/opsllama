# Skills and MCP

Teach the agent your runbooks with `SKILL.md` files, and give it extra tools by connecting MCP servers such as Grafana.

## SKILL.md runbooks

A skill is a directory with a `SKILL.md` file: a short description up top, then the steps an experienced SRE would follow for that kind of incident. opsllama lists every skill name and description in the system prompt, and the model loads the full text of the matching one with `read_skill` on its first turn.

Skills are found in `.opsllama/skills` (in the working directory), `~/.config/opsllama/skills`, and any comma-separated directories in `--skills-dir`. In the Helm chart, mount them from a ConfigMap (`skills.configMap`) or define them inline (`skills.inline`).

Skills are Markdown guidance only. They cannot run scripts, so a skill can steer which tools the model calls but cannot do anything a tool cannot.

## Example runbooks

The repository ships seven runbooks in `examples/skills/`:

- `crashloop-oom-triage`: CrashLoopBackOff, OOMKilled (exit 137), probe kills, memory saturation.
- `pending-pod-scheduling`: FailedScheduling, ResourceQuota, pending PVCs, taints, Karpenter and KEDA limits.
- `service-5xx-endpoints`: 502, 503 and 504 errors, empty EndpointSlices, readiness probes, load balancer checks.
- `node-pressure-evictions`: NotReady nodes, memory, disk and PID pressure, evictions.
- `gpu-triage`: GPU capacity versus requests, pending GPU pods, CUDA out-of-memory errors, DCGM metrics.
- `rollout-gitops-regression`: failed rollouts, Helm revision history and values drift, Argo CD and Flux sync state.
- `rds-latency-saturation`: RDS and Aurora topology, CloudWatch and OS metrics, Performance Insights slow SQL.

```bash
opsllama "Investigate GPU scheduling failures in ml-serving" \
  --namespace ml-serving \
  --skills-dir ./examples/skills
```

## MCP servers

With `--enable-mcp`, opsllama connects to the MCP servers in `.opsllama/mcp.json`, `~/.config/opsllama/mcp.json`, or the file given with `--mcp-config`. Servers can be remote (Streamable HTTP, with `url` and `headers`) or local processes (stdio, with `command`, `args` and `env`). `${VAR}` placeholders in headers, args and env are filled from the environment at startup, and a missing variable is an error.

Their tools are registered as `mcp_<server>_<tool>`, and every response passes through the same secret scrubbing, byte budgets and circuit breakers as built-in tools.

```json
{
  "mcpServers": {
    "grafana": {
      "url": "https://grafana.internal/mcp",
      "headers": { "Authorization": "Bearer ${GRAFANA_MCP_TOKEN}" }
    },
    "runbooks": {
      "command": "/usr/local/bin/runbooks-mcp",
      "args": ["--readonly"],
      "env": { "API_TOKEN": "${RUNBOOKS_TOKEN}" }
    }
  }
}
```

## Read-only filtering and trust

By default only tools that the server marks with `readOnlyHint: true` are registered. To allow others, set `"allowMutating": true` on one server or pass `--mcp-allow-mutating` for all of them.

That filter depends on the server labelling its tools honestly, and an MCP server runs outside the typed tool model. Connect only servers you trust, and review every tool a server offers before allowing writes.
