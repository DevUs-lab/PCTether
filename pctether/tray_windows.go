//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	WM_NULL          = 0x0000
	WM_DESTROY       = 0x0002
	WM_CLOSE         = 0x0010
	WM_COMMAND       = 0x0111
	WM_LBUTTONUP     = 0x0202
	WM_LBUTTONDBLCLK = 0x0203
	WM_RBUTTONUP     = 0x0205
	WM_APP           = 0x8000
	WM_TRAY          = WM_APP + 1
	WM_STATUS        = WM_APP + 2
	WM_DESTROY_TRAY  = WM_APP + 3

	NIM_ADD    = 0
	NIM_MODIFY = 1
	NIM_DELETE = 2

	NIF_MESSAGE = 0x00000001
	NIF_ICON    = 0x00000002
	NIF_TIP     = 0x00000004
	NIF_INFO    = 0x00000010

	NIIF_INFO    = 1
	NIIF_WARNING = 2
	NIIF_ERROR   = 3

	MF_STRING    = 0x00000000
	MF_GRAYED    = 0x00000001
	MF_CHECKED   = 0x00000008
	MF_SEPARATOR = 0x00000800

	TPM_RIGHTBUTTON = 0x00000002
	TPM_NONOTIFY    = 0x00000080
	TPM_RETURNCMD   = 0x00000100

	SW_HIDE            = 0
	IMAGE_ICON         = 1
	LR_DEFAULTCOLOR    = 0
	IDI_APPLICATION    = 32512
	MB_OK              = 0
	MB_ICONERROR       = 0x10
	MB_ICONWARNING     = 0x30
	MB_ICONINFORMATION = 0x40
	MB_SETFOREGROUND   = 0x10000

	createNoWindow = 0x08000000

	menuConnect    = 1001
	menuAuto       = 1002
	menuLog        = 1003
	menuExit       = 1004
	menuHelp       = 1005
	menuWebsite    = 1006
	menuEmail      = 1007
	menuGitHub     = 1008
	menuWifiMode   = 1009
	menuWifiConfig = 1010
)

type point struct {
	X, Y int32
}

type msg struct {
	HWnd     windows.Handle
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       point
	LPrivate uint32
}

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type notifyIconData struct {
	cbSize            uint32
	hWnd              windows.Handle
	uID               uint32
	uFlags            uint32
	uCallbackMessage  uint32
	hIcon             windows.Handle
	szTip             [128]uint16
	dwState           uint32
	dwStateMask       uint32
	szInfo            [256]uint16
	uTimeoutOrVersion uint32
	szInfoTitle       [64]uint16
	dwInfoFlags       uint32
	guidItem          guid
	hBalloonIcon      windows.Handle
}

type trayEvent struct {
	kind string
	err  error
}

type traySettings struct {
	AutoConnect bool   `json:"auto_connect"`
	WifiMode    bool   `json:"wifi_mode"`
	WifiIP      string `json:"wifi_ip"`
	WifiToken   string `json:"wifi_token"`
}

type trayApp struct {
	hwnd  windows.Handle
	hIcon windows.Handle

	mu                       sync.Mutex
	autoConnect              bool
	wifiMode                 bool
	wifiIP                   string
	wifiToken                string
	autoPaused               bool
	phoneConnected           bool
	deviceAbsentSince        time.Time
	status                   string
	running                  bool
	starting                 bool
	stopping                 bool
	restoring                bool
	quitting                 bool
	loadingActive            bool
	loadingText              string
	lastNotify               string
	child                    *exec.Cmd
	childExitCh              chan error
	startCancel              context.CancelFunc
	restoreCancel            context.CancelFunc
	restoreDone              chan struct{}
	previousTetherManaged    bool
	previousTetherWasEnabled bool

	cmdCh   chan string
	eventCh chan trayEvent
}

