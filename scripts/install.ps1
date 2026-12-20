[CmdletBinding()]
param([switch]$AutoStart, [switch]$NoLaunch)
$ErrorActionPreference = 'Stop'
$source = Join-Path (Split-Path -Parent $PSScriptRoot) 'release\WinIslandPlus-MyGo.exe'
if (!(Test-Path -LiteralPath $source -PathType Leaf)) { throw 'Run scripts\build-release.ps1 first.' }
$dir = Join-Path $env:LOCALAPPDATA 'Programs\WinIslandPlus'
$exe = Join-Path $dir 'WinIslandPlus.exe'
if (Get-Process -Name WinIslandPlus,WinIslandPlus-MyGo -ErrorAction SilentlyContinue | Where-Object { $_.Path -in @($exe, $source) }) {
    throw 'Exit WinIslandPlus from its tray menu before installing.'
}
New-Item -Path $dir -ItemType Directory -Force | Out-Null
Copy-Item -LiteralPath $source -Destination $exe -Force
$shell = New-Object -ComObject WScript.Shell
$link = $shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'WinIslandPlus.lnk'))
$link.TargetPath = $exe
$link.WorkingDirectory = $dir
$link.Save()
$run = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$existing = (Get-ItemProperty -LiteralPath $run -Name WinIslandPlus -ErrorAction SilentlyContinue).WinIslandPlus
if ($AutoStart -or $existing -eq ('"' + $source + '" --autostart')) {
    if (!(Test-Path -LiteralPath $run)) { New-Item -Path $run | Out-Null }
    Set-ItemProperty -LiteralPath $run -Name WinIslandPlus -Value ('"' + $exe + '" --autostart')
}
if (!$NoLaunch) { Start-Process -FilePath $exe -WindowStyle Hidden }
Write-Output $exe
