#Requires -RunAsAdministrator
# Phase 4 test - run WHILE `.\pctether.exe up` is running in another Admin window.
# Optional: after stopping pctether, run with -CheckCleanup to verify cleanup.
param(
    [switch]$CheckCleanup
)

$ErrorActionPreference = "Stop"

$IFACE      = "PCTether"
$ADAPTER_IP = "10.1.19.2"
$GATEWAY_IP = "10.1.19.1"

function Pass { param($msg) Write-Host "PASS  $msg" -ForegroundColor Green }
function Fail { param($msg) Write-Host "FAIL  $msg" -ForegroundColor Red; exit 1 }

if ($CheckCleanup) {
    Write-Host ""
    Write-Host "=== Phase 4 Cleanup Verification ===" -ForegroundColor Cyan
    if (Get-NetAdapter -Name $IFACE -ErrorAction SilentlyContinue) {
        Fail "Adapter $IFACE still exists after shutdown"
    }
    Pass "Adapter $IFACE removed"
    $left = Get-NetRoute -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
    if ($left) {
        Fail "Routes still bound to $IFACE"
    }
    Pass "No routes left on $IFACE"
    $tunnelRoutes = Get-NetRoute -AddressFamily IPv4 -ErrorAction SilentlyContinue |
        Where-Object { $_.NextHop -eq $GATEWAY_IP }
    if ($tunnelRoutes) {
        Fail "Routes via tunnel gateway $GATEWAY_IP still exist"
    }
    Pass "No routes left via tunnel gateway $GATEWAY_IP"
    $dnsLeft = Get-DnsClientServerAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue |
        Where-Object { $_.ServerAddresses -contains $ADAPTER_IP }
    if ($dnsLeft) {
        Fail "DNS still points at $ADAPTER_IP on: $(($dnsLeft.InterfaceAlias) -join ', ')"
    }
    Pass "No adapter DNS points at tunnel relay $ADAPTER_IP"
    $adbCmd = Get-Command adb.exe -ErrorAction SilentlyContinue
    if (-not $adbCmd) {
        $localAdb = Join-Path $PSScriptRoot "adb.exe"
        if (Test-Path $localAdb) { $adbCmd = Get-Item $localAdb }
    }
    if ($adbCmd) {
        $fwdLeft = (& $adbCmd.Source forward --list 2>$null | Out-String)
        if ($fwdLeft -match 'tcp:(1080|1081|1082)\b') {
            Fail "adb forwards tcp:1080/1081/1082 still present"
        }
        Pass "adb forwards removed"
    }
    exit 0
}

function Get-StatusCode {
    param([string[]]$CurlArgs, [int]$TimeoutMs = 35000)
    $log = [System.IO.Path]::GetTempFileName()
    $p = Start-Process curl.exe -ArgumentList ($CurlArgs + @("-w", "%{http_code}")) `
        -RedirectStandardOutput $log -NoNewWindow -PassThru
    if (-not $p.WaitForExit($TimeoutMs)) {
        try { $p.Kill() } catch {}
        Remove-Item $log -ErrorAction SilentlyContinue
        return "TIMEOUT"
    }
    $code = (Get-Content $log -Raw -ErrorAction SilentlyContinue).Trim()
    Remove-Item $log -ErrorAction SilentlyContinue
    return $code
}

function Get-Body {
    param([string[]]$CurlArgs, [int]$TimeoutMs = 35000)
    $log = [System.IO.Path]::GetTempFileName()
    $p = Start-Process curl.exe -ArgumentList $CurlArgs `
        -RedirectStandardOutput $log -NoNewWindow -PassThru
    if (-not $p.WaitForExit($TimeoutMs)) {
        try { $p.Kill() } catch {}
        Remove-Item $log -ErrorAction SilentlyContinue
        return ""
    }
    $body = (Get-Content $log -Raw -ErrorAction SilentlyContinue)
    Remove-Item $log -ErrorAction SilentlyContinue
    if ($null -eq $body) { return "" }
    return $body.Trim()
}