var (
	user32DLL   = windows.NewLazySystemDLL("user32.dll")
	kernel32DLL = windows.NewLazySystemDLL("kernel32.dll")
	shell32DLL  = windows.NewLazySystemDLL("shell32.dll")

	procRegisterClassExW    = user32DLL.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32DLL.NewProc("CreateWindowExW")
	procDefWindowProcW      = user32DLL.NewProc("DefWindowProcW")
	procDestroyWindow       = user32DLL.NewProc("DestroyWindow")
	procGetMessageW         = user32DLL.NewProc("GetMessageW")
	procTranslateMessage    = user32DLL.NewProc("TranslateMessage")
	procDispatchMessageW    = user32DLL.NewProc("DispatchMessageW")
	procPostMessageW        = user32DLL.NewProc("PostMessageW")
	procPostQuitMessage     = user32DLL.NewProc("PostQuitMessage")
	procMessageBoxW         = user32DLL.NewProc("MessageBoxW")
	procLoadImageW          = user32DLL.NewProc("LoadImageW")
	procLoadIconW           = user32DLL.NewProc("LoadIconW")
	procGetCursorPos        = user32DLL.NewProc("GetCursorPos")
	procSetForegroundWindow = user32DLL.NewProc("SetForegroundWindow")
	procTrackPopupMenu      = user32DLL.NewProc("TrackPopupMenu")
	procAppendMenuW         = user32DLL.NewProc("AppendMenuW")
	procCreatePopupMenu     = user32DLL.NewProc("CreatePopupMenu")
	procDestroyMenu         = user32DLL.NewProc("DestroyMenu")
	procShowWindow          = user32DLL.NewProc("ShowWindow")

	procGetModuleHandleW      = kernel32DLL.NewProc("GetModuleHandleW")
	procGetConsoleWindow      = kernel32DLL.NewProc("GetConsoleWindow")
	procGetConsoleProcessList = kernel32DLL.NewProc("GetConsoleProcessList")

	procFindWindowW      = user32DLL.NewProc("FindWindowW")
	procShellNotifyIconW = shell32DLL.NewProc("Shell_NotifyIconW")

	trayAppRef          *trayApp
	trayMutex           windows.Handle
	logFile             *os.File
	trayLogPath         string
	trayWndProcCallback = windows.NewCallback(trayWndProc)
)

func cmdTray() {
	// If the tray app is already running, clicking the launcher again is a
	// silent no-op (avoids a pointless UAC prompt and message box).
	if trayWindowExists() {
		return
	}
	// Win32 window messages are delivered to the thread that created the
	// window, so keep this goroutine pinned to its OS thread for the whole
	// tray lifetime.
	runtime.LockOSThread()
	hideConsoleIfOwned()
	if !windows.GetCurrentProcessToken().IsElevated() {
		elevateTray()
		return
	}
	if !acquireSingleInstance() {
		return
	}
	defer func() {
		if trayMutex != 0 {
			_ = windows.CloseHandle(trayMutex)
			trayMutex = 0
		}
	}()

	setupTrayLogging()
	a := newTrayApp()
	trayAppRef = a
	if err := a.createWindow(); err != nil {
		messageBox("PCTether", "Could not create the tray window:\n"+err.Error(), MB_ICONERROR)
		return
	}
	if err := a.addTrayIcon(); err != nil {
		messageBox("PCTether", "Could not add the tray icon:\n"+err.Error(), MB_ICONERROR)
		return
	}
	a.setStatus("Click the tray icon to connect")
	go a.runManager()
	a.messageLoop()
	a.removeTrayIcon()
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
}

func newTrayApp() *trayApp {
	s := loadTraySettings()
	return &trayApp{
		autoConnect: s.AutoConnect,
		wifiMode:    s.WifiMode,
		wifiIP:      s.WifiIP,
		wifiToken:   s.WifiToken,
		cmdCh:       make(chan string, 16),
		eventCh:     make(chan trayEvent, 16),
	}
}

// â”€â”€ Startup helpers â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func trayWindowExists() bool {
	cls, _ := windows.UTF16PtrFromString("PCTetherTrayWindow")
	title, _ := windows.UTF16PtrFromString("PCTether")
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)))
	return h != 0
}

func hideConsoleIfOwned() {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return
	}
	var pids [2]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), 2)
	if n <= 1 {
		procShowWindow.Call(hwnd, SW_HIDE)
	}
}

func elevateTray() {
	exe, err := os.Executable()
	if err != nil {
		messageBox("PCTether", "Could not locate pctether.exe.", MB_ICONERROR)
		return
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	args, _ := windows.UTF16PtrFromString("tray")
	cwd, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	if err := windows.ShellExecute(0, verb, file, args, cwd, 1); err != nil && err != windows.ERROR_CANCELLED {
		messageBox("PCTether", "Administrator rights are required to run PCTether.\n\n"+err.Error(), MB_ICONERROR)
	}
}

func acquireSingleInstance() bool {
	name, _ := windows.UTF16PtrFromString("PCTetherTraySingleton")
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return false
	}
	if err != nil {
		messageBox("PCTether", "Could not create single-instance mutex:\n"+err.Error(), MB_ICONERROR)
		return false
	}
	trayMutex = h
	return true
}

func pctetherDataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "PCTether")
}

func setupTrayLogging() {
	dir := pctetherDataDir()
	_ = os.MkdirAll(dir, 0o755)
	trayLogPath = filepath.Join(dir, "tray.log")
	f, err := os.OpenFile(trayLogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	logFile = f
	log.SetOutput(f)
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("[pctether-tray] ")
}

func traySettingsPath() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		base = pctetherDataDir()
	}
	return filepath.Join(base, "PCTether", "settings.json")
}

func loadTraySettings() traySettings {
	s := traySettings{AutoConnect: true}
	data, err := os.ReadFile(traySettingsPath())
	if err != nil {
		return s
	}
	var got traySettings
	if json.Unmarshal(data, &got) == nil {
		s.AutoConnect = got.AutoConnect
		s.WifiMode = got.WifiMode
		s.WifiIP = got.WifiIP
		s.WifiToken = got.WifiToken
	}
	return s
}

