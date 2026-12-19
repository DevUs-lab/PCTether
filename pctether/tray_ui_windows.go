//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Small "connecting" popup shown near the notification area while the tunnel
// is starting. It is created on the tray UI thread (LockOSThread is held for
// the whole lifetime of cmdTray), driven by WM_LOADING posted from the tunnel
// manager goroutine.

const (
	WM_CREATE  = 0x0001
	WM_TIMER   = 0x0113
	WM_SETFONT = 0x0030
	WM_LOADING = WM_APP + 4

	WS_POPUP         = 0x80000000
	WS_CHILD         = 0x40000000
	WS_VISIBLE       = 0x10000000
	WS_BORDER        = 0x00800000
	WS_EX_TOPMOST    = 0x00000008
	WS_EX_TOOLWINDOW = 0x00000080
	WS_EX_NOACTIVATE = 0x08000000

	SW_SHOWNOACTIVATE = 4

	SPI_GETWORKAREA  = 0x0030
	COLOR_WINDOW     = 5
	DEFAULT_GUI_FONT = 17

	PBM_SETRANGE = 0x0401
	PBM_SETPOS   = 0x0402
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

var (
	procGetSysColorBrush      = user32DLL.NewProc("GetSysColorBrush")
	procSystemParametersInfoW = user32DLL.NewProc("SystemParametersInfoW")
	procSendMessageW          = user32DLL.NewProc("SendMessageW")
	procSetTimer              = user32DLL.NewProc("SetTimer")
	procKillTimer             = user32DLL.NewProc("KillTimer")
	procSetWindowTextW        = user32DLL.NewProc("SetWindowTextW")

	procGetStockObject = windows.NewLazySystemDLL("gdi32.dll").NewProc("GetStockObject")

	loadingHWND       windows.Handle
	loadingLabel      windows.Handle
	loadingBar        windows.Handle
	loadingPos        int32
	loadingDir        int32 = 1
	loadingClassReady bool
	loadingWndProcCB  = windows.NewCallback(loadingWndProc)
)

func registerLoadingClass() {
	if loadingClassReady {
		return
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := windows.UTF16PtrFromString("PCTetherLoadingWindow")
	brush, _, _ := procGetSysColorBrush.Call(COLOR_WINDOW)
	wc := wndClassEx{
		cbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		style:         0x0001 | 0x0002,
		lpfnWndProc:   loadingWndProcCB,
		hInstance:     windows.Handle(hInstance),
		hbrBackground: windows.Handle(brush),
		lpszClassName: className,
	}
	atom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom != 0 {
		loadingClassReady = true
	}
}

func showLoadingUI(text string) {
	label := "Connecting: " + text
	if loadingHWND != 0 {
		if loadingLabel != 0 {
			p, _ := windows.UTF16PtrFromString(label)
			procSetWindowTextW.Call(uintptr(loadingLabel), uintptr(unsafe.Pointer(p)))
		}
		return
	}
	registerLoadingClass()
	if !loadingClassReady {
		return
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)

	var wa winRect
	procSystemParametersInfoW.Call(SPI_GETWORKAREA, 0, uintptr(unsafe.Pointer(&wa)), 0)
	const width, height = 300, 86
	x := int(wa.Right) - width - 16
	y := int(wa.Bottom) - height - 16
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}

	className, _ := windows.UTF16PtrFromString("PCTetherLoadingWindow")
	title, _ := windows.UTF16PtrFromString("PCTether Connecting")
	hwnd, _, _ := procCreateWindowExW.Call(
		WS_EX_TOPMOST|WS_EX_TOOLWINDOW|WS_EX_NOACTIVATE,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		WS_POPUP|WS_VISIBLE|WS_BORDER,
		uintptr(x), uintptr(y), width, height,
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return
	}
	loadingHWND = windows.Handle(hwnd)
	procShowWindow.Call(hwnd, SW_SHOWNOACTIVATE)

	font, _, _ := procGetStockObject.Call(DEFAULT_GUI_FONT)
	staticCls, _ := windows.UTF16PtrFromString("STATIC")
	labelPtr, _ := windows.UTF16PtrFromString(label)
	lbl, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(staticCls)),
		uintptr(unsafe.Pointer(labelPtr)),
		WS_CHILD|WS_VISIBLE,
		16, 12, 268, 24,
		hwnd, 0, hInstance, 0,
	)
	if lbl != 0 {
		loadingLabel = windows.Handle(lbl)
		procSendMessageW.Call(lbl, WM_SETFONT, font, 1)
	}

	barCls, _ := windows.UTF16PtrFromString("msctls_progress32")
	bar, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(barCls)),
		0,
		WS_CHILD|WS_VISIBLE,
		16, 46, 268, 18,
		hwnd, 0, hInstance, 0,
	)
	if bar != 0 {
		loadingBar = windows.Handle(bar)
		procSendMessageW.Call(bar, PBM_SETRANGE, 0, 100<<16)
		procSendMessageW.Call(bar, PBM_SETPOS, 0, 0)
	}
	loadingPos = 0
	loadingDir = 1
	procSetTimer.Call(hwnd, 1, 40, 0)
}

func hideLoadingUI() {
	if loadingHWND != 0 {
		procDestroyWindow.Call(uintptr(loadingHWND))
		loadingHWND = 0
		loadingLabel = 0
		loadingBar = 0
	}
}

func loadingWndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch uint32(message) {
	case WM_TIMER:
		if loadingBar != 0 {
			loadingPos += loadingDir * 5
			if loadingPos >= 100 {
				loadingPos = 100
				loadingDir = -1
			} else if loadingPos <= 0 {
				loadingPos = 0
				loadingDir = 1
			}
			procSendMessageW.Call(uintptr(loadingBar), PBM_SETPOS, uintptr(loadingPos), 0)
		}
		return 0
	case WM_DESTROY:
		procKillTimer.Call(hwnd, 1)
		if loadingHWND == windows.Handle(hwnd) {
			loadingHWND = 0
			loadingLabel = 0
			loadingBar = 0
		}
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return ret
}
