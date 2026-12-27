package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/engine"
	"github.com/xjasonlyu/tun2socks/v2/tunnel/statistic"
)

const (
	adapterIP   = "10.1.19.2"
	gatewayIP   = "10.1.19.1"
	adapterCIDR = "24"
	adapterMTU  = 1500
	proxyURL    = "pctether://127.0.0.1:1080?udp=127.0.0.1:1081"
	dnsListen   = "10.1.19.2:53"
	dnsFallback = "127.0.0.1:53"
	socksAddr   = "127.0.0.1:1080"
	pcLinkAddr  = "127.0.0.1:1082"

	// Auto-connect / device-disconnect poll interval.
	pollInterval = 2 * time.Second
	// Stats print interval in 'up' mode.
	statsInterval = 10 * time.Second
	// Time to wait for the phone SOCKS5 server after adb forward.
	proxyWait = 5 * time.Second
	// Wi-Fi mode: retry a dropped phone link for this long, then clean up.
	wifiRetryTimeout = 30 * time.Second
	clientVer        = "v0.1.3"

	developerName    = "Umair Saeed"
	developerWebsite = "https://devuspk.netlify.app/"
	developerEmail   = "umairdevus@gmail.com"
	developerGitHub  = "https://github.com/DevUs-lab/PCTether"
)

var (
	errPhoneDisconnected = errors.New("phone disconnected")
	errConnectionLost    = errors.New("tunnel connection lost")
	errWiFiLinkLost      = errors.New("Wi-Fi link to phone was lost for 30 seconds - routes, DNS and adapter were cleaned up")
	errAuthFailed        = errors.New("SOCKS5 authentication failed")
)

func main() {
	log.SetFlags(log.Ltime | log.Lmsgprefix)
	log.SetPrefix("[pctether] ")

	cmd := "up"
	if len(os.Args) >= 2 {
		cmd = os.Args[1]
	} else if runtime.GOOS == "windows" {
		// Double-clicking pctether.exe starts the tray app.
		cmd = "tray"
	}

	switch cmd {
	case "tray":
		cmdTray()
	case "up":
		if err := cmdUp(); err != nil {
			log.Printf("Error: %v", err)
			os.Exit(1)
		}
	case "down":
		if err := cmdDown(); err != nil {
			log.Printf("Error: %v", err)
			os.Exit(1)
		}
	case "auto":
		cmdAuto()
	case "status":
		cmdStatus()
	case "version", "-version", "--version", "-v":
		fmt.Printf("pctether %s - PCTether PC client\n", clientVer)
	case "help", "-h", "--help":
		usage(os.Stdout)
	default:
		usage(os.Stderr)
		os.Exit(2)
	}
}

func usage(w *os.File) {
	fmt.Fprintf(w, `pctether %s - USB / optional Wi-Fi tether client

Usage:
  pctether up       Start the tunnel (needs phone connected + PCTether running)
  pctether up --wifi <phone-ip>[:port] --token <token>
                    Start the tunnel over Wi-Fi instead of USB
  pctether down     Stop a running tunnel cleanly
  pctether status   Show tunnel status and usage counters
  pctether auto     Watch for phone plug/unplug and start/stop automatically
  pctether tray     Windows tray app (click icon to connect, auto-connect)
  pctether version  Print version
  pctether help     Show this help and links

Requirements:
  Windows: Administrator shell + wintun.dll next to pctether.exe
  Linux:   root or CAP_NET_ADMIN (/dev/net/tun)
  Both:    adb in PATH, USB debugging enabled, PCTether app started on phone

Developer: %s
Website:   %s
Email:     %s
GitHub:    %s
`, clientVer, developerName, developerWebsite, developerEmail, developerGitHub)
}

// ---- 'up' command ----

type tunnelOptions struct {
	wifiHost  string
	wifiPort  string
	wifiToken string
}

func (o tunnelOptions) wifi() bool { return o.wifiHost != "" }

// wifiProxyURL builds the authenticated SOCKS5 URL used as the tun2socks
// proxy in Wi-Fi mode: socks5://pctether:<token>@<phone-ip>:<port>.
// Never log its return value because it contains the token.
func wifiProxyURL(proxyAddr, token string) string {
	u := &url.URL{
		Scheme: "socks5",
		Host:   proxyAddr,
		User:   url.UserPassword("pctether", token),
	}
	return u.String()
}

