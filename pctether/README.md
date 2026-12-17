# pctether - PC client for LinkBridge USB tether

Routes all PC traffic through the phone's internet connection over USB using
`adb forward` + a SOCKS5 server on the phone (LinkBridge Android app) +
tun2socks. One Go codebase builds for Windows and Linux; only the adapter,
route and DNS setup differs per OS.

## Architecture

```
[PC apps]
  -> TUN adapter 10.1.19.2/24 (gw 10.1.19.1, MTU 1500)
  -> pctether (tun2socks + DNS relay)
  -> adb forward tcp:1080 -> phone 127.0.0.1:1080
  -> LinkBridge SOCKS5 server
  -> phone default network (mobile data / active VPN)
```

Key pieces:

- `adapter.go` - the single `Adapter` interface:
  `Create()`, `ConfigureIP()`, `AddRoutes()`, `SetDNS()`, `FD()`, `Cleanup()`.
  The rest of the program only talks to this interface.
- `netsetup_windows.go` + `iphelper_windows.go` - `WintunAdapter` for adapter
  `PCTether`: checks Administrator + `wintun.dll`, assigns 10.1.19.2/24 and
  MTU 1500 (CreateUnicastIpAddressEntry, waits for Preferred/DAD), sets
  interface metric 1, installs default route 0.0.0.0/0 via 10.1.19.1 metric 1
  plus split defaults 0.0.0.0/1 and 128.0.0.0/1, sets DNS 10.1.19.2 and
  verifies it. Cleanup deletes the routes and restores DHCP DNS before
  tun2socks closes Wintun.
- `netsetup_linux.go` - `LinuxTunAdapter` for `tether0`: opens `/dev/net/tun`
  (root or CAP_NET_ADMIN), MTU 1500, IP 10.1.19.2/24, routes 0.0.0.0/1 and
  128.0.0.0/1 dev tether0 (original default route is left alone). DNS via
  `resolvectl dns tether0 10.1.19.2` + `resolvectl domain tether0 "~."`, with
  fallback to prepending a nameserver in `/etc/resolv.conf` (original bytes
  saved and restored). Cleanup restores DNS while the link exists, removes
  routes and deletes `tether0`.
- `dnsrelay.go` - listens on UDP 10.1.19.2:53 (falls back to 127.0.0.1:53 if
  binding fails), forwards each query as DNS-over-TCP to 8.8.8.8:53 through
  SOCKS5 127.0.0.1:1080, caches replies for 60 seconds, returns SERVFAIL on
  upstream failure, and tracks query/cache-hit counters.
- `main.go` - CLI, signal handling (Ctrl+C, SIGTERM), phone-unplug detection,
  periodic usage stats, lifecycle ordering (DNS/routes cleaned before
  `engine.Stop()` releases the adapter/TUN).
- `control.go` - loopback-only control listener (random 127.0.0.1 port +
  random token stored in the user temp directory as `pctether.state`) that
  serves `status` and `down`.
- `adbmanager.go` - finds a device in `device` state, runs
  `adb forward tcp:1080 tcp:1080`, removes the forward on cleanup.
- `run.go`, `tundevice_*.go`, `wintun_dll_windows.go` - helpers.

## Prerequisites

| Tool | Purpose |
|------|---------|
| Go 1.27+ | Build |
| adb | USB communication (`adb` in PATH, phone in `device` state) |
| LinkBridge APK | SOCKS5 server on the phone, started before `up` |
| wintun.dll (Windows) | Virtual NIC driver - next to `pctether.exe` |
| Administrator (Windows) | Wintun adapter + routing |
| root / CAP_NET_ADMIN (Linux) | TUN device + routing |

## Build

```powershell
# Windows
go build -o pctether.exe ./...

# Linux amd64
$env:GOOS="linux"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"
go build -o pctether_linux_amd64 ./...
# Linux arm64
$env:GOARCH="arm64"
go build -o pctether_linux_arm64 ./...
Remove-Item Env:GOOS,Env:GOARCH,Env:CGO_ENABLED
```

