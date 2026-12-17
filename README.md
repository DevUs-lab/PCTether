# LinkBridge - USB Tether (PdaNet-style)

Route your PC's internet through your phone's mobile data over USB.
No root on the phone, no Wi-Fi hotspot, no per-app proxy settings, and it
works through the phone's active VPN because the phone app uses ordinary
sockets.

This is a clean-room implementation. No PdaNet/FoxFi/June Fabrics files are
used or bundled; the only third-party components are Wintun and the tun2socks
Go library.

## How it works

```
[PC apps]
  -> TUN adapter 10.1.19.2/24 (gw 10.1.19.1, MTU 1500)
  -> pctether (tun2socks + DNS relay)
  -> adb forward tcp:1080 -> 127.0.0.1:1080 on the phone
  -> LinkBridge Android app (SOCKS5 CONNECT server on 127.0.0.1:1080)
  -> phone sockets -> mobile data / active VPN
```

- **Phone app** (Kotlin, minSdk 24, no root, no VpnService): foreground service
  running a no-auth SOCKS5 server bound to 127.0.0.1:1080. Supports CONNECT
  with IPv4, IPv6 and DOMAIN address types (domains are resolved on the
  phone), 5-minute idle timeout, logs every CONNECT with host:port and result,
  and shows live sent/received bytes and active connections.
- **PC client** (`pctether`, Go): one codebase for Windows and Linux. An
  `Adapter` interface has two implementations: `WintunAdapter` (Windows
  adapter `PCTether`) and `LinuxTunAdapter` (Linux TUN `tether0`). tun2socks
  turns TCP/IP from the TUN device into SOCKS5 CONNECTs. A DNS relay listens
  on UDP 10.1.19.2:53 (fallback 127.0.0.1:53) and forwards each query over
  DNS-over-TCP (through the SOCKS5 proxy) to 8.8.8.8:53, caching answers for
  60 seconds and returning SERVFAIL on upstream errors. Bytes and headers are
  never rewritten.

## Quick start

### 1. Phone

1. Enable **USB debugging** (Settings -> Developer options) and connect the
   phone with a data cable.
2. Build and install the release APK:

   ```powershell
   cd android
   .\gradlew.bat assembleRelease
   adb install -r app\build\outputs\apk\release\app-release.apk
   ```

   (On Linux/macOS use `./gradlew assembleRelease`.)
3. Open **LinkBridge**, allow notifications if prompted, and tap **Start**.
   The status changes to `Status: running` and the live upload/download
   counters update every second.
4. Accept the **Allow USB debugging?** RSA prompt on the phone.

### 2. Windows PC (Administrator required for `up`/`auto`)

1. Download `wintun.dll` from https://wintun.net and place it next to
   `pctether.exe`.
2. In an **Administrator** PowerShell:

   ```powershell
   .\pctether.exe up
   ```

   Ctrl+C stops the tunnel and restores routes/DNS and removes the adapter.

### 3. Linux PC (root / CAP_NET_ADMIN required for `up`/`auto`)

```bash
sudo ./pctether_linux_amd64 up
# or: sudo ./pctether_linux_arm64 up
```

## CLI

| Command | What it does |
|---------|--------------|
| `pctether up` | Starts the tunnel and blocks until Ctrl+C, SIGTERM, `down`, or phone unplug. Prints usage stats every 10 seconds. |
| `pctether down` | Asks a running tunnel process to stop cleanly and waits for cleanup. |
| `pctether status` | Shows state, PID, device, adapter, proxy, DNS, upload/download totals, active connections and DNS query/cache-hit counters. |
| `pctether auto` | Watches for the phone. Starts the tunnel when a device is available and the phone app answers; cleans up and waits when it is unplugged; retries if the phone app is not started yet. |
| `pctether version` | Prints the client version. |
| `pctether help` | Prints usage. |

Notes:

- `down` and `status` talk to the running instance through a loopback-only
  control listener (random token stored in the user's temp directory:
  `pctether.state`). On Linux run them with `sudo` too, because the state file
  is created by the root-owned tunnel process.
- The tunnel process refuses to start twice and removes its state file on
  exit.
- Phone unplug is detected by polling `adb devices`; all routes, DNS changes
  and the adapter are removed before the process exits.

## Network layout

| Item | Value |
|------|-------|
| Adapter IP | 10.1.19.2/24 |
| Gateway | 10.1.19.1 |
| MTU | 1500 |
| Windows adapter | `PCTether` (Wintun, interface metric 1, default route metric 1) |
| Linux adapter | `tether0` (TUN) |
| Windows routes | `0.0.0.0/0` via 10.1.19.1 metric 1, plus split defaults `0.0.0.0/1` and `128.0.0.0/1` |
| Linux routes | `0.0.0.0/1` and `128.0.0.0/1` dev `tether0` (existing default route is left untouched) |
| DNS relay | UDP 10.1.19.2:53, fallback 127.0.0.1:53 |
| DNS upstream | 8.8.8.8:53 over TCP through SOCKS5 127.0.0.1:1080 |
| Phone proxy | 127.0.0.1:1080 (reached via `adb forward tcp:1080 tcp:1080`) |

