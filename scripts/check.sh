#!/usr/bin/env bash
# Local validation gate: fmt, vet, test, race (critical pkgs), lint, vuln, mod hygiene
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
GO="${GO:-go}"
# golangci-lint and govulncheck are managed by their official GitHub Actions in CI.
# Locally, they must be installed and available on $PATH.
# Override with a custom binary path before invoking this script if needed:
#   GOLANGCI=/path/to/golangci-lint bash scripts/check.sh
if [[ -n "${GOLANGCI+x}" ]]; then
  read -ra GOLANGCI <<< "$GOLANGCI"
else
  if ! command -v golangci-lint >/dev/null 2>&1; then
    echo "ERROR: golangci-lint not found. Install it from https://golangci-lint.run/welcome/install/" >&2
    exit 1
  fi
  GOLANGCI=(golangci-lint)
fi
if [[ -n "${GOVULN+x}" ]]; then
  read -ra GOVULN <<< "$GOVULN"
else
  if ! command -v govulncheck >/dev/null 2>&1; then
    echo "ERROR: govulncheck not found. Install it with: go install golang.org/x/vuln/cmd/govulncheck@latest" >&2
    exit 1
  fi
  GOVULN=(govulncheck)
fi
FAIL=0

run() { echo "==> $*"; "$@" || FAIL=1; return 0; }

cd "$ROOT"

if ! command -v nproc >/dev/null 2>&1; then
  nproc() { sysctl -n hw.ncpu; }
fi

run "$GO" fmt ./...
run "$GO" vet ./...
run "$GO" test -count=1 -shuffle=on -p=$(nproc) ./...
run "$GO" test -count=1 -shuffle=on -p=$(nproc) -race \
  github.com/devops-thiago/opsllama/internal/agent \
  github.com/devops-thiago/opsllama/internal/guard \
  github.com/devops-thiago/opsllama/internal/audit

# Verify go.mod/go.sum are tidy
cp go.mod go.mod.bak && cp go.sum go.sum.bak 2>/dev/null || true
run "$GO" mod tidy
if ! diff -q go.mod go.mod.bak > /dev/null 2>&1 || ! diff -q go.sum go.sum.bak > /dev/null 2>&1; then
  echo "ERROR: go.mod or go.sum not tidy — run 'go mod tidy'" >&2; FAIL=1
fi
mv go.mod.bak go.mod && mv go.sum.bak go.sum 2>/dev/null || true

run "$GO" mod verify

# Safety gate: no os/exec or syscall.Exec in tool/agent packages
echo "==> checking for forbidden exec usage in internal/tools and internal/agent"
if grep -rEn '"os/exec"|syscall\.Exec|syscall\.ForkExec' \
    "$ROOT/internal/tools" "$ROOT/internal/agent" 2>/dev/null; then
  echo "ERROR: forbidden exec/syscall usage found in tool or agent packages" >&2
  FAIL=1
else
  echo "  ok — no forbidden exec/syscall usage found"
fi

run "${GOLANGCI[@]}" run ./...
# govulncheck exits non-zero when vulnerabilities affect reachable code; Ollama has
# known open advisories with no fixed release in go.mod yet (see CI security job).
echo "==> ${GOVULN[*]} ./..."
if ! "${GOVULN[@]}" ./...; then
  echo "WARNING: govulncheck reported vulnerabilities (see above). Review dependency fixes upstream." >&2
fi

if [[ $FAIL -ne 0 ]]; then echo "FAILED" >&2; exit 1; fi
echo "ALL CHECKS PASSED"
