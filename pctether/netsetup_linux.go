//go:build linux

package main

import (
	"fmt"
	"log"
	"os"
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
	_ = run("ip", "link", "del", a.name)
}

func isFileExists(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "File exists") ||
		strings.Contains(err.Error(), "RTNETLINK answers: File exists"))
}
