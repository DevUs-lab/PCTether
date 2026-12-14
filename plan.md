# USB Tether (PdaNet-style): Android APK + Windows client + Linux client

## Decisions (do not change)
- Own Android app (design-equivalent replica, NOT wire-compatible with PdaNet).
- USB only. No Bluetooth, no Wi-Fi hotspot, no tablet mode in this version.
- ONE phone app serves both PC operating systems. The phone never needs to know the PC OS.
- ONE PC client codebase in Go (cross-compiled to Windows and Linux). Only the adapter/route/DNS part differs per OS.
- Do NOT write a TCP/IP stack or a kernel driver. Use proven parts:
  Wintun (Windows), /dev/net/tun (Linux), tun2socks engine (Go library, github.com/xjasonlyu/tun2socks).
- Phone app: native Android (Kotlin), no root, plain Java/Kotlin sockets. Sockets follow the phone's active VPN automatically.

## Architecture
[PC apps] -> [TUN adapter 10.1.19.2/24, gw 10.1.19.1] -> [PC client: userspace TCP/IP + DNS relay]
 -> adb forward over USB (tcp:1080) -> [Android app: SOCKS5 server on 127.0.0.1:1080]
 -> phone sockets -> phone default network (mobile data / Wi-Fi / VPN)

PdaNet features to match (from public descriptions): USB tethering, no root, works through phone VPN,
auto-connect when USB is plugged in, usage monitoring, no per-app proxy settings.
Out of scope for now: Bluetooth, Wi-Fi Direct hotspot, "WiFi Share", tablet mode.

## Rules for OpenCode
1. Work on ONE phase at a time. Stop at the end of each phase and print the test output.
2. A phase is finished only when its "Done when" tests pass. Do not start the next phase before that.
3. Never expose the proxy beyond 127.0.0.1 on the phone.
4. The PC client must ALWAYS undo its changes (routes, DNS, adapter) on exit, on Ctrl+C, and on crash.
5. If something is unknown, say so and ask. Do not guess.
6. Never read, change or rewrite user data inside the tunnel (no HTTP header or User-Agent rewriting). Pass bytes through unchanged.
7. Do not copy, bundle or reuse PdaNet's files (pneteth.sys, PdaNetPC.exe, its APK). Everything here is our own code plus Wintun / tun2socks.

---
## Phase 0: Setup
Tools: adb, Go (latest stable), Android Studio or Android SDK + Gradle, JDK 17.
Windows also needs wintun.dll (from wintun.net) next to the exe, and an Administrator shell.
ADB driver / connection check (this is a likely reason the old ADB attempt failed):
- Windows: plug the phone in with USB debugging ON. Device Manager must show "Android ADB Interface" (or similar) without a yellow mark.
  If not, install the phone maker's USB driver or Google USB Driver. Use a data cable, not a charge-only cable.
- Phone: accept the "Allow USB debugging?" RSA prompt. `adb devices` must say `device`, not `unauthorized` or `offline`.
- Linux: if `adb devices` shows `no permissions`, add a udev rule for the phone and add your user to the `plugdev` group.
- If another adb server is already running, use it. Do not kill it silently; tell the user and ask.
Done when: `adb devices` shows the phone as `device`, `go version` works, and a blank Android app builds an APK.

## Phase 1: Android app (SOCKS5 server)
Prompt for OpenCode:
"Create a native Kotlin Android app (minSdk 24). One screen with Start/Stop and a status line.
A foreground service (with notification) runs a SOCKS5 server bound to 127.0.0.1:1080.
Support: no-auth method, CONNECT command, address types IPv4, IPv6 and DOMAIN (resolve the domain on the phone).
One thread (or coroutine) per connection, copy bytes both ways, close both sockets on error, 5-minute idle timeout.
Log every connect with host:port and result. Permissions: INTERNET, FOREGROUND_SERVICE. No root, no VpnService."
Done when (PC, USB connected, app started, `adb forward tcp:1080 tcp:1080`):
- `curl --socks5-hostname 127.0.0.1:1080 https://example.com` returns HTML
- `curl --socks5-hostname 127.0.0.1:1080 https://ifconfig.me` shows the phone's IP
- With a VPN enabled on the phone, the same command shows the VPN's IP