func parseUpOptions(args []string) (tunnelOptions, error) {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	wifi := fs.String("wifi", "", "")
	token := fs.String("token", "", "")
	if err := fs.Parse(args); err != nil {
		return tunnelOptions{}, fmt.Errorf("invalid up arguments: usage: pctether up [--wifi <phone-ip>[:port] --token <token>]")
	}
	if fs.NArg() != 0 {
		return tunnelOptions{}, fmt.Errorf("unexpected argument: usage: pctether up [--wifi <phone-ip>[:port] --token <token>]")
	}
	if *wifi == "" {
		if *token != "" {
			return tunnelOptions{}, fmt.Errorf("--token requires --wifi")
		}
		return tunnelOptions{}, nil
	}

	wifiArg := strings.TrimSpace(*wifi)
	host, port := wifiArg, "1080"
	if strings.Contains(wifiArg, ":") {
		h, p, err := net.SplitHostPort(wifiArg)
		if err != nil {
			return tunnelOptions{}, fmt.Errorf("invalid --wifi address %q (expected <phone-ip>[:port])", wifiArg)
		}
		host, port = h, p
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return tunnelOptions{}, fmt.Errorf("invalid --wifi phone IPv4 address %q", host)
	}
	host = ip.To4().String()
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return tunnelOptions{}, fmt.Errorf("invalid --wifi port %q", port)
	}
	if *token == "" {
		return tunnelOptions{}, fmt.Errorf("--token is required when --wifi is used")
	}
	if len(*token) > 255 {
		return tunnelOptions{}, fmt.Errorf("--token is too long (max 255 bytes)")
	}
	return tunnelOptions{wifiHost: host, wifiPort: port, wifiToken: *token}, nil
}

func cmdUp() error {
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts, err := parseUpOptions(os.Args[2:])
	if err != nil {
		return err
	}
	if err := ensureNotRunning(); err != nil {
		return err
	}
	return runTunnel(ctx, false, opts)
}

