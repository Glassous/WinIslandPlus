[CmdletBinding()]
param([switch]$RefreshIcon)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$previous = $env:CGO_ENABLED
Push-Location -LiteralPath $root
try {
    $env:CGO_ENABLED = '0'
    if ((go env GOOS) -ne 'windows' -or (go env GOARCH) -ne 'amd64') {
        throw 'This release script targets Windows x64.'
    }
    if ($RefreshIcon -or !(Test-Path -LiteralPath '.\icon_windows_amd64.syso')) {
        go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico assets/icon.ico -o icon_windows_amd64.syso
        if ($LASTEXITCODE) { throw 'Resource generation failed.' }
    }
    go test ./...
    if ($LASTEXITCODE) { throw 'Tests failed.' }
    go vet ./...
    if ($LASTEXITCODE) { throw 'Go vet failed.' }
    New-Item -Path '.\release' -ItemType Directory -Force | Out-Null
    go build -trimpath -ldflags '-s -w -H windowsgui' -o .\release\WinIslandPlus-MyGo.exe .
    if ($LASTEXITCODE) { throw 'Build failed. Close the running portable copy before rebuilding.' }
    Get-Item -LiteralPath '.\release\WinIslandPlus-MyGo.exe'
} finally {
    $env:CGO_ENABLED = $previous
    Pop-Location
}
