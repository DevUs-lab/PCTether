//go:build windows

package main

// tunDevice returns the tun2socks device string for Windows.
// tun2socks accepts "wintun://AdapterName" for Wintun adapters.
func tunDevice(adp Adapter) string {
	return "wintun://" + adapterName
}
