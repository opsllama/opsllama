$ErrorActionPreference = 'Continue'
$root = Split-Path $PSScriptRoot -Parent
$fail = $false
$parallel = if ($env:NUMBER_OF_PROCESSORS) { $env:NUMBER_OF_PROCESSORS } else { 4 }

function Run {
    param([string[]]$cmd)
    Write-Output "==> $($cmd -join ' ')"
    & $cmd[0] $cmd[1..($cmd.Length-1)]
    if ($LASTEXITCODE -ne 0) { $script:fail = $true }
}

Push-Location $root

Run go, fmt, ./...
Run go, vet, ./...
Run go, test, "-count=1", "-shuffle=on", "-vet=off", "-p=$parallel", ./...
Run go, test, "-count=1", "-shuffle=on", "-vet=off", "-p=$parallel", "-race",
    github.com/devops-thiago/opsllama/internal/agent,
    github.com/devops-thiago/opsllama/internal/guard,
    github.com/devops-thiago/opsllama/internal/audit

Copy-Item go.mod go.mod.bak -Force
if (Test-Path go.sum) { Copy-Item go.sum go.sum.bak -Force }
Run go, mod, tidy
Write-Host "==> go mod verify"
& go mod verify
if ($LASTEXITCODE -ne 0) { $script:fail = $true }
$modOk = (Get-FileHash go.mod -Algorithm SHA256).Hash -eq (Get-FileHash go.mod.bak -Algorithm SHA256).Hash
$sumOk = $true
if (Test-Path go.sum.bak) {
    $sumOk = (Get-FileHash go.sum -Algorithm SHA256).Hash -eq (Get-FileHash go.sum.bak -Algorithm SHA256).Hash
}
Move-Item go.mod.bak go.mod -Force
if (Test-Path go.sum.bak) { Move-Item go.sum.bak go.sum -Force }
if (-not $modOk -or -not $sumOk) {
    Write-Host "ERROR: go.mod or go.sum not tidy — run 'go mod tidy' and commit"
    $script:fail = $true
} else {
    Write-Host "  ok - go.mod and go.sum are tidy"
}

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

Write-Host "==> go tool govulncheck ./..."
& go tool govulncheck ./...
if ($LASTEXITCODE -ne 0) {
    Write-Host "WARNING: govulncheck reported vulnerabilities (see above)."
}

Pop-Location
if ($fail) { Write-Host "FAILED"; throw "checks failed" }
Write-Host "ALL CHECKS PASSED"
