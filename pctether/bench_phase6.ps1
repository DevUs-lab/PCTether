# Phase 6: Speed benchmark - PCTether vs baseline tether vs phone alone
# Run after pctether.exe is up and working (Phase 4 live test passed).
# Results are appended to bench_results.md in this directory.
#
# Usage (Administrator PowerShell, tunnel running for -Mode pctether):
#   .\bench_phase6.ps1 -Mode pctether
#   .\bench_phase6.ps1 -Mode baseline
#   .\bench_phase6.ps1 -Mode phone      # direct USB tether or hotspot

param(
    [ValidateSet("pctether","baseline","phone")]
    [string]$Mode = "pctether",
    [int]$Runs = 3,
    # Payload size per run. Default 100 MB; use a smaller size on slow links.
    [long]$Bytes = 104857600,
    [int]$TimeoutSec = 120,
    # Upload payload size per run (POST to Cloudflare __up).
    [long]$UploadBytes = 1048576,
    [int]$UploadTimeoutSec = 120,
    # Five sites whose full page load time is measured once per mode.
    [string[]]$Sites = @(
        "https://example.com",
        "https://www.wikipedia.org",
        "https://www.cloudflare.com",
        "https://github.com",
        "https://www.google.com"
    ),
    [int]$SiteTimeoutSec = 30
)

$ResultFile = Join-Path $PSScriptRoot "bench_results.md"
$LargeFileUrl = "https://speed.cloudflare.com/__down?bytes=$Bytes"

function Write-Result { param($line)
    Write-Host $line
    Add-Content -Path $ResultFile -Value $line -Encoding UTF8
}

function Test-NetConnectivity {
    $r = curl.exe --noproxy "*" --max-time 10 -s -o NUL -w "%{http_code}" https://example.com
    return $r -eq "200"
}

# -- Header -------------------------------------------------------------------
$ts = Get-Date -Format "yyyy-MM-dd HH:mm"
Write-Result ""
Write-Result "## $Mode - $ts"
Write-Result ""
Write-Result "| Run | Download MB/s | Latency ms | Note |"
Write-Result "|-----|---------------|------------|------|"

# -- Connectivity check -------------------------------------------------------
if (-not (Test-NetConnectivity)) {
    Write-Host "ERROR: No internet connectivity in $Mode mode. Is the tunnel up?" -ForegroundColor Red
    exit 1
}

# -- Latency (3 HTTP HEAD requests to example.com) ----------------------------
$latencies = @()
for ($i = 0; $i -lt 3; $i++) {
    $ms = (Measure-Command {
        curl.exe --noproxy "*" --max-time 10 -s -o NUL -I https://example.com 2>$null
    }).TotalMilliseconds
    $latencies += [math]::Round($ms, 0)
}
$avgLatency = [math]::Round(($latencies | Measure-Object -Average).Average, 0)

# -- Download speed ($Runs runs of 100 MB file) -------------------------------
$speeds = @()
for ($i = 1; $i -le $Runs; $i++) {
    Write-Host "  Run $i/$Runs - downloading $([math]::Round($Bytes / 1MB, 2)) MB..."
    $tmpFile = "$env:TEMP\bench_${Mode}_$i.bin"

    $elapsed = (Measure-Command {
        curl.exe --noproxy "*" --max-time $TimeoutSec -s -o $tmpFile $LargeFileUrl 2>$null
    }).TotalSeconds

    $gotBytes = if (Test-Path $tmpFile) { (Get-Item $tmpFile).Length } else { 0 }
    Remove-Item $tmpFile -ErrorAction SilentlyContinue

    if ($gotBytes -gt 100KB -and $elapsed -gt 0) {
        $mbps = [math]::Round(($gotBytes / 1MB) / $elapsed, 2)
        $speeds += $mbps
        $note = if ($gotBytes -lt $Bytes) { "partial ($([math]::Round($gotBytes / 1MB, 2)) MB in ${TimeoutSec}s)" } else { "" }
        Write-Result "| $i | $mbps | $avgLatency | $note |"
    } else {
        Write-Result "| $i | FAIL | $avgLatency | download failed |"
    }
}

