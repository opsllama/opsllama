#!/usr/bin/env bash
# Reproducible local Ollama model benchmark: runs N trials per model across the
# five Kubernetes diagnostic scenarios plus the paired zero-endpoint
# evidence-sufficiency scenarios, records hardware and Ollama metadata, and
# writes JSON + Markdown reports under docs/benchmarks/.
#
# Usage:
#   scripts/bench-models.sh
#
# Environment overrides:
#   OPSLLAMA_BENCH_MODELS         comma-separated Ollama models (default: qwen4:35b-a3b-q4_K_M,qwen3.8:27b,gemma4:26b,gemma4:12b-it-q8_0)
#   OPSLLAMA_BENCH_TRIALS         trials per scenario per model (default: 3)
#   OPSLLAMA_BENCH_NUM_CTX        Ollama context window (default: 131072)
#   OPSLLAMA_BENCH_NUM_PREDICT    max tokens per turn (default: 8192)
#   OPSLLAMA_BENCH_DATE           report filename stem YYYY-MM-DD (default: UTC today)
#   OPSLLAMA_BENCH_OUT_DIR        output directory (default: docs/benchmarks)
#   OPSLLAMA_BENCH_TIMEOUT        go test timeout (default: 3h)
#   OPSLLAMA_OLLAMA_HOST          Ollama URL (default: $OLLAMA_HOST if set, else http://localhost:11434)
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
MODELS="${OPSLLAMA_BENCH_MODELS:-qwen4:35b-a3b-q4_K_M,qwen3.8:27b,gemma4:26b,gemma4:12b-it-q8_0}"
TRIALS="${OPSLLAMA_BENCH_TRIALS:-3}"
NUM_CTX="${OPSLLAMA_BENCH_NUM_CTX:-131072}"
NUM_PREDICT="${OPSLLAMA_BENCH_NUM_PREDICT:-8192}"
BENCH_DATE="${OPSLLAMA_BENCH_DATE:-$(date -u +%Y-%m-%d)}"
OUT_DIR="${OPSLLAMA_BENCH_OUT_DIR:-$ROOT/docs/benchmarks}"
TIMEOUT="${OPSLLAMA_BENCH_TIMEOUT:-3h}"
OLLAMA_URL="${OPSLLAMA_OLLAMA_HOST:-${OLLAMA_HOST:-http://localhost:11434}}"

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "error: required command '$1' not found on PATH" >&2
    exit 1
  fi
}

require_cmd go
require_cmd curl

echo "==> checking Ollama at $OLLAMA_URL" >&2
if ! curl -fsS --max-time 5 "${OLLAMA_URL%/}/api/version" >/dev/null 2>&1; then
  echo "error: Ollama is not reachable at $OLLAMA_URL — start Ollama first" >&2
  exit 1
fi

detect_os() {
  uname -srm
}

detect_cpu() {
  if command -v lscpu >/dev/null 2>&1; then
    local name count
    name="$(lscpu | awk -F: '/Model name/ { sub(/^[[:space:]]+/, "", $2); print $2; exit }')"
    count="$(lscpu | awk -F: '/^CPU\(s\):/ { sub(/^[[:space:]]+/, "", $2); print $2; exit }')"
    if [[ -n "$name" ]]; then
      echo "${name}${count:+ ($count vCPUs)}"
      return
    fi
  fi
  if command -v sysctl >/dev/null 2>&1; then
    sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m
    return
  fi
  uname -m
}

