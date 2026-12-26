package main

// Adapter abstracts all OS-specific networking operations.
// Every platform provides exactly one implementation.
// The tunnel engine and DNS relay only call this interface,
// so adding a new driver (e.g. TAP-Windows) only requires a
// new file — no changes to the rest of the program.
type Adapter interface {
	// Create creates the TUN/virtual-NIC device.
	Create(name string) error

	// ConfigureIP assigns the static IPv4 address and MTU.
	ConfigureIP(ip, cidr string, mtu int) error

	// AddHostRoute installs a /32 host route for the phone IP via the
	// original default gateway/interface, before AddRoutes adds the
	// catch-all routes. Used by Wi-Fi mode.
	AddHostRoute(ip string) error

	// AddRoutes installs the split-default routes so all traffic
	// goes through the adapter without deleting the existing default route.
	// 0.0.0.0/1 and 128.0.0.0/1 together cover the full address space
	// and have a longer prefix than the existing 0.0.0.0/0.
	AddRoutes() error

	// SetDNS points the adapter's DNS at the given relay IP.
	SetDNS(relayIP string) error

	// FD returns the file descriptor (Linux) or handle used by tun2socks
	// to read/write raw IP packets on the TUN device.
	FD() uintptr

	// Cleanup removes routes, DNS settings, and the device.
	// Always safe to call multiple times.
	Cleanup()
}