## Testing

### Phase 1 - phone SOCKS5 app

With the app started and the phone connected over USB:

```powershell
adb forward tcp:1080 tcp:1080
curl.exe -s --socks5-hostname 127.0.0.1:1080 https://example.com
curl.exe -s --socks5-hostname 127.0.0.1:1080 https://ifconfig.me
```

Expected: the first command returns the example.com HTML page; the second
shows the phone's public IP (or the VPN's exit IP while a VPN is active on the
phone). Check the app screen for the live usage counters and the device log
for `CONNECT ...` lines:

```powershell
adb logcat -s Socks5Service
```

### Phase 2 - DNS relay (runs on either OS, no root needed)

The phone app must be running and `adb forward tcp:1080 tcp:1080` active.

```powershell
cd pctether
go test -v -run TestDNSRelay -timeout 40s ./...
```

This checks `example.com` and `www.msftconnecttest.com` through the DNS relay
and the live phone proxy.

### Phase 3 - Linux full tunnel (Linux host, root)

Copy `pctether_linux_amd64` (or arm64) next to `test_phase3_linux.sh`:

```bash
sudo bash test_phase3_linux.sh
```

The script checks the `tether0` device, IP 10.1.19.2/24, split-default
routes, waits for `pctether status` to report running (DNS configured),
tests `nslookup`, `curl https://example.com`, external IP and CLI status,
then stops the tunnel and verifies that the device, routes, original default
route and DNS settings were restored. In WSL2 the phone USB is owned by
Windows, so point a WSL `adb` shim at a host-side relay to Windows
`adb forward tcp:1080` and run the same script as root.

### Phase 4 - Windows full tunnel (Administrator PowerShell)

Start the tunnel in one Administrator window:

```powershell
.\pctether.exe up
```

Then in a second **Administrator** PowerShell:

```powershell
.\test_phase4_windows.ps1
```

Checks: adapter `PCTether`, static IP 10.1.19.2/24, MTU 1500, interface
metric 1, DNS 10.1.19.2, default route 0.0.0.0/0 via 10.1.19.1, split routes,
best-route selection, DNS lookups, HTTPS/HTTP, external IP, Windows
connectivity probe (`www.msftconnecttest.com` and `Microsoft Connect Test`
for the taskbar "Internet" icon) and TCP local endpoint 10.1.19.2.

Stop the tunnel with Ctrl+C (or `.\pctether.exe down` in another window), then:

```powershell
.\test_phase4_windows.ps1 -CheckCleanup
```

Expected: adapter and all its routes are gone; `Get-NetRoute` and DNS match
the pre-tunnel state.

### Phase 5 - CLI and auto-connect

```powershell
.\pctether.exe status      # while stopped
.\pctether.exe up          # running; check status in another window
.\pctether.exe status
.\pctether.exe down
.\pctether.exe status      # stopped again
```

Then test auto-connect:

```powershell
.\pctether.exe auto
# unplug the USB cable -> tunnel stops and network returns to normal
# plug it back in    -> tunnel starts again automatically
```

On Linux use `sudo ./pctether_linux_amd64 ...` and verify with the cleanup
checks from `test_phase3_linux.sh`.

### Phase 6 - speed benchmark vs real PdaNet

Run all three modes on the same phone, same place, same time and same VPN
setting, 3 runs each. Only run once the Phase 4/3 tunnel tests pass.

```powershell
# phone alone (direct USB tether / hotspot)
.\bench_phase6.ps1 -Mode phone -Runs 3
# real PdaNet active
.\bench_phase6.ps1 -Mode pdanet -Runs 3
# our client tunnel up (Administrator)
.\bench_phase6.ps1 -Mode linkbridge -Runs 3
```

Results are appended to `pctether/bench_results.md`.

## Build from source

### Android APK

```powershell
cd android
.\gradlew.bat assembleRelease
# output: app\build\outputs\apk\release\app-release.apk
```

Release builds are signed with the local release keystore
(`android/app/linkbridge-release.keystore`, gitignored). Requires JDK 17 and
the Android SDK.

### Go PC client

```powershell
cd pctether

# Current OS (Windows: pctether.exe)
go build -o pctether.exe ./...

# Linux cross-builds
$env:GOOS="linux"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"
go build -o pctether_linux_amd64 ./...
$env:GOARCH="arm64"
go build -o pctether_linux_arm64 ./...
Remove-Item Env:GOOS,Env:GOARCH,Env:CGO_ENABLED
```

On bash/Git Bash with `make` available: `make all`, `make test`.

## Requirements

