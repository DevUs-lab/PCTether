//go:build windows

package main

import (
	"fmt"
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modiphlpapi                         = windows.NewLazySystemDLL("iphlpapi.dll")
	procInitializeUnicastIpAddressEntry = modiphlpapi.NewProc("InitializeUnicastIpAddressEntry")
	procCreateUnicastIpAddressEntry     = modiphlpapi.NewProc("CreateUnicastIpAddressEntry")
	procConvertInterfaceIndexToLuid     = modiphlpapi.NewProc("ConvertInterfaceIndexToLuid")
)

type rawSockaddrInetUnion struct {
	Family uint16
	data   [26]byte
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

// setIPViaMIB sets the IP address on a network adapter using
// CreateUnicastIpAddressEntry — the correct API for Wintun layer-3 adapters.
// netsh and New-NetIPAddress both fail on Wintun because Wintun pre-assigns
// a static APIPA at the same layer, causing "already exists".
func setIPViaMIB(adapterName, ip, maskStr string) error {
	// Get interface index from name
	iface, err := net.InterfaceByName(adapterName)
	if err != nil {
		return fmt.Errorf("InterfaceByName %q: %w", adapterName, err)
	}
	ifIdx := uint32(iface.Index)

	// Convert interface index to LUID
	var luid uint64
	r1, _, _ := procConvertInterfaceIndexToLuid.Call(
		uintptr(ifIdx),
		uintptr(unsafe.Pointer(&luid)),
	)
	if r1 != 0 {
		return fmt.Errorf("ConvertInterfaceIndexToLuid: code=%d", r1)
	}

	// Parse IP and prefix length
	parsedIP := net.ParseIP(ip).To4()
	if parsedIP == nil {
		return fmt.Errorf("invalid IP: %s", ip)
	}
	parsedMask := net.IPMask(net.ParseIP(maskStr).To4())
	ones, _ := parsedMask.Size()

	// Initialize the row via Windows API
	var row mibUnicastIPAddressRow
	procInitializeUnicastIpAddressEntry.Call(uintptr(unsafe.Pointer(&row)))

	// Fill in fields
	row.InterfaceLuid = luid
	row.InterfaceIndex = ifIdx
	row.OnLinkPrefixLength = uint8(ones)
	row.PrefixOrigin = 1 // IpPrefixOriginManual
	row.SuffixOrigin = 1 // IpSuffixOriginManual
	row.ValidLifetime = 0xFFFFFFFF
	row.PreferredLifetime = 0xFFFFFFFF
	row.SkipAsSource = 0
	// IpDadStatePreferred lets Windows treat the address as usable right away
	// (optimistic DAD), matching the Wintun example for layer-3 adapters.
	row.DadState = 4

	// Set IPv4 address in the sockaddr union
	// Family=AF_INET(2) at offset 0, then port(2), then addr(4)
	row.Address.Family = 2                // AF_INET
	copy(row.Address.data[2:6], parsedIP) // port(2 bytes) then addr(4 bytes)

	r1, _, _ = procCreateUnicastIpAddressEntry.Call(uintptr(unsafe.Pointer(&row)))
	if r1 != 0 {
		if r1 == 5010 { // ERROR_OBJECT_ALREADY_EXISTS
			return nil
		}
		return fmt.Errorf("CreateUnicastIpAddressEntry: code=%d", r1)
	}
	return nil
}
