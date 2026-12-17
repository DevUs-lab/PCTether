# Phase 6: Speed benchmark - LinkBridge vs PdaNet vs Phone alone
# Run after pctether.exe is up and working (Phase 4 live test passed).
# Results are appended to bench_results.md in this directory.
#
# Usage (Administrator PowerShell, tunnel running for -Mode linkbridge):
#   .\bench_phase6.ps1 -Mode linkbridge
#   .\bench_phase6.ps1 -Mode pdanet
#   .\bench_phase6.ps1 -Mode phone      # direct USB tether or hotspot

param(
    [ValidateSet("linkbridge","pdanet","phone")]
    [string]$Mode = "linkbridge",
    [int]$Runs = 3,
    # Payload size per run. Default 100 MB; use a smaller size on slow links.
    [long]$Bytes = 104857600,
    [int]$TimeoutSec = 120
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

    $bytes = if (Test-Path $tmpFile) { (Get-Item $tmpFile).Length } else { 0 }
    Remove-Item $tmpFile -ErrorAction SilentlyContinue

    if ($bytes -gt 100KB -and $elapsed -gt 0) {
        $mbps = [math]::Round(($bytes / 1MB) / $elapsed, 2)
        $speeds += $mbps
        $note = if ($bytes -lt $Bytes) { "partial ($([math]::Round($bytes / 1MB, 2)) MB in ${TimeoutSec}s)" } else { "" }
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

Write-Host ""
Write-Host "Results appended to: $ResultFile" -ForegroundColor Green
