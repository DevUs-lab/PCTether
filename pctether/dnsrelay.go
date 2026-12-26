package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/proxy"
)

const (
	upstreamDNS   = "8.8.8.8:53"
	dnsTimeout    = 5 * time.Second
	maxDNSMsgSize = 512
)

// DNSRelay listens for UDP DNS queries on listenAddr, forwards each one
// over TCP through the SOCKS5 proxy to 8.8.8.8:53, and sends the reply back.
// Using DNS-over-TCP-through-SOCKS avoids the problem of UDP not being
// carried by the SOCKS5 proxy.
//
// A simple TTL-based cache reduces latency for repeated lookups.
type DNSRelay struct {
	listenAddr string
	proxyAddr  string
	proxyAuth  *proxy.Auth

	mu         sync.RWMutex
	cache      map[string]cacheEntry
	queryCount int64
	cacheHits  int64

	conn *net.UDPConn
}

// QueryCount returns total DNS queries handled.
func (r *DNSRelay) QueryCount() int64 { return atomic.LoadInt64(&r.queryCount) }

// CacheHits returns number of queries answered from cache.
func (r *DNSRelay) CacheHits() int64 { return atomic.LoadInt64(&r.cacheHits) }

type cacheEntry struct {
	response []byte
	expires  time.Time
}

func NewDNSRelay(listenAddr, proxyAddr string) *DNSRelay {
	return &DNSRelay{
		listenAddr: listenAddr,
		proxyAddr:  proxyAddr,
		cache:      make(map[string]cacheEntry),
	}
}

// NewDNSRelayAuth creates a DNS relay that authenticates to SOCKS5 with the
// given username/password (used by Wi-Fi mode).
func NewDNSRelayAuth(listenAddr, proxyAddr, user, pass string) *DNSRelay {
	r := NewDNSRelay(listenAddr, proxyAddr)
	r.proxyAuth = &proxy.Auth{User: user, Password: pass}
	return r
}

// Start begins listening; returns when the listener is ready.
func (r *DNSRelay) Start() error {
	addr, err := net.ResolveUDPAddr("udp4", r.listenAddr)
	if err != nil {
		return fmt.Errorf("resolve listen addr: %w", err)
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return fmt.Errorf("listen UDP %s: %w", r.listenAddr, err)
	}
	r.conn = conn
	log.Printf("DNS relay listening on %s → %s via SOCKS5 %s",
		r.listenAddr, upstreamDNS, r.proxyAddr)

	go r.loop()
	return nil
}

// Stop closes the listener.
func (r *DNSRelay) Stop() {
	if r.conn != nil {
		r.conn.Close()
	}
}

func (r *DNSRelay) loop() {
	buf := make([]byte, maxDNSMsgSize)
	for {
		n, clientAddr, err := r.conn.ReadFromUDP(buf)
		if err != nil {
			return // conn closed
		}
		query := make([]byte, n)
		copy(query, buf[:n])
		go r.handleQuery(query, clientAddr)
	}
}

func (r *DNSRelay) handleQuery(query []byte, client *net.UDPAddr) {
	if len(query) < 12 {
		return
	}
	atomic.AddInt64(&r.queryCount, 1)

	cacheKey := string(query[2:]) // skip 2-byte ID

	// Check cache
	r.mu.RLock()
	entry, hit := r.cache[cacheKey]
	r.mu.RUnlock()
	if hit && time.Now().Before(entry.expires) {
		atomic.AddInt64(&r.cacheHits, 1)
		// Patch the ID from the original query into the cached response
		resp := make([]byte, len(entry.response))
		copy(resp, entry.response)
		resp[0], resp[1] = query[0], query[1]
		_, _ = r.conn.WriteToUDP(resp, client)
		return
	}

	resp, err := r.forwardTCP(query)
	if err != nil {
		log.Printf("DNS relay error: %v", err)
		r.sendServFail(query, client)
		return
	}

	// Cache with a 60-second TTL (regardless of the DNS TTL in the answer)
	r.mu.Lock()
	now := time.Now()
	if len(r.cache) > 1024 {
		for k, e := range r.cache {
			if now.After(e.expires) {
				delete(r.cache, k)
			}
		}
	}
	r.cache[cacheKey] = cacheEntry{response: resp, expires: now.Add(60 * time.Second)}
	r.mu.Unlock()

	_, _ = r.conn.WriteToUDP(resp, client)
}

// sendServFail returns a minimal SERVFAIL response echoing the question so
// clients fail fast instead of waiting for their resolver timeout.
func (r *DNSRelay) sendServFail(query []byte, client *net.UDPAddr) {
	if len(query) < 12 {
		return
	}
	resp := make([]byte, len(query))
	copy(resp, query)
	resp[2] |= 0x80                // QR = response
	resp[3] = (resp[3] & 0xF0) | 2 // RCODE = SERVFAIL
	_, _ = r.conn.WriteToUDP(resp, client)
}

// forwardTCP sends the DNS query over TCP through the SOCKS5 proxy.
// DNS-over-TCP framing: 2-byte big-endian length prefix before the message.
func (r *DNSRelay) forwardTCP(query []byte) ([]byte, error) {
	dialer, err := proxy.SOCKS5("tcp", r.proxyAddr, r.proxyAuth, proxy.Direct)
	if err != nil {
		return nil, fmt.Errorf("create socks5 dialer: %w", err)
	}

	conn, err := dialer.Dial("tcp", upstreamDNS)
	if err != nil {
		return nil, fmt.Errorf("dial upstream DNS: %w", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(dnsTimeout))

	// Write: 2-byte length + query
	buf := make([]byte, 2+len(query))
	binary.BigEndian.PutUint16(buf[:2], uint16(len(query)))
	copy(buf[2:], query)
	if _, err := conn.Write(buf); err != nil {
		return nil, fmt.Errorf("write query: %w", err)
	}

	// Read: 2-byte length prefix
	var respLen [2]byte
	if _, err := io.ReadFull(conn, respLen[:]); err != nil {
		return nil, fmt.Errorf("read response length: %w", err)
	}
	size := binary.BigEndian.Uint16(respLen[:])
	if size == 0 || size > 65535 {
		return nil, fmt.Errorf("invalid DNS response length %d", size)
	}

	resp := make([]byte, size)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	return resp, nil
}
