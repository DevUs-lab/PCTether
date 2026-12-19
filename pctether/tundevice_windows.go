//go:build windows

package main

// tunDevice returns the tun2socks device string for Windows.
// tun2socks uses the "tun" driver on all platforms; on Windows
// it internally uses Wintun (wintun.dll must be next to the exe).
func tunDevice(adp Adapter) string {
	return "tun://" + adapterName
}
