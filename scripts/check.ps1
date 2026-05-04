# Local validation gate for Windows/PowerShell
# Usage: pwsh scripts/check.ps1
$ErrorActionPreference = 'Continue'
$root = Split-Path $PSScriptRoot -Parent
$fail = $false

function Run {
    param([string[]]$cmd)
    Write-Host "==> $($cmd -join ' ')"
    & $cmd[0] $cmd[1..($cmd.Length-1)]
    if ($LASTEXITCODE -ne 0) { $script:fail = $true }
}

Push-Location $root

Run go, fmt, ./...
Run go, vet, ./...
Run go, test, ./...
Run go, test, "-race",
    github.com/devops-thiago/opsllama/internal/agent,
    github.com/devops-thiago/opsllama/internal/guard,
    github.com/devops-thiago/opsllama/internal/audit

Run go, mod, tidy
Write-Host "==> go mod verify"
& go mod verify
if ($LASTEXITCODE -ne 0) { $script:fail = $true }
$tidyDiff = & git diff go.mod go.sum
if ($tidyDiff) {
    Write-Host "ERROR: go.mod or go.sum changed after 'go mod tidy'; commit the updated files"
    $script:fail = $true
} else {
    Write-Host "  ok - go.mod and go.sum are tidy"
}

# Safety gate: no os/exec or syscall.Exec in tool/agent packages
Write-Host "==> checking for forbidden exec usage in internal/tools and internal/agent"
$execMatches = Get-ChildItem -Path "$root/internal/tools","$root/internal/agent" `
    -Filter "*.go" -Recurse -ErrorAction SilentlyContinue |
    Select-String -Pattern '"os/exec"|syscall\.Exec|syscall\.ForkExec'
if ($execMatches) {
    Write-Host "ERROR: forbidden exec/syscall usage found in tool or agent packages"
    $execMatches | ForEach-Object { Write-Host "  $_" }
    $script:fail = $true
} else {
    Write-Host "  ok - no forbidden exec/syscall usage found"
}

Run go, tool, golangci-lint, run, ./...
Run go, tool, govulncheck, ./...

Pop-Location
if ($fail) { Write-Host "FAILED"; throw "checks failed" }
Write-Host "ALL CHECKS PASSED"
