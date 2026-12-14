//go:build linux

package main

import "fmt"

// tunDevice returns the tun2socks device string for Linux.
// tun2socks accepts "fd://N" to use an already-open fd.
func tunDevice(adp Adapter) string {
	return fmt.Sprintf("fd://%d", adp.FD())
}