Write-Host ""
Write-Host "=== Phase 4 Test (pctether must be running in another Admin window) ===" -ForegroundColor Cyan
Write-Host ""

# 1. Adapter
$nic = Get-NetIPConfiguration -InterfaceAlias $IFACE -ErrorAction SilentlyContinue
if (-not $nic) {
    Fail "Adapter $IFACE not found. Run .\pctether.exe up in an elevated window first."
}
Pass "Adapter $IFACE exists"

# 2. Static IP /24
$ip = Get-NetIPAddress -InterfaceAlias $IFACE -AddressFamily IPv4 -IPAddress $ADAPTER_IP -ErrorAction SilentlyContinue
if (-not $ip -or $ip.PrefixLength -ne 24) {
    Fail "IP $ADAPTER_IP/24 not configured on $IFACE (got: $($ip | Out-String))"
}
Pass "IP $ADAPTER_IP/24 configured"

# 3. Interface metric and MTU
$nii = Get-NetIPInterface -InterfaceAlias $IFACE -AddressFamily IPv4 -ErrorAction SilentlyContinue
if (-not $nii) { Fail "Get-NetIPInterface returned nothing for $IFACE" }
if ($nii.InterfaceMetric -le 25) {
    Pass "Interface metric is low ($($nii.InterfaceMetric))"
} else {
    Fail "Interface metric $($nii.InterfaceMetric) is not low enough"
}
if ($nii.NlMtu -ne 1500) {
    Fail "MTU is $($nii.NlMtu), expected 1500"
}
Pass "MTU is 1500"

# 4. DNS server points at the relay
$dns = (Get-DnsClientServerAddress -InterfaceAlias $IFACE -AddressFamily IPv4 -ErrorAction SilentlyContinue).ServerAddresses
if ($dns -notcontains $ADAPTER_IP) {
    Fail "DNS on $IFACE is '$($dns -join ', ')', expected $ADAPTER_IP"
}
Pass "DNS server is $ADAPTER_IP"

# 5. Routes: default gateway + split defaults
$r0 = Get-NetRoute -InterfaceAlias $IFACE -DestinationPrefix "0.0.0.0/0" -ErrorAction SilentlyContinue
if (-not $r0 -or $r0.NextHop -ne $GATEWAY_IP) {
    Fail "Default route 0.0.0.0/0 via $GATEWAY_IP missing on $IFACE"
}
Pass "Default route 0.0.0.0/0 via $GATEWAY_IP on $IFACE"

foreach ($prefix in @("0.0.0.0/1", "128.0.0.0/1")) {
    $r = Get-NetRoute -InterfaceAlias $IFACE -DestinationPrefix $prefix -ErrorAction SilentlyContinue
    if (-not $r) { Fail "Split route $prefix missing on $IFACE" }
}
Pass "Split routes 0.0.0.0/1 and 128.0.0.0/1 present"

# Best-route selection must choose PCTether
$best = Find-NetRoute -RemoteIPAddress "1.1.1.1" -ErrorAction Stop
$route = $best | Where-Object {
    $_.DestinationPrefix -in @("0.0.0.0/0", "0.0.0.0/1", "128.0.0.0/1")
} | Select-Object -First 1
if (-not $route -or $route.InterfaceAlias -ne $IFACE) {
    Fail "Best route to 1.1.1.1 uses '$($route.InterfaceAlias)' (prefix '$($route.DestinationPrefix)'), expected $IFACE (is another tether/VPN adapter still active?)"
}
Pass "PCTether is the best route to the internet (prefix $($route.DestinationPrefix), next hop $($route.NextHop))"

# 6. adb forwards (tcp:1080 SOCKS5, tcp:1081 UDP relay, tcp:1082 PC link)
$adbCmd = Get-Command adb.exe -ErrorAction SilentlyContinue
if (-not $adbCmd) {
    $localAdb = Join-Path $PSScriptRoot "adb.exe"
    if (Test-Path $localAdb) { $adbCmd = Get-Item $localAdb }
}
if (-not $adbCmd) { Fail "adb.exe not found in PATH or next to this script" }
$adb = $adbCmd.Source
$fwd = (& $adb forward --list 2>$null | Out-String)
foreach ($spec in @("tcp:1080", "tcp:1081", "tcp:1082")) {
    if ($fwd -notmatch [regex]::Escape($spec)) {
        Fail "adb forward $spec missing (running tunnel must create 1080/1081/1082)"
    }
}
Pass "adb forwards tcp:1080, tcp:1081 and tcp:1082 present"