# -- Summary ------------------------------------------------------------------
if ($speeds.Count -gt 0) {
    $avg = [math]::Round(($speeds | Measure-Object -Average).Average, 2)
    $max = [math]::Round(($speeds | Measure-Object -Maximum).Maximum, 2)
    Write-Result ""
    Write-Result "**$Mode average: $avg MB/s  peak: $max MB/s  latency: ${avgLatency}ms**"
}

# -- Upload speed ($Runs POST runs to Cloudflare __up) ------------------------
Write-Result ""
Write-Result "### Upload ($Mode)"
Write-Result ""
Write-Result "| Run | Upload KB/s | Note |"
Write-Result "|-----|-------------|------|"

$upFile = "$env:TEMP\bench_${Mode}_upload.bin"
$rng = New-Object System.Random(12345)
$upData = New-Object byte[] $UploadBytes
$rng.NextBytes($upData)
[IO.File]::WriteAllBytes($upFile, $upData)

$upSpeeds = @()
for ($i = 1; $i -le $Runs; $i++) {
    Write-Host "  Run $i/$Runs - uploading $([math]::Round($UploadBytes / 1KB, 1)) KB..."
    $curlOut = & curl.exe --noproxy "*" --max-time $UploadTimeoutSec -s -o NUL `
        -w "%{http_code} %{size_upload} %{time_total} %{speed_upload}" `
        -X POST --data-binary "@$upFile" "https://speed.cloudflare.com/__up" 2>$null
    $curlExit = $LASTEXITCODE
    $parts = ("$curlOut" -split "\s+")
    $code = if ($parts.Count -ge 4) { $parts[0] } else { "000" }
    $sent = if ($parts.Count -ge 4) { [double]$parts[1] } else { 0 }
    $elapsed = if ($parts.Count -ge 4) { [double]$parts[2] } else { 0 }
    $kbps = if ($elapsed -gt 0) { [math]::Round(($sent / 1KB) / $elapsed, 1) } else { 0 }

    if ($sent -gt 1024 -and $kbps -gt 0 -and $code -match "^2") {
        $upSpeeds += $kbps
        $note = if ($sent -lt $UploadBytes -or $curlExit -ne 0) {
            "partial ($([math]::Round($sent / 1KB, 1)) KB in $([math]::Round($elapsed, 1))s)"
        } else { "" }
        Write-Result "| $i | $kbps | $note |"
    } else {
        Write-Result "| $i | FAIL | http=$code exit=$curlExit elapsed=$([math]::Round($elapsed, 1))s |"
    }
}
Remove-Item $upFile -ErrorAction SilentlyContinue

if ($upSpeeds.Count -gt 0) {
    $upAvg = [math]::Round(($upSpeeds | Measure-Object -Average).Average, 1)
    $upMax = [math]::Round(($upSpeeds | Measure-Object -Maximum).Maximum, 1)
    Write-Result ""
    Write-Result "**$Mode upload average: $upAvg KB/s ($([math]::Round($upAvg / 1024, 2)) MB/s)  peak: $upMax KB/s**"
}

# -- Five website load times (full GET with redirects) ------------------------
Write-Result ""
Write-Result "### Website load times ($Mode)"
Write-Result ""
Write-Result "| # | Site | HTTP | Seconds | Note |"
Write-Result "|---|------|------|---------|------|"

$siteIdx = 0
foreach ($site in $Sites) {
    $siteIdx++
    Write-Host "  Site $siteIdx/$($Sites.Count) - $site ..."
    $curlOut = & curl.exe --noproxy "*" --compressed --location --max-time $SiteTimeoutSec -s `
        -o NUL -w "%{http_code} %{time_total}" $site 2>$null
    $curlExit = $LASTEXITCODE
    $parts = ("$curlOut" -split "\s+")
    $code = if ($parts.Count -ge 2) { $parts[0] } else { "000" }
    $secs = if ($parts.Count -ge 2) { [math]::Round([double]$parts[1], 2) } else { 0 }
    $ok = ($code -match "^[23]" -and $curlExit -eq 0)
    $note = if ($ok) { "" } elseif ($curlExit -eq 28) { "timeout after ${SiteTimeoutSec}s" } else { "failed exit=$curlExit" }
    Write-Result "| $siteIdx | $site | $code | $secs | $note |"
}

Write-Host ""
Write-Host "Results appended to: $ResultFile" -ForegroundColor Green