func (a *trayApp) saveTraySettings() {
	a.mu.Lock()
	s := traySettings{
		AutoConnect: a.autoConnect,
		WifiMode:    a.wifiMode,
		WifiIP:      a.wifiIP,
		WifiToken:   a.wifiToken,
	}
	a.mu.Unlock()
	path := traySettingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err == nil {
		_ = os.WriteFile(path, data, 0o644)
	}
}

// â”€â”€ Win32 window and tray icon â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (a *trayApp) createWindow() error {
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := windows.UTF16PtrFromString("PCTetherTrayWindow")
	title, _ := windows.UTF16PtrFromString("PCTether")
	wc := wndClassEx{
		cbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		lpfnWndProc:   trayWndProcCallback,
		hInstance:     windows.Handle(hInstance),
		lpszClassName: className,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return fmt.Errorf("RegisterClassExW: %w", err)
	}
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		0, 0, 0, 0, 0,
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %w", err)
	}
	a.hwnd = windows.Handle(hwnd)
	return nil
}

func loadTrayIcon() windows.Handle {
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	h, _, _ := procLoadImageW.Call(hInstance, 1, IMAGE_ICON, 16, 16, LR_DEFAULTCOLOR)
	if h != 0 {
		return windows.Handle(h)
	}
	h, _, _ = procLoadIconW.Call(hInstance, 1)
	if h != 0 {
		return windows.Handle(h)
	}
	h, _, _ = procLoadIconW.Call(0, IDI_APPLICATION)
	return windows.Handle(h)
}

func (a *trayApp) baseNotifyIcon() notifyIconData {
	return notifyIconData{
		cbSize: uint32(unsafe.Sizeof(notifyIconData{})),
		hWnd:   a.hwnd,
		uID:    1,
	}
}

func (a *trayApp) addTrayIcon() error {
	a.hIcon = loadTrayIcon()
	if a.hIcon == 0 {
		return fmt.Errorf("no icon available")
	}
	nid := a.baseNotifyIcon()
	nid.uFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP
	nid.uCallbackMessage = WM_TRAY
	nid.hIcon = a.hIcon
	copyUTF16(nid.szTip[:], "PCTether - Click to connect")
	ok, _, err := procShellNotifyIconW.Call(NIM_ADD, uintptr(unsafe.Pointer(&nid)))
	if ok == 0 {
		return fmt.Errorf("Shell_NotifyIconW: %w", err)
	}
	return nil
}

func (a *trayApp) updateTrayTip() {
	if a.hwnd == 0 || a.hIcon == 0 {
		return
	}
	tip := "PCTether - " + a.getStatus()
	nid := a.baseNotifyIcon()
	nid.uFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP
	nid.uCallbackMessage = WM_TRAY
	nid.hIcon = a.hIcon
	copyUTF16(nid.szTip[:], tip)
	procShellNotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nid)))
}

func (a *trayApp) removeTrayIcon() {
	if a.hwnd == 0 {
		return
	}
	nid := a.baseNotifyIcon()
	procShellNotifyIconW.Call(NIM_DELETE, uintptr(unsafe.Pointer(&nid)))
}

func (a *trayApp) balloon(title, text string, flags uint32) {
	if a.hwnd == 0 {
		return
	}
	nid := a.baseNotifyIcon()
	nid.uFlags = NIF_INFO
	nid.dwInfoFlags = flags
	nid.uTimeoutOrVersion = 10000
	copyUTF16(nid.szInfoTitle[:], title)
	copyUTF16(nid.szInfo[:], text)
	procShellNotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nid)))
}

func copyUTF16(dst []uint16, s string) {
	for i := range dst {
		dst[i] = 0
	}
	if len(dst) == 0 {
		return
	}
	u, err := windows.UTF16FromString(s)
	if err != nil {
		u, _ = windows.UTF16FromString(strings.ReplaceAll(s, "\x00", ""))
	}
	if len(u) > len(dst)-1 {
		u = u[:len(dst)-1]
	}
	copy(dst, u)
}

func messageBox(title, text string, flags uint32) {
	t, _ := windows.UTF16PtrFromString(title)
	x, _ := windows.UTF16PtrFromString(strings.ReplaceAll(text, "\x00", ""))
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(x)), uintptr(unsafe.Pointer(t)), uintptr(flags|MB_SETFOREGROUND))
}

