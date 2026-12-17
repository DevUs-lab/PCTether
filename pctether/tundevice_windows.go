//go:build windows

package main

// tunDevice returns the tun2socks device string for Windows.
// We pass the GUID so tun2socks reuses the Wintun adapter we
// already created (and configured the IP on) in Create().
func tunDevice(adp Adapter) string {
	wa := adp.(*WintunAdapter)
	return "tun://" + adapterName + "?GUID=" + wa.GUIDString()
}