## Phase 2: PC client core (Go, test on Linux first)
Prompt for OpenCode:
"Create a Go module `pctether` with: (a) adb manager: find the device, run `adb forward tcp:1080 tcp:1080`,
remove the forward on exit; (b) tunnel engine using the tun2socks library with proxy socks5://127.0.0.1:1080;
(c) DNS relay: listens on UDP 53 at the adapter's own IP, forwards each query over TCP (DNS-over-TCP) to 8.8.8.8:53
THROUGH the SOCKS5 proxy, and answers the client. Without this, apps get no DNS (UDP is not carried by the proxy).
Separate OS-specific code into netsetup_linux.go and netsetup_windows.go behind ONE Go interface named `Adapter`:
Create(), ConfigureIP(), AddRoutes(), SetDNS(), Cleanup(). The rest of the program must only talk to this interface,
so another driver (for example TAP-Windows) can be added later without touching the tunnel code. Today: WintunAdapter, LinuxTunAdapter."
DNS notes from the PdaNet analysis: DNS is the most fragile part (PdaNet itself prints "DNS not verified. Reboot computer if no Internet").
Real PdaNet advertises 8.8.8.8 and 8.8.4.4 as the adapter's DNS and intercepts those queries. We use our own relay IP instead
(simpler); if binding port 53 on the adapter IP fails, fall back to 127.0.0.1:53 or to the 8.8.8.8/8.8.4.4 interception approach. Cache answers.
Behaviour to copy: IPv4 only (no IPv6 default route, so apps fall back to IPv4); drop UPnP (UDP 1900) and NetBIOS (UDP 137/138) broadcasts
instead of relaying them; MTU 1500 (if big pages hang but small ones load, retry with MTU 1400).
Done when: unit test for the DNS relay passes (answers `example.com` via the proxy).

## Phase 3: Linux networking
- Create TUN device `tether0` (needs root or CAP_NET_ADMIN).
- IP 10.1.19.2/24, MTU 1500.
- Routes: 0.0.0.0/1 and 128.0.0.0/1 via tether0 (do not delete the original default route).
- DNS: point tether0 at the relay (`resolvectl dns tether0 <relay-ip>` and `resolvectl domain tether0 "~."`; fallback: edit resolv.conf and restore it).
- Cleanup removes routes, DNS and the device.
Done when (no proxy settings anywhere):
- `ping` to an IP may not work (ICMP is not carried); that is expected and documented.
- `nslookup example.com`, `curl https://example.com`, a browser and `apt update` all work
- `curl https://ifconfig.me` shows the phone's (or VPN's) IP
- After stopping the client, `ip route` and DNS are exactly as before

## Phase 4: Windows networking
- Create a Wintun adapter named `PCTether`.
- Static IP 10.1.19.2/24, gateway 10.1.19.1, MTU 1500, DNS = relay IP. Interface metric low enough that this adapter wins
  (real PdaNet shows interface metric 25 and route metric 0; check with `route print` / `Get-NetRoute` that ours is the best default route).
  (Wintun is a layer-3 adapter, so no DHCP server is needed. The user-visible result is the same as PdaNet.)
- Default route 0.0.0.0/0 via 10.1.19.1 on this adapter with the lowest metric.
- Cleanup removes routes, DNS and adapter, also after Ctrl+C.
Done when:
- `Get-NetIPConfiguration -InterfaceAlias PCTether` shows the values above
- `nslookup example.com`, `curl.exe -I https://example.com` (no proxy), a browser, and WhatsApp Desktop all work
- THE TASKBAR NETWORK ICON SHOWS "Internet", NOT "No Internet". This is the exact bug of the old app.
  Windows decides this by (1) a DNS lookup of www.msftconnecttest.com and (2) an HTTP GET to
  http://www.msftconnecttest.com/connecttest.txt that must return `Microsoft Connect Test`.
  Test both by hand with nslookup and curl.exe. If either fails, fix it before anything else.
