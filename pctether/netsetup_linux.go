//go:build linux

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	adapterName = "tether0"
	tunPath     = "/dev/net/tun"
	ifNameMax   = 16
)

// LinuxTunAdapter implements Adapter using /dev/net/tun.
// Requires root or CAP_NET_ADMIN.
type LinuxTunAdapter struct {
	name           string
	fd             int
	resolveCtlOK   bool   // true if resolvectl was used for DNS
	resolvConfOrig []byte // original /etc/resolv.conf if we edited it
	cleaned        bool

	hostRouteIP    string
	hostRouteDev   string
	hostRouteAdded bool
}

func NewAdapter() Adapter { return &LinuxTunAdapter{} }

func (a *LinuxTunAdapter) Create(name string) error {
	a.name = name

	fd, err := unix.Open(tunPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open %s (need root or CAP_NET_ADMIN): %w", tunPath, err)
	}

	// struct ifreq: 16-byte name followed by flags (short) at offset 16.
	var ifr [40]byte
	copy(ifr[:ifNameMax-1], name)
	*(*uint16)(unsafe.Pointer(&ifr[ifNameMax])) = unix.IFF_TUN | unix.IFF_NO_PI

	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
		unix.TUNSETIFF, uintptr(unsafe.Pointer(&ifr[0]))); errno != 0 {
		unix.Close(fd)
		return fmt.Errorf("TUNSETIFF %s: %w", name, errno)
	}

	a.fd = fd
	return nil
}

func (a *LinuxTunAdapter) ConfigureIP(ip, cidr string, mtu int) error {
	if err := run("ip", "link", "set", "dev", a.name, "mtu", fmt.Sprint(mtu), "up"); err != nil {
		return err
	}
	if err := run("ip", "addr", "add", ip+"/"+cidr, "dev", a.name); err != nil && !isFileExists(err) {
		return err
	}
	return nil
}

// AddHostRoute adds a /32 route to the phone through the original default
// gateway/interface before the catch-all split routes are installed.
func contextWithTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), systemCmdTimeout)
}

func (a *LinuxTunAdapter) AddHostRoute(ip string) error {
	// Prefer the route the kernel would actually use for the phone (handles
	// connected/on-link hotspot subnets, VPNs and specific routes). Fall
	// back to the lowest-metric default route if route lookup is unavailable.
	gateway, dev := routeGet(ip)
	if dev == "" || dev == "lo" || dev == a.name {
		gateway, dev = originalDefaultRoute()
	}
	if dev == "" || dev == "lo" || dev == a.name {
		return fmt.Errorf("no original default route/interface found to reach phone %s", ip)
	}
	var args []string
	if gateway != "" && gateway != ip && gateway != "0.0.0.0" {
		args = []string{"route", "add", ip + "/32", "via", gateway, "dev", dev}
	} else {
		// Hotspot case: the default gateway is the phone itself, so use an
		// explicit on-link host route on the same interface.
		args = []string{"route", "add", ip + "/32", "dev", dev, "scope", "link"}
	}
	if err := run("ip", args...); err != nil {
		// A pre-existing host route already keeps phone traffic out of the TUN.
		if isFileExists(err) {
			return nil
		}
		return err
	}
	a.hostRouteIP = ip
	a.hostRouteDev = dev
	a.hostRouteAdded = true
	return nil
}

func originalDefaultRoute() (gateway, dev string) {
	ctx, cancel := contextWithTimeout()
	defer cancel()
	out, err := exec.CommandContext(ctx, "ip", "-4", "route", "show", "default").Output()
	if err != nil {
		return "", ""
	}
	var bestGW, bestDev string
	bestMetric := -1
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "default" {
			continue
		}
		var gw, d string
		metric := 0
		for i := 0; i < len(fields)-1; i++ {
			switch fields[i] {
			case "via":
				gw = fields[i+1]
			case "dev":
				d = fields[i+1]
			case "metric":
				metric, _ = strconv.Atoi(fields[i+1])
			}
		}
		if d != "" && (bestDev == "" || metric < bestMetric) {
			bestGW, bestDev, bestMetric = gw, d, metric
		}
	}
	return bestGW, bestDev
}

