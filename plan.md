# PCTether: Android APK + Windows client + Linux client

## Decisions (do not change)
- Original Android app and PC client; no code or files from other tethering apps.
- USB by default; optional Phase 8 Wi-Fi mode uses token-authenticated SOCKS5 on trusted networks only.
  No Bluetooth, no tablet mode in this version.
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

Out of scope for now: Bluetooth, tablet mode, using the phone proxy from other
devices (phones/TVs/etc.), and public/untrusted Wi-Fi.

## Rules
1. A change is finished only when its tests pass.
2. Never expose the proxy unauthenticated on the phone. USB mode binds
   127.0.0.1 only; Wi-Fi mode binds Wi-Fi/hotspot IPv4 addresses only while
   the switch is ON and requires RFC 1929 username/password auth on every
   connection, with a trusted-network warning.
3. The PC client must ALWAYS undo its changes (routes, DNS, adapter) on exit, on Ctrl+C, and on crash.
4. If something is unknown, say so and ask. Do not guess.
5. Never read, change or rewrite user data inside the tunnel (no HTTP header or User-Agent rewriting). Pass bytes through unchanged.
6. Never copy, bundle or reuse another tethering app's files. Everything is our own code plus Wintun / tun2socks.

## Phase 1: Android app (SOCKS5 + UDP relay + PC link)
- Native Kotlin app (minSdk 24). One screen with Start/Stop, status, PC-connection indicator and live counters.
- A foreground service with a notification runs:
  - SOCKS5 server on 127.0.0.1:1080 (no-auth, CONNECT, IPv4/IPv6/DOMAIN, 5-minute idle timeout).
  - UDP relay on 127.0.0.1:1081, framed over TCP. Tries the phone's local SOCKS5 UDP inbound on 127.0.0.1:10808 when an active VPN exposes one, otherwise direct UDP.
  - PC link on `127.0.0.1:1082`: PC sends a heartbeat every 5 seconds; the phone shows "Phone is connected with PC" over USB or "Phone is connected with PC via Wi-Fi" for an authenticated Wi-Fi link, and updates its notification. A 20-second timeout clears it. In Wi-Fi mode, the PC also authenticates the link with the current token on port 1082.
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

## Phase 8: Wi-Fi mode (optional)
- Android:
  - **Wi-Fi mode** switch is OFF by default and resets to OFF when the service stops.
  - OFF behaves exactly like the existing USB app: SOCKS5 on `127.0.0.1:1080` only.
  - ON also listens on the phone's Wi-Fi/hotspot IPv4 address(es) with mandatory
    SOCKS5 username/password auth (RFC 1929), never unauthenticated clients;
    authenticated clients may use CONNECT and RFC 1928 UDP ASSOCIATE.
  - Generate a secure random 4-digit numeric token (PIN) with `SecureRandom`
    (leading zeros preserved); show the 4-digit token, phone IPv4 address(es)
    and port on screen with a **Regenerate token** button.
  - Limit failed logins: 5 failures from an IP block that IP for 60 seconds; log
    failed attempts; never write the token to logs. Because a 4-digit PIN is low
    entropy, require the trusted-network warning and use only trusted networks.
  - Keep the foreground service and persistent notification stating Wi-Fi mode is ON
    (or "Phone is connected with PC via Wi-Fi" while a Wi-Fi PC link is active);
    show an in-app warning `Use only on trusted networks.`
  - Provide an in-app button to open battery optimization settings with a note to
    set PCTether to **Unrestricted**.
- PC (Go):
  - Keep USB as the default; add `pctether up --wifi <phone-ip>[:port] --token <token>`.
  - Use `socks5://pctether:<token>@<phone-ip>:<port>` as the tun2socks proxy.
  - **CRITICAL:** before adding catch-all tunnel routes, add a host route for
    `<phone-ip>` via the original default gateway/interface (Windows and Linux),
    even when the PC default gateway is the phone itself; remove it on exit.
  - Detect a dropped Wi-Fi link: retry for 30 seconds, then clean up all routes,
    DNS and the adapter and exit with a clear message. Never log the token.
  - Switching USB <-> Wi-Fi must leave no leftover routes, DNS or adapter.
- README: document setup, token, trusted-network warning, battery setting,
  AP isolation/client isolation, and that other devices (phones/TVs) are not supported.

### Done when (live tests; mark untested until a Wi-Fi/hotspot phone is available)
1. Wi-Fi OFF: PC connection to `<phone-ip>:1080` is refused.
2. Wi-Fi ON, no token or wrong token: rejected (SOCKS5 auth failure / curl auth error).
3. Correct token: `curl --socks5-hostname pctether:<token>@<phone-ip>:1080 https://ifconfig.me`
   shows the phone/VPN exit IP.
4. Full tunnel: `nslookup example.com`, browser HTTPS with no proxy, WhatsApp Desktop,
   and Windows taskbar shows "Internet".
5. Route check: route to `<phone-ip>` uses the original gateway, not the TUN
   (`route print` on Windows, `ip route get <phone-ip>` on Linux).
6. Repeat tests 3 and 4 with the phone VPN ON and OFF, on both phone hotspot and
   router Wi-Fi.
7. Stop client: routes, DNS and adapter exactly restored; USB -> Wi-Fi -> USB
   leaves no leftovers.
8. Turn PC Wi-Fi off while running: cleanup completes within about 30 seconds.
9. Token is a 4-digit PIN; phone shows "Phone is connected with PC via Wi-Fi" while
   the Wi-Fi PC link is active and "Phone is connected with PC" over USB.

### v0.1.3 live verification status (2026-12-27, Windows 10 + Android, phone hotspot, phone VPN off)
- PASS: 4-digit numeric PIN generated/displayed; leading-zero formatting preserved.
- PASS: no-auth and wrong-PIN rejected on Wi-Fi SOCKS5 (1080) and PC-link (1082);
  correct PIN authenticated SOCKS5 CONNECT and returned HTTP 200.
- PASS: full tunnel DNS, HTTP, HTTPS, NCSI (`Microsoft Connect Test`) and external IP;
  phone `/32` route used the original Wi-Fi adapter, not the TUN.
- PASS: phone badge showed `Phone is connected with PC via Wi-Fi` in Wi-Fi mode and
  `Phone is connected with PC` in USB mode.
- PASS: Wi-Fi mode OFF refused LAN ports 1080/1082 immediately; PC retried for 30s
  and cleaned up routes, DNS and adapter in ~36s; phone badge cleared.
- PASS: clean stop/restart removed adapter/routes/adb forward and restored USB tunnel;
  USB <-> Wi-Fi switching left no leftovers.
- NOT RUN live: Linux Wi-Fi tunnel, phone VPN ON with Wi-Fi mode, router Wi-Fi with
  AP/client isolation, and GUI browser/WhatsApp (HTTP/HTTPS covered with curl).
- Phase 4 item 8 was tested by turning Wi-Fi mode OFF on the phone (proxy/link loss)
  rather than disabling the PC's Wi-Fi adapter; cleanup messaging/path is identical.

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
| Phone screen during tunnel | "Phone is connected with PC" (USB) or "Phone is connected with PC via Wi-Fi" (Wi-Fi mode) |
| Stop client | routes/DNS/adapter restored, phone indicator clears |
| Unplug cable while running | client cleans up, no stuck routes |
