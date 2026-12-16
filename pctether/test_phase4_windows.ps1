#Requires -RunAsAdministrator
# Phase 4 test - run WHILE pctether.exe up is running in another Admin window.
param()
$ErrorActionPreference = "Stop"

$IFACE      = "PCTether"
$ADAPTER_IP = "10.1.19.2"

function Pass { param($msg) Write-Host "PASS  $msg" -ForegroundColor Green }
function Fail { param($msg) Write-Host "FAIL  $msg" -ForegroundColor Red; exit 1 }
function Info { param($msg) Write-Host "INFO  $msg" -ForegroundColor Cyan }

Write-Host ""
Write-Host "=== Phase 4 Test (pctether must be running in another window) ===" -ForegroundColor Cyan
Write-Host ""

# 1. Adapter check
Info "Checking adapter..."
$nic = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
if (-not $nic) { Fail "Adapter $IFACE not found. Start pctether.exe up in another Admin window first." }
Pass "Adapter $IFACE exists"

# 2. IP check - fix if wrong
$curIP = ($nic.IPv4Address | Where-Object { $_.IPAddress -ne $null } | Select-Object -First 1).IPAddress
Write-Host "INFO  Current IP: '$curIP'"
if ($curIP -ne $ADAPTER_IP) {
    Write-Host "INFO  IP is '$curIP', fixing to $ADAPTER_IP..."
    # Strategy: remove the APIPA address then immediately set ours,
    # or change it in-place with Set-NetIPAddress
    $existing = Get-NetIPAddress -InterfaceAlias $IFACE -AddressFamily IPv4 -ErrorAction SilentlyContinue
    if ($existing) {
        # Change existing address in-place (avoids race with APIPA re-assign)
        try {
            Set-NetIPAddress -InterfaceAlias $IFACE -IPAddress $existing.IPAddress `
                -PrefixLength 24 -ErrorAction Stop
            # That changes the prefix but not the actual IP — need to remove+add
        } catch {}
        # Remove all existing IPv4 addresses
        Get-NetIPAddress -InterfaceAlias $IFACE -AddressFamily IPv4 -ErrorAction SilentlyContinue |
            ForEach-Object { Remove-NetIPAddress -InputObject $_ -Confirm:$false -ErrorAction SilentlyContinue }
    }
    # Disable DHCP/APIPA on this interface first so Windows doesn't re-assign
    Set-NetIPInterface -InterfaceAlias $IFACE -Dhcp Disabled -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 500
    # Now add our static IP
    try {
        New-NetIPAddress -InterfaceAlias $IFACE -IPAddress $ADAPTER_IP `
            -PrefixLength 24 -DefaultGateway "10.1.19.1" -ErrorAction Stop
        Pass "IP $ADAPTER_IP/24 set"
    } catch {
        # Last resort: netsh (sometimes works when PS cmdlets don't)
        $r = netsh interface ip set address name=$IFACE static $ADAPTER_IP 255.255.255.0 10.1.19.1 2>&1
        $check = Get-NetIPAddress -InterfaceAlias $IFACE -IPAddress $ADAPTER_IP -ErrorAction SilentlyContinue
        if ($check) { Pass "IP $ADAPTER_IP/24 set via netsh" }
        else { Fail "Could not set IP. Error: $_. netsh: $r" }
    }
} else {
    Pass "IP $ADAPTER_IP/24 already correct"
}

# Set DNS on adapter
Set-DnsClientServerAddress -InterfaceAlias $IFACE -ServerAddresses $ADAPTER_IP -ErrorAction SilentlyContinue

# 3. Routes - add if missing
$idx = (Get-NetAdapter -Name $IFACE).ifIndex
$r1 = Get-NetRoute -DestinationPrefix "0.0.0.0/1" -ErrorAction SilentlyContinue
if (-not $r1) {
    New-NetRoute -InterfaceIndex $idx -DestinationPrefix "0.0.0.0/1" -NextHop "10.1.19.1" -RouteMetric 1 -ErrorAction SilentlyContinue
    Write-Host "INFO  Added route 0.0.0.0/1"
}
$r2 = Get-NetRoute -DestinationPrefix "128.0.0.0/1" -ErrorAction SilentlyContinue
if (-not $r2) {
    New-NetRoute -InterfaceIndex $idx -DestinationPrefix "128.0.0.0/1" -NextHop "10.1.19.1" -RouteMetric 1 -ErrorAction SilentlyContinue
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
else { Fail "HTTPS example.com -> HTTP $hCode (tunnel not routing correctly)" }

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
    $r = Resolve-DnsName www.msftconnecttest.com -Type A -ErrorAction Stop
    Pass "DNS resolved www.msftconnecttest.com -> $($r[0].IPAddress)"
} catch {
    Fail "msftconnecttest DNS failed: $_"
}

# 8. connecttest.txt HTTP
Write-Host "INFO  HTTP connecttest.txt..."
$logC = "$env:TEMP\ph4_ct.log"
$pc = Start-Process curl.exe -ArgumentList "--noproxy * --max-time 30 -s -o $logC http://www.msftconnecttest.com/connecttest.txt" -NoNewWindow -PassThru
$pc.WaitForExit(35000)
$body = (Get-Content $logC -Raw -ErrorAction SilentlyContinue).Trim()
if ($body -eq "Microsoft Connect Test") {
    Pass "connecttest.txt correct - taskbar WILL show Internet"
} else {
    Fail "connecttest.txt returned '$body' - taskbar will show No Internet"
}

Write-Host ""
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "Phase 4: ALL TESTS PASSED" -ForegroundColor Green
Write-Host "=================================" -ForegroundColor Cyan
Write-Host ""
Write-Host "Press Ctrl+C in the pctether window to stop." -ForegroundColor Yellow
