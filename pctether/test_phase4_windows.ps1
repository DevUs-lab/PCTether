#Requires -RunAsAdministrator
param()
$ErrorActionPreference = "Stop"

$IFACE      = "PCTether"
$ADAPTER_IP = "10.1.19.2"
$BINARY     = ".\pctether.exe"

function Pass($msg) { Write-Host "PASS  $msg" -ForegroundColor Green }
function Fail($msg) { Write-Host "FAIL  $msg" -ForegroundColor Red; exit 1 }

Write-Host "=== Phase 4 Prerequisites ===" -ForegroundColor Cyan

$devices = adb devices 2>&1 | Select-String "device$"
if (-not $devices) { Fail "No ADB device found" }
Pass "ADB device connected"

adb forward tcp:1080 tcp:1080 | Out-Null
Pass "adb forward tcp:1080 tcp:1080"

$logTmp = "$env:TEMP\socks_check.log"
$sp = Start-Process curl.exe -ArgumentList "--socks5-hostname 127.0.0.1:1080 --max-time 10 -s -o NUL -w %{http_code} https://example.com" -RedirectStandardOutput $logTmp -NoNewWindow -PassThru
$sp.WaitForExit(15000)
$code = Get-Content $logTmp -ErrorAction SilentlyContinue
if ($code -ne "200") { Fail "SOCKS5 not responding (HTTP $code)" }
Pass "SOCKS5 proxy responding (HTTP 200)"

if (-not (Test-Path "wintun.dll")) { Fail "wintun.dll not found" }
Pass "wintun.dll present"

Write-Host ""
Write-Host "=== Starting pctether ===" -ForegroundColor Cyan

$proc = Start-Process -FilePath $BINARY -ArgumentList "up" -PassThru -WindowStyle Normal
Write-Host "pctether PID: $($proc.Id)"

$nic = $null
$waited = 0
while ($waited -lt 15) {
    Start-Sleep -Seconds 1
    $waited++
    if ($proc.HasExited) { Fail "pctether exited early (code $($proc.ExitCode))" }
    $nic = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
    if ($nic) { break }
    Write-Host "  Waiting for adapter... ($waited s)"
}

if (-not $nic) { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue; Fail "Adapter $IFACE not created after 15s" }
Pass "Adapter $IFACE created"

# Wait up to 10 more seconds for IP to be assigned
$gotIP = ""
$ipWait = 0
while ($ipWait -lt 10) {
    $nic2 = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
    $gotIP = ($nic2.IPv4Address | Where-Object { $_.IPAddress -ne $null } | Select-Object -First 1).IPAddress
    if ($gotIP -eq $ADAPTER_IP) { break }
    Start-Sleep -Seconds 1
    $ipWait++
    Write-Host "  Waiting for IP... ($ipWait s) current: '$gotIP'"
}
if ($gotIP -ne $ADAPTER_IP) { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue; Fail "IP mismatch: got '$gotIP' want $ADAPTER_IP" }
Pass "IP $ADAPTER_IP/24 configured"

Write-Host ""
Write-Host "=== Connectivity Tests ===" -ForegroundColor Cyan

Write-Host "Testing DNS..."
try {
    $dns = Resolve-DnsName example.com -Type A -ErrorAction Stop
    Pass "Resolve-DnsName example.com -> $($dns[0].IPAddress)"
} catch {
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
    Fail "DNS failed: $_"
}

Write-Host "Testing HTTP..."
$logHttp = "$env:TEMP\http_check.log"
$hp = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 20 -s -o NUL -w %{http_code} http://example.com" -RedirectStandardOutput $logHttp -NoNewWindow -PassThru
$hp.WaitForExit(25000)
$httpCode = Get-Content $logHttp -ErrorAction SilentlyContinue
if ($httpCode -ne "200") { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue; Fail "HTTP example.com: $httpCode" }
Pass "curl http://example.com -> HTTP 200"

Write-Host "Testing HTTPS..."
$logHttps = "$env:TEMP\https_check.log"
$hsp = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 20 -s -o NUL -w %{http_code} https://example.com" -RedirectStandardOutput $logHttps -NoNewWindow -PassThru
$hsp.WaitForExit(25000)
$httpsCode = Get-Content $logHttps -ErrorAction SilentlyContinue
if ($httpsCode -ne "200") { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue; Fail "HTTPS example.com: $httpsCode" }
Pass "curl https://example.com -> HTTP 200"

Write-Host "Checking external IP..."
$logIP = "$env:TEMP\ip_check.log"
$ip = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 20 -s https://ifconfig.me" -RedirectStandardOutput $logIP -NoNewWindow -PassThru
$ip.WaitForExit(25000)
$extIP = Get-Content $logIP -ErrorAction SilentlyContinue
Pass "External IP: $extIP (should match phone IP)"

Write-Host ""
Write-Host "=== Windows Taskbar Internet Test ===" -ForegroundColor Cyan

Write-Host "Step 1: DNS lookup www.msftconnecttest.com..."
try {
    $r = Resolve-DnsName www.msftconnecttest.com -Type A -ErrorAction Stop
    Pass "Resolved www.msftconnecttest.com -> $($r[0].IPAddress)"
} catch {
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
    Fail "msftconnecttest DNS failed: $_"
}

Write-Host "Step 2: GET http://www.msftconnecttest.com/connecttest.txt..."
$logCt = "$env:TEMP\connecttest.log"
$ct = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 20 -s -o $logCt http://www.msftconnecttest.com/connecttest.txt" -NoNewWindow -PassThru
$ct.WaitForExit(25000)
$body = (Get-Content $logCt -Raw -ErrorAction SilentlyContinue).Trim()
if ($body -eq "Microsoft Connect Test") {
    Pass "connecttest.txt = 'Microsoft Connect Test' -- taskbar WILL show Internet"
} else {
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
    Fail "connecttest.txt returned: '$body'"
}

Write-Host ""
Write-Host "=== Stopping pctether ===" -ForegroundColor Cyan
Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 4

Write-Host ""
Write-Host "=== Cleanup Verification ===" -ForegroundColor Cyan

$nicAfter = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
if ($nicAfter) { Fail "Adapter $IFACE still exists after shutdown" }
Pass "Adapter $IFACE removed"

$routes = Get-NetRoute | Where-Object { $_.DestinationPrefix -eq "0.0.0.0/1" -or $_.DestinationPrefix -eq "128.0.0.0/1" }
if ($routes) { Fail "Split-default routes still present" }
Pass "Split-default routes removed"

Write-Host ""
Write-Host "==================================" -ForegroundColor Cyan
Write-Host "Phase 4: ALL TESTS PASSED" -ForegroundColor Green
Write-Host "==================================" -ForegroundColor Cyan