| Component | Requirement |
|-----------|-------------|
| Phone | Android 7.0+ (minSdk 24), USB debugging enabled |
| Windows PC | Windows 10+, Administrator shell, `wintun.dll` next to `pctether.exe` |
| Linux PC | root or CAP_NET_ADMIN, `/dev/net/tun` |
| Tools | `adb` in PATH, Go 1.27+ (build only), JDK 17 + Android SDK (APK build only) |

## Limitations

- **ICMP is not carried**: `ping` does not work through the tunnel; that is
  expected with SOCKS5 CONNECT and tun2socks.
- **TCP only**: the phone app implements SOCKS5 CONNECT. UDP (QUIC/HTTP3,
  games, UPnP/NetBIOS broadcasts) is not carried; browsers and apps fall back
  to TCP, but UDP-only apps and games will not work.
- **IPv4 only** on the PC side (no IPv6 default route is installed, so apps
  fall back to IPv4). The SOCKS5 server does support IPv4/IPv6/DOMAIN CONNECT
  targets.
- **Loopback only / no auth**: the phone listener binds 127.0.0.1 and is only
  reachable through `adb forward`. Do not expose it beyond ADB without adding
  authentication.
- **Bytes are passed through unchanged**: no header, User-Agent or payload
  rewriting.
- **MTU 1500**: if large pages hang while small ones load, try 1400 by
  changing `adapterMTU` in `pctether/main.go` and rebuilding.
- **Windows needs Administrator on every run** (Wintun adapter creation) and
  `wintun.dll` beside the executable. Linux needs root/CAP_NET_ADMIN.
- **Cleanup**: normal exit, Ctrl+C, SIGTERM, panic/crash (deferred cleanup)
  and phone unplug remove routes, DNS changes and the adapter. A hard kill
  (`SIGKILL`/power loss) cannot run deferred cleanup; the OS removes the
  non-persistent TUN/Wintun device and its routes when the process dies, but
  on Linux if the fallback `/etc/resolv.conf` path was used it may need to be
  restored manually. The primary Linux path uses `resolvectl` and leaves
  `/etc/resolv.conf` untouched.

## Verification status

- Phase 1 (Android SOCKS5 app) and Phase 2 (DNS relay tests) were verified
  against a live phone over USB in the development environment.
- Go code builds for Windows amd64 and Linux amd64/arm64; `go vet ./...`
  passes.
- Phase 4 (Windows full tunnel) **verified live** on Windows 10: adapter,
  IP/MTU/metrics/DNS, routes, best-route selection, DNS lookups, HTTP/HTTPS,
  external IP, `connecttest.txt` (`Microsoft Connect Test`), TCP local endpoint
  `10.1.19.2`, and cleanup checks all passed. Stop real PdaNet before testing
  because it uses the same `10.1.19.2/24` subnet and adapter IP.
- Phase 5 (CLI + auto-connect) **verified live** on Windows 10 with PdaNet
  stopped: `up`, `status`, `down` and cleanup passed; `auto` started the
  tunnel, detected an unplug (simulated by making `adb devices` report no
  device, the same polling path as a cable unplug), cleaned up fully, started
  again after reconnect, and cleaned up again. Physical cable removal was not
  separately repeated.
- Phase 3 (Linux full tunnel) **verified** in WSL2 (Alpine Linux 3.20,
  kernel 5.10.16.3-microsoft-standard-WSL2) on this Windows 10 PC:
  `test_phase3_linux.sh` passed with the real Linux TUN `tether0`,
  10.1.19.2/24, split-default routes, DNS relay/fallback `/etc/resolv.conf`,
  `nslookup`, `curl https://example.com`, external IP `77.216.131.249`, CLI
  status, and stop/cleanup restoring routes and DNS. `apk update` also
  succeeded through the tunnel. WSL2 has no USB passthrough, so `adb` inside
  WSL was a shim relaying `tcp:1080` to the phone through the Windows host
  `adb forward`; a bare-metal Linux host with USB was not separately tested.
- Phase 6 benchmark was measured on 2026-12-17 (same phone/place/time/VPN-off
  state, 3 runs each, 1 MB payload because the 100 MB Cloudflare URL returned
  403 and the LTE link was ~0.8 Mbps): phone alone 0.13 MB/s, PdaNet
  0.09 MB/s, LinkBridge 0.12 MB/s - all within noise, dominated by the slow
  phone link. Details are in `pctether/bench_results.md`.

## Project layout

```
android/            Kotlin Android app (SOCKS5 server + UI)
pctether/           Go PC client (Windows + Linux)
  adapter.go        Adapter interface
  netsetup_*.go     platform adapters (Wintun / Linux TUN)
  main.go           CLI, tunnel lifecycle, stats
  control.go        loopback control API for status/down
  dnsrelay.go       UDP -> DNS-over-TCP-through-SOCKS5 relay + cache
  test_phase3_linux.sh
  test_phase4_windows.ps1
  bench_phase6.ps1  / bench_results.md
```

See `pctether/README.md` for implementation details and PC-client testing.

## License

This project is original work. It does not use, copy or redistribute any
PdaNet, FoxFi or June Fabrics files or code.
