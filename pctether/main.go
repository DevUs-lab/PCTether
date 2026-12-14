package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/xjasonlyu/tun2socks/v2/engine"
)

const (
	adapterName = "PCTether"
	adapterIP   = "10.1.19.2"
	adapterCIDR = "24"
	gatewayIP   = "10.1.19.1"
	adapterMTU  = 1500
	proxyAddr   = "socks5://127.0.0.1:1080"
	dnsListen   = "10.1.19.2:53" // relay listens on the adapter's own IP
	socksAddr   = "127.0.0.1:1080"
)

func main() {
	log.SetFlags(log.Ltime | log.Lmsgprefix)
	log.SetPrefix("[pctether] ")

	// ── 1. Find and forward ADB ────────────────────────────────────────────
	adb := &ADBManager{}
	log.Println("Waiting for ADB device...")
	if err := adb.WaitForDevice(); err != nil {
		log.Fatalf("ADB: %v", err)
	}
	log.Printf("Device: %s", adb.DeviceSerial())

	if err := adb.Forward(); err != nil {
		log.Fatalf("ADB forward: %v", err)
	}
	log.Printf("adb forward %s %s — OK", forwardSpec, forwardSpec)
	defer adb.RemoveForward()

	// ── 2. Create the TUN/virtual adapter ─────────────────────────────────
	adp := NewAdapter()
	if err := adp.Create(adapterName); err != nil {
		log.Fatalf("Create adapter: %v", err)
	}
	defer adp.Cleanup()

	if err := adp.ConfigureIP(adapterIP, adapterCIDR, adapterMTU); err != nil {
		log.Fatalf("ConfigureIP: %v", err)
	}
	if err := adp.AddRoutes(); err != nil {
		log.Fatalf("AddRoutes: %v", err)
	}

	// ── 3. DNS relay ───────────────────────────────────────────────────────
	dns := NewDNSRelay(dnsListen, socksAddr)
	if err := dns.Start(); err != nil {
		// Fallback: try 127.0.0.1:53
		log.Printf("DNS relay on %s failed (%v), trying 127.0.0.1:53", dnsListen, err)
		dns = NewDNSRelay("127.0.0.1:53", socksAddr)
		if err2 := dns.Start(); err2 != nil {
			log.Fatalf("DNS relay: %v", err2)
		}
	}
	defer dns.Stop()

	if err := adp.SetDNS(adapterIP); err != nil {
		log.Printf("SetDNS warning: %v (continuing)", err)
	}

	// ── 4. tun2socks engine ────────────────────────────────────────────────
	key := &engine.Key{
		Proxy:   proxyAddr,
		Device:  tunDevice(adp),
		LogLevel: "warning",
	}
	engine.Insert(key)
	defer engine.Stop()

	log.Println("Tunnel up — traffic routed via phone.")

	// ── 5. Wait for signal ─────────────────────────────────────────────────
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	log.Println("Shutting down — restoring routes and DNS...")
	// defers run in LIFO: engine.Stop → dns.Stop → adp.Cleanup → adb.RemoveForward
}
