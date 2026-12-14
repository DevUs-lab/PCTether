package main

import (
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

// WaitForDevice blocks until a device is in 'device' state or timeout.
func (m *ADBManager) WaitForDevice() error {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		serial, err := findDevice()
		if err == nil {
			m.deviceSerial = serial
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("no ADB device found after %s", maxWait)
}

// Forward sets up adb forward tcp:1080 tcp:1080.
func (m *ADBManager) Forward() error {
	args := []string{}
	if m.deviceSerial != "" {
		args = append(args, "-s", m.deviceSerial)
	}
	args = append(args, "forward", forwardSpec, forwardSpec)
	out, err := exec.Command("adb", args...).CombinedOutput()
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
	_ = exec.Command("adb", args...).Run()
}

// DeviceSerial returns the serial of the connected device.
func (m *ADBManager) DeviceSerial() string { return m.deviceSerial }

// findDevice runs adb devices and returns the serial of the first 'device' entry.
func findDevice() (string, error) {
	out, err := exec.Command("adb", "devices").Output()
	if err != nil {
		return "", err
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
