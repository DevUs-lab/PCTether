//go:build windows

package main

import (
	"context"
	"testing"
)

func TestCancelRestoreForConnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	a := &trayApp{
		restoring:     true,
		restoreCancel: cancel,
		restoreDone:   done,
	}
	go func() {
		<-ctx.Done()
		close(done)
	}()

	a.cancelRestoreForConnect()

	select {
	case <-done:
	default:
		t.Fatal("cancelRestoreForConnect did not wait for restore worker")
	}
	a.mu.Lock()
	restoring, rc, rd := a.restoring, a.restoreCancel, a.restoreDone
	a.mu.Unlock()
	if restoring || rc != nil || rd != nil {
		t.Fatalf("restore state not cleared: restoring=%v cancelNil=%v doneNil=%v", restoring, rc == nil, rd == nil)
	}
}

func TestCancelRestoreForConnectIdle(t *testing.T) {
	a := &trayApp{}
	a.cancelRestoreForConnect()
	if a.restoring {
		t.Fatal("idle tray should not be marked restoring")
	}
}
