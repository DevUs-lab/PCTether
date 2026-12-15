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
	tunPath   = "/dev/net/tun"
	ifNameMax = 16
)

// LinuxTunAdapter implements Adapter using /dev/net/tun.
// Requires CAP_NET_ADMIN (run as root or with sudo).
type LinuxTunAdapter struct {
	name            string
	fd              int
	resolveCtlOK    bool   // true if resolvectl was used for DNS
	resolvConfOrig  []byte // original /etc/resolv.conf if we edited it
}

func NewAdapter() Adapter { return &LinuxTunAdapter{} }

func (a *LinuxTunAdapter) Create(name string) error {
	a.name = name

	fd, err := unix.Open(tunPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", tunPath, err)
	}

	// ifreq: first 16 bytes = interface name, offset 16 = IFF_TUN | IFF_NO_PI
	var ifr [40]byte
	copy(ifr[:ifNameMax-1], name)
	*(*uint16)(unsafe.Pointer(&ifr[ifNameMax])) = unix.IFF_TUN | unix.IFF_NO_PI

	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
		unix.TUNSETIFF, uintptr(unsafe.Pointer(&ifr[0]))); errno != 0 {
		unix.Close(fd)
		return fmt.Errorf("TUNSETIFF: %w", errno)
	}

	a.fd = fd
	return nil
}

func (a *LinuxTunAdapter) ConfigureIP(ip, cidr string, mtu int) error {
	if err := run("ip", "link", "set", a.name, "mtu", fmt.Sprint(mtu), "up"); err != nil {
		return err
	}
	return run("ip", "addr", "add", ip+"/"+cidr, "dev", a.name)
}

func (a *LinuxTunAdapter) AddRoutes() error {
	if err := run("ip", "route", "add", "0.0.0.0/1", "dev", a.name); err != nil {
		return err
	}
	return run("ip", "route", "add", "128.0.0.0/1", "dev", a.name)
}

func (a *LinuxTunAdapter) SetDNS(relayIP string) error {
	// Primary: systemd-resolved (available on Ubuntu 18+, Fedora, etc.)
	if err := run("resolvectl", "dns", a.name, relayIP); err == nil {
		if err2 := run("resolvectl", "domain", a.name, "~."); err2 == nil {
			a.resolveCtlOK = true
			log.Printf("DNS set via resolvectl: %s on %s", relayIP, a.name)
			return nil
		}
	}

	// Fallback: prepend to /etc/resolv.conf and save original
	log.Printf("resolvectl not available, editing /etc/resolv.conf")
	orig, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return fmt.Errorf("read resolv.conf: %w", err)
	}
	a.resolvConfOrig = orig

	newConf := "nameserver " + relayIP + "\n" + string(orig)
	// Remove any existing lines pointing at our relay so we don't duplicate
	lines := strings.Split(newConf, "\n")
	seen := false
	var out []string
	for _, l := range lines {
		if strings.TrimSpace(l) == "nameserver "+relayIP {
			if seen {
				continue
			}
			seen = true
		}
		out = append(out, l)
	}
	return os.WriteFile("/etc/resolv.conf", []byte(strings.Join(out, "\n")), 0644)
}

func (a *LinuxTunAdapter) FD() uintptr { return uintptr(a.fd) }

func (a *LinuxTunAdapter) Cleanup() {
	if a.fd > 0 {
		unix.Close(a.fd)
		a.fd = 0
	}

	_ = run("ip", "route", "del", "0.0.0.0/1", "dev", a.name)
	_ = run("ip", "route", "del", "128.0.0.0/1", "dev", a.name)
	_ = run("ip", "link", "del", a.name)

	// Restore DNS
	if a.resolveCtlOK {
		_ = run("resolvectl", "revert", a.name)
	} else if a.resolvConfOrig != nil {
		_ = os.WriteFile("/etc/resolv.conf", a.resolvConfOrig, 0644)
	}
}
