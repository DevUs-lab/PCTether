param(
    [switch]$Elevated,
    [switch]$NoPause
)
# Stops PCTether and restores the previous network connection. The tray app
# normally does this itself; this script asks the tray app to Exit first and
# only performs manual cleanup if something was left behind.
$ErrorActionPreference = "Continue"

function Test-IsAdmin {
    return ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

if (-not (Test-IsAdmin)) {
    try {
        Start-Process -FilePath "powershell.exe" -Verb RunAs -ArgumentList @(
            "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "`"$PSCommandPath`"", "-Elevated"
        ) | Out-Null
    } catch {}
    exit
}

Add-Type @'
using System;
using System.Runtime.InteropServices;
public class PctetherTrayCtl {
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern IntPtr FindWindow(string cls, string title);
    [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);
}
'@

$dir = Split-Path -Parent $MyInvocation.MyCommand.Path
$exe = Join-Path $dir "pctether.exe"

$hwnd = [PctetherTrayCtl]::FindWindow("PCTetherTrayWindow", "PCTether")
if ($hwnd -ne [IntPtr]::Zero) {
    # Same as right-click -> Exit in the tray menu.
    [PctetherTrayCtl]::PostMessage($hwnd, 0x0111, [IntPtr]1004, [IntPtr]::Zero) | Out-Null
    for ($i = 0; $i -lt 45; $i++) {
        Start-Sleep -Seconds 1
        if (-not (Get-Process -Name pctether -ErrorAction SilentlyContinue)) { break }
    }
}

# Fallback when no tray was running (or it did not exit in time).
if (Test-Path $exe) { & $exe down 2>&1 | Out-Null }
$left = Get-Process -Name pctether -ErrorAction SilentlyContinue
if ($left) { $left | Stop-Process -Force -ErrorAction SilentlyContinue }
Remove-Item (Join-Path $env:TEMP "pctether.state") -Force -ErrorAction SilentlyContinue

$adp = Get-NetAdapter -Name "PCTether" -ErrorAction SilentlyContinue
if ($adp -and $adp.PnPDeviceID) {
    pnputil /remove-device $adp.PnPDeviceID 2>&1 | Out-Null
}

# Restore a previously paused USB-tethering connection if one is installed.
Import-Module NetAdapter -Force -ErrorAction SilentlyContinue
$fallbackAdapterName = "PdaNet Broadband Connection"
$fallbackAdapter = Get-NetAdapter -Name $fallbackAdapterName -ErrorAction SilentlyContinue
$fallbackExe = "C:\Program Files (x86)\PdaNet for Android\PdaNetPC.exe"
$hasFallback = ($null -ne $fallbackAdapter) -or (Test-Path $fallbackExe)
if ($fallbackAdapter -and $fallbackAdapter.Status -eq "Disabled") {
    Enable-NetAdapter -Name $fallbackAdapterName -Confirm:$false -ErrorAction SilentlyContinue
}
if (-not (Get-Process PdaNetPC -ErrorAction SilentlyContinue) -and (Test-Path $fallbackExe)) {
    Start-Process -FilePath $fallbackExe
}
if ($hasFallback) {
    for ($i = 0; $i -lt 20; $i++) {
        Start-Sleep -Seconds 1
        $code = (& curl.exe --noproxy "*" -s -o NUL -w "%{http_code}" --max-time 3 https://example.com)
        if ($code -eq "200") { break }
    }
}
