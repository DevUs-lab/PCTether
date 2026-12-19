# pctether - PC client for PCTether USB tether

Routes PC traffic through the phone's internet connection over USB using
`adb forward` + the PCTether Android app + tun2socks. One Go codebase builds
for Windows and Linux; only the adapter, route, DNS and tray integration differ
per OS.

## Architecture

```
[PC apps]
  -> TUN adapter 10.1.19.2/24 (gw 10.1.19.1, MTU 1500)
  -> pctether (tun2socks + DNS relay + UDP-over-TCP relay)
  -> adb forward tcp:1080 -> phone 127.0.0.1:1080  SOCKS5 TCP
     adb forward tcp:1081 -> phone 127.0.0.1:1081  UDP relay over TCP
     adb forward tcp:1082 -> phone 127.0.0.1:1082  PC-link heartbeat
  -> PCTether Android app
  -> phone default network (mobile data / active VPN)
```

Key pieces:

- `adapter.go` - the single `Adapter` interface:
  `Create()`, `ConfigureIP()`, `AddRoutes()`, `SetDNS()`, `FD()`, `Cleanup()`.
  The rest of the program only talks to this interface.
- `netsetup_windows.go` + `iphelper_windows.go` - `WintunAdapter` for adapter
  `PCTether`: checks Administrator + `wintun.dll`, assigns `10.1.19.2/24` and
  MTU 1500 (`CreateUnicastIpAddressEntry`, waits for Preferred/DAD), sets
  interface metric 1, installs default route `0.0.0.0/0` via `10.1.19.1`
  metric 1 plus split defaults `0.0.0.0/1` and `128.0.0.0/1`, sets DNS
  `10.1.19.2` and verifies it. Cleanup deletes routes and restores DHCP DNS
  before tun2socks closes Wintun.
- `netsetup_linux.go` - `LinuxTunAdapter` for `tether0`: opens `/dev/net/tun`
  (root or `CAP_NET_ADMIN`), MTU 1500, IP `10.1.19.2/24`, routes `0.0.0.0/1`
  and `128.0.0.0/1` dev `tether0` (the original default route is left alone).
  DNS via `resolvectl dns tether0 10.1.19.2` + `resolvectl domain tether0 "~."`,
  with fallback to prepending a nameserver in `/etc/resolv.conf` (original
  bytes saved and restored). Cleanup restores DNS while the link exists,
  removes routes and deletes `tether0`.
- `dnsrelay.go` - listens on UDP `10.1.19.2:53` (falls back to
  `127.0.0.1:53` if binding fails), forwards each query as DNS-over-TCP to
  `8.8.8.8:53` through SOCKS5 `127.0.0.1:1080`, caches replies for 60 seconds,
  returns SERVFAIL on upstream failure, and tracks query/cache-hit counters.
- `proxy_udp.go` - registers the `pctether://` tun2socks proxy. TCP metadata
  goes to the normal SOCKS5 proxy on `127.0.0.1:1080`. UDP metadata opens a
  TCP connection to the phone's UDP relay (`127.0.0.1:1081` via `adb forward`)
  and sends a handshake (`version=1`, ATYP, address, port). Each datagram is
  then framed as a 2-byte big-endian length followed by the payload in both
  directions. The phone relay first tries the phone's local SOCKS5 UDP
  inbound on `127.0.0.1:10808` when the active VPN exposes one, and otherwise
  uses a direct `DatagramSocket`.
- `main.go` - CLI, signal handling (Ctrl+C, SIGTERM), phone-unplug detection,
  connection health watchdog (verifies the phone is still present, recreates
  missing adb forwards and tests the SOCKS5 proxy greeting; stops with
  `connection lost` after repeated failures), periodic usage stats, lifecycle
  ordering (DNS/routes cleaned before `engine.Stop()` releases the
  adapter/TUN), and `runPCLink`.
- `runPCLink` - dials `127.0.0.1:1082` (via `adb forward tcp:1082`) while the
  tunnel runs and sends `P\n` immediately and every 5 seconds. The phone marks
  itself connected on accept and uses a 20-second read timeout to clear the
  indicator when the PC stops or the cable is unplugged.
- `control.go` - loopback-only control listener (random `127.0.0.1` port +
  random token stored in the user temp directory as `pctether.state`) that
  serves `status` and `down`.