func routeGet(ip string) (gateway, dev string) {
	ctx, cancel := contextWithTimeout()
	defer cancel()
	out, err := exec.CommandContext(ctx, "ip", "-4", "route", "get", ip).Output()
	if err != nil {
		return "", ""
	}
	fields := strings.Fields(string(out))
	for i := 0; i < len(fields)-1; i++ {
		switch fields[i] {
		case "via":
			gateway = fields[i+1]
		case "dev":
			dev = fields[i+1]
		}
	}
	return gateway, dev
}

func (a *LinuxTunAdapter) AddRoutes() error {
	// Split default routes cover all IPv4 addresses without deleting the
	// existing default route, and have priority because /1 beats /0.
	if err := run("ip", "route", "add", "0.0.0.0/1", "dev", a.name); err != nil && !isFileExists(err) {
		return err
	}
	if err := run("ip", "route", "add", "128.0.0.0/1", "dev", a.name); err != nil && !isFileExists(err) {
		return err
	}
	return nil
}

func (a *LinuxTunAdapter) SetDNS(relayIP string) error {
	// Primary: systemd-resolved (Ubuntu 18+, Fedora, etc.)
	if err := run("resolvectl", "dns", a.name, relayIP); err == nil {
		if err2 := run("resolvectl", "domain", a.name, "~."); err2 == nil {
			a.resolveCtlOK = true
			log.Printf("DNS set via resolvectl: %s on %s", relayIP, a.name)
			return nil
		}
		// Undo the partial resolvectl change before falling back.
		_ = run("resolvectl", "revert", a.name)
	}

	// Fallback: prepend nameserver to /etc/resolv.conf and save original.
	log.Printf("resolvectl unavailable, editing /etc/resolv.conf")
	orig, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return fmt.Errorf("read /etc/resolv.conf: %w", err)
	}
	if a.resolvConfOrig == nil {
		a.resolvConfOrig = append([]byte(nil), orig...)
	}

	lines := strings.Split(string(orig), "\n")
	var out []string
	out = append(out, "nameserver "+relayIP)
	for _, l := range lines {
		if strings.TrimSpace(l) == "nameserver "+relayIP {
			continue // avoid duplicate on re-run
		}
		out = append(out, l)
	}
	return os.WriteFile("/etc/resolv.conf", []byte(strings.Join(out, "\n")), 0644)
}

func (a *LinuxTunAdapter) FD() uintptr { return uintptr(a.fd) }

// Cleanup restores DNS first (while the interface still exists for
// resolvectl), then removes routes and the TUN device. The fd itself is
// closed by tun2socks engine.Stop(), which owns the device after start.
func (a *LinuxTunAdapter) Cleanup() {
	if a.cleaned || a.name == "" {
		return
	}
	a.cleaned = true
	if a.resolveCtlOK {
		_ = run("resolvectl", "revert", a.name)
		a.resolveCtlOK = false
	} else if a.resolvConfOrig != nil {
		_ = os.WriteFile("/etc/resolv.conf", a.resolvConfOrig, 0644)
		a.resolvConfOrig = nil
	}
	_ = run("ip", "route", "del", "0.0.0.0/1", "dev", a.name)
	_ = run("ip", "route", "del", "128.0.0.0/1", "dev", a.name)
	if a.hostRouteAdded && a.hostRouteIP != "" {
		_ = run("ip", "route", "del", a.hostRouteIP+"/32", "dev", a.hostRouteDev)
		a.hostRouteAdded = false
	}
	_ = run("ip", "link", "del", a.name)
}

func isFileExists(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "File exists") ||
		strings.Contains(err.Error(), "RTNETLINK answers: File exists"))
}
