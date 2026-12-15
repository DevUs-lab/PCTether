# pctether — PC client for LinkBridge USB tether

Routes all PC traffic through the phone's internet connection over USB,
using `adb forward` + SOCKS5 (LinkBridge Android app) + tun2socks.

## Architecture

```
[PC apps]
  → TUN adapter 10.1.19.2/24
  → pctether (tun2socks + DNS relay)
  → adb forward tcp:1080 → phone 127.0.0.1:1080
  → LinkBridge SOCKS5 server
  → phone's default network (mobile data / VPN)
```

## Prerequisites

| Tool | Purpose |
|------|---------|
| Go 1.27+ | Build |
| adb | USB communication |
| LinkBridge APK | SOCKS5 server on phone |
| wintun.dll (Windows) | Virtual NIC driver — place next to pctether.exe |
| root / CAP_NET_ADMIN (Linux) | TUN device + routing |
| Administrator (Windows) | Wintun adapter + routing |

## Build

```bash
# Windows
go build -o pctether.exe ./...

# Linux amd64
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o pctether_linux_amd64 ./...

# Linux arm64
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o pctether_linux_arm64 ./...

# All at once (requires make)
make all
```

## Phase 2 test (DNS relay — runs on Windows or Linux, no root needed)

Prerequisites: phone connected, LinkBridge app started, `adb forward tcp:1080 tcp:1080` active.

```bash
go test -v -run TestDNSRelayResolvesExampleCom -timeout 30s
```

Expected output:
```
--- PASS: TestDNSRelayResolvesExampleCom (4.60s)
    dnsrelay_test.go:49: example.com → [172.66.147.243 104.20.23.154 ...]
```

## Phase 3 test (Linux full tunnel)

```bash
# On Linux machine (root required):
sudo bash test_phase3_linux.sh
```

Checks: interface created, IP configured, split-default routes installed,
DNS works, HTTPS works, external IP is phone's IP, cleanup restores everything.

## Phase 4 test (Windows full tunnel)

Requires Administrator shell and `wintun.dll` next to `pctether.exe`.
Download wintun.dll from https://wintun.net

```powershell
# Administrator PowerShell:
.\pctether.exe

# In another window, verify:
Get-NetIPConfiguration -InterfaceAlias PCTether
nslookup example.com
curl.exe --noproxy "*" -I https://example.com
curl.exe --noproxy "*" -s https://ifconfig.me   # should show phone's IP
```

## Cleanup guarantee

pctether always removes routes, DNS, and the adapter on:
- Normal exit (Ctrl+C)
- SIGTERM
- Panic (deferred cleanup runs before the crash)

## Network layout

| Item | Value |
|------|-------|
| Adapter IP | 10.1.19.2/24 |
| Gateway | 10.1.19.1 |
| MTU | 1500 (retry 1400 if large pages hang) |
| DNS relay | 10.1.19.2:53 (or 127.0.0.1:53 fallback) |
| DNS upstream | 8.8.8.8:53 via TCP-over-SOCKS5 |
| SOCKS5 proxy | 127.0.0.1:1080 (via adb forward) |
