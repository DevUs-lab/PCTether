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
	const listenAddr = "127.0.0.1:15353" // unprivileged port for testing
	const proxyAddr  = "127.0.0.1:1080"

	relay := NewDNSRelay(listenAddr, proxyAddr)
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Stop()

	// Brief pause for the UDP listener to bind
	time.Sleep(100 * time.Millisecond)

	// Use net.Resolver pointing at our relay
	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			// Always dial our relay regardless of what address the resolver wants
			return net.Dial("udp", listenAddr)
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	addrs, err := r.LookupHost(ctx, "example.com")
	if err != nil {
		t.Fatalf("LookupHost example.com via DNS relay: %v", err)
	}
	if len(addrs) == 0 {
		t.Fatal("LookupHost returned empty result")
	}
	t.Logf("example.com → %v", addrs)
}
