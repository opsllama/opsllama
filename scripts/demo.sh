#!/usr/bin/env bash
# Reproducible local demo: spins up a disposable kind cluster via
# scripts/integration-cluster.sh, deploys the OOMKilled and CrashLoopBackOff
# scenarios from deploy/scenarios/, runs a read-only opsllama investigation
# against a local Ollama server, and writes the captured report plus run
# metadata under docs/examples/.
#
# Usage:
#   scripts/demo.sh
#
# Environment overrides:
#   OPSLLAMA_KIND_CLUSTER         kind cluster name (default: opsllama-demo)
#   OPSLLAMA_KEEP_CLUSTER=1       preserve the kind cluster after exit
#   OPSLLAMA_BIN                  use an existing opsllama binary instead of building
#   OPSLLAMA_MODEL                Ollama model tag (default: qwen3.8:27b)
#   OPSLLAMA_NUM_CTX              Ollama context window (default: 131072)
#   OPSLLAMA_OLLAMA_HOST          Ollama URL (default: $OLLAMA_HOST if set, else http://localhost:11434)
#   OPSLLAMA_DEMO_PROMPT          prompt to run (default: "Why is oom-app restarting?")
#   OPSLLAMA_DEMO_OUT_DIR         output directory (default: docs/examples)
#   OPSLLAMA_DEMO_CAPTURE_STDERR  optional file path to save raw stderr logs
#   DEMO_WAIT_SECONDS             seconds to wait for failing pods (default: 180)
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CLUSTER="${OPSLLAMA_KIND_CLUSTER:-opsllama-demo}"
MODEL="${OPSLLAMA_MODEL:-qwen3.8:27b}"
NUM_CTX="${OPSLLAMA_NUM_CTX:-131072}"
OLLAMA_URL="${OPSLLAMA_OLLAMA_HOST:-${OLLAMA_HOST:-http://localhost:11434}}"
PROMPT="${OPSLLAMA_DEMO_PROMPT:-Why is oom-app restarting?}"
OUT_DIR="${OPSLLAMA_DEMO_OUT_DIR:-$ROOT/docs/examples}"
WAIT_SECONDS="${DEMO_WAIT_SECONDS:-180}"
NAMESPACE="sre-demo"

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "error: required command '$1' not found on PATH" >&2
    exit 1
  fi
}

require_cmd kubectl
require_cmd kind
require_cmd curl
if [[ -z "${OPSLLAMA_BIN:-}" ]]; then
  require_cmd go
fi

echo "==> checking Ollama at $OLLAMA_URL" >&2
OLLAMA_VER_JSON="$(curl -fsS --max-time 5 "${OLLAMA_URL%/}/api/version" 2>/dev/null || true)"
if [[ -z "$OLLAMA_VER_JSON" ]]; then
  echo "error: Ollama is not reachable at $OLLAMA_URL — start Ollama and pull '$MODEL' first" >&2
  exit 1
fi
OLLAMA_VERSION="$(printf '%s' "$OLLAMA_VER_JSON" | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
OLLAMA_VERSION="${OLLAMA_VERSION:-unknown}"

TMP_DIR="$(mktemp -d -t opsllama-demo.XXXXXXXX)"
# The demo writes its own kubeconfig inside TMP_DIR and never reads or deletes
# the user's: every kubectl and opsllama call below uses DEMO_KUBECONFIG.
DEMO_KUBECONFIG="$TMP_DIR/kubeconfig"
CLUSTER_STARTED=""
cleanup() {
  local rc=$?
  if [[ -n "$CLUSTER_STARTED" && -n "${OPSLLAMA_KEEP_CLUSTER:-}" ]]; then
    echo "==> keeping demo cluster '$CLUSTER' (kubeconfig: $DEMO_KUBECONFIG)" >&2
    exit "$rc"
  fi
  if [[ -n "$CLUSTER_STARTED" ]]; then
    echo "==> tearing down demo cluster '$CLUSTER'" >&2
    OPSLLAMA_KIND_CLUSTER="$CLUSTER" OPSLLAMA_KUBECONFIG="$DEMO_KUBECONFIG" \
      "$ROOT/scripts/integration-cluster.sh" down || true
  fi
  rm -rf "$TMP_DIR"
  exit "$rc"
}
trap cleanup EXIT

