[CmdletBinding()]
param([switch]$Settings, [switch]$Check)
$ErrorActionPreference = 'Stop'
Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    $flags = @()
    if ($Settings) { $flags += '--settings' }
    if ($Check) { $flags += '--check' }
    New-Item -ItemType Directory -Path '.\release' -Force | Out-Null
    go build -o .\release\WinIslandPlus-dev.exe .
    if ($LASTEXITCODE) { throw 'Build failed.' }
    & .\release\WinIslandPlus-dev.exe @flags
    if ($LASTEXITCODE) { throw 'WinIslandPlus exited with an error.' }
} finally {
    Pop-Location
}