Bash/Git Bash with `make` available: `make all` (Windows target is useful on
Windows; cross-builds produce `pctether_linux_amd64` and
`pctether_linux_arm64`).

## CLI

```
pctether up       Start the tunnel (needs phone connected + LinkBridge running)
pctether down     Stop a running tunnel cleanly
pctether status   Show tunnel status and usage counters
pctether auto     Watch for phone plug/unplug and start/stop automatically
pctether version  Print version
```

- `up` waits for an ADB device, starts tun2socks, sets up
  `adb forward tcp:1080`, verifies the SOCKS5 no-auth greeting on the phone,
  configures IP/routes/DNS, then blocks. It prints upload/download bytes,
  active connections and DNS stats every 10 seconds.
- `down` sends an authenticated stop request to the running control listener
  and waits until the process has cleaned up and removed its state file.
- `status` queries the live control listener. When stopped it prints
  `Status:  stopped`.
- `auto` starts a tunnel when a phone is detected and the app is reachable;
  on unplug it cleans up and waits for reconnect; on setup errors it retries
  every 2 seconds.
- Usage stats come from tun2socks `statistic.DefaultManager` (bytes sent and
  received by the tunnel) plus DNS relay counters.

Example (`status` while running):

```
Status:  running (pid 1234, since 2026-12-16 20:00:00)
Device:  <adb serial>
Adapter: PCTether  10.1.19.2/24
Proxy:   127.0.0.1:1080
DNS:     10.1.19.2:53 -> 8.8.8.8:53 via TCP/SOCKS5
Traffic: up 1.2 MB  down 8.4 MB  (active connections: 3)
DNS:     queries 42  cache hits 17
```

## Testing

### Phase 2 - DNS relay (needs live phone app + adb forward)

```powershell
adb forward tcp:1080 tcp:1080
go test -v -run TestDNSRelay -timeout 40s ./...
```

Runs `TestDNSRelayResolvesExampleCom` and
`TestDNSRelayResolvesMsftConnectTest`. No root/Administrator needed.

### Phase 3 - Linux full tunnel (Linux host, root)

```bash
sudo bash test_phase3_linux.sh
```

Checks `tether0`, IP 10.1.19.2/24, split-default routes, waits for
`pctether status` to report running (DNS configured), tests `nslookup`,
`curl https://example.com`, external IP and CLI `status`, then stops and
checks that `tether0`, routes, the original default route and DNS are
restored. A failure trap kills the background `pctether` with SIGTERM so
cleanup still runs.

### Phase 4 - Windows full tunnel (Administrator PowerShell)

```powershell
# Window 1 (Administrator):
.\pctether.exe up

# Window 2 (Administrator):
.\test_phase4_windows.ps1
```

Checks `PCTether` adapter, 10.1.19.2/24, MTU 1500, interface metric 1, DNS
10.1.19.2, default route 0.0.0.0/0 via 10.1.19.1, split routes, best-route
selection for 1.1.1.1, DNS lookups, HTTP/HTTPS, external IP, Windows
connectivity probe (`www.msftconnecttest.com` + `Microsoft Connect Test` for
the taskbar "Internet" icon) and TCP local endpoint 10.1.19.2.

After stopping with Ctrl+C or `.\pctether.exe down`:

```powershell
.\test_phase4_windows.ps1 -CheckCleanup
```

Expected: adapter `PCTether` and its routes are gone and DNS is back to the
pre-tunnel state.

### Phase 6 - benchmark

Run with identical phone/place/time/VPN setting, 3 runs per mode:

```powershell
.\bench_phase6.ps1 -Mode phone -Runs 3
.\bench_phase6.ps1 -Mode pdanet -Runs 3
.\bench_phase6.ps1 -Mode linkbridge -Runs 3
```

The script appends per-run tables (100 MB download from Cloudflare speed
endpoint, latency from example.com HEAD requests) to `bench_results.md`.

## Cleanup guarantee

`runTunnel` registers deferred cleanup immediately after tun2socks starts, so
the following paths remove routes, DNS changes, the adapter and the adb
forward:

- normal exit and Ctrl+C (`os.Interrupt`)
- SIGTERM (Linux)
- panic/crash (deferred functions run before the stack trace)
- phone unplug (detected by polling `adb devices`, cancels the tunnel context)
- errors during `adb forward`, proxy reachability check, IP/route setup, or
  DNS setup

Ordering matters: the DNS relay is stopped, then the OS adapter cleanup runs
while the interface still exists, then `engine.Stop()` closes the TUN/Wintun
device (which also closes the Linux file descriptor owned by tun2socks), then
the adb forward is removed. Windows prerequisites (Administrator + `wintun.dll`)
are checked before `engine.Start()` (which calls `log.Fatalf` on failure) so
there is no state to leak on that fatal path.

A SIGKILL/power loss cannot run deferred cleanup. On Windows the Wintun
adapter disappears when the process handle closes; on Linux the non-persistent
TUN device and its routes disappear with the process, but a fallback edit to
`/etc/resolv.conf` may need to be restored manually if that path was used.

## Network layout

| Item | Value |
|------|-------|
| Adapter IP | 10.1.19.2/24 |
| Gateway | 10.1.19.1 |
| MTU | 1500 (try 1400 in `main.go` if only large transfers hang) |
| Windows adapter | `PCTether` |
| Linux adapter | `tether0` |
| DNS relay | 10.1.19.2:53, fallback 127.0.0.1:53 (UDP) |
| DNS upstream | 8.8.8.8:53 via DNS-over-TCP through SOCKS5 |
| SOCKS5 proxy | 127.0.0.1:1080 via `adb forward` |
| Phone listener | 127.0.0.1:1080, no auth, loopback only |

## Limitations

- ICMP/ping is not carried.
- TCP CONNECT only: UDP (QUIC, games, UPnP, NetBIOS broadcasts) is not
  carried; browsers/apps fall back to TCP.
- IPv4 only on the PC side; no IPv6 default route is installed.
- No proxy authentication; stay on loopback/adb.
- Bytes/headers are passed through unchanged.
- Requires root/Administrator to create the adapter and change routes/DNS.

## Verification status

- DNS relay tests pass against the live phone proxy.
- Windows and Linux cross-builds and `go vet ./...` pass.
- Phase 4 (Windows full tunnel) **verified live** on Windows 10: all checks
  passed (adapter/IP/DNS/routes/best route, DNS lookups, HTTP/HTTPS, external
  IP, taskbar connectivity probe, local endpoint `10.1.19.2`) and cleanup
  removed the adapter, routes and DNS settings. Stop real PdaNet while testing
  because it uses the same `10.1.19.2/24` subnet and adapter IP.
- Phase 5 (CLI + auto-connect) **verified live** on Windows 10 with PdaNet
  stopped: `up`, `status`, `down` and cleanup passed; `auto` started the
  tunnel, detected an unplug (simulated by making `adb devices` report no
  device, the same polling path as a cable unplug), cleaned up fully, started
  again after reconnect, and cleaned up again. Physical cable removal was not
  separately repeated.
- Phase 3 (Linux full tunnel) **verified** in WSL2 (Alpine Linux 3.20,
  kernel 5.10.16.3-microsoft-standard-WSL2) on Windows 10:
  `test_phase3_linux.sh` passed (`tether0`, 10.1.19.2/24, split routes, DNS
  relay, `nslookup`, HTTPS, external IP, CLI status, and cleanup restoring
  routes/resolv.conf), and `apk update` succeeded through the tunnel. WSL2 has
  no USB passthrough, so WSL `adb` was a shim relaying `tcp:1080` to Windows
  host `adb forward`; a bare-metal Linux USB host was not separately tested.
- Phase 6 measured on 2026-12-17 (Infinix X6837 LTE, no VPN; 1 MB payload,
  45 s timeout because the 100 MB URL returned 403 and the link was ~0.8 Mbps):
  phone alone 0.13 MB/s, PdaNet 0.09 MB/s, LinkBridge 0.12 MB/s (peak 0.17);
  all in the same narrow range, dominated by the phone link. See
  `bench_results.md` for per-run tables and measurement notes.