- The same checks the PdaNet report used: `Resolve-DnsName example.com -Type A`, `curl.exe --noproxy "*" -I http://example.com`
  returns 200, and a TCP probe shows local endpoint 10.1.19.2 (proves traffic used our adapter)
- Creating the adapter needs Administrator on every run (PdaNet only needed admin once for its driver). Later, an installed service can fix this.
- After exit, `Get-NetRoute` and DNS are exactly as before

## Phase 5: Usability
- CLI first: `pctether up`, `pctether down`, `pctether status`.
- Auto-connect: when the phone is plugged in and the app is running, start the tunnel; on unplug, clean up.
- Show bytes sent/received (usage monitor) in the CLI and in the phone app.
- Then a small tray/GUI for Windows and Linux (optional, after everything above is stable).
Done when: plug in -> internet works; unplug -> network returns to normal, with no leftovers.

## Phase 6: Speed test (compare with real PdaNet)
Same phone, same place, same time, same VPN setting. Run each test 3 times and write the results in a table:
- `speedtest-cli` (or speedtest.net) download/upload and latency
- Download one large file (100 MB+) with curl and note MB/s; open 5 websites and note load time
Run on: (a) phone alone, (b) real PdaNet, (c) our client. Expected: (c) close to (b); both limited mostly by the phone's connection.
Known design limit: split TCP means two TCP stacks, so a small loss versus the phone alone is normal.
If (c) is clearly slower than (b): check CPU use of pctether, buffer sizes in the SOCKS relay (use 32-64 KB buffers), and the
USB cable/port (use USB 2.0+ direct port, no hub). Fix the cause before adding features.
Done when: results table exists and (c) is within a reasonable range of (b).

## Phase 7: Extras and release
- UDP (QUIC, games): best-effort only, via a later UDP-over-TCP extension (real PdaNet also has no full-cone NAT, no UPnP). Document that browsers fall back to TCP.
- If you later want to turn the PC into a Wi-Fi hotspot (PdaNet's "WiFi Share"), add a second Adapter implementation (TAP-Windows) behind the Adapter interface.
- Phone listener has no authentication in PdaNet; ours stays on 127.0.0.1 only. If it is ever exposed beyond adb, add authentication first.
- Optional "hide tether usage" (TTL change) only if you need it; keep it off by default.
- Sign the APK with your own release key. Build `pctether.exe` (Windows) and `pctether` (Linux) with `GOOS`/`GOARCH`.
- Write a README with the exact test commands.

## Final checklist (run on BOTH Windows and Linux, with the phone VPN off AND on)
| Test | Expected |
|---|---|
| DNS lookup (no proxy) | answer returned |
| HTTPS in browser | page loads |
| External IP check | phone/VPN IP |
| Windows taskbar icon | "Internet" |
| WhatsApp Desktop + another app | both work |
| `curl --noproxy "*" -I http://example.com` (Windows) | HTTP 200 |
| Local endpoint of a TCP probe | 10.1.19.2 |
| Speed vs real PdaNet (Phase 6) | similar |
| Stop client | routes/DNS restored |
| Unplug cable while running | client cleans up, no stuck routes |

## Reference: facts from the PdaNet analysis report (for understanding only, we do not copy PdaNet)
- PdaNet = virtual Ethernet adapter (NDIS 6 driver, 2017) + a PC program with its own DHCP, DNS and TCP/UDP stack + a phone app using ordinary sockets.
  The PC program ends the TCP connection itself and asks the phone to open a matching socket (split TCP). Our design does the same through tun2socks + SOCKS5.
- Its adapter: 10.1.19.2/24, gateway 10.1.19.1, MTU 1500, DNS 8.8.8.8 / 8.8.4.4, default route via 10.1.19.1.
- Why VPN works: the phone app opens normal sockets, so Android routes them through the active VPN. Ours does the same.
- Known PdaNet limits we accept: UDP best-effort, IPv4 only, no encryption of its own, throughput limited by two TCP stacks.
- Known PdaNet problems we avoid: rewrites User-Agent (we never do), unauthenticated listener (we bind 127.0.0.1), debug-signed APK (we sign with our own release key).