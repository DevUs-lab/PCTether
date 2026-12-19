# PCTether: Android APK + Windows client + Linux client

## Decisions (do not change)
- Original Android app and PC client; no code or files from other tethering apps.
- USB only. No Bluetooth, no Wi-Fi hotspot, no tablet mode in this version.
- ONE phone app serves both PC operating systems. The phone never needs to know the PC OS.
- ONE PC client codebase in Go (cross-compiled to Windows and Linux). Only the adapter/route/DNS/tray part differs per OS.
- Do NOT write a TCP/IP stack or a kernel driver. Use proven parts:
  Wintun (Windows), /dev/net/tun (Linux), tun2socks engine (Go library, github.com/xjasonlyu/tun2socks).
- Phone app: native Android (Kotlin), no root, plain Java/Kotlin sockets. Sockets follow the phone's active VPN automatically.
- The phone app is always started and stopped manually on the phone; the PC app never automates the phone UI.
- The phone's active VPN is never changed or disconnected.

## Architecture
```
[PC apps]
  -> TUN adapter 10.1.19.2/24 (gw 10.1.19.1, MTU 1500)
  -> pctether (tun2socks + DNS relay + UDP-over-TCP relay)
  -> adb forward tcp:1080 -> 127.0.0.1:1080  SOCKS5 TCP
     adb forward tcp:1081 -> 127.0.0.1:1081  UDP relay over TCP
     adb forward tcp:1082 -> 127.0.0.1:1082  PC-link heartbeat
  -> PCTether Android app
  -> phone sockets -> phone default network (mobile data / active VPN)
```

Product features: USB tethering, no root, works through the phone VPN,
auto-connect when the phone is plugged in, usage monitoring, tray app on
Windows, no per-app proxy settings.

Out of scope for now: Bluetooth, Wi-Fi Direct hotspot, tablet mode.

## Rules
1. A change is finished only when its tests pass.
2. Never expose the proxy beyond 127.0.0.1 on the phone.
3. The PC client must ALWAYS undo its changes (routes, DNS, adapter) on exit, on Ctrl+C, and on crash.
4. If something is unknown, say so and ask. Do not guess.
5. Never read, change or rewrite user data inside the tunnel (no HTTP header or User-Agent rewriting). Pass bytes through unchanged.
6. Never copy, bundle or reuse another tethering app's files. Everything is our own code plus Wintun / tun2socks.

## Phase 1: Android app (SOCKS5 + UDP relay + PC link)
- Native Kotlin app (minSdk 24). One screen with Start/Stop, status, PC-connection indicator and live counters.
- A foreground service with a notification runs:
  - SOCKS5 server on 127.0.0.1:1080 (no-auth, CONNECT, IPv4/IPv6/DOMAIN, 5-minute idle timeout).
  - UDP relay on 127.0.0.1:1081, framed over TCP. Tries the phone's local SOCKS5 UDP inbound on 127.0.0.1:10808 when an active VPN exposes one, otherwise direct UDP.
  - PC link on 127.0.0.1:1082: PC sends a heartbeat every 5 seconds; the phone shows "Phone is connected with PC" and updates its notification. A 20-second timeout clears it.
- Permissions: INTERNET, FOREGROUND_SERVICE (plus notifications on Android 13+). No root, no VpnService.
- Done when: SOCKS5 TCP, UDP DNS through the relay, and the phone PC indicator all work over USB.

## Phase 2: PC client core (Go)
- Adapter interface behind OS-specific implementations: WintunAdapter (Windows) and LinuxTunAdapter (Linux).
- adb manager: find the device, forward tcp:1080/1081/1082, remove forwards on exit.
- tun2socks engine using the `pctether://` proxy: TCP delegates to SOCKS5 127.0.0.1:1080; UDP opens a framed TCP stream to 127.0.0.1:1081.
- DNS relay: listens on UDP 10.1.19.2:53 (fallback 127.0.0.1:53), forwards DNS-over-TCP to 8.8.8.8:53 through SOCKS5, caches replies for 60 seconds, returns SERVFAIL on failure.
- PC link heartbeat to 127.0.0.1:1082 while the tunnel is up.
- Done when: unit test for the DNS relay passes and live TCP/UDP tests work through the proxy.

## Phase 3: Linux networking
- Create TUN device `tether0` (needs root or CAP_NET_ADMIN), IP 10.1.19.2/24, MTU 1500.
- Routes: 0.0.0.0/1 and 128.0.0.0/1 via tether0 (do not delete the original default route).
- DNS: point tether0 at the relay via resolvectl; fallback: edit resolv.conf and restore original bytes.
- Cleanup removes routes, DNS and the device.
- Done when: DNS, HTTPS, external IP, UDP DNS and cleanup all pass on Linux (including Kali).

## Phase 4: Windows networking
- Create a Wintun adapter named `PCTether`, static IP 10.1.19.2/24, gateway 10.1.19.1, MTU 1500, interface metric 1.
- Install default route 0.0.0.0/0 via 10.1.19.1 with a low metric plus split defaults 0.0.0.0/1 and 128.0.0.0/1.
- Set DNS to the relay IP 10.1.19.2.
- Cleanup removes routes, DNS and adapter, also after Ctrl+C.
- Done when: `Get-NetIPConfiguration -InterfaceAlias PCTether`, DNS, HTTP/HTTPS and the Windows connectivity probe
  (`www.msftconnecttest.com` -> `Microsoft Connect Test`) all work, and cleanup restores the previous state.

## Phase 5: Usability
- CLI: `pctether up`, `pctether down`, `pctether status`, `pctether auto`.
- Windows tray app: click to connect, right-click menu (Connect/Disconnect, Auto-connect, Open log, Exit),
  loading feedback while connecting, notifications for connected/disconnected/errors, persisted auto-connect setting.
- Windows installer: one-click wizard, bundled adb, Wintun, shortcuts, optional sign-in start, optional APK copy.
- If another tethering app shares the 10.1.19.2/24 subnet, pause it while PCTether is active and restore it on disconnect/unplug/exit.
- Done when: plug in -> internet works; unplug -> network returns to normal with no leftovers.

## Phase 6: Speed benchmark
- Compare phone alone, a baseline tether, and PCTether with the same phone, place, time and VPN setting.
- Write results in `pctether/bench_results.md`.

## Phase 7: Release
- Sign the APK with the project release key. Build Windows amd64 and Linux amd64/arm64.
- Package the Windows installer, portable zip, Linux tarballs, install.sh, APK and SHA256SUMS.txt.
- Write README with test commands and troubleshooting.

## Final checklist (Windows and Linux, with phone VPN off and on)
| Test | Expected |
|---|---|
| DNS lookup (no proxy) | answer returned |
| HTTPS in browser | page loads |
| External IP check | phone/VPN IP |
| Windows taskbar icon | "Internet" |
| `curl --noproxy "*" -I http://example.com` | HTTP 200 |
| Local endpoint of a TCP probe | 10.1.19.2 |
| UDP DNS `8.8.8.8:53` | answer returned |
| Phone screen during tunnel | "Phone is connected with PC" |
| Stop client | routes/DNS/adapter restored, phone indicator clears |
| Unplug cable while running | client cleans up, no stuck routes |
