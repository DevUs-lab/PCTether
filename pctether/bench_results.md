# Phase 6: Speed Benchmark Results

Status: **pending - no measurements recorded yet.**

Same phone, same location, same time, same VPN setting for all three modes.
100 MB download from `https://speed.cloudflare.com/__down?bytes=104857600`,
latency from 3 HTTPS HEAD requests to example.com, 3 runs each.

Do not run this until the Phase 4 (Windows) or Phase 3 (Linux) full-tunnel
test passes and real PdaNet is installed on the same PC.

## How to run

```powershell
# 1. With LinkBridge tunnel up (pctether.exe running as Administrator):
.\bench_phase6.ps1 -Mode linkbridge -Runs 3

# 2. Disable pctether, switch to real PdaNet, then:
.\bench_phase6.ps1 -Mode pdanet -Runs 3

# 3. Phone alone (direct USB tether / hotspot), no pctether/PdaNet:
.\bench_phase6.ps1 -Mode phone -Runs 3
```

## Results

<!-- Per-run tables are appended here automatically by bench_phase6.ps1 -->

| Mode | Avg MB/s | Peak MB/s | Latency ms | Notes |
|------|----------|-----------|------------|-------|
| phone (direct) | TBD | TBD | TBD | baseline |
| PdaNet | TBD | TBD | TBD | reference |
| **LinkBridge** | **TBD** | **TBD** | **TBD** | our client |

No numbers are filled in until all three modes are actually measured under
identical conditions.

## Expected outcome

- LinkBridge close to PdaNet (both use split-TCP style proxying)
- Both limited mostly by the phone's connection speed
- Small overhead vs phone-alone is normal (two TCP stacks)
- If LinkBridge is clearly slower than PdaNet: check CPU usage of pctether,
  buffers in the SOCKS relay (the Android app already uses 64 KB copy
  buffers), and use a direct USB 2.0+ port instead of a hub
