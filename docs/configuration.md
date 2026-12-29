# Configuration

Where settings come from: flags, environment variables, config files, per-project instruction files and the secrets file, and which one wins.

## Precedence

From highest to lowest: an explicit CLI flag, then instruction-file front-matter (for the keys it supports), then environment variables (`OPSLLAMA_*`), then config files, then compiled defaults. Every flag and its variable is listed in the CLI parameters reference.

## Config files

opsllama reads a user config at `~/.opsllama/config.json` and a project config at `.opsllama/config.json` in the working directory; the project file wins on conflicts. `opsllama config init` writes a starter file and `opsllama config show` prints the effective configuration with secrets masked.

```bash
opsllama config init
opsllama config show
```

## Instruction files

Put team context in an instruction file at the root of a project: service names, where logs live, what "healthy" means for you. opsllama auto-discovers `OLLAMA.md`, `CLAUDE.md`, `GEMINI.md`, `AGENTS.md` or `AGENT.md`, or you can pass one with `--instructions`. The Markdown body is added to the system prompt.

An optional YAML front-matter block can set model and budget options for that project: `model`, `ollama-host`, `num-ctx`, `temperature`, `top-k`, `top-p`, `repeat-penalty`, `max-iterations`, `max-tool-calls`, `max-repeated-calls`, `max-duration`, `max-tool-bytes` and `max-context-tokens`.

```markdown
---
model: qwen4:35b-a3b-q4_K_M
num-ctx: 65536
max-duration: 10m
---
# payments platform

- Services run in the payments and payments-workers namespaces.
- checkout-api depends on Postgres (RDS orders-prod) and Redis (ElastiCache).
- A p99 above 800 ms on /checkout is an incident.
```

## Secrets file

Header values and tokens passed as flags are visible in the process list. Put them in a file with exactly `0600` permissions and pass `--secrets-file`; opsllama refuses to start if the permissions are looser. Keys in the file override the matching flags and variables. Secret settings are masked in config dumps and audit output.

```env
LLM_API_KEY=your-server-token
PROMETHEUS_HEADERS=Authorization=Bearer xxx,X-Scope-OrgID=monitoring
DATADOG_HEADERS=DD-API-KEY=xxx,DD-APPLICATION-KEY=yyy
NEWRELIC_HEADERS=API-Key=zzz
OTEL_HEADERS=x-api-key=abc
```
