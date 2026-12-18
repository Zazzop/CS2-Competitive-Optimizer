<#
.SYNOPSIS
  Builds cs2opt.exe (and optionally runs tests) reproducibly.
.EXAMPLE
  .\build.ps1            # test + build bin\cs2opt.exe
  .\build.ps1 -SkipTests
  .\build.ps1 -Integration   # also run read-only integration tests on this PC
#>
param(
    [switch]$SkipTests,
    [switch]$Integration,
    [string]$Version = "1.0.0"
)
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot

$go = Get-Command go -ErrorAction SilentlyContinue
if (-not $go) {
    $candidate = Join-Path $env:ProgramFiles 'Go\bin\go.exe'
    if (Test-Path $candidate) { $go = Get-Item $candidate } else { throw "Go 1.26+ is required: https://go.dev/dl/ (or: winget install GoLang.Go)" }
}
$goExe = if ($go -is [System.Management.Automation.CommandInfo]) { $go.Source } else { $go.FullName }

& $goExe vet ./...
if ($LASTEXITCODE) { throw "go vet failed" }
if (-not $SkipTests) {
    & $goExe test ./...
    if ($LASTEXITCODE) { throw "unit tests failed" }
    if ($Integration) {
        & $goExe test -tags integration ./...
        if ($LASTEXITCODE) { throw "integration tests failed" }
    }
}
New-Item -ItemType Directory -Force bin | Out-Null
$env:CGO_ENABLED = '0'
& $goExe build -trimpath -ldflags "-s -w -X github.com/Zazzop/cs2opt/internal/core.Version=$Version" -o bin\cs2opt.exe ./cmd/cs2opt
if ($LASTEXITCODE) { throw "build failed" }
$hash = (Get-FileHash bin\cs2opt.exe -Algorithm SHA256).Hash
Write-Host "built bin\cs2opt.exe  v$Version  SHA-256 $hash"
