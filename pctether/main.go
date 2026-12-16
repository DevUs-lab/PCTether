package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync/atomic"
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

	// Auto-connect poll interval
	pollInterval = 3 * time.Second
	// Stats print interval in 'up' mode
	statsInterval = 10 * time.Second
)

func main() {
	log.SetFlags(log.Ltime | log.Lmsgprefix)
	log.SetPrefix("[pctether] ")

	cmd := "up" // default command
	if len(os.Args) >= 2 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "up":
		cmdUp(false)
	case "auto":
		cmdAuto()
	case "status":
		cmdStatus()
	case "version":
		fmt.Println("pctether v0.5.0 — LinkBridge PC client")
	default:
		fmt.Fprintf(os.Stderr, `pctether — LinkBridge USB tether client

Usage:
  pctether up      Start the tunnel (requires phone connected + LinkBridge running)
  pctether auto    Watch for phone plug/unplug and start/stop automatically
  pctether status  Show current tunnel status and byte counters
  pctether version Print version

Flags:
  (none yet — single instance, single phone)
`)
		os.Exit(1)
	}
}

// ── 'up' command ──────────────────────────────────────────────────────────────

func cmdUp(quietStart bool) {
	if !quietStart {
		log.Println("Starting tunnel...")
	}

	// 1. ADB forward
	adb := &ADBManager{}
	if err := adb.WaitForDevice(); err != nil {
		log.Fatalf("ADB: %v", err)
	}
	log.Printf("Device: %s", adb.DeviceSerial())
	if err := adb.Forward(); err != nil {
		log.Fatalf("ADB forward: %v", err)
	}
	log.Printf("adb forward %s — OK", forwardSpec)
	defer adb.RemoveForward()

	// 2. Adapter
	adp := NewAdapter()
	if err := adp.Create(adapterName); err != nil {
		log.Fatalf("Create adapter: %v", err)
	}
	defer adp.Cleanup()

	// 3. tun2socks engine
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
	time.Sleep(1 * time.Second)

	// 4. IP / routes
	if err := adp.ConfigureIP(adapterIP, adapterCIDR, adapterMTU); err != nil {
		log.Printf("ConfigureIP warning: %v (continuing)", err)
	}
	if err := adp.AddRoutes(); err != nil {
		log.Printf("AddRoutes warning: %v (continuing)", err)
	}

	// 5. DNS relay — bind on 127.0.0.1:53 (always available, loopback bypasses TUN)
	// We try the adapter IP first so the adapter's own DNS setting points there,
	// but fall back to 127.0.0.1 immediately if it fails (IP not yet configured).
	dnsBindAddr := dnsListen
	dns := NewDNSRelay(dnsBindAddr, socksAddr)
	if err := dns.Start(); err != nil {
		log.Printf("DNS relay on %s failed (%v), falling back to 127.0.0.1:53", dnsBindAddr, err)
		dnsBindAddr = "127.0.0.1:53"
		dns = NewDNSRelay(dnsBindAddr, socksAddr)
		if err2 := dns.Start(); err2 != nil {
			log.Printf("DNS relay on 127.0.0.1:53 also failed (%v), trying :5353", err2)
			dnsBindAddr = "127.0.0.1:5353"
			dns = NewDNSRelay(dnsBindAddr, socksAddr)
			if err3 := dns.Start(); err3 != nil {
				log.Fatalf("DNS relay: %v", err3)
			}
		}
	}
	defer dns.Stop()

	// Point the adapter's DNS at whatever address we bound on
	dnsIP := dnsBindAddr
	if idx := len(dnsBindAddr) - 1; dnsBindAddr[idx-2] == ':' || dnsBindAddr[idx-1] == ':' || dnsBindAddr[0:7] == "127.0.0" {
		// strip port — take just the IP part
		if host, _, err := splitHostPort(dnsBindAddr); err == nil {
			dnsIP = host
		}
	}
	if err := adp.SetDNS(dnsIP); err != nil {
		log.Printf("SetDNS warning: %v (continuing)", err)
	}

	// Write state file so 'status' can read it
	writeState("running", adb.DeviceSerial())
	defer writeState("stopped", "")

	log.Printf("Tunnel UP — %s  proxy %s  dns %s",
		adapterIP+"/"+adapterCIDR, socksAddr, dnsListen)
	log.Println("Press Ctrl+C to stop.")

	// 6. Stats printer
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		t := time.NewTicker(statsInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				printStats(dns)
			}
		}
	}()

	// 7. Watch for device disconnect — stop tunnel if phone unplugs
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pollInterval):
				if _, err := findDevice(); err != nil {
					log.Println("Phone disconnected — stopping tunnel")
					stop()
					return
				}
			}
		}
	}()

	<-ctx.Done()
	printStats(dns)
	log.Println("Shutting down — restoring routes and DNS...")
}

// ── 'auto' command ────────────────────────────────────────────────────────────

func cmdAuto() {
	log.Println("Auto-connect mode — watching for phone...")
	log.Println("Press Ctrl+C to exit.")

	var tunnelRunning atomic.Bool

	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollInterval):
		}

		_, err := findDevice()
		phonePresent := err == nil

		if phonePresent && !tunnelRunning.Load() {
			log.Println("Phone detected — starting tunnel")
			tunnelRunning.Store(true)
			go func() {
				defer tunnelRunning.Store(false)
				cmdUp(true)
				log.Println("Tunnel stopped — waiting for phone reconnect...")
			}()
		}
		// If phone disappeared, cmdUp's internal watcher already called stop()
		// and tunnelRunning will reset to false via the defer above.
	}
}

// ── 'status' command ──────────────────────────────────────────────────────────

func cmdStatus() {
	state, device := readState()
	fmt.Printf("Status:  %s\n", state)
	if device != "" {
		fmt.Printf("Device:  %s\n", device)
	}
	fmt.Printf("Adapter: %s  %s/%s\n", adapterName, adapterIP, adapterCIDR)
	fmt.Printf("Proxy:   %s\n", socksAddr)
	fmt.Printf("DNS:     %s → 8.8.8.8:53 via SOCKS5\n", dnsListen)
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func printStats(dns *DNSRelay) {
	log.Printf("Stats — DNS queries served: %d  cache hits: %d",
		dns.QueryCount(), dns.CacheHits())
}

// stateFile stores a one-line status for 'pctether status'
func stateFile() string {
	return os.TempDir() + "/pctether.state"
}

func writeState(status, device string) {
	content := fmt.Sprintf("%s\n%s\n", status, device)
	_ = os.WriteFile(stateFile(), []byte(content), 0644)
}

func readState() (status, device string) {
	data, err := os.ReadFile(stateFile())
	if err != nil {
		return "stopped", ""
	}
	lines := splitLines(string(data))
	if len(lines) >= 1 {
		status = lines[0]
	}
	if len(lines) >= 2 {
		device = lines[1]
	}
	return
}

func splitHostPort(addr string) (host, port string, err error) {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			return addr[:i], addr[i+1:], nil
		}
	}
	return addr, "", fmt.Errorf("no port in %q", addr)
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, c := range s {
		if c == '\n' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
		} else {
			cur += string(c)
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
