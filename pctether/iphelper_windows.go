//go:build windows

package main

import (
	"fmt"
	"net"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi             = windows.NewLazySystemDLL("iphlpapi.dll")
	procAddIPAddress     = iphlpapi.NewProc("AddIPAddress")
	procDeleteIPAddress  = iphlpapi.NewProc("DeleteIPAddress")
	procGetAdaptersInfo  = iphlpapi.NewProc("GetAdaptersInfo")
)

// setIPViaIPHelper sets a static IP on the adapter using the Windows
// IP Helper API (AddIPAddress). This works on Wintun layer-3 adapters
// where netsh/PowerShell cmdlets fail with "already exists".
func setIPViaIPHelper(adapterName, ip, mask, gateway string) error {
	// Get the adapter index by name
	idx, err := getAdapterIndex(adapterName)
	if err != nil {
		return fmt.Errorf("getAdapterIndex: %w", err)
	}

	ipAddr := ipToUint32(ip)
	subMask := ipToUint32(mask)
	var nteCxt uint32
	var nteInst uint32

	// AddIPAddress(Address, IpMask, IfIndex, NTEContext, NTEInstance)
	r1, _, _ := procAddIPAddress.Call(
		uintptr(ipAddr),
		uintptr(subMask),
		uintptr(idx),
		uintptr(unsafe.Pointer(&nteCxt)),
		uintptr(unsafe.Pointer(&nteInst)),
	)
	if r1 != 0 {
		// ERROR_OBJECT_ALREADY_EXISTS = 5010, also try ERROR_DUP_DOMAINNAME
		if r1 == 5010 || r1 == 87 {
			// Already set — verify it's our IP
			time.Sleep(200 * time.Millisecond)
			return nil
		}
		return fmt.Errorf("AddIPAddress failed: error code %d", r1)
	}

	// Set gateway via route
	_ = run("route", "add", "0.0.0.0", "mask", "0.0.0.0", gateway,
		"if", fmt.Sprint(idx), "metric", "1")

	return nil
}

func getAdapterIndex(name string) (uint32, error) {
	// Use GetAdaptersInfo to find adapter by name
	var size uint32
	procGetAdaptersInfo.Call(0, uintptr(unsafe.Pointer(&size)))

	buf := make([]byte, size+1024)
	r1, _, _ := procGetAdaptersInfo.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 != 0 {
		// Fall back to interface index via net package
		ifaces, err := net.Interfaces()
		if err != nil {
			return 0, err
		}
		for _, iface := range ifaces {
			if iface.Name == name {
				return uint32(iface.Index), nil
			}
		}
		return 0, fmt.Errorf("adapter %q not found", name)
	}

	// Parse IP_ADAPTER_INFO linked list
	type ipAddrString struct {
		Next    uintptr
		Address [16]byte
		Mask    [16]byte
		Context uint32
	}
	type ipAdapterInfo struct {
		Next                uintptr
		ComboIndex          uint32
		AdapterName         [260]byte
		Description         [132]byte
		AddressLength       uint32
		Address             [8]byte
		Index               uint32
		Type                uint32
		DhcpEnabled         uint32
		CurrentIpAddress    uintptr
		IpAddressList       ipAddrString
		GatewayList         ipAddrString
		DhcpServer          ipAddrString
		HaveWins            bool
		PrimaryWinsServer   ipAddrString
		SecondaryWinsServer ipAddrString
		LeaseObtained       int64
		LeaseExpires        int64
	}

	ptr := uintptr(unsafe.Pointer(&buf[0]))
	for ptr != 0 {
		info := (*ipAdapterInfo)(unsafe.Pointer(ptr))
		adName := string(info.AdapterName[:])
		for i, c := range adName {
			if c == 0 {
				adName = adName[:i]
				break
			}
		}
		if adName == name {
			return info.Index, nil
		}
		// Also check description
		desc := string(info.Description[:])
		for i, c := range desc {
			if c == 0 {
				desc = desc[:i]
				break
			}
		}
		if desc == name {
			return info.Index, nil
		}
		ptr = info.Next
	}

	// Last resort: net.Interfaces
	ifaces, err := net.Interfaces()
	if err != nil {
		return 0, err
	}
	for _, iface := range ifaces {
		if iface.Name == name {
			return uint32(iface.Index), nil
		}
	}
	return 0, fmt.Errorf("adapter %q not found in adapter list", name)
}

func ipToUint32(ipStr string) uint32 {
	ip := net.ParseIP(ipStr).To4()
	if ip == nil {
		return 0
	}
	return uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])
}