// runTunnel brings up the whole tunnel and blocks until ctx is cancelled,
// the control server receives 'down', or the phone is unplugged.
// All cleanup is handled by deferred calls, including on error/panic.
func runTunnel(ctx context.Context, quiet bool, opts tunnelOptions) (retErr error) {
	if err := ensureNotRunning(); err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ctl, err := newControlServer(cancel)
	if err != nil {
		return fmt.Errorf("control server: %w", err)
	}
	if err := ctl.start(); err != nil {
		return fmt.Errorf("control server: %w", err)
	}
	defer ctl.close()

	if !quiet {
		log.Println("Starting tunnel...")
	}

	wifiMode := opts.wifi()
	proxyAddr := socksAddr
	displayProxy := socksAddr
	engineProxyURL := proxyURL
	if wifiMode {
		proxyAddr = net.JoinHostPort(opts.wifiHost, opts.wifiPort)
		engineProxyURL = wifiProxyURL(proxyAddr, opts.wifiToken)
		displayProxy = proxyAddr + " (Wi-Fi, auth)"
	}

	// 1. Wait for the phone over ADB (USB mode), or use the Wi-Fi address.
	adb := &ADBManager{}
	if wifiMode {
		ctl.setDevice("wifi:" + opts.wifiHost)
		ctl.setProxy(displayProxy)
		if !quiet {
			log.Printf("Wi-Fi phone: %s", proxyAddr)
		}
	} else {
		if err := adb.WaitForDevice(runCtx); err != nil {
			return err
		}
		ctl.setDevice(adb.DeviceSerial())
		log.Printf("Device: %s", adb.DeviceSerial())
	}

	// 2. Create/validate the TUN/virtual adapter.
	adp := NewAdapter()
	if err := adp.Create(adapterName); err != nil {
		return fmt.Errorf("create adapter: %w", err)
	}

	// 3. Start tun2socks. engine.Start() exits on fatal startup errors;
	// at this point no routes, DNS or adb forward have been touched yet.
	key := &engine.Key{
		Proxy:    engineProxyURL,
		Device:   tunDevice(adp),
		MTU:      adapterMTU,
		LogLevel: "warning",
	}
	engine.Insert(key)
	engine.Start()

	// Everything below is cleaned up in reverse order on any return path.
	var dns *DNSRelay
	var forwardSet bool
	engineStarted := true
	defer func() {
		ctl.setStatus("stopping")
		if dns != nil {
			dns.Stop()
		}
		log.Println("Cleanup: removing routes and DNS")
		// Adapter routes/DNS must be removed while the interface still exists.
		adp.Cleanup()
		if engineStarted {
			log.Println("Cleanup: stopping engine")
			done := make(chan struct{})
			go func() {
				engine.Stop()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(6 * time.Second):
				// Never let a stuck netstack shutdown keep the adapter/routes
				// alive or leave Ctrl+C hanging. The process exit releases the
				// Wintun session; the launcher/stop script removes any leftover
				// adapter if Windows keeps it.
				log.Println("Cleanup: engine stop timed out")
			}
		}
		if forwardSet {
			log.Println("Cleanup: removing adb forward")
			adb.RemoveForward()
		}
		log.Println("Cleanup: done")
	}()

	statistic.DefaultManager.ResetStatistic()

	// 4. USB: adb forward tcp:1080 tcp:1080. Wi-Fi: nothing to forward.
	if !wifiMode {
		if err := adb.Forward(); err != nil {
			return fmt.Errorf("adb forward: %w", err)
		}
		forwardSet = true
		log.Printf("adb forward %s - OK", forwardSpec)
	}

	// 5. Make sure the phone-side SOCKS5 listener is actually reachable.
	// A TCP connect alone is not enough: adb forward accepts connections
	// locally and only then fails to reach the phone. Complete a SOCKS5
	// greeting (and RFC1929 auth in Wi-Fi mode) so `up` fails cleanly when
	// the app is not started or the token is wrong.
	if wifiMode {
		if err := waitForWiFiProxy(runCtx, proxyAddr, "pctether", opts.wifiToken, proxyWait); err != nil {
			return fmt.Errorf("phone Wi-Fi SOCKS5 proxy unreachable at %s - enable Wi-Fi mode on the phone: %w",
				proxyAddr, err)
		}
	} else {
		if err := waitForProxy(runCtx, socksAddr, proxyWait); err != nil {
			return fmt.Errorf("phone SOCKS5 proxy unreachable at %s - start PCTether on the phone: %w",
				socksAddr, err)
		}
	}

	// 6. IP / routes.
	if err := adp.ConfigureIP(adapterIP, adapterCIDR, adapterMTU); err != nil {
		return fmt.Errorf("configure IP: %w", err)
	}
	if wifiMode {
		// CRITICAL: keep phone traffic out of the TUN by routing the phone IP
		// via the original default gateway/interface before catch-all routes.
		if err := adp.AddHostRoute(opts.wifiHost); err != nil {
			return fmt.Errorf("add phone host route: %w", err)
		}
	}
	if err := adp.AddRoutes(); err != nil {
		return fmt.Errorf("add routes: %w", err)
	}

	// 7. DNS relay. Prefer the adapter's own IP; fall back to 127.0.0.1:53.
	// (A non-53 port cannot be advertised as a DNS server, so there is no
	// 5353 fallback.)
	var lastDNSerr error
	var dnsAddr string
	for _, addr := range []string{dnsListen, dnsFallback} {
		var relay *DNSRelay
		if wifiMode {
			relay = NewDNSRelayAuth(addr, proxyAddr, "pctether", opts.wifiToken)
		} else {
			relay = NewDNSRelay(addr, socksAddr)
		}
		if err := relay.Start(); err != nil {
			lastDNSerr = err
			log.Printf("DNS relay on %s failed: %v", addr, err)
			continue
		}
		dns = relay
		dnsAddr = addr
		break
	}
	if dns == nil {
		return fmt.Errorf("start DNS relay: %w", lastDNSerr)
	}
	dnsIP, _, err := net.SplitHostPort(dnsAddr)
	if err != nil {
		return fmt.Errorf("DNS listen address %q: %w", dnsAddr, err)
	}
	if err := adp.SetDNS(dnsIP); err != nil {
		return fmt.Errorf("set DNS %s: %w", dnsIP, err)
	}
	ctl.setDNS(dnsAddr, dns)
	ctl.setStatus("running")

	if wifiMode {
		log.Printf("Tunnel UP - adapter %s (%s/%s)  proxy %s (SOCKS5 auth)  dns %s -> %s over TCP/SOCKS5  udp via SOCKS5 ASSOCIATE",
			adapterName, adapterIP, adapterCIDR, proxyAddr, dnsAddr, upstreamDNS)
		log.Printf("Wi-Fi mode: phone %s via original gateway  (token hidden)", opts.wifiHost)
	} else {
		log.Printf("Tunnel UP - adapter %s (%s/%s)  proxy %s  dns %s -> %s over TCP/SOCKS5  udp relay tcp:1081",
			adapterName, adapterIP, adapterCIDR, proxyAddr, dnsAddr, upstreamDNS)
	}
	log.Println("Press Ctrl+C to stop.")

	// Tell the phone app the PC tunnel is active (shown on the phone screen).
	// USB mode: via adb forward on 127.0.0.1:1082.
	// Wi-Fi mode: dial phone's Wi-Fi IP on port 1082 directly.
	if wifiMode {
		pcLinkTarget := net.JoinHostPort(opts.wifiHost, "1082")
		go runPCLink(runCtx, pcLinkTarget, opts.wifiToken)
	} else {
		go runPCLink(runCtx, pcLinkAddr, "")
	}

	// 8. Periodic usage stats.
	go func() {
		t := time.NewTicker(statsInterval)
		defer t.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
				printStats(ctl)
			}
		}
	}()

	// 9. Watch for the phone being unplugged, and keep the adb forwards and
	// the phone proxy alive. A brief USB/adb transport reset can drop all adb
	// forwards even though the phone is still listed, and stopping the app on
	// the phone drops the proxy while the USB device stays connected. Without
	// this check the tray would keep showing "Connected" while new
	// connections are refused or fail.
	phoneGone := make(chan struct{})
	connLost := make(chan struct{})
	wifiLost := make(chan struct{})
	go func() {
		t := time.NewTicker(pollInterval)
		defer t.Stop()
		if wifiMode {
			var failingSince time.Time
			for {
				select {
				case <-runCtx.Done():
					return
				case <-t.C:
					perr := probeWiFiTunnel(proxyAddr, "pctether", opts.wifiToken)
					if perr == nil {
						if !failingSince.IsZero() {
							log.Println("Wi-Fi link restored")
							failingSince = time.Time{}
						}
						continue
					}
					if failingSince.IsZero() {
						failingSince = time.Now()
						log.Printf("Wi-Fi link check failed (%v) - retrying for %s", perr, wifiRetryTimeout)
						continue
					}
					if time.Since(failingSince) >= wifiRetryTimeout {
						log.Printf("Wi-Fi link to phone lost for %s - cleaning up and exiting", wifiRetryTimeout)
						close(wifiLost)
						cancel()
						return
					}
				}
			}
		}
		missed := 0
		hardUnhealthy := 0
		softUnhealthy := 0
		recovering := false
		for {
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
				serial, err := findDevice()
				if err != nil || serial != adb.DeviceSerial() {
					missed++
					if missed >= 2 {
						close(phoneGone)
						cancel()
						return
					}
					continue
				}
				missed = 0

				recreated, ferr := adb.EnsureForwards()
				if recreated {
					if ferr == nil {
						log.Println("adb forwards were missing - restored")
					} else {
						log.Printf("adb forwards were missing - restore incomplete: %v", ferr)
					}
					if !sleepCtx(runCtx, 200*time.Millisecond) {
						return
					}
				}
				perr := ferr
				if perr == nil {
					perr = probeTunnelHealth()
				}
				if perr != nil {
					// A dead proxy closes the forwarded connection quickly
					// (connection refused/reset/EOF): treat that as a hard
					// failure. A timeout can also happen when the phone is
					// busy with other traffic, so retry it longer before
					// tearing down a working tunnel (~18s at 3s per probe).
					var ne net.Error
					if errors.As(perr, &ne) && ne.Timeout() {
						softUnhealthy++
						hardUnhealthy = 0
						if !recovering {
							recovering = true
							log.Printf("Tunnel health check timed out (%v) - retrying", perr)
						}
						if softUnhealthy >= 6 {
							log.Println("Tunnel connection lost - stopping so it can reconnect")
							close(connLost)
							cancel()
							return
						}
					} else {
						hardUnhealthy++
						softUnhealthy = 0
						if !recovering {
							recovering = true
							log.Printf("Tunnel health check failed (%v) - retrying", perr)
						}
						if hardUnhealthy >= 2 {
							log.Println("Tunnel connection lost - stopping so it can reconnect")
							close(connLost)
							cancel()
							return
						}
					}
					continue
				}
				if recovering {
					log.Println("Tunnel connection restored")
					recovering = false
				}
				hardUnhealthy = 0
				softUnhealthy = 0
			}
		}
	}()

	<-runCtx.Done()

	printStats(ctl)
	select {
	case <-phoneGone:
		log.Println("Phone disconnected - stopping tunnel")
		return errPhoneDisconnected
	case <-connLost:
		log.Println("Connection lost - tunnel stopped")
		return errConnectionLost
	case <-wifiLost:
		log.Println("Wi-Fi link lost - tunnel stopped")
		return errWiFiLinkLost
	default:
	}

	if runCtx.Err() != nil {
		log.Println("Shutting down - restoring routes and DNS...")
	}
	return nil
}

