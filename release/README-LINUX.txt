PCTether for Linux (PC client) - v0.1.3
=======================================

Files in this archive:
  pctether              Linux client binary (amd64 or arm64)
  README-LINUX.txt      this file
  pctether.desktop      desktop menu entry
  icons/hicolor/...     PCTether icons

Requirements:
  - Linux PC with root or CAP_NET_ADMIN and /dev/net/tun
  - Android phone with USB debugging enabled and the PCTether phone app
    running (tap Start on the phone; Status: running)
  - Android platform-tools (adb) installed yourself; adb is NOT bundled
  - curl or wget only for the optional one-line installer

Install:
  sudo install -m 755 pctether /usr/local/bin/pctether

Optional desktop menu entry:
  sudo install -Dm 644 pctether.desktop /usr/local/share/applications/pctether.desktop
  sudo cp -r icons/hicolor/* /usr/local/share/icons/hicolor/

Use:
  sudo pctether up       start the tunnel over USB
  sudo pctether up --wifi <phone-ip>[:port] --token <token>
                            optional Wi-Fi mode (4-digit token; trusted networks only)
  sudo pctether status   show tunnel status and usage counters
  sudo pctether down     stop the tunnel cleanly
  sudo pctether auto     console auto-connect watcher
  pctether version       print version
  pctether help          show help and developer links

The tunnel creates tether0 with 10.1.19.2/24, sets split-default routes and
DNS, forwards adb ports 1080 (SOCKS5 TCP), 1081 (UDP relay over TCP) and 1082
(PC-link heartbeat). The phone screen shows "Phone is connected with PC" (USB)
or "Phone is connected with PC via Wi-Fi" (Wi-Fi mode) while the tunnel is up
and clears it when the tunnel stops or the link is lost.

Note: `sudo pctether up` creates the virtual network adapter and changes
routes/DNS. Stop it with Ctrl+C or `sudo pctether down` to restore them.
The phone's active VPN is used automatically and is never disconnected.

The phone app main screen shows the app version, quick connection steps and
helpful links.

Developer: Umair Saeed
Website:   https://devuspk.netlify.app/
Email:     umairdevus@gmail.com
GitHub:    https://github.com/DevUs-lab/PCTether

For full documentation, troubleshooting and license information see:
  https://github.com/DevUs-lab/PCTether
