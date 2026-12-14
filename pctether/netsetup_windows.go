//go:build windows

package main

import (
	"fmt"
	"os/exec"

	"golang.zx2c4.com/wintun"
)

// WintunAdapter implements Adapter using the Wintun layer-3 driver.
// wintun.dll must be next to the executable.
type WintunAdapter struct {
	name    string
	adapter *wintun.Adapter
	session wintun.Session
}

func NewAdapter() Adapter { return &WintunAdapter{} }

func (a *WintunAdapter) Create(name string) error {
	a.name = name
	adp, err := wintun.CreateAdapter(name, "PCTether", nil)
	if err != nil {
		return fmt.Errorf("wintun.CreateAdapter: %w", err)
	}
	a.adapter = adp

	sess, err := adp.StartSession(0x400000) // 4 MB ring buffer
	if err != nil {
		adp.Close()
		return fmt.Errorf("wintun StartSession: %w", err)
	}
	a.session = sess
	return nil
}

func (a *WintunAdapter) ConfigureIP(ip, cidr string, mtu int) error {
	// Use netsh to set static IP — no DHCP server needed for Wintun (layer-3).
	return run("netsh", "interface", "ip", "set", "address",
		"name="+a.name, "static", ip, cidrToMask(cidr), "10.1.19.1")
}

func (a *WintunAdapter) AddRoutes() error {
	// Delete any existing default route via our adapter, then add one with low metric.
	_ = run("route", "delete", "0.0.0.0", "mask", "0.0.0.0")
	return run("route", "add", "0.0.0.0", "mask", "0.0.0.0", "10.1.19.1", "metric", "1")
}

func (a *WintunAdapter) SetDNS(relayIP string) error {
	return run("netsh", "interface", "ip", "set", "dns",
		"name="+a.name, "static", relayIP)
}

func (a *WintunAdapter) FD() uintptr {
	// Wintun uses its own read/write API, not a raw fd.
	// tun2socks on Windows uses the wintun.Session directly.
	// Return 0; the tunnel engine uses WindowsSession() instead.
	return 0
}

func (a *WintunAdapter) WindowsSession() wintun.Session { return a.session }

func (a *WintunAdapter) Cleanup() {
	if a.session != (wintun.Session{}) {
		a.session.End()
	}
	if a.adapter != nil {
		a.adapter.Close()
		a.adapter = nil
	}
	_ = run("route", "delete", "0.0.0.0", "mask", "0.0.0.0")
}

// cidrToMask converts a prefix length string ("24") to dotted-decimal mask.
func cidrToMask(prefix string) string {
	masks := map[string]string{
		"8": "255.0.0.0", "16": "255.255.0.0",
		"24": "255.255.255.0", "32": "255.255.255.255",
	}
	if m, ok := masks[prefix]; ok {
		return m
	}
	return "255.255.255.0"
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %s", name, args, out)
	}
	return nil
}
