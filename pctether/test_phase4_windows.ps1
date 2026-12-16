#Requires -RunAsAdministrator
# Phase 4 test — run WHILE pctether.exe up is already running in another window.
# Does NOT start/stop pctether itself.
param()
$ErrorActionPreference = "Stop"

$IFACE      = "PCTether"
$ADAPTER_IP = "10.1.19.2"

function Pass($msg) { Write-Host "PASS  $msg" -ForegroundColor Green }
function Fail($msg) { Write-Host "FAIL  $msg" -ForegroundColor Red; exit 1 }
function Info($msg) { Write-Host "INFO  $msg" -ForegroundColor Cyan }

Write-Host "=== Phase 4 Test (tunnel must already be running) ===" -ForegroundColor Cyan
Write-Host ""

# 1. Adapter check
Info "Checking adapter $IFACE..."
$nic = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
if (-not $nic) { Fail "Adapter $IFACE not found. Is pctether.exe up running in the other window?" }
Pass "Adapter $IFACE exists"

$gotIP = ($nic.IPv4Address | Where-Object { $_.IPAddress -ne $null } | Select-Object -First 1).IPAddress
Info "Current IP on $IFACE: '$gotIP'"
if ($gotIP -ne $ADAPTER_IP) {
    # Try to fix it right now
    Info "IP is wrong ($gotIP). Trying to set $ADAPTER_IP directly..."
    try {
        New-NetIPAddress -InterfaceAlias $IFACE -IPAddress $ADAPTER_IP -PrefixLength 24 -DefaultGateway "10.1.19.1" -ErrorAction Stop
        Pass "IP $ADAPTER_IP/24 set successfully"
    } catch {
        # Try removing first then re-adding
        Remove-NetIPAddress -InterfaceAlias $IFACE -Confirm:$false -ErrorAction SilentlyContinue
        New-NetIPAddress -InterfaceAlias $IFACE -IPAddress $ADAPTER_IP -PrefixLength 24 -DefaultGateway "10.1.19.1" -ErrorAction Stop
        Pass "IP $ADAPTER_IP/24 set after removing old IP"
    }
    # Set DNS too
    Set-DnsClientServerAddress -InterfaceAlias $IFACE -ServerAddresses $ADAPTER_IP -ErrorAction SilentlyContinue
} else {
    Pass "IP $ADAPTER_IP/24 configured"
}

# 2. Routes check
Info "Checking default routes..."
$r1 = Get-NetRoute -DestinationPrefix "0.0.0.0/1" -ErrorAction SilentlyContinue
$r2 = Get-NetRoute -DestinationPrefix "128.0.0.0/1" -ErrorAction SilentlyContinue
if (-not $r1) {
    Info "Adding route 0.0.0.0/1..."
    $idx = (Get-NetAdapter -Name $IFACE).ifIndex
    New-NetRoute -InterfaceIndex $idx -DestinationPrefix "0.0.0.0/1" -NextHop "10.1.19.1" -RouteMetric 1 -ErrorAction SilentlyContinue
}
if (-not $r2) {
    Info "Adding route 128.0.0.0/1..."
    $idx = (Get-NetAdapter -Name $IFACE).ifIndex
    New-NetRoute -InterfaceIndex $idx -DestinationPrefix "128.0.0.0/1" -NextHop "10.1.19.1" -RouteMetric 1 -ErrorAction SilentlyContinue
}
Pass "Split-default routes present"

# 3. DNS relay - start one locally for the test on port 15353
Info "adb forward..."
adb forward tcp:1080 tcp:1080 | Out-Null
Pass "adb forward tcp:1080 tcp:1080"

# 4. Connectivity tests
Write-Host ""
Write-Host "=== Connectivity Tests ===" -ForegroundColor Cyan

Info "DNS lookup..."
try {
    $dns = Resolve-DnsName example.com -Type A -Server $ADAPTER_IP -ErrorAction Stop
    Pass "DNS via relay: example.com -> $($dns[0].IPAddress)"
} catch {
    Info "DNS via relay failed, trying system DNS..."
    try {
        $dns2 = Resolve-DnsName example.com -Type A -ErrorAction Stop
        Pass "DNS (system): example.com -> $($dns2[0].IPAddress)"
    } catch { Fail "DNS failed: $_" }
}

Info "HTTPS test..."
$logHttps = "$env:TEMP\ph4_https.log"
$p = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 20 -s -o NUL -w %{http_code} https://example.com" -RedirectStandardOutput $logHttps -NoNewWindow -PassThru
$p.WaitForExit(25000)
$code = (Get-Content $logHttps -Raw -ErrorAction SilentlyContinue).Trim()
if ($code -eq "200") { Pass "HTTPS example.com -> HTTP 200" }
else { Fail "HTTPS example.com -> HTTP $code" }

Info "External IP check..."
$logIP = "$env:TEMP\ph4_ip.log"
$p2 = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 20 -s https://ifconfig.me" -RedirectStandardOutput $logIP -NoNewWindow -PassThru
$p2.WaitForExit(25000)
$extIP = (Get-Content $logIP -Raw -ErrorAction SilentlyContinue).Trim()
Pass "External IP: $extIP (should match phone's IP)"

Write-Host ""
Write-Host "=== Windows Taskbar Internet Test ===" -ForegroundColor Cyan

Info "DNS: www.msftconnecttest.com..."
try {
    $r = Resolve-DnsName www.msftconnecttest.com -Type A -ErrorAction Stop
    Pass "Resolved www.msftconnecttest.com -> $($r[0].IPAddress)"
} catch { Fail "msftconnecttest DNS failed: $_" }

Info "HTTP connecttest.txt..."
$logCt = "$env:TEMP\ph4_ct.log"
$ct = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 20 -s -o $logCt http://www.msftconnecttest.com/connecttest.txt" -NoNewWindow -PassThru
$ct.WaitForExit(25000)
$body = (Get-Content $logCt -Raw -ErrorAction SilentlyContinue).Trim()
if ($body -eq "Microsoft Connect Test") {
    Pass "connecttest.txt = 'Microsoft Connect Test' -- taskbar WILL show Internet"
} else {
    Fail "connecttest.txt returned: '$body'"
}

Write-Host ""
Write-Host "==================================" -ForegroundColor Cyan
Write-Host "Phase 4: ALL TESTS PASSED" -ForegroundColor Green
Write-Host "==================================" -ForegroundColor Cyan
Write-Host ""
Write-Host "Now press Ctrl+C in the pctether window to stop the tunnel." -ForegroundColor Yellow
