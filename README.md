# PCTether - USB Tether for Windows and Linux

Route your PC's internet through your Android phone's mobile data over a USB
cable, or optionally over Wi-Fi/hotspot with token authentication. USB mode
needs no root on the phone, no Wi-Fi hotspot, and no per-app proxy settings,
and it keeps working while a VPN is active on the phone because the phone app
uses ordinary sockets. Wi-Fi mode is off by default and requires a random
token shown in the phone app; use it only on trusted networks.

PCTether has two parts:

- **PCTether for Android** - foreground service with a local SOCKS5 server,
  a UDP relay, and a PC-connection indicator on the phone screen.
- **PCTether for PC** - one Go codebase for Windows and Linux. Windows includes
  a tray app and a one-click installer; Linux uses the same tunnel engine from
  the command line.

PCTether is original work. It does not use, copy or bundle files or code from
other tethering apps. The only third-party components are Wintun (Windows
virtual adapter) and the tun2socks Go library.

## Quick start

Download the files from the **Releases page**:
<https://github.com/DevUs-lab/PCTether/releases/latest>.

**You need both files:** the Android app for your phone and the PC app for your
computer.

### Windows in 4 steps

1. **Phone:** install `PCTether-v0.1.3-android.apk`, open **PCTether**, allow
   notifications, and tap **Start**.
2. **PC:** run `PCTetherSetup-v0.1.3.exe` and click **Next** / **Install** /
   **Finish**.
3. **Cable:** connect the phone with a USB data cable. On the phone, turn on
   **Developer options -> USB debugging** and tap **Allow** when asked.
4. **Connect:** click the PCTether icon near the clock. A small progress window
   appears, then a **Connected** notification. The phone screen shows
   **`Phone is connected with PC`**.

Click the tray icon again to disconnect. Right-click it for Auto-connect,
status, Open log and Exit.

### Linux in 3 steps

```bash
curl -fsSL https://github.com/DevUs-lab/PCTether/releases/latest/download/install.sh | sudo sh
sudo pctether up
sudo pctether down   # stop when finished
```

Start the phone app first, connect the USB cable, and enable USB debugging.