echo "==> creating kind cluster '$CLUSTER'" >&2
# Run `up` as a plain command, not inside eval "$(...)", so a failed cluster
# creation stops the script under set -e instead of falling through to the
# user's current kubeconfig context.
CLUSTER_STARTED=1
OPSLLAMA_KIND_CLUSTER="$CLUSTER" OPSLLAMA_KUBECONFIG="$DEMO_KUBECONFIG" \
  "$ROOT/scripts/integration-cluster.sh" up >/dev/null
export KUBECONFIG="$DEMO_KUBECONFIG"

# Refuse to touch anything but the demo cluster.
CURRENT_CONTEXT="$(kubectl config current-context 2>/dev/null || true)"
if [[ "$CURRENT_CONTEXT" != "kind-$CLUSTER" ]]; then
  echo "error: expected kubectl context 'kind-$CLUSTER' but got '${CURRENT_CONTEXT:-none}'; not applying the demo scenarios" >&2
  exit 1
fi

echo "==> deploying sre-demo scenarios (oomkilled + crashloop)" >&2
kubectl apply -f "$ROOT/deploy/scenarios/namespace.yaml" >&2
kubectl apply -f "$ROOT/deploy/scenarios/oomkilled.yaml" >&2
kubectl apply -f "$ROOT/deploy/scenarios/crashloop.yaml" >&2

wait_for_failure() {
  local deadline=$((SECONDS + WAIT_SECONDS))
  while (( SECONDS < deadline )); do
    local oom_restarts crash_restarts
    oom_restarts="$(kubectl -n "$NAMESPACE" get pods -l app=oom-app \
      -o jsonpath='{.items[0].status.containerStatuses[0].restartCount}' 2>/dev/null || echo 0)"
    crash_restarts="$(kubectl -n "$NAMESPACE" get pods -l app=crashloop-app \
      -o jsonpath='{.items[0].status.containerStatuses[0].restartCount}' 2>/dev/null || echo 0)"
    oom_restarts="${oom_restarts:-0}"
    crash_restarts="${crash_restarts:-0}"

    local oom_reason
    oom_reason="$(kubectl -n "$NAMESPACE" get pods -l app=oom-app \
      -o jsonpath='{.items[0].status.containerStatuses[0].lastState.terminated.reason}' 2>/dev/null || true)"

    if (( oom_restarts >= 1 )) && [[ "$oom_reason" == "OOMKilled" ]] && (( crash_restarts >= 1 )); then
      echo "==> failure state observed: oom-app (OOMKilled, restarts=$oom_restarts), crashloop-app (restarts=$crash_restarts)" >&2
      return 0
    fi
    sleep 3
  done

  echo "error: timed out after ${WAIT_SECONDS}s waiting for oom-app (OOMKilled) and crashloop-app restarts" >&2
  kubectl -n "$NAMESPACE" get pods -o wide >&2 || true
  return 1
}

wait_for_failure

BIN="${OPSLLAMA_BIN:-$TMP_DIR/opsllama}"
if [[ -z "${OPSLLAMA_BIN:-}" ]]; then
  echo "==> building opsllama from current working tree" >&2
  COMMIT="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo none)"
  BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  MOD_PATH="$(awk '$1 == "module" { print $2; exit }' "$ROOT/go.mod")"
  (
    cd "$ROOT"
    go build -trimpath -ldflags \
      "-X ${MOD_PATH}/internal/build.Commit=${COMMIT} -X ${MOD_PATH}/internal/build.Date=${BUILD_DATE}" \
      -o "$BIN" ./cmd/opsllama
  )
fi

OPSLLAMA_VERSION="$("$BIN" --version | head -n1)"
K8S_VERSION="$(kubectl version -o json 2>/dev/null | sed -n '/"serverVersion"/,/}/s/.*"gitVersion"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1 || true)"
K8S_VERSION="${K8S_VERSION:-kind}"

TMP_REPORT="$TMP_DIR/report.json"
TMP_STDERR="$TMP_DIR/stderr.log"

echo "==> running read-only opsllama demo ($MODEL, --num-ctx $NUM_CTX)" >&2
"$BIN" "$PROMPT" \
  --kubeconfig "$KUBECONFIG" \
  --namespace "$NAMESPACE" \
  --model "$MODEL" \
  --num-ctx "$NUM_CTX" \
  --ollama-host "$OLLAMA_URL" \
  --skills-dir "$ROOT/examples/skills" \
  --json \
  >"$TMP_REPORT" 2>"$TMP_STDERR" || RUN_RC=$?
RUN_RC="${RUN_RC:-0}"

