//go:build windows

package main

import (
	"fmt"
	"net"
	"os/exec"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wintun"
)

const adapterName = "PCTether"

// WintunAdapter implements Adapter for Windows.
// We create the Wintun adapter OURSELVES (before tun2socks),
// set the IP via CreateUnicastIpAddressEntry, then pass the
// adapter to tun2socks via its GUID so it reuses our adapter.
type WintunAdapter struct {
	name    string
	cleaned bool
	guid    windows.GUID
	adp     *wintun.Adapter
}

func NewAdapter() Adapter { return &WintunAdapter{} }

// Create creates the Wintun adapter and sets the IP immediately.
// By owning the adapter before tun2socks, we can set the IP
// on the NativeTun LUID directly after creation.
func (a *WintunAdapter) Create(name string) error {
	a.name = name

	// Use a fixed GUID so we always get the same adapter
	var err error
	a.guid, err = windows.GUIDFromString("{12345678-1234-5678-1234-567812345678}")
	if err != nil {
		return fmt.Errorf("GUIDFromString: %w", err)
	}

	// Create (or open existing) Wintun adapter
	a.adp, err = wintun.CreateAdapter(name, "PCTether", &a.guid)
	if err != nil {
		return fmt.Errorf("wintun.CreateAdapter: %w", err)
	}
	return nil
}

// ConfigureIP sets the IP using the adapter's LUID via CreateUnicastIpAddressEntry.
func (a *WintunAdapter) ConfigureIP(ip, cidr string, mtu int) error {
	if a.adp == nil {
		return fmt.Errorf("adapter not created")
	}
	mask := cidrToMask(cidr)
	luid := a.adp.LUID()
	return setIPViaLUID(luid, ip, mask)
}

// AddRoutes installs the split-default routes with metric 1.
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

// SetDNS sets the adapter's DNS server.
func (a *WintunAdapter) SetDNS(relayIP string) error {
	return run("netsh", "interface", "ipv4", "set", "dns",
		"name="+a.name, "source=static", "address="+relayIP, "register=none")
}

// FD is not used on Windows.
func (a *WintunAdapter) FD() uintptr { return 0 }

// GUIDString returns the GUID string for tun2socks device URL.
func (a *WintunAdapter) GUIDString() string {
	return fmt.Sprintf("{%08X-%04X-%04X-%04X-%012X}",
		a.guid.Data1, a.guid.Data2, a.guid.Data3,
		a.guid.Data4[:2], a.guid.Data4[2:])
}

// Cleanup removes routes, DNS, and the Wintun adapter.
func (a *WintunAdapter) Cleanup() {
	if a.cleaned {
		return
	}
	a.cleaned = true
	_ = run("route", "delete", "0.0.0.0", "mask", "128.0.0.0")
	_ = run("route", "delete", "128.0.0.0", "mask", "128.0.0.0")
	_ = run("netsh", "interface", "ipv4", "set", "dns",
		"name="+a.name, "source=dhcp")
	if a.adp != nil {
		a.adp.Close()
	}
}

// ── IP Helper ─────────────────────────────────────────────────────────────────

var (
	modiphlpapi                         = windows.NewLazySystemDLL("iphlpapi.dll")
	procInitializeUnicastIpAddressEntry = modiphlpapi.NewProc("InitializeUnicastIpAddressEntry")
	procCreateUnicastIpAddressEntry     = modiphlpapi.NewProc("CreateUnicastIpAddressEntry")
)

type rawSockaddrInetUnion struct {
	Family uint16
	Data   [26]byte
}

type mibUnicastIPAddressRow struct {
	Address            rawSockaddrInetUnion
	InterfaceLuid      uint64
	InterfaceIndex     uint32
	PrefixOrigin       uint32
	SuffixOrigin       uint32
	ValidLifetime      uint32
	PreferredLifetime  uint32
	OnLinkPrefixLength uint8
	SkipAsSource       uint8
	DadState           uint32
	ScopeId            uint32
	CreationTimeStamp  int64
}

func setIPViaLUID(luid uint64, ip, mask string) error {
	parsedIP := net.ParseIP(ip).To4()
	if parsedIP == nil {
		return fmt.Errorf("invalid IP: %s", ip)
	}
	parsedMask := net.IPMask(net.ParseIP(mask).To4())
	ones, _ := parsedMask.Size()

	var row mibUnicastIPAddressRow
	procInitializeUnicastIpAddressEntry.Call(uintptr(unsafe.Pointer(&row)))

	row.InterfaceLuid = luid
	row.OnLinkPrefixLength = uint8(ones)
	row.PrefixOrigin = 1  // IpPrefixOriginManual
	row.SuffixOrigin = 1  // IpSuffixOriginManual
	row.ValidLifetime = 0xFFFFFFFF
	row.PreferredLifetime = 0xFFFFFFFF
	row.Address.Family = 2 // AF_INET
	copy(row.Address.Data[2:6], parsedIP)

	r1, _, _ := procCreateUnicastIpAddressEntry.Call(uintptr(unsafe.Pointer(&row)))
	if r1 != 0 && r1 != 5010 { // 5010 = already exists
		return fmt.Errorf("CreateUnicastIpAddressEntry: code=%d", r1)
	}
	return nil
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func getInterfaceIndex(name string) (string, error) {
	for i := 0; i < 20; i++ {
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
	return "", fmt.Errorf("interface %q not found after 10s", name)
}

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

func cidrToPrefix(cidr string) string { return cidr }

func runPS(cmd string) error {
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", cmd).CombinedOutput()
	if err != nil {
		return fmt.Errorf("powershell: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}
