package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/tunnel/statistic"
)

const tokenHeader = "X-Pctether-Token"

// stateFile is written while a tunnel process is alive so that
// `pctether status` and `pctether down` can find its control listener.
type stateFile struct {
	Status    string    `json:"status"`
	Device    string    `json:"device,omitempty"`
	PID       int       `json:"pid"`
	Control   string    `json:"control"`
	Token     string    `json:"token"`
	StartedAt time.Time `json:"started_at"`
}

// StatusInfo is the live status returned by the control listener.
type StatusInfo struct {
	Status            string    `json:"status"`
	Device            string    `json:"device,omitempty"`
	PID               int       `json:"pid"`
	Adapter           string    `json:"adapter"`
	AdapterIP         string    `json:"adapter_ip"`
	Proxy             string    `json:"proxy"`
	DNS               string    `json:"dns"`
	UploadTotal       int64     `json:"upload_total"`
	DownloadTotal     int64     `json:"download_total"`
	ActiveConnections int       `json:"active_connections"`
	DNSQueries        int64     `json:"dns_queries"`
	DNSCacheHits      int64     `json:"dns_cache_hits"`
	StartedAt         time.Time `json:"started_at"`
}

type controlServer struct {
	mu    sync.RWMutex
	info  StatusInfo
	state stateFile
	dns   *DNSRelay

	ln     net.Listener
	srv    *http.Server
	token  string
	cancel context.CancelFunc
}

func newControlServer(cancel context.CancelFunc) (*controlServer, error) {
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		return nil, fmt.Errorf("generate token: %w", err)
	}
	now := time.Now()
	return &controlServer{
		info: StatusInfo{
			Status:    "starting",
			PID:       os.Getpid(),
			Adapter:   adapterName,
			AdapterIP: adapterIP + "/" + adapterCIDR,
			Proxy:     socksAddr,
			DNS:       dnsListen,
			StartedAt: now,
		},
		state: stateFile{
			Status:    "starting",
			PID:       os.Getpid(),
			Token:     hex.EncodeToString(tok),
			StartedAt: now,
		},
		token:  hex.EncodeToString(tok),
		cancel: cancel,
	}, nil
}

func (c *controlServer) start() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	c.ln = ln
	c.mu.Lock()
	c.state.Control = ln.Addr().String()
	c.mu.Unlock()

	mux := http.NewServeMux()
	mux.HandleFunc("/status", c.handleStatus)
	mux.HandleFunc("/stop", c.handleStop)
	c.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 2 * time.Second,
	}
	go func() { _ = c.srv.Serve(ln) }()

	return c.persist()
}

func (c *controlServer) setStatus(status string) {
	c.mu.Lock()
	c.info.Status = status
	c.state.Status = status
	c.mu.Unlock()
	_ = c.persist()
}

func (c *controlServer) setDevice(serial string) {
	c.mu.Lock()
	c.info.Device = serial
	c.state.Device = serial
	c.mu.Unlock()
	_ = c.persist()
}

func (c *controlServer) setProxy(proxy string) {
	c.mu.Lock()
	c.info.Proxy = proxy
	c.mu.Unlock()
}

func (c *controlServer) setDNS(dnsAddr string, relay *DNSRelay) {
	c.mu.Lock()
	c.info.DNS = dnsAddr
	c.dns = relay
	c.mu.Unlock()
}

func (c *controlServer) snapshot() StatusInfo {
	c.mu.RLock()
	info := c.info
	relay := c.dns
	c.mu.RUnlock()

	snap := statistic.DefaultManager.Snapshot()
	if snap != nil {
		info.UploadTotal = snap.UploadTotal
		info.DownloadTotal = snap.DownloadTotal
		info.ActiveConnections = len(snap.Connections)
	}
	if relay != nil {
		info.DNSQueries = relay.QueryCount()
		info.DNSCacheHits = relay.CacheHits()
	}
	return info
}

func (c *controlServer) authorized(r *http.Request) bool {
	got := r.Header.Get(tokenHeader)
	return len(got) == len(c.token) &&
		subtle.ConstantTimeCompare([]byte(got), []byte(c.token)) == 1
}

func (c *controlServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !c.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(c.snapshot())
}

func (c *controlServer) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !c.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
	c.cancel()
}

func (c *controlServer) persist() error {
	c.mu.RLock()
	data, err := json.Marshal(c.state)
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	return os.WriteFile(stateFilePath(), data, 0600)
}

// close stops the control listener and removes the state file if it still
// belongs to this tunnel process.
func (c *controlServer) close() {
	if c.srv != nil {
		_ = c.srv.Close()
	}
	if c.ln != nil {
		_ = c.ln.Close()
	}
	if cur, err := readStateFile(); err == nil && cur.Token == c.token {
		_ = os.Remove(stateFilePath())
	}
}

func stateFilePath() string {
	return filepath.Join(os.TempDir(), "pctether.state")
}

func readStateFile() (stateFile, error) {
	var st stateFile
	data, err := os.ReadFile(stateFilePath())
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
	}
	if st.Control == "" || st.Token == "" {
		return st, fmt.Errorf("empty control fields")
	}
	return st, nil
}

func controlClient() *http.Client {
	return &http.Client{Timeout: 2 * time.Second}
}

func queryStatus(st stateFile) (StatusInfo, error) {
	var info StatusInfo
	req, err := http.NewRequest(http.MethodGet, "http://"+st.Control+"/status", nil)
	if err != nil {
		return info, err
	}
	req.Header.Set(tokenHeader, st.Token)
	resp, err := controlClient().Do(req)
	if err != nil {
		return info, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return info, fmt.Errorf("status: HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return info, err
	}
	return info, nil
}

// ensureNotRunning fails if a live pctether control listener is present.
func ensureNotRunning() error {
	st, err := readStateFile()
	if err != nil {
		return nil
	}
	info, err := queryStatus(st)
	if err != nil {
		return nil // stale state file from a crash
	}
	return fmt.Errorf("pctether is already running (pid %d)", info.PID)
}

// ── 'down' command ────────────────────────────────────────────────────────────

func cmdDown() error {
	st, err := readStateFile()
	if err != nil {
		fmt.Println("pctether is not running")
		return nil
	}
	if _, err := queryStatus(st); err != nil {
		fmt.Println("pctether is not running")
		return nil
	}

	req, err := http.NewRequest(http.MethodPost, "http://"+st.Control+"/stop", nil)
	if err != nil {
		return err
	}
	req.Header.Set(tokenHeader, st.Token)
	resp, err := controlClient().Do(req)
	if err != nil {
		return fmt.Errorf("send stop request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("stop request: HTTP %d", resp.StatusCode)
	}

	deadline := time.Now().Add(30 * time.Second)
	lastStatus := ""
	for time.Now().Before(deadline) {
		info, err := queryStatus(st)
		if err != nil {
			fmt.Println("pctether stopped")
			return nil
		}
		lastStatus = info.Status
		time.Sleep(100 * time.Millisecond)
	}
	if lastStatus == "" {
		lastStatus = "unknown"
	}
	return fmt.Errorf("pctether did not stop within 30s (status: %s)", lastStatus)
}
