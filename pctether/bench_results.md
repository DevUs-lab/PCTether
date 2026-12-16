# Phase 6: Speed Benchmark Results

Same phone, same location, same time, same VPN setting for all three modes.
100 MB download from speed.hetzner.de, 3 runs each.

## How to run

```powershell
# 1. With LinkBridge tunnel up (pctether.exe running as Admin):
.\bench_phase6.ps1 -Mode linkbridge -Runs 3

# 2. Switch to PdaNet, then:
.\bench_phase6.ps1 -Mode pdanet -Runs 3

# 3. Phone alone (direct hotspot / USB RNDIS), no pctether:
.\bench_phase6.ps1 -Mode phone -Runs 3
```

## Results

<!-- Results are appended here automatically by bench_phase6.ps1 -->

| Mode | Avg MB/s | Peak MB/s | Latency ms | Notes |
|------|----------|-----------|------------|-------|
| phone (direct) | TBD | TBD | TBD | baseline |
| PdaNet | TBD | TBD | TBD | reference |
| **LinkBridge** | **TBD** | **TBD** | **TBD** | our client |

## Expected outcome

- LinkBridge close to PdaNet (both use split-TCP via SOCKS5)
- Both limited mostly by the phone's connection speed
- Small overhead vs phone-alone is normal (two TCP stacks)
- If LinkBridge is clearly slower than PdaNet: check CPU usage,
  increase buffer sizes (32→64 KB in dnsrelay.go), verify USB 2.0+ direct port
