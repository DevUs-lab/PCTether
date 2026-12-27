package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestParseUpOptions(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    tunnelOptions
		wantErr bool
	}{
		{name: "usb default", args: nil, want: tunnelOptions{}},
		{
			name: "wifi default port",
			args: []string{"--wifi", "192.168.43.1", "--token", "abcdefghijklmnop"},
			want: tunnelOptions{wifiHost: "192.168.43.1", wifiPort: "1080", wifiToken: "abcdefghijklmnop"},
		},
		{
			name: "wifi explicit port",
			args: []string{"--wifi", "192.168.1.50:2080", "--token", "abcdefghijklmnop"},
			want: tunnelOptions{wifiHost: "192.168.1.50", wifiPort: "2080", wifiToken: "abcdefghijklmnop"},
		},
		{
			name:    "wifi address normalized",
			args:    []string{"--wifi", "  192.168.001.050:1080 ", "--token", "abcdefghijklmnop"},
			wantErr: true,
		},
		{
			name: "wifi address spaces trimmed",
			args: []string{"--wifi", " 192.168.1.50:2080 ", "--token", "abcdefghijklmnop"},
			want: tunnelOptions{wifiHost: "192.168.1.50", wifiPort: "2080", wifiToken: "abcdefghijklmnop"},
		},
		{name: "token without wifi", args: []string{"--token", "abc"}, wantErr: true},
		{name: "wifi without token", args: []string{"--wifi", "192.168.1.50"}, wantErr: true},
		{name: "invalid ipv4", args: []string{"--wifi", "not-an-ip", "--token", "abc"}, wantErr: true},
		{
			name:    "invalid ipv4 with token",
			args:    []string{"--wifi", "not-an-ip", "--token", "secretToken1234567890"},
			wantErr: true,
		},
		{name: "ipv6 rejected", args: []string{"--wifi", "::1", "--token", "abc"}, wantErr: true},
		{name: "invalid port", args: []string{"--wifi", "192.168.1.50:70000", "--token", "abc"}, wantErr: true},
		{
			name:    "token too long",
			args:    []string{"--wifi", "192.168.1.50", "--token", strings.Repeat("x", 256)},
			wantErr: true,
		},
		{name: "unexpected arg", args: []string{"extra"}, wantErr: true},
		{name: "unknown flag", args: []string{"--nope", "x"}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseUpOptions(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				for _, secret := range []string{"abcdefghijklmnop", "secretToken1234567890", strings.Repeat("x", 256)} {
					if strings.Contains(err.Error(), secret) {
						t.Fatalf("error leaked token: %v", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestWiFiProxyURL(t *testing.T) {
	got := wifiProxyURL("192.168.43.1:1080", "s3cretToken1234567890")
	want := "socks5://pctether:s3cretToken1234567890@192.168.43.1:1080"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSocks5AuthHandshake(t *testing.T) {
	const user = "pctether"
	const pass = "s3cretToken1234567890"

	runServer := func(t *testing.T, expectedUser, expectedPass string, chooseNoAuth bool) (string, func()) {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					hdr := make([]byte, 2)
					if _, err := io.ReadFull(c, hdr); err != nil {
						return
					}
					methods := make([]byte, int(hdr[1]))
					if _, err := io.ReadFull(c, methods); err != nil {
						return
					}
					if chooseNoAuth {
						_, _ = c.Write([]byte{5, 0})
						return
					}
					_, _ = c.Write([]byte{5, 2})
					ver := make([]byte, 2)
					if _, err := io.ReadFull(c, ver); err != nil || ver[0] != 1 {
						return
					}
					u := make([]byte, int(ver[1]))
					if _, err := io.ReadFull(c, u); err != nil {
						return
					}
					plen := make([]byte, 1)
					if _, err := io.ReadFull(c, plen); err != nil {
						return
					}
					p := make([]byte, int(plen[0]))
					if _, err := io.ReadFull(c, p); err != nil {
						return
					}
					if string(u) == expectedUser && string(p) == expectedPass {
						_, _ = c.Write([]byte{1, 0})
					} else {
						_, _ = c.Write([]byte{1, 1})
					}
				}(c)
			}
		}()
		return ln.Addr().String(), func() {
			_ = ln.Close()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
	}

	t.Run("success", func(t *testing.T) {
		addr, stop := runServer(t, user, pass, false)
		defer stop()
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		if err := socks5AuthHandshake(c, user, pass); err != nil {
			t.Fatalf("handshake failed: %v", err)
		}
	})

	t.Run("wrong password", func(t *testing.T) {
		addr, stop := runServer(t, user, pass, false)
		defer stop()
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		const wrong = "wrongSecretValue987654"
		err = socks5AuthHandshake(c, user, wrong)
		if !errors.Is(err, errAuthFailed) {
			t.Fatalf("got error %v, want errAuthFailed", err)
		}
		if strings.Contains(err.Error(), wrong) || strings.Contains(err.Error(), pass) {
			t.Fatalf("error leaked password: %v", err)
		}
	})

	t.Run("server requires no auth", func(t *testing.T) {
		addr, stop := runServer(t, user, pass, true)
		defer stop()
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer c.Close()
		if err := socks5AuthHandshake(c, user, pass); err == nil {
			t.Fatal("expected error when server selects no-auth")
		}
	})
}

func TestRunPCLinkAuth(t *testing.T) {
	tests := []struct {
		name  string
		token string
		want  []string
	}{
		{name: "usb", token: "", want: []string{"P\n"}},
		{name: "wifi", token: "s3cretToken1234567890", want: []string{"AUTH s3cretToken1234567890\n", "P\n"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			defer ln.Close()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go runPCLink(ctx, ln.Addr().String(), tc.token)

			conn, err := ln.Accept()
			if err != nil {
				t.Fatalf("accept: %v", err)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			r := bufio.NewReader(conn)
			for _, want := range tc.want {
				line, err := r.ReadString('\n')
				if err != nil {
					t.Fatalf("read: %v", err)
				}
				if line != want {
					t.Fatalf("got %q, want %q", line, want)
				}
			}
			cancel()
		})
	}
}