Write-Host ""
Write-Host "=== Connectivity Tests ===" -ForegroundColor Cyan

# 7. DNS lookups (no proxy)
try {
    $ex = Resolve-DnsName example.com -Type A -ErrorAction Stop
    Pass "DNS example.com -> $($ex[0].IPAddress)"
} catch {
    Fail "DNS example.com failed: $_"
}
try {
    $ms = Resolve-DnsName www.msftconnecttest.com -Type A -ErrorAction Stop
    $msIP = ($ms | Where-Object { $_.IPAddress } | Select-Object -First 1).IPAddress
    Pass "DNS www.msftconnecttest.com -> $msIP"
} catch {
    Fail "DNS www.msftconnecttest.com failed: $_"
}

# 7b. UDP DNS through the relay (explicit server 8.8.8.8 bypasses the local DNS relay)
try {
    $udp = Resolve-DnsName example.com -Type A -Server 8.8.8.8 -DnsOnly -ErrorAction Stop
    $udpIP = ($udp | Where-Object { $_.IPAddress } | Select-Object -First 1).IPAddress
    if (-not $udpIP) { throw "no A record returned" }
    Pass "UDP DNS via relay to 8.8.8.8 -> $udpIP"
} catch {
    Fail "UDP DNS via relay to 8.8.8.8 failed: $_"
}

# 8. HTTPS
$https = Get-StatusCode @("--noproxy", "*", "--max-time", "30", "-s", "-o", "NUL", "https://example.com")
if ($https -eq "200") {
    Pass "HTTPS example.com -> 200"
} else {
    Fail "HTTPS example.com -> $https"
}

# 9. Plain HTTP (no proxy) - as requested by the plan
$http = Get-StatusCode @("--noproxy", "*", "--max-time", "30", "-s", "-o", "NUL", "http://example.com")
if ($http -eq "200") {
    Pass "HTTP example.com -> 200"
} else {
    Fail "HTTP example.com -> $http"
}

# 10. External IP
$extIP = Get-Body @("--noproxy", "*", "--max-time", "30", "-s", "https://ifconfig.me")
if (-not $extIP) { Fail "Could not read external IP" }
Pass "External IP: $extIP (should match phone's IP/VPN IP)"

# 11. Windows taskbar internet detection
$body = Get-Body @("--noproxy", "*", "--max-time", "30", "-s", "http://www.msftconnecttest.com/connecttest.txt")
if ($body -eq "Microsoft Connect Test") {
    Pass "connecttest.txt returned 'Microsoft Connect Test' (taskbar shows Internet)"
} else {
    Fail "connecttest.txt returned '$body'"
}

# 12. TCP probe local endpoint must be 10.1.19.2
try {
    $client = [System.Net.Sockets.TcpClient]::new()
    $client.Connect("example.com", 80)
    $localIP = $client.Client.LocalEndPoint.Address.IPAddressToString
    $client.Close()
    if ($localIP -ne $ADAPTER_IP) {
        Fail "TCP probe local endpoint was $localIP, expected $ADAPTER_IP"
    }
    Pass "TCP probe local endpoint is $ADAPTER_IP"
} catch {
    Fail "TCP probe failed: $_"
}

Write-Host ""
Write-Host "=================================" -ForegroundColor Cyan
Write-Host "Phase 4: ALL TESTS PASSED" -ForegroundColor Green
Write-Host "=================================" -ForegroundColor Cyan
Write-Host ""
Write-Host "Now test Ctrl+C in the pctether window (or run '.\pctether.exe down')," -ForegroundColor Yellow
Write-Host "then run: .\test_phase4_windows.ps1 -CheckCleanup" -ForegroundColor Yellow
Write-Host ""
