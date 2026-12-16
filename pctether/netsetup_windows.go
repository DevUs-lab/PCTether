//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// WintunAdapter implements Adapter for Windows.
// tun2socks creates the Wintun device itself when given "tun://PCTether".
// This struct only handles IP configuration, routing, and DNS —
// things that happen AFTER the engine has brought the interface up.
type WintunAdapter struct {
	name    string
	cleaned bool
}

func NewAdapter() Adapter { return &WintunAdapter{} }

// Create on Windows is a no-op — tun2socks owns the Wintun device.
func (a *WintunAdapter) Create(name string) error {
	a.name = name
	return nil
}

// ConfigureIP sets a static IPv4 address on the Wintun interface.
// Must be called after engine.Start() has brought the interface up.
func (a *WintunAdapter) ConfigureIP(ip, cidr string, mtu int) error {
	prefix := cidrToPrefix(cidr)

	// Step 1: disable DHCP/APIPA so Windows stops auto-assigning 169.254.x.x
	_ = runPS(fmt.Sprintf(
		`Set-NetIPInterface -InterfaceAlias '%s' -Dhcp Disabled -ErrorAction SilentlyContinue`,
		a.name))

	// Step 2: remove any existing IPv4 addresses (ignore errors)
	_ = runPS(fmt.Sprintf(
		`Get-NetIPAddress -InterfaceAlias '%s' -AddressFamily IPv4 -ErrorAction SilentlyContinue | Remove-NetIPAddress -Confirm:$false -ErrorAction SilentlyContinue`,
		a.name))

	// Brief pause so removal propagates
	time.Sleep(300 * time.Millisecond)

	// Step 3: set our static IP
	err := runPS(fmt.Sprintf(
		`New-NetIPAddress -InterfaceAlias '%s' -IPAddress '%s' -PrefixLength %s -DefaultGateway '10.1.19.1' -ErrorAction Stop`,
		a.name, ip, prefix))
	if err != nil && (strings.Contains(err.Error(), "already") || strings.Contains(err.Error(), "duplicate")) {
		return nil
	}
	return err
}

// AddRoutes installs the split-default routes with metric 1 so they win
// over the existing default route without deleting it.
// Ignores "already exists" so re-running after a crash is safe.
func (a *WintunAdapter) AddRoutes() error {
	idx, err := getInterfaceIndex(a.name)
	if err != nil {
		return fmt.Errorf("getInterfaceIndex: %w", err)
	}
	err = run("route", "add", "0.0.0.0", "mask", "128.0.0.0",
		"10.1.19.1", "if", idx, "metric", "1")
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	err = run("route", "add", "128.0.0.0", "mask", "128.0.0.0",
		"10.1.19.1", "if", idx, "metric", "1")
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	return nil
}

// SetDNS sets the adapter's DNS server to our relay IP.
func (a *WintunAdapter) SetDNS(relayIP string) error {
	return runPS(fmt.Sprintf(
		`Set-DnsClientServerAddress -InterfaceAlias '%s' -ServerAddresses '%s' -ErrorAction Stop`,
		a.name, relayIP))
}

// FD is not used on Windows (tun2socks owns the Wintun session).
func (a *WintunAdapter) FD() uintptr { return 0 }

// Cleanup removes the split-default routes and resets DNS to DHCP.
// The Wintun device itself is destroyed by engine.Stop().
func (a *WintunAdapter) Cleanup() {
	if a.cleaned {
		return
	}
	a.cleaned = true
	_ = run("route", "delete", "0.0.0.0", "mask", "128.0.0.0")
	_ = run("route", "delete", "128.0.0.0", "mask", "128.0.0.0")
	_ = runPS(fmt.Sprintf(
		`Set-DnsClientServerAddress -InterfaceAlias '%s' -ResetServerAddresses -ErrorAction SilentlyContinue`,
		a.name))
}

// getInterfaceIndex returns the Windows interface index for the named adapter.
// Retries for up to 5 seconds since the adapter may take a moment to appear.
func getInterfaceIndex(name string) (string, error) {
	for i := 0; i < 10; i++ {
		out, err := exec.Command("powershell", "-NoProfile", "-Command",
			fmt.Sprintf(`(Get-NetAdapter -Name '%s' -ErrorAction SilentlyContinue).ifIndex`, name),
		).Output()
		if err == nil {
			idx := strings.TrimSpace(string(out))
			if idx != "" && idx != "0" {
				return idx, nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", fmt.Errorf("interface %q not found after 5s", name)
}

// cidrToMask converts a prefix-length string to a dotted-decimal subnet mask.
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

// cidrToPrefix returns the numeric prefix as-is (e.g. "24").
func cidrToPrefix(cidr string) string { return cidr }

// runPS runs a PowerShell command and returns any error.
func runPS(cmd string) error {
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", cmd).CombinedOutput()
	if err != nil {
		return fmt.Errorf("powershell: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}
