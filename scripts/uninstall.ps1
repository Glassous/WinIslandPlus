[CmdletBinding()]
param([switch]$RemoveSettings)
$ErrorActionPreference = 'Stop'
$exe = Join-Path $env:LOCALAPPDATA 'Programs\WinIslandPlus\WinIslandPlus.exe'
if (Get-Process -Name WinIslandPlus -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe }) {
    throw 'Exit WinIslandPlus from its tray menu before uninstalling.'
}
if (Test-Path -LiteralPath $exe -PathType Leaf) { Remove-Item -LiteralPath $exe }
$path = Join-Path ([Environment]::GetFolderPath('Programs')) 'WinIslandPlus.lnk'
$shell = New-Object -ComObject WScript.Shell
if ((Test-Path -LiteralPath $path) -and $shell.CreateShortcut($path).TargetPath -eq $exe) {
    Remove-Item -LiteralPath $path
}
$run = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$existing = (Get-ItemProperty -LiteralPath $run -Name WinIslandPlus -ErrorAction SilentlyContinue).WinIslandPlus
if ($existing -eq ('"' + $exe + '" --autostart')) {
    Remove-ItemProperty -LiteralPath $run -Name WinIslandPlus
}
if ($RemoveSettings) {
    $path = Join-Path $env:LOCALAPPDATA 'WinIslandPlus\settings-mygo.json'
    if (Test-Path -LiteralPath $path -PathType Leaf) { Remove-Item -LiteralPath $path }
}
