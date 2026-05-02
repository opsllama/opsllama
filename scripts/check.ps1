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
Run go, test, -race,
    github.com/thiago-gonzaga/sre-agent/internal/agent,
    github.com/thiago-gonzaga/sre-agent/internal/guard,
    github.com/thiago-gonzaga/sre-agent/internal/audit

Run go, mod, verify

if (Get-Command golangci-lint -ErrorAction SilentlyContinue) {
    Run golangci-lint, run, ./...
} else { Write-Host "SKIP: golangci-lint not found" }

if (Get-Command govulncheck -ErrorAction SilentlyContinue) {
    Run govulncheck, ./...
} else { Write-Host "SKIP: govulncheck not found" }

Pop-Location
if ($fail) { Write-Host "FAILED"; throw "checks failed" }
Write-Host "ALL CHECKS PASSED"
