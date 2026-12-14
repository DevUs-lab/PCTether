//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"time"
)

// WintunAdapter implements Adapter for Windows.
// tun2socks creates the Wintun device itself when given "tun://PCTether".
// This struct only handles IP configuration, routing, and DNS —
// things that must happen AFTER the engine has brought the interface up.
type WintunAdapter struct {
	name    string
	cleaned bool
}

func NewAdapter() Adapter { return &WintunAdapter{} }

// Create on Windows is a no-op — tun2socks owns the Wintun device.
// We just store the name so the other methods know which interface to configure.
func (a *WintunAdapter) Create(name string) error {
	a.name = name
	return nil
}

// ConfigureIP sets a static IPv4 address on the Wintun interface.
// Must be called after engine.Start() has brought the interface up.
func (a *WintunAdapter) ConfigureIP(ip, cidr string, mtu int) error {
	mask := cidrToMask(cidr)
	// Remove any existing address first (ignore error if none)
	_ = run("netsh", "interface", "ip", "set", "address",
		"name="+a.name, "source=static",
		"address="+ip, "mask="+mask, "gateway=10.1.19.1")
	return nil
}

// AddRoutes installs the split-default routes.
// 0.0.0.0/1 + 128.0.0.0/1 together override the existing default route
// without deleting it, so cleanup can simply delete these two routes.
func (a *WintunAdapter) AddRoutes() error {
	// Get the interface index for our adapter
	idx, err := getInterfaceIndex(a.name)
	if err != nil {
		return fmt.Errorf("getInterfaceIndex: %w", err)
	}
	if err := run("route", "add", "0.0.0.0", "mask", "128.0.0.0",
		"10.1.19.1", "if", idx, "metric", "1"); err != nil {
		return err
	}
	return run("route", "add", "128.0.0.0", "mask", "128.0.0.0",
		"10.1.19.1", "if", idx, "metric", "1")
}

// SetDNS sets the DNS server for the adapter to our relay IP.
func (a *WintunAdapter) SetDNS(relayIP string) error {
	return run("netsh", "interface", "ip", "set", "dns",
		"name="+a.name, "source=static", "address="+relayIP, "register=none")
}

// FD is not used on Windows (tun2socks owns the Wintun session).
func (a *WintunAdapter) FD() uintptr { return 0 }

// Cleanup removes routes and DNS. The Wintun device is destroyed by tun2socks.
func (a *WintunAdapter) Cleanup() {
	if a.cleaned {
		return
	}
	a.cleaned = true
	_ = run("route", "delete", "0.0.0.0", "mask", "128.0.0.0")
	_ = run("route", "delete", "128.0.0.0", "mask", "128.0.0.0")
	// Reset DNS to DHCP
	_ = run("netsh", "interface", "ip", "set", "dns",
		"name="+a.name, "source=dhcp")
}

// getInterfaceIndex returns the Windows interface index as a string.
func getInterfaceIndex(name string) (string, error) {
	// Retry a few times — the interface may not be visible immediately after engine.Start
	for i := 0; i < 10; i++ {
		out, err := exec.Command("powershell", "-NoProfile", "-Command",
			fmt.Sprintf(`(Get-NetAdapter -Name '%s' -ErrorAction SilentlyContinue).ifIndex`, name),
		).Output()
		if err == nil {
			idx := string(out)
			// trim whitespace/newlines
			for _, c := range []string{"\r", "\n", " "} {
				idx = replaceAll(idx, c, "")
			}
			if idx != "" && idx != "0" {
				return idx, nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", fmt.Errorf("interface %q not found", name)
}

func replaceAll(s, old, new string) string {
	result := ""
	for i := 0; i < len(s); {
		if i+len(old) <= len(s) && s[i:i+len(old)] == old {
			result += new
			i += len(old)
		} else {
			result += string(s[i])
			i++
		}
	}
	return result
}

// cidrToMask converts a prefix length string to dotted-decimal mask.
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
