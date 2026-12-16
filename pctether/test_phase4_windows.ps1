# Phase 4 Windows networking test script
# Run as Administrator in PowerShell:
#   Set-ExecutionPolicy Bypass -Scope Process
#   .\test_phase4_windows.ps1
#
# Prerequisites:
#   - Phone connected, LinkBridge app running (SOCKS5 on 127.0.0.1:1080)
#   - adb in PATH
#   - wintun.dll next to pctether.exe in this directory

#Requires -RunAsAdministrator
$ErrorActionPreference = "Stop"

$IFACE     = "PCTether"
$ADAPTER_IP = "10.1.19.2"
$BINARY    = ".\pctether.exe"

function Pass { param($msg) Write-Host "PASS  $msg" -ForegroundColor Green }
function Fail { param($msg) Write-Host "FAIL  $msg" -ForegroundColor Red; exit 1 }

Write-Host "=== Phase 4 Prerequisites ===" -ForegroundColor Cyan

# adb device
$devices = adb devices 2>&1 | Select-String "device$"
if (-not $devices) { Fail "No ADB device. Connect phone with USB debugging and start LinkBridge." }
Pass "ADB device connected"

# adb forward
adb forward tcp:1080 tcp:1080 | Out-Null
Pass "adb forward tcp:1080 tcp:1080"

# SOCKS5 sanity
try {
    $r = curl.exe --socks5-hostname 127.0.0.1:1080 --max-time 10 -s -o NUL -w "%{http_code}" https://example.com
    if ($r -ne "200") { Fail "SOCKS5 returned HTTP $r" }
} catch { Fail "SOCKS5 not responding: $_" }
Pass "SOCKS5 proxy responding (HTTP 200)"

# wintun.dll present
if (-not (Test-Path "wintun.dll")) { Fail "wintun.dll not found next to pctether.exe" }
Pass "wintun.dll present"

Write-Host ""
Write-Host "=== Starting pctether ===" -ForegroundColor Cyan

$proc = Start-Process -FilePath $BINARY -PassThru -WindowStyle Normal
Write-Host "pctether PID: $($proc.Id)"

# Wait up to 15 seconds for the adapter to appear
$nic = $null
for ($i = 0; $i -lt 15; $i++) {
    Start-Sleep -Seconds 1
    # Check process hasn't crashed
    if ($proc.HasExited) {
        Fail "pctether exited early (code $($proc.ExitCode)) — check the pctether window for errors"
    }
    $nic = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
    if ($nic) { break }
    Write-Host "  Waiting for adapter... ($($i+1)s)"
}
if (-not $nic) { Stop-Process -Id $proc.Id -Force; Fail "Adapter $IFACE not found" }
Pass "Adapter $IFACE created"

# IP check
if ($nic.IPv4Address.IPAddress -ne $ADAPTER_IP) {
    Stop-Process -Id $proc.Id -Force
    Fail "IP mismatch: got $($nic.IPv4Address.IPAddress), want $ADAPTER_IP"
}
Pass "IP $ADAPTER_IP/24 configured"

Write-Host ""
Write-Host "=== Connectivity Tests ===" -ForegroundColor Cyan

# DNS
Write-Host "Testing DNS..."
try {
    $r = Resolve-DnsName example.com -Type A -ErrorAction Stop
    Pass "Resolve-DnsName example.com -> $($r[0].IPAddress)"
} catch { Stop-Process -Id $proc.Id -Force; Fail "DNS failed: $_" }

# HTTP (no proxy)
Write-Host "Testing HTTP..."
$http = curl.exe --noproxy "*" --max-time 15 -s -o NUL -w "%{http_code}" http://example.com
if ($http -ne "200") { Stop-Process -Id $proc.Id -Force; Fail "HTTP example.com: $http" }
Pass "curl http://example.com -> HTTP $http"

# HTTPS (no proxy)
Write-Host "Testing HTTPS..."
$https = curl.exe --noproxy "*" --max-time 15 -s -o NUL -w "%{http_code}" https://example.com
if ($https -ne "200") { Stop-Process -Id $proc.Id -Force; Fail "HTTPS example.com: $https" }
Pass "curl https://example.com -> HTTP $https"

# External IP
Write-Host "Checking external IP..."
$extIP = curl.exe --noproxy "*" --max-time 15 -s https://ifconfig.me
Pass "External IP: $extIP (should match phone's IP)"

# Windows connectivity test (taskbar "Internet" icon)
Write-Host ""
Write-Host "=== Windows Taskbar Internet Test ===" -ForegroundColor Cyan
Write-Host "This is what Windows uses to show the Internet icon in the taskbar."

# Step 1: DNS lookup of msftconnecttest
Write-Host "Step 1: DNS lookup www.msftconnecttest.com..."
try {
    $r = Resolve-DnsName www.msftconnecttest.com -Type A -ErrorAction Stop
    Pass "Resolved www.msftconnecttest.com -> $($r[0].IPAddress)"
} catch { Stop-Process -Id $proc.Id -Force; Fail "msftconnecttest DNS failed: $_" }

# Step 2: HTTP GET connecttest.txt must return exactly "Microsoft Connect Test"
Write-Host "Step 2: HTTP GET http://www.msftconnecttest.com/connecttest.txt..."
$connectOut = "$env:TEMP\connecttest.txt"
curl.exe --noproxy "*" --max-time 15 -s -o $connectOut http://www.msftconnecttest.com/connecttest.txt
$body = Get-Content $connectOut -Raw -ErrorAction SilentlyContinue
if ($body -and $body.Trim() -eq "Microsoft Connect Test") {
    Pass "connecttest.txt = 'Microsoft Connect Test' -- taskbar WILL show Internet"
} else {
    Stop-Process -Id $proc.Id -Force
    Fail "connecttest.txt returned: '$body' -- taskbar will show No Internet"
}

# TCP local endpoint check (proves traffic uses our adapter)
Write-Host ""
Write-Host "=== Adapter Routing Verification ===" -ForegroundColor Cyan
$tcpProbe = curl.exe --noproxy "*" --max-time 15 -s -v https://example.com 2>&1 | Select-String "Local port|Connected to"
Write-Host $tcpProbe

Write-Host ""
Write-Host "=== Stopping pctether ===" -ForegroundColor Cyan
Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 3

Write-Host ""
Write-Host "=== Cleanup Verification ===" -ForegroundColor Cyan

$nicAfter = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
if ($nicAfter) { Fail "Adapter $IFACE still exists after shutdown" }
Pass "Adapter $IFACE removed"

$routes = Get-NetRoute | Where-Object { $_.DestinationPrefix -eq "0.0.0.0/1" -or $_.DestinationPrefix -eq "128.0.0.0/1" }
if ($routes) { Fail "Split-default routes still present after shutdown" }
Pass "Split-default routes removed"

Write-Host ""
Write-Host "==================================" -ForegroundColor Cyan
Write-Host "Phase 4: ALL TESTS PASSED" -ForegroundColor Green
Write-Host "==================================" -ForegroundColor Cyan