func (a *trayApp) messageLoop() {
	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (a *trayApp) postCmd(cmd string) {
	select {
	case a.cmdCh <- cmd:
	default:
	}
}

func (a *trayApp) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	a.mu.Lock()
	running := a.running
	starting := a.starting
	stopping := a.stopping
	auto := a.autoConnect
	wifiMode := a.wifiMode
	wifiIP := a.wifiIP
	status := a.status
	a.mu.Unlock()

	label := "Connect"
	if running || starting {
		label = "Disconnect"
	}
	flags := uintptr(MF_STRING)
	if stopping {
		flags |= MF_GRAYED
	}
	appendMenu(menu, flags, menuConnect, label)
	autoFlags := uintptr(MF_STRING)
	if auto {
		autoFlags |= MF_CHECKED
	}
	appendMenu(menu, autoFlags, menuAuto, "Auto-connect (watch phone)")
	appendMenu(menu, MF_SEPARATOR, 0, "")

	// Wi-Fi mode section
	wifiFlags := uintptr(MF_STRING)
	if wifiMode {
		wifiFlags |= MF_CHECKED
	}
	appendMenu(menu, wifiFlags, menuWifiMode, "Wi-Fi mode")
	wifiConfigLabel := "Set Phone IP & Token..."
	if wifiIP != "" {
		wifiConfigLabel = "Phone IP: " + wifiIP + "  (click to change)"
	}
	appendMenu(menu, MF_STRING, menuWifiConfig, wifiConfigLabel)
	appendMenu(menu, MF_SEPARATOR, 0, "")

	appendMenu(menu, MF_STRING|MF_GRAYED, 0, "Status: "+truncate(status, 50))
	appendMenu(menu, MF_SEPARATOR, 0, "")
	appendMenu(menu, MF_STRING, menuLog, "Open log")
	appendMenu(menu, MF_SEPARATOR, 0, "")
	appendMenu(menu, MF_STRING, menuHelp, "Help / About PCTether "+clientVer)
	appendMenu(menu, MF_STRING, menuWebsite, "Website: devuspk.netlify.app")
	appendMenu(menu, MF_STRING, menuEmail, "Email: umairdevus@gmail.com")
	appendMenu(menu, MF_STRING, menuGitHub, "GitHub: DevUs-lab/PCTether")
	appendMenu(menu, MF_SEPARATOR, 0, "")
	appendMenu(menu, MF_STRING, menuExit, "Exit")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(uintptr(a.hwnd))
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		TPM_RIGHTBUTTON|TPM_RETURNCMD|TPM_NONOTIFY,
		uintptr(pt.X), uintptr(pt.Y), 0, uintptr(a.hwnd), 0,
	)
	procPostMessageW.Call(uintptr(a.hwnd), WM_NULL, 0, 0)
	if cmd != 0 {
		a.handleMenuCommand(int(cmd))
	}
}

func appendMenu(menu, flags, id uintptr, text string) {
	if id == 0 {
		procAppendMenuW.Call(menu, flags, 0, 0)
		return
	}
	p, _ := windows.UTF16PtrFromString(text)
	procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "..."
}

func (a *trayApp) handleMenuCommand(id int) {
	switch id {
	case menuConnect:
		a.postCmd("toggle")
	case menuAuto:
		a.postCmd("auto")
	case menuWifiMode:
		a.postCmd("wifitoggle")
	case menuWifiConfig:
		a.postCmd("wificonfig")
	case menuLog:
		a.postCmd("openlog")
	case menuHelp:
		a.showHelp()
	case menuWebsite:
		openTarget(developerWebsite)
	case menuEmail:
		openTarget("mailto:" + developerEmail)
	case menuGitHub:
		openTarget(developerGitHub)
	case menuExit:
		a.postCmd("exit")
	}
}

func (a *trayApp) showHelp() {
	a.mu.Lock()
	wifiMode := a.wifiMode
	wifiIP := a.wifiIP
	a.mu.Unlock()

	modeDesc := "USB mode (phone connected via USB cable)"
	if wifiMode {
		modeDesc = "Wi-Fi mode (phone IP: " + wifiIP + ")"
	}

	text := fmt.Sprintf("PCTether %s\r\nUSB / Wi-Fi tethering via SOCKS5\r\n\r\n"+
		"Current mode: %s\r\n\r\n"+
		"USB mode (default):\r\n"+
		"1. Connect phone with a USB data cable.\r\n"+
		"2. Enable USB debugging and accept the PC prompt on the phone.\r\n"+
		"3. Open PCTether on the phone and tap Start.\r\n"+
		"4. Left-click the tray icon to Connect.\r\n\r\n"+
		"Wi-Fi mode:\r\n"+
		"1. Open PCTether on the phone and tap Start.\r\n"+
		"2. Turn on Wi-Fi mode on the phone.\r\n"+
		"3. Right-click the tray icon -> Wi-Fi mode (tick it on).\r\n"+
		"4. Right-click -> Set Phone IP & Token... and enter what the phone shows.\r\n"+
		"5. Left-click the tray icon to Connect.\r\n\r\n"+
		"Developer: %s\r\nWebsite: %s\r\nEmail: %s\r\nGitHub: %s",
		clientVer, modeDesc, developerName, developerWebsite, developerEmail, developerGitHub)
	messageBox("PCTether "+clientVer+" - Help & About", text, MB_ICONINFORMATION|MB_SETFOREGROUND)
}

