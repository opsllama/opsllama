#!/usr/bin/env bash
# Lifecycle helper for the kind cluster used by the integration suite
# (internal/integration). Cluster orchestration lives here — never in the Go
# test code — so the suite itself stays free of os/exec and shell-outs.
#
# Usage:
#   scripts/integration-cluster.sh up     # create the cluster, print the
#                                          # KUBECONFIG export line on stdout
#   scripts/integration-cluster.sh down   # delete the cluster
#
# Environment knobs:
#   OPSLLAMA_KIND_CLUSTER   override the cluster name (default opsllama-integration)
#   OPSLLAMA_KUBECONFIG     explicit kubeconfig path to write (default: mktemp)
#   OPSLLAMA_KEEP_CLUSTER=1 on `down`, keep the cluster (only remove kubeconfig)
#
# Typical local run:
#   eval "$(scripts/integration-cluster.sh up)"
#   INTEGRATION=1 go test ./internal/integration/... -timeout 30m
#   scripts/integration-cluster.sh down
set -euo pipefail

CLUSTER="${OPSLLAMA_KIND_CLUSTER:-opsllama-integration}"

cmd="${1:-up}"
case "$cmd" in
  up)
    if ! command -v kind >/dev/null 2>&1; then
      echo "kind not found on PATH; install it from https://kind.sigs.k8s.io" >&2
      exit 1
    fi
    # Write an isolated kubeconfig so we never merge into (or read exec-plugin
    # contexts from) the developer's ~/.kube/config. Use an explicit override
    # when provided, otherwise mint an unpredictable file via mktemp so we never
    # rely on a guessable name in a world-writable directory.
    if [[ -n "${OPSLLAMA_KUBECONFIG:-}" ]]; then
      kubeconfig_out="$OPSLLAMA_KUBECONFIG"
      : >"$kubeconfig_out"
    else
      kubeconfig_out="$(mktemp -t opsllama-integration.kubeconfig.XXXXXXXX)"
    fi
    if ! kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
      # Progress goes to stderr so stdout carries only the export line.
      kind create cluster --name "$CLUSTER" --wait 120s 1>&2
    fi
    kind export kubeconfig --name "$CLUSTER" --kubeconfig "$kubeconfig_out" 1>&2
    echo "export KUBECONFIG=$kubeconfig_out"
    ;;
  down)
    # OPSLLAMA_KEEP_CLUSTER=1 preserves the kind cluster for inspection/debugging
    # while still cleaning up the isolated kubeconfig.
    if [[ -n "${OPSLLAMA_KEEP_CLUSTER:-}" ]]; then
      echo "OPSLLAMA_KEEP_CLUSTER set; leaving cluster '$CLUSTER' running" >&2
    else
      kind delete cluster --name "$CLUSTER" 1>&2 || true
    fi
    # Clean up the isolated kubeconfig minted by `up`, if its path was carried
    # over via the active environment.
    kubeconfig_out="${OPSLLAMA_KUBECONFIG:-${KUBECONFIG:-}}"
    [[ -n "$kubeconfig_out" ]] && rm -f "$kubeconfig_out"
    ;;
  *)
    echo "usage: $0 {up|down}" >&2
    exit 2
    ;;
esac
