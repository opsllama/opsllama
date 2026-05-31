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
# Typical local run:
#   eval "$(scripts/integration-cluster.sh up)"
#   INTEGRATION=1 go test ./internal/integration/... -timeout 30m
#   scripts/integration-cluster.sh down
set -euo pipefail

CLUSTER="${OPSLLAMA_KIND_CLUSTER:-opsllama-integration}"
KUBECONFIG_OUT="${OPSLLAMA_KUBECONFIG:-${TMPDIR:-/tmp}/opsllama-integration.kubeconfig}"

cmd="${1:-up}"
case "$cmd" in
  up)
    if ! command -v kind >/dev/null 2>&1; then
      echo "kind not found on PATH; install it from https://kind.sigs.k8s.io" >&2
      exit 1
    fi
    if ! kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
      # Progress goes to stderr so stdout carries only the export line.
      kind create cluster --name "$CLUSTER" --wait 120s 1>&2
    fi
    # Write an isolated kubeconfig so we never merge into (or read exec-plugin
    # contexts from) the developer's ~/.kube/config.
    kind export kubeconfig --name "$CLUSTER" --kubeconfig "$KUBECONFIG_OUT" 1>&2
    echo "export KUBECONFIG=$KUBECONFIG_OUT"
    ;;
  down)
    kind delete cluster --name "$CLUSTER" 1>&2 || true
    rm -f "$KUBECONFIG_OUT"
    ;;
  *)
    echo "usage: $0 {up|down}" >&2
    exit 2
    ;;
esac
