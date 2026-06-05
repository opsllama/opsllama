#!/usr/bin/env bash
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
GO="${GO:-go}"
if [[ -n "${GOLANGCI+x}" ]]; then
  read -ra GOLANGCI <<< "$GOLANGCI"
else
  GOLANGCI=("$GO" tool golangci-lint)
fi
if [[ -n "${GOVULN+x}" ]]; then
  read -ra GOVULN <<< "$GOVULN"
else
  GOVULN=("$GO" tool govulncheck)
fi
FAIL=0

run() { echo "==> $*"; "$@" || FAIL=1; return 0; }

cd "$ROOT"

if ! command -v nproc >/dev/null 2>&1; then
  nproc() { sysctl -n hw.ncpu; }
fi

# Verify go.mod/go.sum are tidy
# Snapshot before any 'go tool' invocations.
cp go.mod go.mod.bak && cp go.sum go.sum.bak 2>/dev/null || true

echo "==> checking formatting (gofumpt)"
UNFORMATTED=$("$GO" tool gofumpt -l .)
if [[ -n "$UNFORMATTED" ]]; then
  echo "ERROR: The following files are not formatted properly:" >&2
  echo "$UNFORMATTED" >&2
  echo "Run 'go tool gofumpt -w .' to fix them." >&2
  FAIL=1
fi

run "$GO" vet ./...
run "$GO" test -count=1 -shuffle=on -vet=off -p=$(nproc) ./...
run "$GO" test -count=1 -shuffle=on -vet=off -p=$(nproc) -race \
  github.com/devops-thiago/opsllama/internal/agent \
  github.com/devops-thiago/opsllama/internal/guard \
  github.com/devops-thiago/opsllama/internal/audit

run "$GO" mod tidy
if ! diff -q go.mod go.mod.bak > /dev/null 2>&1 || ! diff -q go.sum go.sum.bak > /dev/null 2>&1; then
  echo "ERROR: go.mod or go.sum not tidy — run 'go mod tidy'" >&2; FAIL=1
fi
mv go.mod.bak go.mod && mv go.sum.bak go.sum 2>/dev/null || true

run "$GO" mod verify

echo "==> checking for forbidden exec usage in internal/tools and internal/agent"
if grep -rEn '"os/exec"|syscall\.Exec|syscall\.ForkExec' \
    "$ROOT/internal/tools" "$ROOT/internal/agent" 2>/dev/null; then
  echo "ERROR: forbidden exec/syscall usage found in tool or agent packages" >&2
  FAIL=1
else
  echo "  ok — no forbidden exec/syscall usage found"
fi

run "${GOLANGCI[@]}" run ./...
echo "==> ${GOVULN[*]} ./..."
if ! "${GOVULN[@]}" ./...; then
  echo "WARNING: govulncheck reported vulnerabilities (see above)." >&2
fi

if [[ $FAIL -ne 0 ]]; then echo "FAILED" >&2; exit 1; fi
echo "ALL CHECKS PASSED"
