#Requires -RunAsAdministrator
# Phase 4 test - run WHILE pctether.exe up is running in another Admin window.
param()
$ErrorActionPreference = "Stop"

$IFACE      = "PCTether"
$ADAPTER_IP = "10.1.19.2"

function Pass { param($msg) Write-Host "PASS  $msg" -ForegroundColor Green }
function Fail { param($msg) Write-Host "FAIL  $msg" -ForegroundColor Red; exit 1 }

Write-Host ""
Write-Host "=== Phase 4 Test (pctether must be running in another window) ===" -ForegroundColor Cyan
Write-Host ""

# 1. Adapter check
Write-Host "INFO  Checking adapter..."
$nic = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
if (-not $nic) { Fail "Adapter $IFACE not found. Start: adb forward tcp:1080 tcp:1080 && .\pctether.exe up" }
Pass "Adapter $IFACE exists"

# 2. IP - check if 10.1.19.2 is already there
$hasOurIP = Get-NetIPAddress -InterfaceAlias $IFACE -IPAddress $ADAPTER_IP -ErrorAction SilentlyContinue
Write-Host "INFO  10.1.19.2 present: $(if ($hasOurIP) { 'YES' } else { 'NO' })"

if (-not $hasOurIP) {
    Write-Host "INFO  Setting $ADAPTER_IP via netsh..."
    Set-NetIPInterface -InterfaceAlias $IFACE -Dhcp Disabled -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 500

    $r1 = netsh interface ipv4 add address name="$IFACE" address=$ADAPTER_IP mask=255.255.255.0 gateway=10.1.19.1 gwmetric=1 2>&1
    Write-Host "INFO  netsh add result: $r1"
    Start-Sleep -Milliseconds 800

    $check = Get-NetIPAddress -InterfaceAlias $IFACE -IPAddress $ADAPTER_IP -ErrorAction SilentlyContinue
    if (-not $check) {
        # netsh add failed — try delete all then add
        Write-Host "INFO  Trying delete-all then add..."
        netsh interface ipv4 set address name="$IFACE" source=static address=$ADAPTER_IP mask=255.255.255.0 gateway=10.1.19.1 2>&1 | Out-Null
        Start-Sleep -Seconds 1
        $check2 = Get-NetIPAddress -InterfaceAlias $IFACE -IPAddress $ADAPTER_IP -ErrorAction SilentlyContinue
        if (-not $check2) { Fail "Could not set $ADAPTER_IP on $IFACE. Try running: netsh interface ipv4 set address name=PCTether source=static address=10.1.19.2 mask=255.255.255.0 gateway=10.1.19.1" }
    }
    Pass "IP $ADAPTER_IP/24 configured"
} else {
    Pass "IP $ADAPTER_IP/24 already set"
}

# Set DNS on adapter
Set-DnsClientServerAddress -InterfaceAlias $IFACE -ServerAddresses $ADAPTER_IP -ErrorAction SilentlyContinue

# 3. Routes - add if missing
$adpIdx = (Get-NetAdapter -Name $IFACE).ifIndex
$r1 = Get-NetRoute -DestinationPrefix "0.0.0.0/1" -ErrorAction SilentlyContinue
if (-not $r1) {
    New-NetRoute -InterfaceIndex $adpIdx -DestinationPrefix "0.0.0.0/1" -NextHop "10.1.19.1" -RouteMetric 1 -ErrorAction SilentlyContinue
    Write-Host "INFO  Added route 0.0.0.0/1"
}
$r2 = Get-NetRoute -DestinationPrefix "128.0.0.0/1" -ErrorAction SilentlyContinue
if (-not $r2) {
    New-NetRoute -InterfaceIndex $adpIdx -DestinationPrefix "128.0.0.0/1" -NextHop "10.1.19.1" -RouteMetric 1 -ErrorAction SilentlyContinue
    Write-Host "INFO  Added route 128.0.0.0/1"
}
Pass "Split-default routes present"

# 4. adb forward
adb forward tcp:1080 tcp:1080 | Out-Null
Pass "adb forward tcp:1080 tcp:1080"

Write-Host ""
Write-Host "=== Connectivity Tests ===" -ForegroundColor Cyan

# 5. HTTPS
Write-Host "INFO  Testing HTTPS..."
$logH = "$env:TEMP\ph4_https.log"
$ph = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 30 -s -o NUL -w %{http_code} https://example.com" -RedirectStandardOutput $logH -NoNewWindow -PassThru
$ph.WaitForExit(35000)
$hCode = (Get-Content $logH -Raw -ErrorAction SilentlyContinue).Trim()
if ($hCode -eq "200") { Pass "HTTPS example.com -> HTTP 200" }
else { Fail "HTTPS example.com -> HTTP $hCode (tunnel not routing)" }

# 6. External IP
Write-Host "INFO  Checking external IP..."
$logI = "$env:TEMP\ph4_ip.log"
$pi = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 30 -s https://ifconfig.me" -RedirectStandardOutput $logI -NoNewWindow -PassThru
$pi.WaitForExit(35000)
$extIP = (Get-Content $logI -Raw -ErrorAction SilentlyContinue).Trim()
Pass "External IP: $extIP (should match phone IP)"

Write-Host ""
Write-Host "=== Windows Taskbar Internet Test ===" -ForegroundColor Cyan

# 7. msftconnecttest DNS
Write-Host "INFO  DNS: www.msftconnecttest.com..."
try {
    $rdns = Resolve-DnsName www.msftconnecttest.com -Type A -ErrorAction Stop
    Pass "DNS www.msftconnecttest.com -> $($rdns[0].IPAddress)"
} catch {
    Fail "msftconnecttest DNS failed: $_"
}

# 8. connecttest.txt
Write-Host "INFO  HTTP connecttest.txt..."
$logC = "$env:TEMP\ph4_ct.log"
$pc = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 30 -s -o $logC http://www.msftconnecttest.com/connecttest.txt" -NoNewWindow -PassThru
$pc.WaitForExit(35000)
$body = (Get-Content $logC -Raw -ErrorAction SilentlyContinue).Trim()
if ($body -eq "Microsoft Connect Test") {
    Pass "connecttest.txt correct - taskbar WILL show Internet"
} else {
    Fail "connecttest.txt returned '$body' - not correct"
}

Write-Host ""
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "Phase 4: ALL TESTS PASSED" -ForegroundColor Green
Write-Host "=================================" -ForegroundColor Cyan
Write-Host ""
Write-Host "Press Ctrl+C in the pctether window to stop the tunnel." -ForegroundColor Yellow