func openTarget(target string) {
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(target)
	if err := windows.ShellExecute(0, verb, file, nil, nil, 1); err != nil {
		messageBox("PCTether", "Could not open:\n"+target+"\n\n"+err.Error(), MB_ICONERROR)
	}
}

func trayWndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	app := trayAppRef
	switch uint32(message) {
	case WM_TRAY:
		if app == nil {
			return 0
		}
		switch uint32(lParam & 0xFFFF) {
		case WM_LBUTTONUP, WM_LBUTTONDBLCLK:
			app.postCmd("toggle")
		case WM_RBUTTONUP:
			app.showMenu()
		}
		return 0
	case WM_COMMAND:
		if app != nil {
			app.handleMenuCommand(int(wParam & 0xFFFF))
		}
		return 0
	case WM_STATUS:
		if app != nil {
			app.updateTrayTip()
		}
		return 0
	case WM_LOADING:
		if app != nil {
			if wParam != 0 {
				text := app.getLoadingText()
				showLoadingUI(text)
			} else {
				hideLoadingUI()
			}
		}
		return 0
	case WM_CLOSE:
		if app != nil {
			app.postCmd("exit")
		}
		return 0
	case WM_DESTROY_TRAY:
		hideLoadingUI()
		if app != nil {
			app.removeTrayIcon()
		}
		procDestroyWindow.Call(hwnd)
		return 0
	case WM_DESTROY:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return ret
}

// â”€â”€ Tunnel manager â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (a *trayApp) setStatus(s string) {
	a.mu.Lock()
	if a.status == s {
		a.mu.Unlock()
		return
	}
	a.status = s
	loading := a.loadingActive
	if loading {
		a.loadingText = s
	}
	a.mu.Unlock()
	log.Printf("status: %s", s)
	if a.hwnd != 0 {
		procPostMessageW.Call(uintptr(a.hwnd), WM_STATUS, 0, 0)
		if loading {
			procPostMessageW.Call(uintptr(a.hwnd), WM_LOADING, 1, 0)
		}
	}
}

func (a *trayApp) getStatus() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

// beginLoading shows the small "Connecting..." progress window near the tray.
// endLoading hides it again.
func (a *trayApp) beginLoading(text string) {
	a.mu.Lock()
	a.loadingActive = true
	a.loadingText = text
	a.mu.Unlock()
	if a.hwnd != 0 {
		procPostMessageW.Call(uintptr(a.hwnd), WM_LOADING, 1, 0)
	}
}

func (a *trayApp) endLoading() {
	a.mu.Lock()
	if !a.loadingActive {
		a.mu.Unlock()
		return
	}
	a.loadingActive = false
	a.loadingText = ""
	a.mu.Unlock()
	if a.hwnd != 0 {
		procPostMessageW.Call(uintptr(a.hwnd), WM_LOADING, 0, 0)
	}
}

func (a *trayApp) getLoadingText() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.loadingText
}

// notify shows a tray balloon notification. Repeated identical notifications
// (for example an auto-connect retry while the phone app is not started yet)
// are suppressed until something else is reported or the user clicks Connect.
func (a *trayApp) notify(title, text string, flags uint32) {
	a.mu.Lock()
	if a.quitting {
		a.mu.Unlock()
		return
	}
	key := title + "\x00" + text
	if key == a.lastNotify {
		a.mu.Unlock()
		return
	}
	a.lastNotify = key
	a.mu.Unlock()
	log.Printf("notify: %s", text)
	a.balloon(title, text, flags)
}

func (a *trayApp) clearNotifyDedup() {
	a.mu.Lock()
	a.lastNotify = ""
	a.mu.Unlock()
}

func (a *trayApp) runManager() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case cmd := <-a.cmdCh:
			switch cmd {
			case "toggle":
				a.toggle()
			case "auto":
				a.mu.Lock()
				a.autoConnect = !a.autoConnect
				on := a.autoConnect
				if on {
					a.autoPaused = false
				}
				a.mu.Unlock()
				a.saveTraySettings()
				if on {
					a.setStatus("Auto-connect on")
				} else {
					a.setStatus("Auto-connect off")
				}
			case "wifitoggle":
				a.mu.Lock()
				a.wifiMode = !a.wifiMode
				wifiOn := a.wifiMode
				a.mu.Unlock()
				a.saveTraySettings()
				if wifiOn {
					a.setStatus("Wi-Fi mode on - set phone IP & token before connecting")
				} else {
					a.setStatus("Wi-Fi mode off - USB mode active")
				}
			case "wificonfig":
				a.showWifiConfigDialog()
			case "openlog":
				a.openLog()
			case "exit":
				a.mu.Lock()
				a.quitting = true
				a.mu.Unlock()
				a.doStop(true)
				a.saveTraySettings()
				procPostMessageW.Call(uintptr(a.hwnd), WM_DESTROY_TRAY, 0, 0)
				return
			}
		case ev := <-a.eventCh:
			a.handleEvent(ev)
		case <-ticker.C:
			a.autoTick()
		}
	}
}