if [[ -n "${OPSLLAMA_DEMO_CAPTURE_STDERR:-}" ]]; then
  mkdir -p "$(dirname "$OPSLLAMA_DEMO_CAPTURE_STDERR")"
  cp "$TMP_STDERR" "$OPSLLAMA_DEMO_CAPTURE_STDERR"
fi

if (( RUN_RC != 0 )); then
  echo "error: opsllama exited with status $RUN_RC (is '$MODEL' pulled in Ollama?); stderr follows:" >&2
  cat "$TMP_STDERR" >&2
  exit "$RUN_RC"
fi
if ! grep -q '"status"' "$TMP_REPORT"; then
  echo "error: opsllama did not produce a valid JSON report; stderr follows:" >&2
  cat "$TMP_STDERR" >&2
  exit 1
fi

mkdir -p "$OUT_DIR"
REPORT_JSON_PATH="$OUT_DIR/oom-demo-report.json"
REPORT_MD_PATH="$OUT_DIR/oom-demo.md"

cp "$TMP_REPORT" "$REPORT_JSON_PATH"

TOOL_CALLS_MD="$TMP_DIR/tool_calls.md"
if command -v python3 >/dev/null 2>&1; then
  python3 - "$TMP_STDERR" >"$TOOL_CALLS_MD" <<'PY'
import json, sys

rows = []
with open(sys.argv[1], encoding="utf-8", errors="replace") as f:
    for line in f:
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            rec = json.loads(line)
        except json.JSONDecodeError:
            continue
        if rec.get("msg") != "tool executed":
            continue
        tname = rec.get("tool_name", "")
        outcome = rec.get("outcome", "")
        summary = rec.get("summary", "")
        if not tname:
            continue
        if summary:
            rows.append(f"- `{tname}` (`{outcome}`) — {summary}")
        else:
            rows.append(f"- `{tname}` (`{outcome}`)")

if not rows:
    rows.append("- No tool execution logs captured.")
print("\n".join(rows))
PY
elif command -v jq >/dev/null 2>&1; then
  jq -rR 'fromjson? | select(.msg == "tool executed" and .tool_name != null) | if (.summary // "") != "" then "- `\(.tool_name)` (`\(.outcome // "")`) — \(.summary)" else "- `\(.tool_name)` (`\(.outcome // "")`)" end' "$TMP_STDERR" >"$TOOL_CALLS_MD" || : >"$TOOL_CALLS_MD"
  [[ -s "$TOOL_CALLS_MD" ]] || printf -- '- No tool execution logs captured.\n' >"$TOOL_CALLS_MD"
else
  printf -- '- Tool execution log extraction requires `python3` or `jq`.\n' >"$TOOL_CALLS_MD"
fi

{
  cat <<EOF
# Captured demo investigation (\`oomkilled\` + \`crashloop\`)

Generated by [\`scripts/demo.sh\`](../../scripts/demo.sh) against a real local Kubernetes cluster (\`kind\`) and a local Ollama server. Do not edit by hand; re-run \`./scripts/demo.sh\` to regenerate.

## Run metadata

| Field | Value |
| --- | --- |
| opsllama version | \`$OPSLLAMA_VERSION\` |
| Ollama version | \`$OLLAMA_VERSION\` |
| Model (\`--model\`) | \`$MODEL\` |
| Context (\`--num-ctx\`) | \`$NUM_CTX\` |
| Kubernetes server | \`$K8S_VERSION\` |
| Namespace | \`$NAMESPACE\` |
| Scenarios applied | [\`deploy/scenarios/oomkilled.yaml\`](../../deploy/scenarios/oomkilled.yaml), [\`deploy/scenarios/crashloop.yaml\`](../../deploy/scenarios/crashloop.yaml) |
| Report JSON | [\`oom-demo-report.json\`](oom-demo-report.json) |

## Command

\`\`\`bash
opsllama "$PROMPT" \\
  --namespace $NAMESPACE \\
  --model $MODEL \\
  --num-ctx $NUM_CTX \\
  --skills-dir ./examples/skills \\
  --json
\`\`\`

## Tool calls executed during this run

EOF
  cat "$TOOL_CALLS_MD"
  cat <<'EOF'

## Captured `final_report` JSON

```json
EOF
  cat "$REPORT_JSON_PATH"
  cat <<'EOF'
```

## Regenerating

```bash
./scripts/demo.sh
```
EOF
} >"$REPORT_MD_PATH"

echo "==> wrote $REPORT_JSON_PATH and $REPORT_MD_PATH" >&2
