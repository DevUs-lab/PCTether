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

func psOutputCtx(ctx context.Context, script string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func psOutput(script string) (string, error) {
	return psOutputCtx(context.Background(), script)
}

func processRunningCtx(ctx context.Context, image string) bool {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "tasklist", "/FI", "IMAGENAME eq "+image, "/NH").Output()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(out)), strings.ToLower(image))
}

func processRunning(image string) bool {
	return processRunningCtx(context.Background(), image)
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

func internetOKCtx(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
	if err != nil {
		return false
	}
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	client := &http.Client{Timeout: 3 * time.Second, Transport: tr}
	resp, err := client.Do(req)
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
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.restoreCancel = cancel
	a.restoreDone = done
	a.mu.Unlock()

	a.setStatus("Restoring network...")
	go func() {
		defer close(done)
		err := a.restorePreviousTetherWorker(ctx, wasEnabled)
		a.mu.Lock()
		current := a.restoring && a.restoreDone == done
		a.mu.Unlock()
		if !current {
			cancel()
			return
		}
		a.eventCh <- trayEvent{kind: "restored", err: err}
	}()
}

func enablePreviousTetherAdapter(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	_ = runPSCtx(ctx, fmt.Sprintf("Enable-NetAdapter -Name '%s' -Confirm:$false -ErrorAction SilentlyContinue", previousTetherAdapter))
}

func startPreviousTetherHelper(ctx context.Context) {
	if ctx.Err() != nil || processRunningCtx(ctx, "PdaNetPC.exe") {
		return
	}
	if ctx.Err() != nil {
		return
	}
	exe := previousTetherExe()
	if _, err := os.Stat(exe); err == nil {
		_ = exec.Command(exe).Start()
	}
}

// cancelRestoreForConnect stops a pending fallback restore when the user asks
// to connect again, so a slow restore never blocks reconnecting.
func (a *trayApp) cancelRestoreForConnect() {
	a.mu.Lock()
	if !a.restoring {
		a.mu.Unlock()
		return
	}
	cancel := a.restoreCancel
	done := a.restoreDone
	a.restoring = false
	a.restoreCancel = nil
	a.restoreDone = nil
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

// restorePreviousTetherQuick enables the fallback adapter and starts its
// helper without waiting for the link, so Exit is never delayed.
func (a *trayApp) restorePreviousTetherQuick(wasEnabled bool) {
	if wasEnabled {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		enablePreviousTetherAdapter(ctx)
		cancel()
	}
	startPreviousTetherHelper(context.Background())
}

// restorePreviousTetherWorker reconnects the fallback tether and waits for
// real internet access. It runs off the tray manager goroutine so the menu
// and Exit stay responsive while the adapter reconnects.
func (a *trayApp) restorePreviousTetherWorker(ctx context.Context, wasEnabled bool) error {
	if wasEnabled {
		enablePreviousTetherAdapter(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if ctx.Err() == nil {
		startPreviousTetherHelper(ctx)
	}

	deadline := time.Now().Add(120 * time.Second)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if internetOKCtx(ctx) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("internet check timed out")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
