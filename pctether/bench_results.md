# Phase 6: Speed Benchmark Results

Status: **measured on 2026-12-17** (same phone, same location, same time,
same network/phone VPN-off state, 3 runs each).

Conditions: Infinix X6837 on LTE (no VPN), Windows 10 PC, USB cable.
The Cloudflare `bytes=104857600` endpoint returned HTTP 403 during the test
and the mobile link was very slow (~0.7-1.3 Mbps), so both PC-side runs used
a 1 MB payload (`-Bytes 1048576 -TimeoutSec 45`) and the phone-alone baseline
used the same 1 MB payload/45 s timeout with an on-phone benchmark binary
(same Cloudflare URL; example.com resolved to IP beforehand so DNS was not
part of the phone-side latency measurement). PC-side latency is from
`curl.exe -I https://example.com` through each mode (includes DNS).

## How to run

```powershell
# 1. With LinkBridge tunnel up (pctether.exe running as Administrator):
.\bench_phase6.ps1 -Mode linkbridge -Runs 3 -Bytes 1048576 -TimeoutSec 45

# 2. Disable pctether, switch to real PdaNet, then:
.\bench_phase6.ps1 -Mode pdanet -Runs 3 -Bytes 1048576 -TimeoutSec 45

# 3. Phone alone (direct USB tether / hotspot), no pctether/PdaNet:
.\bench_phase6.ps1 -Mode phone -Runs 3 -Bytes 1048576 -TimeoutSec 45
```

(Defaults remain `-Bytes 104857600 -TimeoutSec 120` for normal/faster links.)

## Results

<!-- Per-run tables are appended here automatically by bench_phase6.ps1 -->

| Mode | Avg MB/s | Peak MB/s | Latency ms | Notes |
|------|----------|-----------|------------|-------|
| phone (direct) | 0.13 | 0.16 | 569 | baseline, measured on-phone via adb shell |
| PdaNet | 0.09 | 0.11 | 3804 | reference |
| **LinkBridge** | **0.12** | **0.17** | **4145** | our client |

All three modes are in the same narrow 0.09-0.13 MB/s range, dominated by
the phone's slow LTE link at the time of measurement; LinkBridge is within
noise of PdaNet and the phone-alone baseline.

## Expected outcome

- LinkBridge close to PdaNet (both use split-TCP style proxying)
- Both limited mostly by the phone's connection speed
- Small overhead vs phone-alone is normal (two TCP stacks)
- If LinkBridge is clearly slower than PdaNet: check CPU usage of pctether,
  buffers in the SOCKS relay (the Android app already uses 64 KB copy
  buffers), and use a direct USB 2.0+ port instead of a hub

## phone - 2026-12-17 15:57 (on-phone baseline, adb shell, 1 MB payload)

| Run | Download MB/s | Latency ms | Note |
|-----|---------------|------------|------|
| 1 | 0.16 | 569 | |
| 2 | 0.12 | 569 | |
| 3 | 0.11 | 569 | |

**phone average: 0.13 MB/s  peak: 0.16 MB/s  latency: 569ms**

## pdanet - 2026-12-17 15:39

| Run | Download MB/s | Latency ms | Note |
|-----|---------------|------------|------|
| 1 | 0.11 | 3804 |  |
| 2 | 0.05 | 3804 |  |
| 3 | 0.11 | 3804 |  |

**pdanet average: 0.09 MB/s  peak: 0.11 MB/s  latency: 3804ms**

## linkbridge - 2026-12-17 15:43

| Run | Download MB/s | Latency ms | Note |
|-----|---------------|------------|------|
| 1 | 0.08 | 4145 |  |
| 2 | 0.17 | 4145 |  |
| 3 | 0.11 | 4145 |  |

**linkbridge average: 0.12 MB/s  peak: 0.17 MB/s  latency: 4145ms**