// probeTunnelHealth verifies that the local adb forward still reaches the
// phone SOCKS5 proxy by completing a no-auth SOCKS5 greeting.
func probeTunnelHealth() error {
	c, err := net.DialTimeout("tcp", socksAddr, 2*time.Second)
	if err != nil {
		return fmt.Errorf("SOCKS5 proxy at %s: %w", socksAddr, err)
	}
	err = socks5Greeting(c)
	_ = c.Close()
	if err != nil {
		return fmt.Errorf("SOCKS5 proxy at %s: %w", socksAddr, err)
	}
	return nil
}

// probeWiFiTunnel verifies that the phone's authenticated SOCKS5 listener is
// still reachable over Wi-Fi (greeting + RFC1929 username/password).
func probeWiFiTunnel(addr, user, pass string) error {
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return fmt.Errorf("SOCKS5 proxy at %s: %w", addr, err)
	}
	err = socks5AuthHandshake(c, user, pass)
	_ = c.Close()
	if err != nil {
		return fmt.Errorf("SOCKS5 proxy at %s: %w", addr, err)
	}
	return nil
}

// ---- 'auto' command ----

func cmdAuto() {
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Println("Auto-connect mode - watching for phone...")
	log.Println("Press Ctrl+C to exit.")

	for {
		if ctx.Err() != nil {
			return
		}

		if _, err := findDevice(); err != nil {
			if !sleepCtx(ctx, pollInterval) {
				return
			}
			continue
		}

		if err := ensureNotRunning(); err != nil {
			log.Printf("%v - waiting", err)
			if !sleepCtx(ctx, pollInterval) {
				return
			}
			continue
		}

		log.Println("Phone detected - starting tunnel")
		err := runTunnel(ctx, true, tunnelOptions{})
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errPhoneDisconnected) {
			log.Println("Tunnel stopped - waiting for phone to reconnect...")
		} else if err != nil {
			log.Printf("Tunnel stopped: %v - retrying in %s...", err, pollInterval)
		} else {
			log.Println("Tunnel stopped - waiting for phone...")
		}
		if !sleepCtx(ctx, pollInterval) {
			return
		}
	}
}

