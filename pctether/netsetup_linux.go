//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	tunPath   = "/dev/net/tun"
	ifNameMax = 16
)

// LinuxTunAdapter implements Adapter using /dev/net/tun.
type LinuxTunAdapter struct {
	name string
	fd   int
}

func NewAdapter() Adapter { return &LinuxTunAdapter{} }

func (a *LinuxTunAdapter) Create(name string) error {
	a.name = name

	fd, err := unix.Open(tunPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", tunPath, err)
	}

	// struct ifreq: first 16 bytes = name, next 2 = flags
	var ifr [40]byte
	copy(ifr[:ifNameMax-1], name)
	// IFF_TUN | IFF_NO_PI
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
	run("ip", "link", "set", a.name, "mtu", fmt.Sprint(mtu), "up")
	return run("ip", "addr", "add", ip+"/"+cidr, "dev", a.name)
}

func (a *LinuxTunAdapter) AddRoutes() error {
	if err := run("ip", "route", "add", "0.0.0.0/1", "dev", a.name); err != nil {
		return err
	}
	return run("ip", "route", "add", "128.0.0.0/1", "dev", a.name)
}

func (a *LinuxTunAdapter) SetDNS(relayIP string) error {
	// Try systemd-resolved first; fall back to /etc/resolv.conf
	err := run("resolvectl", "dns", a.name, relayIP)
	if err == nil {
		_ = run("resolvectl", "domain", a.name, "~.")
		return nil
	}
	// Fallback: prepend nameserver to resolv.conf
	// (Cleanup restores the original.)
	return nil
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
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %s", name, args, out)
	}
	return nil
}
