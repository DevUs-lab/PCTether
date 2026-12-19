//go:build windows

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// An optional third-party USB tethering fallback may already be installed and
// uses the same 10.1.19.2/24 subnet as PCTether. PCTether pauses it while the
// tunnel is active and restores it when the tunnel stops.
const previousTetherAdapter = "PdaNet Broadband Connection"

func previousTetherExe() string {
	candidates := []string{
		`C:\Program Files (x86)\PdaNet for Android\PdaNetPC.exe`,
		`C:\Program Files\PdaNet for Android\PdaNetPC.exe`,
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return candidates[0]
}

func psOutput(script string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func processRunning(image string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tasklist", "/FI", "IMAGENAME eq "+image, "/NH").Output()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(out)), strings.ToLower(image))
}

func adapterStatus(name string) string {
	out, err := psOutput(fmt.Sprintf("(Get-NetAdapter -Name '%s' -ErrorAction SilentlyContinue | Select-Object -First 1).Status", name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// removePCTetherAdapter removes a leftover Wintun adapter. Windows has no
// Remove-NetAdapter cmdlet on this platform, so remove the PnP device itself.
func removePCTetherAdapter() {
	id, err := psOutput("(Get-NetAdapter -Name 'PCTether' -ErrorAction SilentlyContinue | Select-Object -First 1).PnPDeviceID")
	if err != nil {
		return
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	_ = run("pnputil", "/remove-device", id)
	for i := 0; i < 20; i++ {
		if _, err := net.InterfaceByName("PCTether"); err != nil {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func internetOK() bool {
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	client := &http.Client{Timeout: 3 * time.Second, Transport: tr}
	resp, err := client.Get("https://example.com")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode == http.StatusOK
}

// pausePreviousTether frees 10.1.19.2/24 before PCTether takes over. The
// previous connection is restored on tunnel stop, phone unplug, startup error,
// and tray exit.
func (a *trayApp) pausePreviousTether() {
	wasRunning := processRunning("PdaNetPC.exe")
	status := adapterStatus(previousTetherAdapter)
	wasEnabled := status != "" && !strings.EqualFold(status, "Disabled")

	a.mu.Lock()
	a.previousTetherManaged = wasRunning || wasEnabled
	a.previousTetherWasEnabled = wasEnabled
	a.mu.Unlock()

	if !wasRunning && !wasEnabled {
		return
	}
	a.setStatus("Switching connection...")
	if wasRunning {
		_ = run("taskkill", "/IM", "PdaNetPC.exe", "/F")
	}
	if wasEnabled {
		_ = runPS(fmt.Sprintf("Disable-NetAdapter -Name '%s' -Confirm:$false -ErrorAction Stop", previousTetherAdapter))
	}
	time.Sleep(time.Second)
}

func (a *trayApp) restorePreviousTether() {
	a.mu.Lock()
	managed := a.previousTetherManaged
	wasEnabled := a.previousTetherWasEnabled
	quitting := a.quitting
	restoring := a.restoring
	if !managed {
		a.mu.Unlock()
		if quitting && restoring {
			a.restorePreviousTetherQuick(wasEnabled)
			return
		}
		a.setStatus("Disconnected")
		a.notify("PCTether", "Disconnected - internet tunnel stopped.", NIIF_INFO)
		return
	}
	a.previousTetherManaged = false
	if quitting {
		a.mu.Unlock()
		// Exiting: enable the fallback adapter and start its helper again,
		// then return immediately so Exit is not delayed while it reconnects.
		a.restorePreviousTetherQuick(wasEnabled)
		return
	}
	if restoring {
		a.mu.Unlock()
		return
	}
	a.restoring = true
	a.mu.Unlock()

	a.setStatus("Restoring network...")
	go func() {
		err := a.restorePreviousTetherWorker(wasEnabled)
		a.eventCh <- trayEvent{kind: "restored", err: err}
	}()
}

// restorePreviousTetherQuick enables the fallback adapter and starts its
// helper without waiting for the link, so Exit is never delayed.
func (a *trayApp) restorePreviousTetherQuick(wasEnabled bool) {
	if wasEnabled {
		for i := 0; i < 10; i++ {
			st := adapterStatus(previousTetherAdapter)
			if st != "" && !strings.EqualFold(st, "Disabled") {
				break
			}
			_ = runPS(fmt.Sprintf("Enable-NetAdapter -Name '%s' -Confirm:$false -ErrorAction SilentlyContinue", previousTetherAdapter))
			time.Sleep(300 * time.Millisecond)
		}
	}
	if !processRunning("PdaNetPC.exe") {
		exe := previousTetherExe()
		if _, err := os.Stat(exe); err == nil {
			_ = exec.Command(exe).Start()
		}
	}
}

// restorePreviousTetherWorker reconnects the fallback tether and waits for
// real internet access. It runs off the tray manager goroutine so the menu
// and Exit stay responsive while the adapter reconnects.
func (a *trayApp) restorePreviousTetherWorker(wasEnabled bool) error {
	if wasEnabled {
		for i := 0; i < 10; i++ {
			st := adapterStatus(previousTetherAdapter)
			if st != "" && !strings.EqualFold(st, "Disabled") {
				break
			}
			_ = runPS(fmt.Sprintf("Enable-NetAdapter -Name '%s' -Confirm:$false -ErrorAction SilentlyContinue", previousTetherAdapter))
			time.Sleep(500 * time.Millisecond)
		}
	}
	if !processRunning("PdaNetPC.exe") {
		exe := previousTetherExe()
		if _, err := os.Stat(exe); err == nil {
			_ = exec.Command(exe).Start()
		}
	}

	deadline := time.Now().Add(120 * time.Second)
	for {
		if internetOK() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("internet check timed out")
		}
		time.Sleep(time.Second)
	}
}