func (a *trayApp) toggle() {
	a.mu.Lock()
	running, starting, stopping := a.running, a.starting, a.stopping
	a.mu.Unlock()
	if stopping {
		return
	}
	if running || starting {
		a.doStop(true)
		return
	}
	a.doStart(true)
}

func (a *trayApp) autoTick() {
	if _, err := findDevice(); err != nil {
		a.mu.Lock()
		now := time.Now()
		if a.phoneConnected || a.deviceAbsentSince.IsZero() {
			a.phoneConnected = false
			a.deviceAbsentSince = now
		}
		// Only a real unplug clears the "paused after manual stop/error"
		// latch. A brief adb blip right after Disconnect must not make
		// auto-connect immediately reconnect behind the user's back.
		if now.Sub(a.deviceAbsentSince) >= 4*time.Second {
			a.autoPaused = false
		}
		busy := a.running || a.starting || a.stopping || a.restoring
		auto := a.autoConnect
		a.mu.Unlock()
		if auto && !busy {
			a.setStatus("Waiting for phone")
		}
		return
	}

	a.mu.Lock()
	wasPresent := a.phoneConnected
	absentFor := time.Duration(0)
	if !a.deviceAbsentSince.IsZero() {
		absentFor = time.Since(a.deviceAbsentSince)
	}
	a.phoneConnected = true
	a.deviceAbsentSince = time.Time{}
	if !wasPresent && absentFor >= 4*time.Second {
		a.autoPaused = false
	}
	auto, paused, busy := a.autoConnect, a.autoPaused, a.running || a.starting || a.stopping || a.restoring
	a.mu.Unlock()
	if !auto || paused || busy {
		return
	}
	a.doStart(false)
}

func (a *trayApp) doStart(manual bool) {
	a.mu.Lock()
	if manual {
		a.autoPaused = false
		a.lastNotify = ""
	}
	a.mu.Unlock()

	a.mu.Lock()
	if a.running || a.starting || a.stopping {
		a.mu.Unlock()
		return
	}
	a.starting = true
	a.mu.Unlock()

	// Read Wi-Fi settings once at start so the whole function uses a consistent snapshot.
	a.mu.Lock()
	wifiMode := a.wifiMode
	wifiIP := strings.TrimSpace(a.wifiIP)
	wifiToken := a.wifiToken
	a.mu.Unlock()

	a.beginLoading("Connecting...")
	ok := false
	defer func() {
		if !ok {
			a.mu.Lock()
			a.starting = false
			a.mu.Unlock()
			a.endLoading()
		}
	}()

	a.setStatus("Checking phone...")
	if wifiMode {
		if err := probePhoneProxyWifi(wifiIP); err != nil {
			a.mu.Lock()
			a.autoPaused = true
			a.mu.Unlock()
			a.endLoading()
			a.setStatus("Cannot reach phone on Wi-Fi")
			a.notify("PCTether", "Cannot reach the phone at "+wifiIP+".\nMake sure Wi-Fi mode is ON on the phone and both devices are on the same network.", NIIF_WARNING)
			return
		}
	} else {
		if _, err := findDevice(); err != nil {
			a.endLoading()
			a.setStatus("Phone not connected")
			a.notify("PCTether", "Phone not connected. Connect the phone with USB debugging enabled, then try again.", NIIF_WARNING)
			return
		}
		if err := ensureNotRunning(); err != nil {
			a.mu.Lock()
			a.autoPaused = true
			a.mu.Unlock()
			a.endLoading()
			a.setStatus("PCTether is already running")
			a.notify("PCTether", "Another PCTether tunnel is already running.", NIIF_WARNING)
			return
		}
		if err := probePhoneProxy(); err != nil {
			a.mu.Lock()
			a.autoPaused = true
			a.mu.Unlock()
			a.endLoading()
			a.setStatus("Start PCTether on phone")
			a.notify("PCTether", "Start PCTether on the phone, then connect again.", NIIF_WARNING)
			return
		}
	}
	if err := ensureNotRunning(); err != nil {
		a.mu.Lock()
		a.autoPaused = true
		a.mu.Unlock()
		a.endLoading()
		a.setStatus("PCTether is already running")
		a.notify("PCTether", "Another PCTether tunnel is already running.", NIIF_WARNING)
		return
	}

	a.cancelRestoreForConnect()
	a.cleanupLeftover()
	a.pausePreviousTether()

	exe, err := os.Executable()
	if err != nil {
		a.restorePreviousTether()
		a.endLoading()
		a.setStatus("Could not locate pctether.exe")
		a.notify("PCTether", "Could not locate pctether.exe.", NIIF_ERROR)
		return
	}

	// Build tunnel args: USB mode or Wi-Fi mode.
	var tunnelArgs []string
	if wifiMode {
		if wifiIP == "" || wifiToken == "" {
			a.endLoading()
			a.setStatus("Set phone IP & token first")
			a.notify("PCTether", "Wi-Fi mode is on but phone IP or token is not set.\nRight-click → Set Phone IP & Token...", NIIF_WARNING)
			return
		}
		tunnelArgs = []string{"up", "--wifi", wifiIP, "--token", wifiToken}
	} else {
		tunnelArgs = []string{"up"}
	}
	tunnelLog := filepath.Join(pctetherDataDir(), "tunnel.log")
	lf, err := os.OpenFile(tunnelLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		a.restorePreviousTether()
		a.endLoading()
		a.setStatus("Could not open tunnel log")
		a.notify("PCTether", "Could not open the tunnel log file:\n"+err.Error(), NIIF_ERROR)
		return
	}
	cmd := exec.Command(exe, tunnelArgs...)
	cmd.Dir = filepath.Dir(exe)
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	a.setStatus("Starting tunnel...")
	if err := cmd.Start(); err != nil {
		_ = lf.Close()
		a.mu.Lock()
		a.autoPaused = true
		a.mu.Unlock()
		a.restorePreviousTether()
		a.endLoading()
		a.setStatus("Could not start tunnel")
		a.notify("PCTether", "Could not start the tunnel:\n"+err.Error(), NIIF_ERROR)
		return
	}
	_ = lf.Close()

	ctx, cancel := context.WithCancel(context.Background())
	exitCh := make(chan error, 1)
	a.mu.Lock()
	a.child = cmd
	a.childExitCh = exitCh
	a.startCancel = cancel
	a.mu.Unlock()

	go a.watchChild(cmd, exitCh)
	go a.watchReady(ctx)
	ok = true
}

