#!/usr/bin/env bash
# bootstrap-airgap.sh — package Ollama models for air-gapped transfer
#
# Usage: ./scripts/bootstrap-airgap.sh [model-name] [output-dir]
#   model-name  Model to pull and verify before export (default: qwen3.6:35b)
#   output-dir  Directory for the tar archive (default: ./models-export/)
#
# The archive contains the entire Ollama models directory (~/.ollama/models),
# not just the named model. Other models already on disk are included too.
# The model-name argument only controls which model is pulled and verified.
#
# The script is idempotent: re-running with the same model skips the pull when
# the model is already present and overwrites the previous archive.
set -euo pipefail

MODEL="${1:-qwen3.6:35b}"
OUTPUT_DIR="${2:-./models-export}"

# Ollama stores blobs under ~/.ollama/models unless OLLAMA_MODELS is set.
if [[ -n "${OLLAMA_MODELS:-}" ]]; then
  MODELS_DIR="$OLLAMA_MODELS"
else
  MODELS_DIR="${HOME}/.ollama/models"
fi

# Sanitize model name for the archive filename (avoid echo|tr for shellcheck).
MODEL_SAFE="${MODEL//:/-}"
MODEL_SAFE="${MODEL_SAFE//\//-}"
ARCHIVE_NAME="ollama-models-${MODEL_SAFE}.tar.gz"

die() { printf 'error: %s\n' "$*" >&2; exit 1; }

# model_listed reports whether MODEL appears in ollama list. Untagged names
# (e.g. llama3) match tagged entries (e.g. llama3:latest).
model_listed() {
  local model="$1" name list_output
  if ! list_output="$(ollama list 2>&1)"; then
    die "ollama list failed; is the Ollama server running? ${list_output}"
  fi
  while IFS= read -r name; do
    [[ "$name" == "$model" ]] && return 0
    if [[ "$model" != *:* && "$name" == "${model}:"* ]]; then
      return 0
    fi
  done < <(printf '%s\n' "$list_output" | awk 'NR > 1 { print $1 }')
  return 1
}

command -v ollama >/dev/null 2>&1 || die "ollama not found on PATH; install from https://ollama.com"

if model_listed "$MODEL"; then
  echo "==> model already present; skipping pull: ${MODEL}"
else
  echo "==> pulling model: ${MODEL}"
  ollama pull "$MODEL"
fi

echo "==> verifying model is available"
if ! model_listed "$MODEL"; then
  die "model ${MODEL} not found after pull; check ollama list output"
fi
ollama list

if [[ ! -d "$MODELS_DIR" ]]; then
  die "models directory not found: ${MODELS_DIR}"
fi

MODELS_DIR_ABS="$(cd -P "$MODELS_DIR" && pwd -P)"
mkdir -p "$OUTPUT_DIR"
OUTPUT_DIR_ABS="$(cd -P "$OUTPUT_DIR" && pwd -P)"
ARCHIVE_PATH="${OUTPUT_DIR_ABS}/${ARCHIVE_NAME}"

case "${OUTPUT_DIR_ABS}/" in
"${MODELS_DIR_ABS}/"*)
  die "output-dir must not be inside models directory (${MODELS_DIR_ABS})"
  ;;
esac

PARENT_DIR="$(dirname "$MODELS_DIR_ABS")"
DIR_NAME="$(basename "$MODELS_DIR_ABS")"

echo "==> exporting entire models directory (${MODELS_DIR}) to ${ARCHIVE_PATH}"
echo "    (includes all models on disk, not only ${MODEL})"
tar -C "$PARENT_DIR" -czf "$ARCHIVE_PATH" "$DIR_NAME"

echo ""
echo "Export complete: ${ARCHIVE_PATH}"
echo "Archive size: $(du -h "$ARCHIVE_PATH" | awk '{ print $1 }')"
echo ""
echo "=== Import on the air-gapped target ==="
echo ""
echo "1. Transfer the archive (scp, USB, S3, etc.):"
echo "     ${ARCHIVE_PATH}"
echo ""
echo "2. Stop Ollama if running, then extract:"
if [[ "$MODELS_DIR" == "${HOME}/.ollama/models" ]]; then
  echo "     mkdir -p ~/.ollama"
  echo "     tar -C ~/.ollama -xzf ${ARCHIVE_NAME}"
else
  IMPORT_PARENT="$(dirname "$MODELS_DIR")"
  echo "     mkdir -p ${IMPORT_PARENT}"
  echo "     tar -C ${IMPORT_PARENT} -xzf ${ARCHIVE_NAME}"
  echo "     export OLLAMA_MODELS=${MODELS_DIR}"
  echo "     # (add OLLAMA_MODELS=${MODELS_DIR} to the Ollama service environment)"
fi
echo ""
echo "3. Start Ollama and verify:"
echo "     ollama list"
echo "     ollama run ${MODEL} \"hello\""
echo ""
echo "4. Run opsllama (Ollama must be reachable at http://localhost:11434):"
echo "     opsllama \"your diagnostic prompt\" --kubeconfig /path/to/kubeconfig"
echo ""
echo "See docs/airgap.md for tool flags, proxy, and validation steps."
