package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	forwardSpec = "tcp:1080"
	maxWait     = 30 * time.Second
)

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

// Forward sets up adb forward tcp:1080 tcp:1080.
func (m *ADBManager) Forward() error {
	args := []string{}
	if m.deviceSerial != "" {
		args = append(args, "-s", m.deviceSerial)
	}
	args = append(args, "forward", forwardSpec, forwardSpec)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "adb", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("adb forward: %s: %w", out, err)
	}
	return nil
}

// RemoveForward removes the port forward on exit.
func (m *ADBManager) RemoveForward() {
	args := []string{}
	if m.deviceSerial != "" {
		args = append(args, "-s", m.deviceSerial)
	}
	args = append(args, "forward", "--remove", forwardSpec)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "adb", args...).Run()
}

// DeviceSerial returns the serial of the connected device.
func (m *ADBManager) DeviceSerial() string { return m.deviceSerial }

// findDevice runs adb devices and returns the serial of the first 'device' entry.
func findDevice() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "adb", "devices").Output()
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