func (a *trayApp) watchChild(cmd *exec.Cmd, exitCh chan<- error) {
	err := cmd.Wait()
	exitCh <- err
	a.eventCh <- trayEvent{kind: "exited", err: err}
}

func (a *trayApp) watchReady(ctx context.Context) {
	deadline := time.Now().Add(35 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			a.eventCh <- trayEvent{kind: "ready_timeout"}
			return
		}
		st, err := readStateFile()
		if err != nil {
			continue
		}
		info, err := queryStatus(st)
		if err == nil && info.Status == "running" {
			a.eventCh <- trayEvent{kind: "ready"}
			return
		}
	}
}

func (a *trayApp) handleEvent(ev trayEvent) {
	switch ev.kind {
	case "ready":
		a.mu.Lock()
		connected := a.starting && !a.stopping
		if connected {
			a.starting = false
			a.running = true
		}
		a.mu.Unlock()
		if connected {
			a.endLoading()
			a.setStatus("Connected")
			a.notify("PCTether", "Connected - internet tunnel is up.", NIIF_INFO)
		}
	case "ready_timeout":
		a.mu.Lock()
		starting := a.starting
		a.mu.Unlock()
		if starting {
			a.endLoading()
			a.setStatus("Tunnel is taking longer than expected")
			a.notify("PCTether", "The tunnel is taking longer than expected. Check the log if it does not connect.", NIIF_WARNING)
		}
	case "exited":
		a.handleChildExit(ev.err)
	case "restored":
		a.mu.Lock()
		wasRestoring := a.restoring
		a.restoring = false
		a.restoreCancel = nil
		a.restoreDone = nil
		a.mu.Unlock()
		if !wasRestoring {
			return
		}
		if ev.err == nil {
			a.setStatus("Network restored - internet OK")
			a.notify("PCTether", "Disconnected - network restored, internet is back.", NIIF_INFO)
		} else {
			a.setStatus("Network restore timed out")
			a.notify("PCTether", "Disconnected, but the fallback connection did not reconnect. Reconnect the phone or check your network.", NIIF_WARNING)
		}
	}
}

func (a *trayApp) handleChildExit(err error) {
	a.mu.Lock()
	if a.child == nil {
		a.mu.Unlock()
		return
	}
	wasStopping := a.stopping
	a.child = nil
	a.childExitCh = nil
	a.running = false
	a.starting = false
	a.stopping = false
	cancel := a.startCancel
	a.startCancel = nil
	a.autoPaused = true
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if wasStopping {
		return
	}

	a.endLoading()
	if _, derr := findDevice(); derr != nil {
		a.setStatus("Phone disconnected - waiting")
		a.notify("PCTether", "Phone disconnected - waiting for it to reconnect.", NIIF_WARNING)
	} else {
		a.setStatus("Connection lost - click tray icon to retry")
		a.notify("PCTether", "Connection to the phone was lost. Check PCTether on the phone, then click the tray icon to retry.", NIIF_WARNING)
	}
	log.Printf("tunnel exited unexpectedly: %v", err)
	a.cleanupLeftover()
	a.restorePreviousTether()
}

