param(
    [switch]$Elevated,
    [switch]$NoPause
)
# Convenience launcher for the PCTether tray app.
# The tray app requests Administrator rights itself, watches for the phone,
# connects on click, and restores the previous connection on every stop/exit.
$ErrorActionPreference = "Stop"
$dir = Split-Path -Parent $MyInvocation.MyCommand.Path
$exe = Join-Path $dir "pctether.exe"
if (-not (Test-Path $exe)) {
    Write-Host "pctether.exe not found in $dir" -ForegroundColor Red
    exit 1
}
Start-Process -FilePath $exe -ArgumentList "tray" -WorkingDirectory $dir
