package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	forwardSpec       = "tcp:1080"
	udpForwardSpec    = "tcp:1081"
	pcLinkForwardSpec = "tcp:1082"
	maxWait           = 30 * time.Second
)

// adbPath prefers an adb.exe bundled next to pctether.exe so the Windows
// installer works without a separate platform-tools install.
func adbPath() string {
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, name := range []string{"adb.exe", "adb"} {
			p := filepath.Join(dir, name)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p
			}
		}
	}
	return "adb"
}

// ADBManager finds the connected device and manages the port forward.
type ADBManager struct {
	deviceSerial string
}

// WaitForDevice blocks until a device is in 'device' state, ctx ends, or timeout.
func (m *ADBManager) WaitForDevice(ctx context.Context) error {
	deadline := time.Now().Add(maxWait)
	for {
		serial, err := findDevice()
		if err == nil {
			m.deviceSerial = serial
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no ADB device in 'device' state after %s (check USB debugging and the RSA prompt): %w", maxWait, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Forward sets up adb forward tcp:1080 (SOCKS5), tcp:1081 (UDP relay) and
// tcp:1082 (PC link heartbeat shown on the phone screen).
func (m *ADBManager) Forward() error {
	if err := m.forwardSpec(forwardSpec); err != nil {
		return err
	}
	// UDP relay and the PC-presence link are best-effort for compatibility
	// with older phone apps/adb; TCP still works if they cannot be created.
	_ = m.forwardSpec(udpForwardSpec)
	_ = m.forwardSpec(pcLinkForwardSpec)
	return nil
}

var forwardSpecs = []string{forwardSpec, udpForwardSpec, pcLinkForwardSpec}

// EnsureForwards makes sure all required port forwards exist, recreating any
// that disappeared (for example after a brief USB/adb transport reset).
// It reports whether at least one forward had to be recreated.
func (m *ADBManager) EnsureForwards() (bool, error) {
	missing, err := m.missingForwards()
	if err != nil {
		return false, err
	}
	recreated := false
	var firstErr error
	for _, spec := range missing {
		if err := m.forwardSpec(spec); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		recreated = true
	}
	return recreated, firstErr
}

func (m *ADBManager) missingForwards() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, adbPath(), "forward", "--list").Output()
	if err != nil {
		return nil, fmt.Errorf("adb forward --list: %w", err)
	}
	return missingForwards(string(out), m.deviceSerial), nil
}

func missingForwards(out, serial string) []string {
	present := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == serial && fields[1] == fields[2] {
			present[fields[1]] = true
		}
	}
	var missing []string
	for _, spec := range forwardSpecs {
		if !present[spec] {
			missing = append(missing, spec)
		}
	}
	return missing
}

func (m *ADBManager) forwardSpec(spec string) error {
	args := []string{}
	if m.deviceSerial != "" {
		args = append(args, "-s", m.deviceSerial)
	}
	args = append(args, "forward", spec, spec)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, adbPath(), args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("adb forward %s: %s: %w", spec, out, err)
	}
	return nil
}

// RemoveForward removes the port forwards on exit.
func (m *ADBManager) RemoveForward() {
	for _, spec := range []string{forwardSpec, udpForwardSpec, pcLinkForwardSpec} {
		args := []string{}
		if m.deviceSerial != "" {
			args = append(args, "-s", m.deviceSerial)
		}
		args = append(args, "forward", "--remove", spec)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = exec.CommandContext(ctx, adbPath(), args...).Run()
		cancel()
	}
}

// DeviceSerial returns the serial of the connected device.
func (m *ADBManager) DeviceSerial() string { return m.deviceSerial }

// findDevice runs adb devices and returns the serial of the first 'device' entry.
func findDevice() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, adbPath(), "devices").Output()
	if err != nil {
		return "", fmt.Errorf("adb devices: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) == 2 && parts[1] == "device" {
			return parts[0], nil
		}
	}
	return "", fmt.Errorf("no device in 'device' state")
}
