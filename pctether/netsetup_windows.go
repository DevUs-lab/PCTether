//go:build windows

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const adapterName = "PCTether"

// WintunAdapter implements Adapter for Windows.
// tun2socks creates the Wintun device itself when given "tun://PCTether".
// This struct validates prerequisites and handles IP, routing and DNS after
// the engine has brought the interface up.
type WintunAdapter struct {
	name    string
	idx     string
	cleaned bool

	hostRouteIP      string
	hostRouteIface   string
	hostRouteNextHop string
	hostRouteAdded   bool
}

func NewAdapter() Adapter { return &WintunAdapter{} }

// Create checks the Windows prerequisites up front so the user gets a clear
// error (and clean state) instead of a fatal error inside tun2socks.
func (a *WintunAdapter) Create(name string) error {
	a.name = name

	if !windows.GetCurrentProcessToken().IsElevated() {
		return fmt.Errorf("administrator privileges required - run pctether from an elevated PowerShell/Command Prompt")
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	dll := filepath.Join(filepath.Dir(exe), "wintun.dll")
	if _, err := os.Stat(dll); err != nil {
		return fmt.Errorf("wintun.dll not found next to %s - download it from https://wintun.net and place it beside pctether.exe", exe)
	}

	// Another tether adapter already holding our static IP would make
	// CreateUnicastIpAddressEntry fail later with an opaque error.
	if other := conflictingIPv4Adapter(name, adapterIP); other != "" {
		return fmt.Errorf("IP %s is already assigned to adapter %q - disable that adapter or close the other tethering app before starting PCTether", adapterIP, other)
	}
	return nil
}

func conflictingIPv4Adapter(adapterName, ip string) string {
	target := net.ParseIP(ip).To4()
	if target == nil {
		return ""
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Name == adapterName {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var x net.IP
			switch v := a.(type) {
			case *net.IPNet:
				x = v.IP
			case *net.IPAddr:
				x = v.IP
			}
			if x != nil && x.To4() != nil && x.To4().Equal(target) {
				return iface.Name
			}
		}
	}
	return ""
}

// ConfigureIP assigns 10.1.19.2/24 using CreateUnicastIpAddressEntry, which
// works on Wintun layer-3 adapters where netsh/New-NetIPAddress can fail.
func (a *WintunAdapter) ConfigureIP(ip, cidr string, mtu int) error {
	if _, err := waitInterface(a.name, 10*time.Second); err != nil {
		return err
	}

	mask := cidrToMask(cidr)
	// Stop Windows from keeping a DHCP/APIPA address on the Wintun adapter
	// and make sure the MTU is what the plan specifies.
	_ = runPS(fmt.Sprintf("Set-NetIPInterface -InterfaceAlias '%s' -AddressFamily IPv4 -Dhcp Disabled -NlMtuBytes %d -ErrorAction SilentlyContinue", a.name, mtu))

	var lastErr error
	for i := 0; i < 10; i++ {
		if err := setIPViaMIB(a.name, ip, mask); err != nil {
			lastErr = err
		} else if hasIPv4(a.name, ip) {
			break
		}

		// Fallback after a few tries: PowerShell New-NetIPAddress.
		if i == 4 {
			cmd := fmt.Sprintf("New-NetIPAddress -InterfaceAlias '%s' -AddressFamily IPv4 -IPAddress '%s' -PrefixLength %d -ErrorAction Stop | Out-Null",
				a.name, ip, prefixLen(cidr))
			if err := runPS(cmd); err != nil && !strings.Contains(strings.ToLower(err.Error()), "already exists") {
				lastErr = err
			}
			if hasIPv4(a.name, ip) {
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !hasIPv4(a.name, ip) {
		if lastErr == nil {
			lastErr = fmt.Errorf("address %s not present on %s after configuration", ip, a.name)
		}
		return fmt.Errorf("configure %s on %s: %w", ip, a.name, lastErr)
	}
	// Wait until duplicate-address detection completes so the DNS relay can
	// bind to this IP right away and sockets can use it as source address.
	if !waitIPv4Preferred(a.name, ip, 5*time.Second) {
		return fmt.Errorf("address %s on %s did not become Preferred (DAD still pending?)", ip, a.name)
	}
	return nil
}

// AddHostRoute adds a /32 route to the phone through the original default
// gateway and interface. This must run before AddRoutes so the tunnel's
// catch-all routes never capture traffic to the phone itself.
func (a *WintunAdapter) AddHostRoute(ip string) error {
	ourIdx, err := getInterfaceIndex(a.name)
	if err != nil {
		return err
	}
	// Find-NetRoute uses the same route lookup as the TCP/IP stack, so it
	// picks the real interface/next hop for the phone (LAN, Wi-Fi hotspot,
	// on-link subnet or VPN) instead of guessing from default routes. Fall
	// back to the lowest-metric default route if no specific match is found.
	script := fmt.Sprintf(`$ip = '%s'
$ours = [int]%s
$route = Find-NetRoute -RemoteIPAddress $ip -ErrorAction SilentlyContinue |
  Where-Object { $_.PSObject.Properties['NextHop'] -ne $null -and [int]$_.InterfaceIndex -ne $ours } |
  Select-Object -First 1
if ($null -eq $route) {
  $route = Get-NetRoute -DestinationPrefix '0.0.0.0/0' -AddressFamily IPv4 -PolicyStore ActiveStore -ErrorAction SilentlyContinue |
    Where-Object { [int]$_.ifIndex -ne $ours } |
    ForEach-Object {
      $im = (Get-NetIPInterface -InterfaceIndex $_.ifIndex -AddressFamily IPv4 -ErrorAction SilentlyContinue).InterfaceMetric
      if ($null -eq $im) { $im = 0 }
      [pscustomobject]@{ InterfaceIndex = [int]$_.ifIndex; NextHop = $_.NextHop; Score = [int]$_.RouteMetric + [int]$im }
    } |
    Sort-Object Score | Select-Object -First 1
}
if ($null -ne $route) { "$($route.InterfaceIndex)|$($route.NextHop)" }`, ip, ourIdx)
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return fmt.Errorf("find original route for %s: %w", ip, err)
	}
	fields := strings.Split(strings.TrimSpace(string(out)), "|")
	if len(fields) != 2 || fields[0] == "" || fields[1] == "" {
		return fmt.Errorf("no original IPv4 route found to reach phone %s", ip)
	}
	idx := fields[0]
	gateway := fields[1]
	nextHop := gateway
	// On-link routes (including the hotspot case where the default gateway
	// is the phone itself) are installed with next hop 0.0.0.0.
	if gateway == "0.0.0.0" || gateway == ip {
		nextHop = "0.0.0.0"
	}
	cmd := fmt.Sprintf("New-NetRoute -DestinationPrefix '%s/32' -InterfaceIndex %s -NextHop '%s' -RouteMetric 1 -PolicyStore ActiveStore -ErrorAction Stop | Out-Null", ip, idx, nextHop)
	if err := runPS(cmd); err != nil {
		return fmt.Errorf("add host route to %s via %s if %s: %w", ip, nextHop, idx, err)
	}
	a.hostRouteIP = ip
	a.hostRouteIface = idx
	a.hostRouteNextHop = nextHop
	a.hostRouteAdded = true
	return nil
}

// AddRoutes installs the default route 0.0.0.0/0 via 10.1.19.1 on this
// adapter with a low metric, leaving the original default route intact.
func (a *WintunAdapter) AddRoutes() error {
	idx, err := getInterfaceIndex(a.name)
	if err != nil {
		return fmt.Errorf("getInterfaceIndex: %w", err)
	}
	a.idx = idx

	if err := setInterfaceMetric(a.name, 1); err != nil {
		return fmt.Errorf("set interface metric: %w", err)
	}

	// The /0 route provides the gateway shown by Get-NetIPConfiguration.
	// The split /1 routes are a belt-and-braces guarantee that all IPv4
	// traffic uses this adapter even if another default route has a lower
	// metric.
	routes := [][2]string{
		{"0.0.0.0", "0.0.0.0"},
		{"0.0.0.0", "128.0.0.0"},
		{"128.0.0.0", "128.0.0.0"},
	}
	for _, r := range routes {
		err = run("route", "add", r[0], "mask", r[1], gatewayIP,
			"if", idx, "metric", "1")
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "already exists") {
			return err
		}
	}
	return nil
}

// SetDNS points the adapter's DNS server at our relay IP.
func (a *WintunAdapter) SetDNS(relayIP string) error {
	var lastErr error
	for i := 0; i < 10; i++ {
		err := run("netsh", "interface", "ipv4", "set", "dns",
			"name="+a.name, "source=static", "address="+relayIP, "register=none")
		if err == nil {
			if dnsServersContain(a.name, relayIP) {
				return nil
			}
			lastErr = fmt.Errorf("DNS %s not applied on %s", relayIP, a.name)
		} else {
			lastErr = err
		}
		time.Sleep(300 * time.Millisecond)
	}
	return lastErr
}

// FD is not used on Windows (tun2socks owns the Wintun session).
func (a *WintunAdapter) FD() uintptr { return 0 }

// Cleanup removes our default route and resets DNS to DHCP while the adapter
// still exists. The Wintun device itself is destroyed by engine.Stop().
func (a *WintunAdapter) Cleanup() {
	if a.cleaned || a.name == "" {
		return
	}
	a.cleaned = true
	// Reset the adapter's DNS first, then remove the catch-all routes before
	// the phone's host route so phone traffic is never captured by the TUN.
	_ = run("netsh", "interface", "ipv4", "set", "dns",
		"name="+a.name, "source=dhcp")
	if a.idx != "" {
		for _, r := range [][2]string{
			{"0.0.0.0", "0.0.0.0"},
			{"0.0.0.0", "128.0.0.0"},
			{"128.0.0.0", "128.0.0.0"},
		} {
			_ = run("route", "delete", r[0], "mask", r[1], gatewayIP, "if", a.idx)
		}
	}
	if a.hostRouteAdded && a.hostRouteIP != "" {
		nextHop := a.hostRouteNextHop
		if nextHop == "" {
			nextHop = "0.0.0.0"
		}
		cmd := fmt.Sprintf("Remove-NetRoute -DestinationPrefix '%s/32' -InterfaceIndex %s -NextHop '%s' -PolicyStore ActiveStore -Confirm:$false -ErrorAction SilentlyContinue | Out-Null", a.hostRouteIP, a.hostRouteIface, nextHop)
		_ = runPS(cmd)
		_ = run("route", "delete", a.hostRouteIP, "mask", "255.255.255.255", "if", a.hostRouteIface)
		a.hostRouteAdded = false
	}
}

func waitInterface(name string, timeout time.Duration) (*net.Interface, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		iface, err := net.InterfaceByName(name)
		if err == nil {
			return iface, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("interface %q not found after %s: %w", name, timeout, lastErr)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func getInterfaceIndex(name string) (string, error) {
	iface, err := waitInterface(name, 5*time.Second)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(iface.Index), nil
}

func hasIPv4(name, ip string) bool {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return false
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		var x net.IP
		switch v := a.(type) {
		case *net.IPNet:
			x = v.IP
		case *net.IPAddr:
			x = v.IP
		}
		if x != nil && x.To4() != nil && x.String() == ip {
			return true
		}
	}
	return false
}

func setInterfaceMetric(name string, metric int) error {
	err := runPS(fmt.Sprintf("Set-NetIPInterface -InterfaceAlias '%s' -AddressFamily IPv4 -InterfaceMetric %d -AutomaticMetric Disabled -ErrorAction Stop", name, metric))
	if err != nil {
		return err
	}
	return nil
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

func prefixLen(cidr string) int {
	if n, err := strconv.Atoi(cidr); err == nil && n >= 0 && n <= 32 {
		return n
	}
	return 24
}

func waitIPv4Preferred(name, ip string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if ipv4AddressState(name, ip) == "Preferred" {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func ipv4AddressState(name, ip string) string {
	cmd := fmt.Sprintf("(Get-NetIPAddress -InterfaceAlias '%s' -IPAddress '%s' -AddressFamily IPv4 -ErrorAction SilentlyContinue | Select-Object -First 1).AddressState", name, ip)
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", cmd).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func dnsServersContain(name, ip string) bool {
	cmd := fmt.Sprintf("(Get-DnsClientServerAddress -InterfaceAlias '%s' -AddressFamily IPv4 -ErrorAction SilentlyContinue).ServerAddresses -join ','", name)
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", cmd).Output()
	if err != nil {
		return false
	}
	for _, s := range strings.Split(strings.TrimSpace(string(out)), ",") {
		if strings.TrimSpace(s) == ip {
			return true
		}
	}
	return false
}

// runPS runs a PowerShell command and returns any error.
func runPS(cmd string) error {
	return runPSCtx(context.Background(), cmd)
}

// runPSCtx runs a PowerShell command and stops it if ctx is cancelled.
func runPSCtx(ctx context.Context, cmd string) error {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", cmd).CombinedOutput()
	if err != nil {
		return fmt.Errorf("powershell: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}