If the PC says the phone is not connected, see
[Common problems and fixes](#common-problems-and-fixes).

## What's new in v0.1.3

- **Optional Wi-Fi mode** - off by default. On the phone, turn **Wi-Fi mode**
  ON to show the phone's Wi-Fi/hotspot IPv4 address(es), port `1080`, and a
  random 4-digit token (for example `4827`). On the PC run
  `pctether up --wifi <phone-ip> --token <token>`, or configure the phone IP
  and token from the Windows tray app. Use only on trusted networks.
- **Authenticated by default** - every Wi-Fi SOCKS5 connection requires
  `pctether` + the current token (RFC 1929), including UDP ASSOCIATE. Failed
  logins are rate-limited per source IP. The Wi-Fi PC-link heartbeat on port
  `1082` also requires the token; the token is never written to logs or
  `pctether status`. A 4-digit PIN has low entropy (10,000 possible values), so
  use Wi-Fi mode only on trusted networks.
- **Safe routing and cleanup** - the PC keeps the phone IP on the original
  gateway/interface with a `/32` host route, routes DNS through the
  authenticated SOCKS5 listener, and cleans up routes, DNS and the adapter
  after 30 seconds without the phone link. Wi-Fi mode always resets to OFF
  and clears the token when the phone service stops.
- **Windows tray support** - right-click the tray icon for **Wi-Fi mode**,
  **Set Phone IP & Token...**, and persistent settings; connect over Wi-Fi
  without a USB cable.
- **Phone UI** - Wi-Fi switch, current 4-digit token, **Regenerate token**,
  local addresses, trusted-network warning, a battery-optimization shortcut,
  and a **`Phone is connected with PC via Wi-Fi`** indicator while the PC is
  linked over Wi-Fi.

## What's new in v0.1.2

- **Connection health checks** - the PC now checks the `adb` forwards and the
  phone proxy while connected. If a forward disappears after a brief USB/adb
  blip, it is recreated automatically. If the phone app stops, the tray
  switches to **Connection lost** / **Disconnected** within a few seconds
  instead of staying **Connected**. Clicking the tray icon while a previous
  connection is restoring cancels that restore and reconnects immediately.
  Heavy phone traffic no longer causes false disconnects: the phone relay
  uses a dedicated thread pool and busy timeout replies are retried for about
  18 seconds.
- **Windows tray app** - click the tray icon to connect or disconnect, right
  click for the menu, and let Auto-connect watch for the phone over USB.
- **Connecting feedback and notifications** - a small progress window appears
  while connecting; the tray notifies you when connected, disconnected, or if
  something needs attention.
- **Windows one-click installer** - `PCTetherSetup-v0.1.2.exe` includes the
  tray app, Wintun, `adb`, shortcuts, optional sign-in start and an optional
  copy of the Android APK.
- **UDP / QUIC support** - UDP datagrams travel over a dedicated TCP relay
  through `adb`, so DNS, QUIC/HTTP3 and UDP apps can work through the phone.
- **Phone connection indicator** - the phone app shows
  `Phone is connected with PC` while the PC tunnel is active.
- **Help & About on PC and phone** - both sides show the version, quick
  connection steps and clickable links for the developer website, email and
  GitHub. On Windows, right-click the tray icon and choose **Help / About**;
  on the phone, they appear on the main screen.
- **Linux update** - the Linux amd64/arm64 client includes the same UDP relay
  and PC-link support, with an updated installer and test script.

## Download

Get everything from the **Releases page**:
<https://github.com/DevUs-lab/PCTether/releases/latest>

| Device | Download this file |
|--------|--------------------|
| Windows PC (64-bit) - recommended | `PCTetherSetup-v0.1.3.exe` |
| Windows PC (64-bit) - portable | `PCTether-v0.1.3-windows-x64.zip` |
| Android phone | `PCTether-v0.1.3-android.apk` |
| Linux PC (x86_64) | `pctether-linux-amd64.tar.gz` |
| Linux PC (aarch64) | `pctether-linux-arm64.tar.gz` |
| Linux one-line installer | `install.sh` |
| Checksums | `SHA256SUMS.txt` |

**Verify downloads (optional):** on Linux run
`sha256sum -c --ignore-missing SHA256SUMS.txt`. On Windows PowerShell run
`Get-FileHash .\PCTetherSetup-v0.1.3.exe -Algorithm SHA256` and compare the
result with `SHA256SUMS.txt`. The Android APK is signed with certificate
SHA-256 fingerprint
`85:4D:BA:4F:29:C9:E6:0D:67:EB:F1:55:6C:F4:EE:A3:AF:E9:18:95:45:9B:A4:7C:98:E2:36:AB:D4:9C:FA:05`.

## 1. Phone (Android)

1. On the phone: **Settings -> About phone -> tap Build number 7 times**, then
   **Developer options -> enable USB debugging**.
2. Connect the phone with a **data cable** (not a charge-only cable).
3. On the PC run `adb devices`. If the phone shows `unauthorized`, accept the
   **Allow USB debugging?** prompt on the phone. The list must say `device`.
4. Install the APK over USB:
   ```powershell
   adb install -r PCTether-v0.1.3-android.apk
   ```
   Or copy `PCTether-v0.1.3-android.apk` to the phone and tap it (allow
   "Install unknown apps"), or use the optional APK copy installed with the
   Windows installer.
5. Open **PCTether**, allow notifications when asked, and tap **Start**.
   The screen shows `Status: running`.
6. When the PC tunnel is running, the phone screen shows
   **`Phone is connected with PC`** (USB) or
   **`Phone is connected with PC via Wi-Fi`** (Wi-Fi mode) in green. It returns
   to `Not connected to PC` when the PC disconnects or the cable is unplugged.

Leave the phone's VPN exactly as it is. PCTether works through the active VPN
and never changes or disconnects it. The phone app is started and stopped
manually on the phone; the PC app does not automate the phone UI.

> The internal Android package id is still `com.linkbridge.tether`, so this
> installs as an update of an earlier LinkBridge build instead of a second app.

## 2. Windows PC

### Option A - one-click installer (recommended)

1. Download `PCTetherSetup-v0.1.3.exe` and run it.
2. Click **Next** / **Install** / **Finish**. Administrator approval is
   requested when the installer starts.
3. The installer places PCTether in `Program Files\PCTether` and bundles:
   - `pctether.exe` and `wintun.dll`
   - `adb.exe`, `AdbWinApi.dll`, `AdbWinUsbApi.dll`
   - `Start-PCTether.ps1`, `Stop-PCTether.ps1`, `README-WINDOWS.txt`
   - optional copy of `PCTether-v0.1.3-android.apk`
4. Choose the optional tasks during setup:
   - create a Desktop shortcut (default on)
   - start PCTether automatically when you sign in (optional)
   - copy the Android APK to the install folder (default on)
5. Shortcuts launch `pctether.exe tray`. The tray app requests Administrator
   rights when needed and hides its console window.

Using the tray app:

| Action | Result |
|--------|--------|
| Left-click the tray icon | Connect; click again to disconnect |
| Right-click the tray icon | Connect/Disconnect, Auto-connect, status, Open log, Exit |
| Auto-connect | Watches for the phone over USB and connects automatically |
| While connecting | A small progress window shows the current step |
| Connected | Notification: `Connected - internet tunnel is up.` |
| Disconnected | Notification confirms the network is restored |
| Error | Notification explains what to fix (phone, cable, phone app) |

If another USB-tethering app that shares the `10.1.19.2/24` subnet is already
active, the tray app pauses it while PCTether is connected and restores it
when you disconnect, unplug, or exit. The tray menu also has **Exit**, which
stops the tunnel and restores the previous connection before quitting.

### Option B - portable zip or command line

`PCTether-v0.1.3-windows-x64.zip` contains `pctether.exe`, `wintun.dll`,
`adb.exe`, the two `AdbWin*.dll` files, `README-WINDOWS.txt`,
`Start-PCTether.ps1` and `Stop-PCTether.ps1`. Keep the files together in one
folder.

- Double-click `pctether.exe` (or run `pctether.exe tray`) to start the tray
  app. It self-elevates.
- Or use the classic command line in an **Administrator PowerShell**:

```powershell
.\pctether.exe up
# check: curl.exe --noproxy "*" -I https://example.com
# stop from another Administrator PowerShell:
.\pctether.exe down
```

Other commands:

```powershell
.\pctether.exe status    # show tunnel status and usage counters
.\pctether.exe auto      # console auto-connect watcher
.\pctether.exe version   # print version
```

## 3. Linux PC

Check your CPU with `uname -m`: `x86_64` uses `amd64` and `aarch64` uses
`arm64`. The virtual adapter and routing need root (or `CAP_NET_ADMIN`).

### Option A - one-line installer

```bash
curl -fsSL https://github.com/DevUs-lab/PCTether/releases/latest/download/install.sh | less
curl -fsSL https://github.com/DevUs-lab/PCTether/releases/latest/download/install.sh | sudo sh
```

The installer detects the CPU, downloads the matching archive, verifies it
against `SHA256SUMS.txt`, installs `/usr/local/bin/pctether`, installs the
desktop menu entry and icons, and prints the `adb` package command for your
distro if `adb` is missing. It never installs `adb` automatically.

### Option B - manual install

```bash
# amd64 example; use arm64 on aarch64 machines
curl -fsSLO https://github.com/DevUs-lab/PCTether/releases/latest/download/pctether-linux-amd64.tar.gz
curl -fsSLO https://github.com/DevUs-lab/PCTether/releases/latest/download/SHA256SUMS.txt
sha256sum -c --ignore-missing SHA256SUMS.txt
tar -xzf pctether-linux-amd64.tar.gz
sudo install -m 755 pctether /usr/local/bin/pctether
```

### Run on Linux

```bash
# Start PCTether on the phone first (Status: running)
sudo pctether up
# check: curl --noproxy "*" -I https://example.com
# open another terminal to watch status:
pctether status
# stop cleanly:
sudo pctether down
```

`sudo pctether auto` watches for the phone and connects/disconnects
automatically. Run `status` and `down` with `sudo` too, because the state file
is created by the root-owned tunnel process. `pctether tray` is Windows-only.

Optional desktop menu entry (the one-line installer does this for you):

```bash
mkdir -p ~/.local/share/icons/hicolor ~/.local/share/applications
cp -r pctether-icons/linux/icons/hicolor/* ~/.local/share/icons/hicolor/
cp pctether-icons/linux/pctether.desktop ~/.local/share/applications/
```

## Wi-Fi mode (optional)

USB mode is the default and still uses `127.0.0.1` only. Wi-Fi mode lets the
PC reach the phone over Wi-Fi or a phone hotspot instead of a USB cable. It is
off by default and resets to off whenever the phone service stops.

> **Warning: use only on trusted networks.** The 4-digit token is shown on the
> phone screen and is sent as the SOCKS5 password. Wi-Fi mode requires SOCKS5
> username/password authentication on every connection and never accepts
> unauthenticated clients, but SOCKS5 authentication is not encrypted and a
> 4-digit PIN has low entropy (10,000 possible values). Do not use it on public,
> shared or untrusted Wi-Fi.

### Setup

1. Connect the phone to Wi-Fi, or enable the phone's Wi-Fi hotspot.
2. Open **PCTether** on the phone and tap **Start** so the service is running.
3. Turn **Wi-Fi mode** ON in the app. The screen shows every Wi-Fi/hotspot
   IPv4 address with port `1080`, the current random 4-digit token, and the PC
   command to copy.
4. On the PC, run the client as Administrator (Windows) or root (Linux):
   ```powershell
   # default port 1080
   .\pctether.exe up --wifi 192.168.43.1 --token <token>

   # explicit phone IP and port
   .\pctether.exe up --wifi 192.168.43.1:1080 --token <token>
   ```
   On Linux use `sudo pctether up --wifi 192.168.43.1 --token <token>`.
   Without `--wifi`, `pctether up` is unchanged USB mode.
5. Stop with `pctether down` (or Ctrl+C). The PC removes its adapter, DNS and
   routes, including the phone host route. Turning the phone service off also
   resets **Wi-Fi mode** to OFF and clears the token.

### Token and security

- The token is a random 4-digit PIN generated with Android's `SecureRandom`
  (leading zeros are preserved). Tap **Regenerate token** to replace it;
  already-open authenticated connections stay open, while new connections must
  use the new token. This also applies to the Wi-Fi PC-link heartbeat on port
  `1082`.
- Username is always `pctether`; password is the token.
- Each source IP gets 5 failed login attempts before being blocked for 60
  seconds. Failed attempts are logged on the phone without the token. Because a
  4-digit PIN is short, use Wi-Fi mode only on trusted networks.
- The PC logs and its status output never print the token.
- Keep the phone screen private while Wi-Fi mode is ON, and regenerate the
  token if it was visible to someone else.

### Phone battery setting

Android battery optimization can stop or delay the service in the background.
Tap **Open battery optimization settings** in the app and set **PCTether** to
**Unrestricted** (or **Don't optimize**). Keep the ongoing notification
visible; it says **Wi-Fi mode is ON** while the mode is enabled.

### Network requirements

- The PC and phone must be on the same reachable Wi-Fi/hotspot network.
- **AP isolation / client isolation** blocks traffic between clients on many
  guest Wi-Fi networks and some hotspots. If the PC cannot reach the phone's
  Wi-Fi IPv4 address, disable **AP isolation** / **Client isolation** in the
  router or phone hotspot settings, or use another trusted network.
- The PC adds a `/32` host route for the phone IP via its original default
  gateway/interface before installing tunnel routes, so the proxy connection
  itself does not enter the tunnel. This also works when the phone is the PC's
  default gateway (hotspot mode).
- If the PC's Wi-Fi link to the phone drops, the client retries for 30 seconds,
  then removes routes, DNS and the adapter and exits with an error.
- **Other devices such as phones, smart TVs or tablets are not supported.**
  Wi-Fi mode is not general internet sharing or a proxy for your LAN; only run
  the PCTether PC client with the token. Do not configure other devices to use
  the phone's SOCKS5 listener.

### Wi-Fi mode troubleshooting

| Problem / message | What to do |
|-------------------|------------|
| `Wi-Fi mode is OFF` / `connection refused` to `<phone-ip>:1080` | Turn **Wi-Fi mode** ON in the phone app. The listener exists only on the phone's Wi-Fi/hotspot IPv4 addresses while the switch is ON. |
| `SOCKS5 authentication failed - check --token` | Copy the current token from the phone screen, or tap **Regenerate token** and use the new one. |
| `no original IPv4 default route found` | Connect the PC to the phone's Wi-Fi/hotspot network first and confirm the PC has an IPv4 default route, then start `pctether up --wifi ...`. |
| Phone shows no Wi-Fi/hotspot IPv4 address | Connect the phone to Wi-Fi or turn on its hotspot, wait a few seconds, then reopen the Wi-Fi mode details in the app. |
| `Wi-Fi link to phone was lost for 30 seconds` | The PC could not reach the authenticated proxy for 30 seconds and cleaned up. Restore Wi-Fi/hotspot connectivity and start the client again. |
| Login blocked for 60 seconds | Wait 60 seconds after 5 failed attempts from that PC IP, then use the current token. |

## Common problems and fixes

| Problem / message | What to do |
|-------------------|------------|
| `adb devices` shows nothing | Use a data cable, enable USB debugging, accept the RSA prompt, or install the phone maker's USB driver / Google USB Driver. On Linux add a udev rule and add your user to `plugdev`. |
| `adb devices` shows `unauthorized` or `offline` | Tap **Revoke USB debugging authorizations** on the phone, reconnect, and accept the new prompt. Then run `adb kill-server` followed by `adb devices`. |
| `No ADB device found` / `pctether` exits at start | Start the **PCTether** phone app and make sure `adb devices` says `device`. |
| `phone SOCKS5 proxy unreachable` | Open **PCTether** on the phone and tap **Start**. Check `adb forward tcp:1080 tcp:1080` and test with `curl.exe --socks5-hostname 127.0.0.1:1080 https://example.com`. |
| Windows tray says phone not connected | Reconnect the USB cable, unlock the phone, accept **Allow USB debugging**, and make sure the PCTether phone app is started. |
| Windows: `Administrator` / `wintun.dll` error | Use the installer, or run PowerShell **as Administrator** and put `wintun.dll` next to `pctether.exe` (download from <https://wintun.net>). |
| Windows: `IP 10.1.19.2 is already assigned` | Close the other tethering app or disable its adapter in `ncpa.cpl`, then click Connect again in the tray. |
| Browsers say "No Internet" / DNS fails | Keep the tunnel running, then test `nslookup example.com` and `curl.exe --noproxy "*" -I http://example.com`. Check `pctether status`. For the taskbar icon test `curl.exe --noproxy "*" http://www.msftconnecttest.com/connecttest.txt` (must return `Microsoft Connect Test`). |
| `ping` fails | Expected: ICMP is not carried through SOCKS5. Test with `curl` or a browser instead. |
| UDP test | `nslookup example.com 8.8.8.8` (Windows/Linux) or `dig @8.8.8.8 example.com`. DNS/QUIC UDP is relayed over TCP; some UDP apps or games may still not work. |
| Linux: `operation not permitted` or `/dev/net/tun` missing | Run with `sudo` (or `CAP_NET_ADMIN`). Load the TUN module if needed: `sudo modprobe tun`. |
| Linux DNS not restored after a hard kill | Use `sudo pctether down` or Ctrl+C for normal cleanup. If the fallback `/etc/resolv.conf` path was used and the process was killed with `SIGKILL`, restore `/etc/resolv.conf` manually or reboot. |
| Computer loses power / cable unplugged mid-tunnel | Reconnect the phone and use the tray app (or `pctether auto`, or `pctether up` again). The OS removes the virtual adapter on process exit; check `pctether status` and `Get-NetRoute`/`ip route`. |
| App install fails with signature error | Uninstall the old copy first: `adb uninstall com.linkbridge.tether`, then install the new APK. |
| Speed is slow | Check phone signal, use a direct USB data port (no hub), close other heavy apps on the phone, and run `bench_phase6.ps1`. |
| Phone VPN is on | PCTether works through the phone's active VPN automatically and never disconnects it. Verify the exit IP with `curl --socks5-hostname 127.0.0.1:1080 https://ifconfig.me` (should match the VPN IP). |
| Phone still says `Not connected to PC` | Start the tunnel from the PC tray (or `pctether up`), keep the USB cable connected, and check `adb forward --list` includes `tcp:1082`. |
| Phone app stopped while connected | Within a few seconds the PC tray changes to `Connection lost` (or restores your previous connection) and shows a notification. Start **PCTether** on the phone again, then click the tray icon to reconnect. |
| Still stuck | Collect `pctether status`, the phone app screen/status, `adb devices`, and the console output; run `pctether\test_phase4_windows.ps1` (Windows) or `sudo bash test_phase3_linux.sh` (Linux), then open an issue at <https://github.com/DevUs-lab/PCTether/issues>. |

## How it works

```
[PC apps]
  -> TUN adapter 10.1.19.2/24 (gw 10.1.19.1, MTU 1500)
  -> pctether (tun2socks + DNS relay + UDP-over-TCP relay)
  -> adb forward tcp:1080 -> 127.0.0.1:1080  SOCKS5 TCP
     adb forward tcp:1081 -> 127.0.0.1:1081  UDP relay over TCP
     adb forward tcp:1082 -> 127.0.0.1:1082  PC heartbeat for phone UI
  -> PCTether Android app
  -> phone sockets / active VPN
```

- **Phone app** (Kotlin, minSdk 24, no root, no VpnService): a foreground
  service bound to `127.0.0.1` only in USB mode. Optional Wi-Fi mode adds
  token-authenticated SOCKS5 listeners on the phone's Wi-Fi/hotspot IPv4
  addresses; see [Wi-Fi mode](#wi-fi-mode-optional).
  - SOCKS5 server on `127.0.0.1:1080` with no-auth CONNECT for IPv4, IPv6 and
    DOMAIN targets; 5-minute idle timeout; live byte/connection counters.
  - UDP relay on `127.0.0.1:1081`, framed over TCP with a small handshake
    (`version=1`, address type, target address, port) followed by
    length-prefixed datagrams. It first tries the phone's local SOCKS5 UDP
    inbound on `127.0.0.1:10808` when a VPN app provides one, and otherwise
    uses a direct `DatagramSocket`. This keeps UDP working through the phone's
    VPN where supported.
  - PC link on `127.0.0.1:1082`: the PC sends a heartbeat every 5 seconds; the
    phone marks itself connected and shows `Phone is connected with PC` over
    USB, or `Phone is connected with PC via Wi-Fi` when the authenticated Wi-Fi
    link is active (and updates its notification). A 20-second timeout clears
    the indicator if the PC stops or the cable/network link is lost. In Wi-Fi
    mode the PC sends the current token before heartbeats and the listener
    rejects unauthenticated clients.
  - Never starts itself from the PC; the user taps **Start** / **Stop** on the
    phone.
- **PC client** (`pctether`, Go): one codebase for Windows and Linux. An
  `Adapter` interface has two implementations: `WintunAdapter` (Windows
  adapter `PCTether`) and `LinuxTunAdapter` (Linux TUN `tether0`). tun2socks
  turns TCP/IP packets into proxy connections. A DNS relay listens on UDP
  `10.1.19.2:53` (fallback `127.0.0.1:53`) and forwards each query over
  DNS-over-TCP through SOCKS5 to `8.8.8.8:53`, caching answers for 60 seconds
  and returning SERVFAIL on upstream errors. Bytes and headers are never
  rewritten. While the tunnel is up, a watchdog checks `adb devices`,
  recreates any missing `tcp:1080`/`tcp:1081`/`tcp:1082` forwards, and tests
  the phone SOCKS5 proxy with a no-auth greeting; a dead proxy stops the
  tunnel cleanly so the tray shows the real connection state, while slow
  replies are retried for about 18 seconds to tolerate a busy phone.

## CLI reference

| Command | What it does |
|---------|--------------|
| `pctether tray` | Windows tray app: click to connect, auto-connect watcher, notifications (default when `pctether.exe` is double-clicked). |
| `pctether up` | Starts the tunnel over USB and blocks until Ctrl+C, SIGTERM, `down`, or phone unplug. Prints usage stats every 10 seconds. |
| `pctether up --wifi <phone-ip>[:port] --token <token>` | Starts the tunnel over Wi-Fi/hotspot with mandatory authenticated SOCKS5 (`socks5://pctether:<token>@<phone-ip>:<port>`); default port 1080. |
| `pctether down` | Asks a running tunnel process to stop cleanly and waits for cleanup. |
| `pctether status` | Shows state, PID, device, adapter, proxy, DNS, upload/download totals, active connections and DNS query/cache-hit counters. |
| `pctether auto` | Console watcher for the phone. Starts when a device is available and the phone app answers; cleans up and waits when unplugged; retries if the phone app is not started yet. |
| `pctether version` | Prints the client version. |
| `pctether help` | Prints usage. |

Notes:

- `down` and `status` talk to the running instance through a loopback-only
  control listener (random token stored in the user's temp directory:
  `pctether.state`). On Linux run them with `sudo` too, because the state file
  is created by the root-owned tunnel process.
- The tunnel process refuses to start twice and removes its state file on exit.
- Phone unplug is detected by polling `adb devices`; all routes, DNS changes
  and the adapter are removed before the process exits.
- The Windows tray app stores `auto_connect` in
  `%APPDATA%\PCTether\settings.json` and logs to
  `%LOCALAPPDATA%\PCTether\tray.log` and `tunnel.log`.

## Network layout

| Item | Value |
|------|-------|
| Adapter IP | `10.1.19.2/24` |
| Gateway | `10.1.19.1` |
| MTU | 1500 |
| Windows adapter | `PCTether` (Wintun, interface metric 1, default route metric 1) |
| Linux adapter | `tether0` (TUN) |
| Windows routes | `0.0.0.0/0` via 10.1.19.1 metric 1, plus split defaults `0.0.0.0/1` and `128.0.0.0/1` |
| Linux routes | `0.0.0.0/1` and `128.0.0.0/1` dev `tether0` (existing default route is left untouched) |
| DNS relay | UDP `10.1.19.2:53`, fallback `127.0.0.1:53` |
| DNS upstream | `8.8.8.8:53` over TCP through SOCKS5 `127.0.0.1:1080` |
| Phone TCP proxy | `127.0.0.1:1080` (`adb forward tcp:1080`) |
| Phone UDP relay | `127.0.0.1:1081` over TCP (`adb forward tcp:1081`) |
| Phone PC link | `127.0.0.1:1082` (`adb forward tcp:1082`) |
| Phone local UDP via VPN | `127.0.0.1:10808` SOCKS5 UDP ASSOCIATE when present, else direct UDP |
| Phone Wi-Fi mode (optional) | TCP SOCKS5 on each Wi-Fi/hotspot IPv4 `:1080`, RFC 1929 auth (`pctether` / random 4-digit PIN), RFC 1928 UDP ASSOCIATE on the same authenticated listener; token-authenticated PC-link heartbeat on each Wi-Fi/hotspot IPv4 `:1082`; phone shows `Phone is connected with PC via Wi-Fi` |
| PC Wi-Fi mode proxy | `socks5://pctether:<token>@<phone-ip>:<port>` (hidden in logs/status) |
| PC Wi-Fi host route | `<phone-ip>/32` via the original IPv4 default gateway/interface, removed on cleanup |

## Testing

### Phase 1 - phone app

With the app started and the phone connected over USB:

```powershell
adb forward tcp:1080 tcp:1080
curl.exe -s --socks5-hostname 127.0.0.1:1080 https://example.com
curl.exe -s --socks5-hostname 127.0.0.1:1080 https://ifconfig.me
```

Expected: the first command returns the example.com HTML page; the second
shows the phone's public IP (or the VPN's exit IP while a VPN is active on the
phone). Check the app screen for live counters and:

```powershell
adb logcat -s Socks5Service
```

### Phase 2 - DNS relay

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

The script checks the `tether0` device, IP `10.1.19.2/24`, split-default
routes, `pctether status`, DNS, HTTPS, UDP DNS through `8.8.8.8`, external IP
and the PC-link forward, then stops the tunnel and verifies that the device,
routes, original default route and DNS settings were restored.

In WSL2 the phone USB is owned by Windows, so point a WSL `adb` shim at a
host-side relay to Windows `adb forward tcp:1080/1081/1082` and run the same
script as root.

### Phase 4 - Windows full tunnel (Administrator PowerShell)

Start the tunnel in one Administrator window:

```powershell
.\pctether.exe up
```

Then in a second **Administrator** PowerShell:

```powershell
.\test_phase4_windows.ps1
```

Checks: adapter `PCTether`, static IP `10.1.19.2/24`, MTU 1500, interface
metric 1, DNS `10.1.19.2`, default route `0.0.0.0/0` via `10.1.19.1`, split
routes, best-route selection, DNS lookups, UDP DNS through `8.8.8.8`,
HTTPS/HTTP, external IP, Windows connectivity probe
(`www.msftconnecttest.com` and `Microsoft Connect Test` for the taskbar
"Internet" icon), TCP local endpoint `10.1.19.2` and the `tcp:1082` PC-link
forward.

Stop the tunnel with Ctrl+C (or `.\pctether.exe down` in another window), then:

```powershell
.\test_phase4_windows.ps1 -CheckCleanup
```

Expected: adapter and all its routes are gone; `Get-NetRoute` and DNS match
the pre-tunnel state, and the `tcp:1082` forward is removed.

### Phase 5 - CLI, tray app and auto-connect

```powershell
.\pctether.exe status      # while stopped
.\pctether.exe up          # running; check status in another window
.\pctether.exe status
.\pctether.exe down
.\pctether.exe status      # stopped again
```

Tray app test:

1. Run `pctether.exe tray` (or use the shortcut).
2. Left-click the tray icon; watch the progress window appear near the tray.
3. Connect: a `Connected - internet tunnel is up.` notification appears and
   the phone screen shows `Phone is connected with PC` (or
   `Phone is connected with PC via Wi-Fi` in Wi-Fi mode).
4. Left-click again: the tunnel stops, the phone returns to
   `Not connected to PC`, and the disconnect notification appears.
5. Turn Auto-connect on, unplug/replug USB (or start with the phone connected),
   and confirm the tunnel connects without manual clicks.
6. Right-click -> Exit; confirm the tray exits and the previous network
   connection is restored.

On Linux use `sudo pctether ...` and verify with the cleanup checks from
`test_phase3_linux.sh`.

### Phase 6 - speed benchmark

Run each mode on the same phone, place, time and VPN setting, 3 runs each.
Only run after the Phase 3/4 tunnel tests pass.

```powershell
# phone alone (direct USB tether / hotspot)
.\bench_phase6.ps1 -Mode phone -Runs 3
# another active USB-tethering baseline
.\bench_phase6.ps1 -Mode baseline -Runs 3
# PCTether tunnel up (Administrator)
.\bench_phase6.ps1 -Mode pctether -Runs 3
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
go build -trimpath -ldflags "-s -w" -o pctether.exe ./...

# Linux cross-builds
$env:GOOS="linux"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags "-s -w" -o pctether_linux_amd64 ./...
$env:GOARCH="arm64"
go build -trimpath -ldflags "-s -w" -o pctether_linux_arm64 ./...
Remove-Item Env:GOOS,Env:GOARCH,Env:CGO_ENABLED
```

The Windows executable embeds `pctether/rsrc_windows_amd64.syso` (generated
from `pctether-icons/windows/pctether.ico`); Linux builds ignore it.

### Windows installer

Install Inno Setup 6, then compile `installer\PCTether.iss` with
`ISCC.exe`. The output is `release\PCTetherSetup-v0.1.3.exe`.

## Requirements

| Component | Requirement |
|-----------|-------------|
| Phone | Android 7.0+ (minSdk 24), USB debugging enabled |
| Windows PC | Windows 10 or newer, 64-bit; Administrator for the virtual adapter; `wintun.dll` beside `pctether.exe` (bundled by installer) |
| Linux PC | root or `CAP_NET_ADMIN`, `/dev/net/tun` |
| Tools | `adb` in PATH or beside `pctether.exe` (bundled on Windows), Go 1.27+ (build only), JDK 17 + Android SDK (APK build only) |

## Limitations

- **ICMP is not carried**: `ping` does not work through the tunnel; that is
  expected with SOCKS5 CONNECT and tun2socks.
- **UDP is relayed, not a full-cone NAT**: UDP datagrams are carried over TCP
  through the phone relay. DNS and QUIC/HTTP3 generally work; some games, LAN
  discovery, broadcast or peer-to-peer UDP may still fail. If the phone's VPN
  app exposes a local SOCKS5 UDP server on `127.0.0.1:10808`, PCTether uses it;
  otherwise it sends UDP directly from the phone, which some VPNs block.
- **IPv4 only on the PC side** (no IPv6 default route is installed, so apps
  fall back to IPv4). The SOCKS5 server supports IPv4/IPv6/DOMAIN CONNECT
  targets.
- **USB loopback only / Wi-Fi mode requires a token**: in USB mode the phone
  listeners bind `127.0.0.1` and are only reachable through `adb forward`. In
  optional Wi-Fi mode the SOCKS5 listener binds the phone's Wi-Fi/hotspot IPv4
  addresses and requires RFC 1929 username/password authentication using a
  4-digit PIN on every connection. A 4-digit PIN has low entropy and is not
  encrypted by SOCKS5, so use Wi-Fi mode only on trusted networks and never
  configure other devices (phones, TVs, etc.) to use it.
- **Bytes are passed through unchanged**: no header, User-Agent or payload
  rewriting.
- **MTU 1500**: if large pages hang while small ones load, try 1400 by
  changing `adapterMTU` in `pctether/main.go` and rebuilding.
- **Windows needs Administrator on every run** (Wintun adapter creation) and
  `wintun.dll` beside the executable. Linux needs root/`CAP_NET_ADMIN`.
- **Phone app is manual**: the PC never taps or automates the phone UI, and it
  never disconnects the phone's VPN. The user starts/stops PCTether on the
  phone.
- **Cleanup**: normal exit, Ctrl+C, SIGTERM, panic/crash (deferred cleanup)
  and phone unplug remove routes, DNS changes and the adapter. A hard kill
  (`SIGKILL`/power loss) cannot run deferred cleanup; the OS removes the
  non-persistent TUN/Wintun device and its routes when the process dies, but
  on Linux if the fallback `/etc/resolv.conf` path was used it may need to be
  restored manually. The primary Linux path uses `resolvectl` and leaves
  `/etc/resolv.conf` untouched.

## Verification status

- **v0.1.1 Windows tray app** verified live on Windows 10: left-click connect,
  loading popup and status updates, Connected and Disconnected notifications,
  Auto-connect toggle persisted to `settings.json`, right-click Exit, tunnel
  internet check (`200`), UDP DNS through the tunnel, and previous-connection
  restore when stopping.
- **v0.1.1 phone app** verified live over USB: SOCKS5 TCP, UDP relay on 1081,
  PC-link listener on 1082, phone screen switching between
  `Phone is connected with PC` and `Not connected to PC`, and the foreground
  notification updating with the PC link.
- **UDP relay** verified end-to-end with DNS to `8.8.8.8:53` through the phone
  relay (including through the phone's active VPN).
- **Windows installer** tested for install, Start Menu/Desktop shortcuts,
  optional startup task, bundled files and uninstall.
- **Linux** amd64/arm64 builds pass `go vet ./...`; the Phase 3 Linux tunnel
  test was verified in WSL2 (Alpine Linux 3.20, kernel 5.10.16.3-microsoft-
  standard-WSL2) with real `tether0`, routes, DNS, HTTPS, external IP and
  cleanup. The Linux client also runs on bare-metal Kali/Debian/Ubuntu; root is
  required for the adapter.
- **Windows Phase 4/5** tunnel, cleanup, CLI `up`/`status`/`down` and
  auto-connect tests passed on Windows 10.
- **Phase 6 benchmark** (2026-12-17, same phone/location/time, 3 runs each,
  1 MB payload because the 100 MB endpoint returned 403 and the LTE link was
  about 0.8 Mbps): phone alone 0.13 MB/s, baseline tether 0.09 MB/s, PCTether
  0.12 MB/s - within noise and dominated by the phone link. Details are in
  `pctether/bench_results.md`.
- **Wi-Fi mode (optional)** - offline Go unit tests, `go vet`, Windows/Linux
  builds and Android debug/release builds cover flag parsing, `socks5://` URL
  construction with credentials, RFC 1929 handshake success/failure, token
  redaction, and the Android auth/listener code. **Live v0.1.3 verification
  (Windows 10 PC + Android phone over the phone's hotspot, phone VPN off,
  2026-12-27):** the phone generated and displayed a 4-digit PIN with leading
  zeros supported; the UI showed `Phone is connected with PC via Wi-Fi` during
  Wi-Fi mode and `Phone is connected with PC` over USB; with Wi-Fi mode ON,
  no-auth and wrong-PIN clients were rejected on both the Wi-Fi SOCKS5 port
  (1080) and PC-link port (1082); the correct PIN authenticated, completed a
  SOCKS5 CONNECT with HTTP 200, and carried full-tunnel DNS, HTTP, HTTPS,
  the Windows connectivity probe (`Microsoft Connect Test`) and external IP;
  the phone `/32` route stayed on the original Wi-Fi adapter, not the tunnel;
  turning Wi-Fi mode OFF refused the LAN ports immediately, cleared the phone
  badge, and the PC retried for 30 seconds then cleaned up routes, DNS and
  adapter in ~36 seconds; clean stop and restart restored the adapter, routes,
  DNS and adb forward, and USB/Wi-Fi switching left no leftovers. Still not
  exercised live here: Linux Wi-Fi mode, phone VPN ON during Wi-Fi mode,
  router Wi-Fi with AP/client isolation, and GUI browser/WhatsApp apps (HTTP/
  HTTPS were tested with curl). See [Phase 8 in plan.md](plan.md).

## Project layout

```
android/            Kotlin Android app (SOCKS5 + UDP relay + PC-link UI)
pctether/           Go PC client (Windows + Linux)
  adapter.go        Adapter interface
  netsetup_*.go     platform adapters (Wintun / Linux TUN)
  main.go           CLI, tunnel lifecycle, PC-link heartbeat, stats
  control.go        loopback control API for status/down
  dnsrelay.go       UDP -> DNS-over-TCP-through-SOCKS5 relay + cache
  proxy_udp.go      PCTether proxy: SOCKS5 TCP + UDP-over-TCP relay (USB)
  wifi_test.go      Wi-Fi flag, proxy URL and SOCKS5 auth handshake tests
  adbmanager.go     device detection and adb forwards (1080/1081/1082)
  tray_windows.go   Windows tray app, manager loop, settings, notifications
  tray_ui_windows.go progress window for connecting feedback
  previous_tether_windows.go  pause/restore of a conflicting tether fallback
  test_phase3_linux.sh
  test_phase4_windows.ps1
  bench_phase6.ps1  / bench_results.md
installer/          Inno Setup script for PCTetherSetup-v0.1.3.exe
release/            install.sh, Windows/Linux packages and checksums
```

See `pctether/README.md` for implementation details and PC-client testing.

## Help and contact

- **PC:** `pctether help`, `pctether version`, or right-click the Windows tray
  icon and choose **Help / About PCTether v0.1.3**.
- **Phone:** open **PCTether**; the version, quick steps and links are shown
  on the main screen.
- **Developer:** Umair Saeed
  - Website: <https://devuspk.netlify.app/>
  - Email: <umairdevus@gmail.com>
  - GitHub: <https://github.com/DevUs-lab/PCTether>

## License

PCTether is original work. It does not use, copy or redistribute files or code
from other tethering applications. Third-party components retain their own
licenses: Wintun and the tun2socks Go library.