func (a *trayApp) doStop(manual bool) {
	a.mu.Lock()
	if a.stopping {
		a.mu.Unlock()
		return
	}
	if manual {
		a.autoPaused = true
	}
	if !a.running && !a.starting && a.child == nil {
		a.mu.Unlock()
		a.endLoading()
		a.restorePreviousTether()
		return
	}
	a.stopping = true
	cancel := a.startCancel
	child := a.child
	exitCh := a.childExitCh
	a.mu.Unlock()

	a.endLoading()
	a.setStatus("Stopping...")
	if cancel != nil {
		cancel()
	}
	_ = cmdDown()

	if child != nil && child.Process != nil {
		if exitCh != nil {
			select {
			case <-exitCh:
			case <-time.After(5 * time.Second):
				_ = child.Process.Kill()
				select {
				case <-exitCh:
				case <-time.After(3 * time.Second):
				}
			}
		} else {
			_ = child.Process.Kill()
		}
	}

	a.mu.Lock()
	a.child = nil
	a.childExitCh = nil
	a.startCancel = nil
	a.running = false
	a.starting = false
	a.stopping = false
	a.mu.Unlock()

	a.cleanupLeftover()
	a.restorePreviousTether()
}

func probePhoneProxy() error {
	serial, err := findDevice()
	if err != nil {
		return err
	}
	m := &ADBManager{deviceSerial: serial}
	if err := m.forwardSpec(forwardSpec); err != nil {
		return err
	}
	defer m.RemoveForward()
	c, err := net.DialTimeout("tcp", socksAddr, 2*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	return socks5Greeting(c)
}

func probePhoneProxyWifi(ip string) error {
	addr := net.JoinHostPort(ip, fmt.Sprintf("%d", 1080))
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return fmt.Errorf("cannot reach phone at %s: %w", addr, err)
	}
	defer c.Close()
	return nil
}

func (a *trayApp) cleanupLeftover() {
	_ = os.Remove(stateFilePath())
	removePCTetherAdapter()
	serial, _ := findDevice()
	m := &ADBManager{deviceSerial: serial}
	m.RemoveForward()
}

func (a *trayApp) openLog() {
	path := trayLogPath
	if path == "" {
		path = filepath.Join(pctetherDataDir(), "tray.log")
	}
	if _, err := os.Stat(path); err != nil {
		path = filepath.Join(pctetherDataDir(), "tunnel.log")
	}
	if _, err := os.Stat(path); err != nil {
		a.notify("PCTether", "No log file yet.", NIIF_INFO)
		return
	}
	_ = exec.Command("notepad.exe", path).Start()
}

// showWifiConfigDialog shows a simple InputBox-style dialog for entering
// the phone IP and token. It uses a MessageBox with a pre-filled text that the
// user edits by showing an input prompt via the Windows scripting host
// (mshta/VBScript InputBox) so we don't need a full custom dialog.
// This keeps the code simple while giving the user a proper text field.
func (a *trayApp) showWifiConfigDialog() {
	a.mu.Lock()
	currentIP := a.wifiIP
	currentToken := a.wifiToken
	a.mu.Unlock()

	newIP := wifiInputBox("Enter phone Wi-Fi IP (shown in PCTether app on phone):", currentIP)
	if newIP == "" {
		// User cancelled or left blank — only skip if they cancelled (empty
		// means cancelled from our helper). Don't clear a valid existing IP.
		if currentIP != "" {
			return
		}
	}

	newToken := wifiInputBox("Enter 4-digit token (shown in PCTether app on phone):", currentToken)
	if newToken == "" {
		if currentToken != "" {
			return
		}
	}

	a.mu.Lock()
	if newIP != "" {
		a.wifiIP = newIP
	}
	if newToken != "" {
		a.wifiToken = newToken
	}
	ip := a.wifiIP
	a.mu.Unlock()
	a.saveTraySettings()
	if ip != "" {
		a.setStatus("Wi-Fi: phone IP set to " + ip)
	}
}

// wifiInputBox shows a VBScript InputBox via cscript.exe — a simple text input
// that works on all Windows versions without extra dependencies.
func wifiInputBox(prompt, defaultVal string) string {
	script := fmt.Sprintf(`Dim r : r = InputBox("%s", "PCTether Wi-Fi Setup", "%s") : WScript.Echo r`,
		strings.ReplaceAll(prompt, `"`, `'`),
		strings.ReplaceAll(defaultVal, `"`, `'`),
	)
	tmp, err := os.CreateTemp("", "pctether_input_*.vbs")
	if err != nil {
		return ""
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(script); err != nil {
		tmp.Close()
		return ""
	}
	tmp.Close()

	cmd := exec.Command("cscript", "//NoLogo", tmp.Name())
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: false}
	result, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(result), "\r\n"))
}
