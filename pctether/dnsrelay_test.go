package main

import (
	"context"
	"net"
	"testing"
	"time"
)

// TestDNSRelayResolvesExampleCom starts the DNS relay, which proxies queries
// through the SOCKS5 proxy on 127.0.0.1:1080 to 8.8.8.8:53 over TCP, and
// verifies that a lookup of example.com returns at least one A record.
//
// Prerequisites (run with `go test -v -run TestDNSRelay`):
//   - The LinkBridge app is running on the phone with SOCKS5 server started
//   - adb forward tcp:1080 tcp:1080 is active on the PC
func TestDNSRelayResolvesExampleCom(t *testing.T) {
	testDNSRelay(t, "example.com", "127.0.0.1:15353")
}

// TestDNSRelayResolvesMsftConnectTest verifies the relay resolves
// www.msftconnecttest.com — the domain Windows uses for the taskbar
// "Internet" / "No Internet" detection.
func TestDNSRelayResolvesMsftConnectTest(t *testing.T) {
	testDNSRelay(t, "www.msftconnecttest.com", "127.0.0.1:15355")
}

func testDNSRelay(t *testing.T, domain, listenAddr string) {
	t.Helper()
	const proxyAddr = "127.0.0.1:1080"

	relay := NewDNSRelay(listenAddr, proxyAddr)
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Stop()

	time.Sleep(100 * time.Millisecond)

	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			return net.Dial("udp", listenAddr)
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	addrs, err := r.LookupHost(ctx, domain)
	if err != nil {
		t.Fatalf("LookupHost %s via DNS relay: %v", domain, err)
	}
	if len(addrs) == 0 {
		t.Fatalf("LookupHost %s returned empty result", domain)
	}
	t.Logf("%s → %v", domain, addrs)
}
