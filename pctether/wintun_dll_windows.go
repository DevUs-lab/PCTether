//go:build windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

func init() {
	// Ensure Windows can find wintun.dll by adding the exe's directory
	// to the DLL search path. This matters when pctether is started from
	// a different working directory (e.g. via test scripts).
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	exeDir := filepath.Dir(exePath)

	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setDllDirectory := kernel32.NewProc("SetDllDirectoryW")
	dirPtr, _ := syscall.UTF16PtrFromString(exeDir)
	setDllDirectory.Call(uintptr(unsafe.Pointer(dirPtr)))
}
