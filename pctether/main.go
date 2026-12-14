package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/engine"
)

const (
	adapterName = "PCTether"
	adapterIP   = "10.1.19.2"
	adapterCIDR = "24"
	adapterMTU  = 1500
	proxyURL    = "socks5://127.0.0.1:1080"
	dnsListen   = "10.1.19.2:53"
	socksAddr   = "127.0.0.1:1080"
)

func main() {
	log.SetFlags(log.Ltime | log.Lmsgprefix)
	log.SetPrefix("[pctether] ")

	// ── 1. Find device and set up adb forward ─────────────────────────────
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

	// ── 2. Create adapter object (no-op on Windows, opens fd on Linux) ────
	adp := NewAdapter()
	if err := adp.Create(adapterName); err != nil {
		log.Fatalf("Create adapter: %v", err)
	}
	defer adp.Cleanup()

	// ── 3. Start tun2socks engine ─────────────────────────────────────────
	// On Windows: creates Wintun adapter named adapterName.
	// On Linux:   uses the fd we opened in Create().
	key := &engine.Key{
		Proxy:    proxyURL,
		Device:   tunDevice(adp),
		MTU:      adapterMTU,
		LogLevel: "warning",
	}
	engine.Insert(key)
	engine.Start()
	defer engine.Stop()
	log.Println("tun2socks engine started")

	// Brief pause for the interface to become visible to the OS
	time.Sleep(1 * time.Second)

	// ── 4. Configure IP, routes, DNS ──────────────────────────────────────
	if err := adp.ConfigureIP(adapterIP, adapterCIDR, adapterMTU); err != nil {
		log.Fatalf("ConfigureIP: %v", err)
	}
	if err := adp.AddRoutes(); err != nil {
		log.Fatalf("AddRoutes: %v", err)
	}

	// ── 5. DNS relay ───────────────────────────────────────────────────────
	dns := NewDNSRelay(dnsListen, socksAddr)
	if err := dns.Start(); err != nil {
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

	log.Println("Tunnel up. Ctrl+C to stop.")

	// ── 6. Wait for signal ─────────────────────────────────────────────────
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	log.Println("Shutting down — restoring routes and DNS...")
	// defers run LIFO: dns.Stop → adp.Cleanup → engine.Stop → adb.RemoveForward
}