detect_gpu_and_memory() {
  local sys_ram=""
  if command -v free >/dev/null 2>&1; then
    sys_ram="$(free -h | awk '/^Mem:/ { print $2 }')"
  elif command -v sysctl >/dev/null 2>&1; then
    local bytes
    bytes="$(sysctl -n hw.memsize 2>/dev/null || true)"
    if [[ -n "$bytes" ]]; then
      sys_ram="$(awk -v b="$bytes" 'BEGIN { printf "%.0f GiB", b / 1073741824 }')"
    fi
  fi

  local gpu="none / CPU"
  local vram=""
  if command -v nvidia-smi >/dev/null 2>&1; then
    local gpu_lines
    gpu_lines="$(nvidia-smi --query-gpu=name,memory.total --format=csv,noheader 2>/dev/null || true)"
    if [[ -n "$gpu_lines" ]]; then
      gpu="$(printf '%s\n' "$gpu_lines" | awk -F', ' '
        { c[$1]++; n++ }
        END {
          out=""
          for (k in c) {
            item = (c[k] > 1) ? c[k] "x " k : k
            out = (out == "") ? item : out ", " item
          }
          print out
        }')"
      vram="$(printf '%s\n' "$gpu_lines" | awk -F', ' '
        {
          split($2, p, " ")
          mib += p[1]
        }
        END {
          if (mib > 0) printf "%.1f GiB VRAM (%d MiB)", mib / 1024, mib
        }')"
    fi
  elif [[ "$(uname -s)" == "Darwin" ]]; then
    gpu="Apple Silicon unified GPU"
  fi

  local mem_desc="unknown"
  if [[ -n "$vram" && -n "$sys_ram" ]]; then
    mem_desc="$vram / $sys_ram system RAM"
  elif [[ -n "$vram" ]]; then
    mem_desc="$vram"
  elif [[ -n "$sys_ram" ]]; then
    mem_desc="$sys_ram system/unified RAM"
  fi

  printf '%s\n%s\n' "$gpu" "$mem_desc"
}

OS_INFO="$(detect_os)"
CPU_INFO="$(detect_cpu)"
GPU_MEM="$(detect_gpu_and_memory)"
GPU_INFO="$(printf '%s\n' "$GPU_MEM" | sed -n '1p')"
MEM_INFO="$(printf '%s\n' "$GPU_MEM" | sed -n '2p')"
OPS_VERSION="$(awk -F\" '/^var Version = "/ { print $2; exit }' "$ROOT/internal/build/version.go")"
OPS_COMMIT="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo none)"

REPRO_CMD="OPSLLAMA_BENCH_MODELS='$MODELS' OPSLLAMA_BENCH_TRIALS=$TRIALS OPSLLAMA_BENCH_NUM_CTX=$NUM_CTX OPSLLAMA_BENCH_NUM_PREDICT=$NUM_PREDICT ./scripts/bench-models.sh"

echo "==> running model benchmark ($TRIALS trials x [$MODELS], --num-ctx $NUM_CTX)" >&2
echo "==> hardware: OS=$OS_INFO | CPU=$CPU_INFO | GPU=$GPU_INFO | MEM=$MEM_INFO" >&2
echo "==> writing results to $OUT_DIR/${BENCH_DATE}.{json,md}" >&2

(
  cd "$ROOT"
  OLLAMA_HOST="$OLLAMA_URL" \
  OPSLLAMA_MODEL_BENCH=1 \
  OPSLLAMA_BENCH_MODELS="$MODELS" \
  OPSLLAMA_BENCH_TRIALS="$TRIALS" \
  OPSLLAMA_BENCH_NUM_CTX="$NUM_CTX" \
  OPSLLAMA_BENCH_NUM_PREDICT="$NUM_PREDICT" \
  OPSLLAMA_BENCH_DATE="$BENCH_DATE" \
  OPSLLAMA_BENCH_OUT_DIR="$OUT_DIR" \
  OPSLLAMA_BENCH_OS="$OS_INFO" \
  OPSLLAMA_BENCH_CPU="$CPU_INFO" \
  OPSLLAMA_BENCH_GPU="$GPU_INFO" \
  OPSLLAMA_BENCH_MEMORY="$MEM_INFO" \
  OPSLLAMA_BENCH_VERSION="${OPS_VERSION:-unknown}" \
  OPSLLAMA_BENCH_COMMIT="$OPS_COMMIT" \
  OPSLLAMA_BENCH_COMMAND="$REPRO_CMD" \
  go test -v -count=1 -timeout "$TIMEOUT" -run '^TestLiveOllama_Benchmark$' ./internal/modelbench
)