// ---- 'status' command ----

func cmdStatus() {
	st, err := readStateFile()
	if err != nil {
		fmt.Println("Status:  stopped")
		return
	}
	info, err := queryStatus(st)
	if err != nil {
		fmt.Println("Status:  stopped (stale state file)")
		return
	}
	printStatus(info)
}

func printStatus(s StatusInfo) {
	fmt.Printf("Status:  %s (pid %d, since %s)\n", s.Status, s.PID, s.StartedAt.Format("2006-01-02 15:04:05"))
	if s.Device != "" {
		fmt.Printf("Device:  %s\n", s.Device)
	}
	fmt.Printf("Adapter: %s  %s\n", s.Adapter, s.AdapterIP)
	fmt.Printf("Proxy:   %s\n", s.Proxy)
	fmt.Printf("DNS:     %s -> %s via TCP/SOCKS5\n", s.DNS, upstreamDNS)
	fmt.Printf("Traffic: up %s  down %s  (active connections: %d)\n",
		formatBytes(s.UploadTotal), formatBytes(s.DownloadTotal), s.ActiveConnections)
	fmt.Printf("DNS:     queries %d  cache hits %d\n", s.DNSQueries, s.DNSCacheHits)
}

func printStats(ctl *controlServer) {
	s := ctl.snapshot()
	log.Printf("Stats - up %s  down %s  connections %d  DNS %d queries/%d cache hits",
		formatBytes(s.UploadTotal), formatBytes(s.DownloadTotal),
		s.ActiveConnections, s.DNSQueries, s.DNSCacheHits)
}

// ---- Helpers ----

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func waitForProxy(ctx context.Context, addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		d := net.Dialer{Timeout: 500 * time.Millisecond}
		c, err := d.DialContext(ctx, "tcp", addr)
		if err == nil {
			lastErr = socks5Greeting(c)
			_ = c.Close()
			if lastErr == nil {
				return nil
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return lastErr
		}
		if !sleepCtx(ctx, 200*time.Millisecond) {
			return ctx.Err()
		}
	}
}

