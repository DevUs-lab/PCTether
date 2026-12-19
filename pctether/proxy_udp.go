package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/url"
	"sync"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/dialer"
	M "github.com/xjasonlyu/tun2socks/v2/metadata"
	"github.com/xjasonlyu/tun2socks/v2/proxy"
	socks5proxy "github.com/xjasonlyu/tun2socks/v2/proxy/socks5"
)

const (
	udpRelayVersion = 1
	udpDialTimeout  = 5 * time.Second
	maxUDPPayload   = 65535
)

// pctetherProxy combines the phone's SOCKS5 TCP server (port 1080) with
// PCTether's UDP-over-TCP relay (port 1081). adb forward only carries TCP,
// so UDP datagrams are framed inside a TCP connection to the phone app.
type pctetherProxy struct {
	tcp     *socks5proxy.Socks5
	udpAddr string
}

func parsePctetherProxy(u *url.URL) (proxy.Proxy, error) {
	if u.Host == "" {
		return nil, fmt.Errorf("pctether proxy: missing SOCKS5 address")
	}
	tcp, err := socks5proxy.New(u.Host, "", "")
	if err != nil {
		return nil, err
	}
	udpAddr := u.Query().Get("udp")
	if udpAddr == "" {
		host, _, splitErr := net.SplitHostPort(u.Host)
		if splitErr != nil {
			host = u.Host
		}
		udpAddr = net.JoinHostPort(host, "1081")
	}
	return &pctetherProxy{tcp: tcp, udpAddr: udpAddr}, nil
}

func (p *pctetherProxy) DialContext(ctx context.Context, metadata *M.Metadata) (net.Conn, error) {
	return p.tcp.DialContext(ctx, metadata)
}

func (p *pctetherProxy) DialUDP(metadata *M.Metadata) (net.PacketConn, error) {
	header, err := encodeUDPRelayTarget(metadata)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), udpDialTimeout)
	defer cancel()
	conn, err := dialer.DialContext(ctx, "tcp", p.udpAddr)
	if err != nil {
		return nil, fmt.Errorf("udp relay connect %s: %w", p.udpAddr, err)
	}
	if _, err := conn.Write(header); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("udp relay handshake: %w", err)
	}
	return &udpRelayPacketConn{
		conn:   conn,
		remote: metadata.Addr(),
	}, nil
}

// encodeUDPRelayTarget builds the phone relay handshake:
// version(1) + ATYP(1) + address(4 or 16) + port(2, big endian).
func encodeUDPRelayTarget(metadata *M.Metadata) ([]byte, error) {
	if !metadata.DstIP.IsValid() {
		return nil, fmt.Errorf("udp relay: invalid destination IP")
	}
	var atyp byte
	var ipBytes []byte
	if metadata.DstIP.Is4() {
		atyp = 1
		a := metadata.DstIP.As4()
		ipBytes = a[:]
	} else if metadata.DstIP.Is6() {
		atyp = 4
		a := metadata.DstIP.As16()
		ipBytes = a[:]
	} else {
		return nil, fmt.Errorf("udp relay: unsupported destination %s", metadata.DstIP)
	}
	header := make([]byte, 2+len(ipBytes)+2)
	header[0] = udpRelayVersion
	header[1] = atyp
	copy(header[2:], ipBytes)
	binary.BigEndian.PutUint16(header[2+len(ipBytes):], metadata.DstPort)
	return header, nil
}

// udpRelayPacketConn implements net.PacketConn on top of one TCP connection
// to the phone's UDP relay. Each UDP datagram is sent a 2-byte length prefix
// followed by the payload.
type udpRelayPacketConn struct {
	conn    net.Conn
	remote  net.Addr
	writeMu sync.Mutex
}

func (p *udpRelayPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	var hdr [2]byte
	for {
		if _, err := io.ReadFull(p.conn, hdr[:]); err != nil {
			return 0, nil, err
		}
		n := int(binary.BigEndian.Uint16(hdr[:]))
		if n == 0 {
			continue
		}
		if n <= len(b) {
			if _, err := io.ReadFull(p.conn, b[:n]); err != nil {
				return 0, nil, err
			}
			return n, p.remote, nil
		}
		// Datagram larger than caller's buffer: truncate like UDP sockets do.
		if _, err := io.ReadFull(p.conn, b); err != nil {
			return 0, nil, err
		}
		if _, err := io.CopyN(io.Discard, p.conn, int64(n-len(b))); err != nil {
			return 0, nil, err
		}
		return len(b), p.remote, nil
	}
}

func (p *udpRelayPacketConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	if len(b) > maxUDPPayload {
		return 0, fmt.Errorf("udp relay: packet too large (%d bytes)", len(b))
	}
	frame := make([]byte, 2+len(b))
	binary.BigEndian.PutUint16(frame[:2], uint16(len(b)))
	copy(frame[2:], b)

	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if _, err := p.conn.Write(frame); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (p *udpRelayPacketConn) Close() error                       { return p.conn.Close() }
func (p *udpRelayPacketConn) LocalAddr() net.Addr                { return p.conn.LocalAddr() }
func (p *udpRelayPacketConn) SetDeadline(t time.Time) error      { return p.conn.SetDeadline(t) }
func (p *udpRelayPacketConn) SetReadDeadline(t time.Time) error  { return p.conn.SetReadDeadline(t) }
func (p *udpRelayPacketConn) SetWriteDeadline(t time.Time) error { return p.conn.SetWriteDeadline(t) }

func init() {
	proxy.RegisterProtocol("pctether", parsePctetherProxy)
}
