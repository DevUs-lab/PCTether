PCTether for Windows (PC client) - v0.1.3
=========================================

Files in this folder:
  pctether.exe          Windows client and tray app
  wintun.dll            Official Wintun driver DLL (do not modify)
  adb.exe               Android platform-tools adb (bundled)
  AdbWinApi.dll         adb helper DLL
  AdbWinUsbApi.dll      adb helper DLL
  Start-PCTether.ps1    shortcut/launcher for the tray app
  Stop-PCTether.ps1     stop helper and fallback cleanup
  README-WINDOWS.txt    this file
  PCTether-v0.1.3-android.apk  optional copy of the phone app installer

Requirements:
  - Windows 10 or newer, 64-bit
  - Android phone with USB debugging enabled
  - PCTether phone app installed and started manually (Status: running)

Quick start:
  1. Install the phone app from PCTether-v0.1.3-android.apk (or copy the APK
     to the phone and tap it). Open PCTether, allow notifications, tap Start.
  2. Connect the phone with a USB data cable and accept the "Allow USB
     debugging" RSA prompt.
  3. Start PCTether from the Start Menu or Desktop shortcut. The shortcut runs
     `pctether.exe tray`; Administrator approval is requested if needed.
  4. Left-click the tray icon to connect. While connecting, a small progress
     window appears; when it finishes you get a Connected notification.
  5. The phone screen shows "Phone is connected with PC" (USB) or "Phone is
     connected with PC via Wi-Fi" in Wi-Fi mode while the tunnel is up.

Tray app:
  - Left-click: connect / disconnect.
  - Right-click: Connect/Disconnect, Auto-connect (watch phone), status,
    Open log, Help / About (shows version and quick steps), Website, Email,
    GitHub, Exit.
  - Auto-connect is saved in %APPDATA%\PCTether\settings.json.
  - Connected, disconnected and error notifications appear as tray balloons.
  - Logs: %LOCALAPPDATA%\PCTether\tray.log and tunnel.log.
  - Exit stops the tunnel, cleans up routes/adapter/forwards and restores any
    previous USB-tethering fallback that was paused while PCTether was active.

Command line (Administrator PowerShell):
  pctether.exe up          Start the tunnel in this window
  pctether.exe up --wifi <phone-ip>[:port] --token <token>
                           Optional Wi-Fi mode (4-digit token; trusted networks only)
  pctether.exe down        Stop a running tunnel cleanly
  pctether.exe status      Show tunnel status and usage counters
  pctether.exe auto        Console auto-connect watcher
  pctether.exe tray        Start the tray app
  pctether.exe version     Print version
  pctether.exe help        Show help and developer links

Notes:
  - PCTether works through the phone's active VPN and never changes or
    disconnects it. The PC app never starts or stops the phone app.
  - If Windows SmartScreen warns, it is because PCTether creates a virtual
    network adapter and changes routes. Only run the copy downloaded from:
    https://github.com/DevUs-lab/PCTether/releases
  - If `adb devices` shows `unauthorized`, accept the prompt on the phone or
    run `adb kill-server` and try again.
  - UDP (DNS, QUIC/HTTP3) is relayed over TCP. Some games or peer-to-peer UDP
    may still not work.

The phone app main screen shows the app version, quick connection steps and
helpful links. The tray app has Help / About with the PC client version.

Developer: Umair Saeed
Website:   https://devuspk.netlify.app/
Email:     umairdevus@gmail.com
GitHub:    https://github.com/DevUs-lab/PCTether

For full docs, troubleshooting and checksums see:
  https://github.com/DevUs-lab/PCTether