- `adbmanager.go` - finds a device in `device` state, prefers an `adb`/`adb.exe`
  next to the executable (so the Windows installer's bundled adb is used),
  forwards `tcp:1080`, `tcp:1081` and `tcp:1082`, recreates missing forwards
  with `EnsureForwards` (checking `adb forward --list` against the active
  serial), and removes them on cleanup.
- `tray_windows.go` / `tray_ui_windows.go` - Windows tray app and connecting
  progress window (see below).
- `previous_tether_windows.go` - pauses an optional pre-existing USB-tethering
  fallback that uses the same `10.1.19.2/24` subnet while PCTether is active
  and restores it on disconnect, unplug, startup error or exit. It is
  implemented asynchronously so the tray stays responsive while the fallback
  reconnects.
- `run.go`, `tundevice_*.go`, `wintun_dll_windows.go` - helpers.

## Windows tray app

`pctether.exe` with no arguments (or `pctether.exe tray`) starts the tray app.

- Pure Win32 tray icon; no console window stays visible. If not elevated, it
  relaunches itself with `runas`.
- **Left-click** toggles connect/disconnect. **Right-click** opens the menu:
  Connect/Disconnect, Auto-connect (watch phone), status, Open log,
  Help / About `<version>`, Website, Email, GitHub, Exit.
- **Help / About**: shows the built-in PC client version, quick connection
  steps, developer name and clickable website/email/GitHub menu entries
  (`https://devuspk.netlify.app/`, `umairdevus@gmail.com`,
  `https://github.com/DevUs-lab/PCTether`).
- **Connecting feedback**: `beginLoading` shows an indeterminate progress
  window near the tray with the current step (`Checking phone...`,
  `Switching connection...`, `Starting tunnel...`). It closes on success or
  error.
- **Notifications**: balloon notifications on Connected, Disconnected, and all
  errors (phone not connected, phone app not started, tunnel start failure,
  unexpected stop, connection lost, restore timeout). Identical repeated
  notifications are deduplicated so auto-retry does not spam.
- **Connection health**: while connected, the tunnel watchdog checks every 2
  seconds. Missing adb forwards are restored first, so brief USB/adb blips
  recover without disconnecting. A dead proxy (connection refused/closed)
  stops the tunnel after two checks and the tray shows
  `Connection lost - click tray icon to retry` within a few seconds; slow
  proxy replies are retried for about 18 seconds so a busy phone does not
  cause a false disconnect. On the phone, blocking socket relays run on a
  dedicated cached thread pool instead of `Dispatchers.IO`, so heavy traffic
  with many open connections cannot starve new SOCKS5 greetings.
- **Reconnect while restoring**: if a previous-connection restore is still
  running, clicking Connect checks the phone/app first and, when ready,
  cancels the restore and starts PCTether immediately instead of staying on
  `Restoring network... please wait`. The restore worker is bounded and
  cancellable, and its adapter-enable step no longer loops on slow PowerShell
  status checks.
- **Auto-connect**: enabled by default, persisted in
  `%APPDATA%\PCTether\settings.json` as `auto_connect`. Polls `adb devices`
  every 3 seconds. A manual Disconnect pauses auto-connect until the next
  manual Connect or a real 4+ second unplug/replug. A phone-app-not-started
  failure also pauses auto-retry until the user acts or the phone is
  replugged.
- **Exit**: stops the tunnel cleanly, cleans up routes/adapter/forwards and
  quickly re-enables/restarts the previous fallback before exiting.
- **Logs**: `%LOCALAPPDATA%\PCTether\tray.log` and `tunnel.log`.
- Single instance: clicking a shortcut again while the tray is running is a
  silent no-op.

## Installer

`installer/PCTether.iss` compiles with Inno Setup 6 (`ISCC.exe`) to
`release/PCTetherSetup-v0.1.2.exe`. It installs to `Program Files\PCTether`
with:

- `pctether.exe`, `wintun.dll`
- bundled `adb.exe`, `AdbWinApi.dll`, `AdbWinUsbApi.dll`
- `Start-PCTether.ps1`, `Stop-PCTether.ps1`, `README-WINDOWS.txt`
- optional copy of `PCTether-v0.1.2-android.apk`
- Desktop and Start Menu shortcuts launching `pctether.exe tray`
- optional sign-in startup shortcut launching `pctether.exe tray`
- uninstall entry that stops the tray/tunnel before removing files

## Prerequisites

| Tool | Purpose |
|------|---------|
| Go 1.27+ | Build |
| adb | USB communication (`adb` in PATH or next to `pctether.exe`) |
| PCTether APK | SOCKS5 + UDP relay + PC-link server on the phone, started manually |
| wintun.dll (Windows) | Virtual NIC driver - next to `pctether.exe` |
| Administrator (Windows) | Wintun adapter + routing |
| root / CAP_NET_ADMIN (Linux) | TUN device + routing |

## Build

```powershell
# Windows
$env:GOOS="windows"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags "-s -w" -o pctether.exe ./...

# Linux amd64
$env:GOOS="linux"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags "-s -w" -o pctether_linux_amd64 ./...

# Linux arm64
$env:GOARCH="arm64"
go build -trimpath -ldflags "-s -w" -o pctether_linux_arm64 ./...
Remove-Item Env:GOOS,Env:GOARCH,Env:CGO_ENABLED
```

Bash/Git Bash with `make` available: `make all`, `make test`.

## CLI

```
pctether up       Start the tunnel (needs phone connected + PCTether running)
pctether down     Stop a running tunnel cleanly
pctether status   Show tunnel status and usage counters
pctether auto     Watch for phone plug/unplug and start/stop automatically
pctether tray     Windows tray app (click icon to connect, auto-connect)
pctether version  Print client version
pctether help     Show usage, version and developer links
```

- `version` also accepts `-v`, `-version`, `--version`. `help` also accepts
  `-h`, `--help`.
- Developer: Umair Saeed - <https://devuspk.netlify.app/> -
  <umairdevus@gmail.com> - <https://github.com/DevUs-lab/PCTether>.
- Windows tray **Help / About** shows the version, steps and the same links.
- The phone app main screen shows the version, help steps and the same links.

- `up` waits for an ADB device, starts tun2socks, sets up
  `adb forward` for 1080/1081/1082, verifies the SOCKS5 no-auth greeting on
  the phone, configures IP/routes/DNS and the PC-link heartbeat, then blocks.
  It prints upload/download bytes, active connections and DNS stats every 10
  seconds.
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

Checks `tether0`, IP `10.1.19.2/24`, split-default routes, waits for
`pctether status` to report running (DNS configured), tests `nslookup`,
`curl https://example.com`, UDP DNS through `8.8.8.8`, external IP, CLI
`status` and the PC-link forward, then stops and checks that `tether0`, routes,
the original default route and DNS are restored. A failure trap kills the
background `pctether` with SIGTERM so cleanup still runs.

### Phase 4 - Windows full tunnel (Administrator PowerShell)

```powershell
# Window 1 (Administrator):
.\pctether.exe up

# Window 2 (Administrator):
.\test_phase4_windows.ps1
```

Checks `PCTether` adapter, `10.1.19.2/24`, MTU 1500, interface metric 1, DNS
`10.1.19.2`, default route `0.0.0.0/0` via `10.1.19.1`, split routes,
best-route selection for `1.1.1.1`, DNS lookups, UDP DNS through `8.8.8.8`,
HTTP/HTTPS, external IP, Windows connectivity probe
(`www.msftconnecttest.com` + `Microsoft Connect Test` for the taskbar
"Internet" icon), TCP local endpoint `10.1.19.2` and the `tcp:1082` forward.

After stopping with Ctrl+C or `.\pctether.exe down`:

```powershell
.\test_phase4_windows.ps1 -CheckCleanup
```

Expected: adapter `PCTether`, routes and forwards are gone and DNS is back to
the pre-tunnel state.

### Phase 5 - tray app

Tested via the tray icon and window messages: left-click connect starts the
loading popup and finishes with a Connected notification; phone screen shows
`Phone is connected with PC`; left-click disconnect removes the tunnel and
clears the phone indicator; Auto-connect persists; Exit stops the tray,
restores the previous network connection, removes leftover adapter/state/forwards.

### Phase 6 - benchmark

Run with identical phone/place/time/VPN setting, 3 runs per mode:

```powershell
.\bench_phase6.ps1 -Mode phone -Runs 3
.\bench_phase6.ps1 -Mode baseline -Runs 3
.\bench_phase6.ps1 -Mode pctether -Runs 3
```

The script appends per-run tables (download/upload/latency/website load
times) to `bench_results.md`.

## Cleanup guarantee

`runTunnel` registers deferred cleanup immediately after tun2socks starts, so
the following paths remove routes, DNS changes, the adapter and the adb
forwards:

- normal exit and Ctrl+C (`os.Interrupt`)
- SIGTERM (Linux)
- panic/crash (deferred functions run before the stack trace)
- phone unplug (detected by polling `adb devices`, cancels the tunnel context)
- errors during `adb forward`, proxy reachability check, IP/route setup, or
  DNS setup

Ordering matters: the DNS relay is stopped, then OS adapter cleanup runs while
the interface still exists, then `engine.Stop()` closes the TUN/Wintun device
(which also closes the Linux file descriptor owned by tun2socks), then the adb
forwards are removed. Windows prerequisites (Administrator + `wintun.dll`) are
checked before `engine.Start()` (which calls `log.Fatalf` on failure) so there
is no state to leak on that fatal path.

A SIGKILL/power loss cannot run deferred cleanup. On Windows the Wintun
adapter disappears when the process handle closes; on Linux the non-persistent
TUN device and its routes disappear with the process, but a fallback edit to
`/etc/resolv.conf` may need to be restored manually if that path was used.

## Network layout

| Item | Value |
|------|-------|
| Adapter IP | `10.1.19.2/24` |
| Gateway | `10.1.19.1` |
| MTU | 1500 (try 1400 in `main.go` if only large transfers hang) |
| Windows adapter | `PCTether` |
| Linux adapter | `tether0` |
| DNS relay | `10.1.19.2:53`, fallback `127.0.0.1:53` (UDP) |
| DNS upstream | `8.8.8.8:53` via DNS-over-TCP through SOCKS5 |
| SOCKS5 proxy | `127.0.0.1:1080` via `adb forward` |
| UDP relay | `127.0.0.1:1081` via `adb forward`, TCP framed datagrams |
| PC link | `127.0.0.1:1082` via `adb forward`, heartbeat every 5 s |
| Phone listeners | all bound to `127.0.0.1`, no auth, loopback only |

## Limitations

- ICMP/ping is not carried.
- UDP is relayed over TCP rather than a full-cone UDP NAT. DNS and QUIC/HTTP3
  generally work; some games, broadcast, LAN discovery or peer-to-peer UDP may
  still fail. The phone relay prefers the local SOCKS5 UDP inbound on
  `127.0.0.1:10808` when the active VPN provides one, otherwise direct UDP.
- IPv4 only on the PC side; no IPv6 default route is installed.
- No proxy authentication; stay on loopback/adb.
- Bytes/headers are passed through unchanged.
- Requires root/Administrator to create the adapter and change routes/DNS.
- The PC never starts/stops the phone app and never changes the phone's VPN.

## Verification status

- Go code builds for Windows amd64 and Linux amd64/arm64; `go vet ./...`
  passes.
- Phase 4 (Windows full tunnel) verified live on Windows 10: adapter/IP/DNS/
  routes/best route, DNS lookups, UDP DNS through the relay, HTTP/HTTPS,
  external IP, taskbar connectivity probe, local endpoint `10.1.19.2` and
  cleanup.
- Phase 5 (CLI + auto-connect) verified live on Windows 10; tray app verified
  live with loading popup, notifications, auto-connect persistence, Exit and
  previous-connection restore.
- Phone app verified live over USB: SOCKS5, UDP relay, PC-link indicator and
  notifications.
- Phase 3 (Linux full tunnel) verified in WSL2 (Alpine Linux 3.20, kernel
  5.10.16.3-microsoft-standard-WSL2) on Windows 10: `test_phase3_linux.sh`
  passed (`tether0`, `10.1.19.2/24`, split routes, DNS relay, `nslookup`,
  HTTPS, external IP, CLI status, cleanup restoring routes/resolv.conf), and
  `apk update` succeeded through the tunnel. WSL2 has no USB passthrough, so
  WSL `adb` was a shim relaying `tcp:1080/1081/1082` to the Windows host
  `adb forward`; bare-metal Linux requires normal USB adb.
- Phase 6 measured on 2026-12-17 (Infinix X6837 LTE, no VPN; 1 MB payload,
  45 s timeout because the 100 MB URL returned 403 and the link was ~0.8 Mbps):
  phone alone 0.13 MB/s, baseline tether 0.09 MB/s, PCTether 0.12 MB/s (peak
  0.17); all in the same narrow range, dominated by the phone link. See
  `bench_results.md` for per-run tables and notes.