func waitForWiFiProxy(ctx context.Context, addr, user, pass string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		d := net.Dialer{Timeout: 500 * time.Millisecond}
		c, err := d.DialContext(ctx, "tcp", addr)
		if err == nil {
			lastErr = socks5AuthHandshake(c, user, pass)
			_ = c.Close()
			if lastErr == nil {
				return nil
			}
			if errors.Is(lastErr, errAuthFailed) {
				return fmt.Errorf("%w - check --token", errAuthFailed)
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return lastErr
		}
		if !sleepCtx(ctx, 200*time.Millisecond) {
			return ctx.Err()
		}
	}
}

// socks5AuthHandshake performs SOCKS5 method negotiation requiring
// username/password (RFC 1929). The password is never included in errors.
func socks5AuthHandshake(c net.Conn, user, pass string) error {
	if len(user) > 255 || len(pass) > 255 {
		return fmt.Errorf("credentials too long")
	}
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte{5, 1, 2}); err != nil {
		return fmt.Errorf("socks5 greeting write: %w", err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(c, buf); err != nil {
		return fmt.Errorf("socks5 greeting read: %w", err)
	}
	if buf[0] != 5 {
		return fmt.Errorf("unexpected socks5 greeting reply %v", buf)
	}
	if buf[1] == 0xFF {
		return fmt.Errorf("socks5 server rejected username/password method")
	}
	if buf[1] != 2 {
		return fmt.Errorf("unexpected socks5 auth method %d", buf[1])
	}
	msg := make([]byte, 0, 3+len(user)+len(pass))
	msg = append(msg, 1, byte(len(user)))
	msg = append(msg, user...)
	msg = append(msg, byte(len(pass)))
	msg = append(msg, pass...)
	if _, err := c.Write(msg); err != nil {
		return fmt.Errorf("socks5 auth write: %w", err)
	}
	if _, err := io.ReadFull(c, buf); err != nil {
		return fmt.Errorf("socks5 auth read: %w", err)
	}
	if buf[0] != 1 {
		return fmt.Errorf("unexpected socks5 auth reply %v", buf)
	}
	if buf[1] != 0 {
		return errAuthFailed
	}
	return nil
}

// socks5Greeting performs the no-auth method negotiation to confirm the
// listener on the other end really is the PCTether SOCKS5 app.
func socks5Greeting(c net.Conn) error {
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		return fmt.Errorf("socks5 greeting write: %w", err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(c, buf); err != nil {
		return fmt.Errorf("socks5 greeting read: %w", err)
	}
	if buf[0] != 5 || buf[1] != 0 {
		return fmt.Errorf("unexpected socks5 greeting reply %v", buf)
	}
	return nil
}

func formatBytes(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1f GB", float64(n)/1_000_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1f MB", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1f KB", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// runPCLink keeps a small TCP connection to the phone app alive while the
// tunnel is up, sending a periodic heartbeat. The phone shows "Phone is
// connected with PC" while this link is open and clears it when the PC stops.
//
// In USB mode addr is pcLinkAddr (127.0.0.1:1082, reached via adb forward).
// In Wi-Fi mode addr is <phone-wifi-ip>:1082, dialled directly over the LAN,
// and token authenticates the link before heartbeats. The token is never logged.
func runPCLink(ctx context.Context, addr string, token string) {
	for {
		if ctx.Err() != nil {
			return
		}
		d := net.Dialer{Timeout: 2 * time.Second}
		c, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			if !sleepCtx(ctx, 2*time.Second) {
				return
			}
			continue
		}
		log.Println("PC link connected to phone")
		first := []byte("P\n")
		if token != "" {
			first = []byte("AUTH " + token + "\nP\n")
		}
		writeErr := make(chan error, 1)
		hbCtx, hbCancel := context.WithCancel(ctx)
		go func(conn net.Conn) {
			defer conn.Close()
			if _, err := conn.Write(first); err != nil {
				writeErr <- err
				return
			}
			t := time.NewTicker(5 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-hbCtx.Done():
					writeErr <- hbCtx.Err()
					return
				case <-t.C:
					if _, err := conn.Write([]byte("P\n")); err != nil {
						writeErr <- err
						return
					}
				}
			}
		}(c)
		select {
		case <-ctx.Done():
			hbCancel()
			_ = c.Close()
			return
		case <-writeErr:
			hbCancel()
			_ = c.Close()
			log.Println("PC link to phone lost - reconnecting")
		}
		if !sleepCtx(ctx, time.Second) {
			return
		}
	}
}
