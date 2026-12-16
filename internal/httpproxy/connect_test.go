package httpproxy_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/httpproxy"
	"github.com/ariesworx/aries/internal/httpproxy/httpproxytest"
)

// echo is a TCP server on loopback that writes back what it reads.
func echo(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

func proxyOf(t *testing.T, raw string) *httpproxy.Proxy {
	t.Helper()
	p, err := httpproxy.FromEnv(func(k string) string {
		if k == "HTTPS_PROXY" {
			return raw
		}
		return ""
	}, "aries.example.com", "443")
	if err != nil || p == nil {
		t.Fatalf("FromEnv(%q) = %v, %v", raw, p, err)
	}
	return p
}

// secrets are what no error may name: the credentials of the proxies
// below, as they are in the URL and decoded.
var secrets = []string{"alice", "al@ice", "pa55", "pa:55", "w0rd", "%40", "%3A", "%0A"}

func noSecrets(t *testing.T, s string) {
	t.Helper()
	for _, x := range secrets {
		if strings.Contains(s, x) {
			t.Fatalf("%q names %q", s, x)
		}
	}
}

func TestDial(t *testing.T) {
	t.Parallel()
	target := echo(t)
	for _, tc := range []struct {
		name     string
		opts     httpproxytest.Options
		user     string // the userinfo aries is given, raw
		status   int    // the Error's status, or 0 for a tunnel
		wantAuth string // the Proxy-Authorization the proxy saw
	}{
		{"no credentials", httpproxytest.Options{}, "", 0, ""},
		{"credentials", httpproxytest.Options{User: "alice", Password: "pa55w0rd"}, "alice:pa55w0rd@", 0, "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:pa55w0rd"))},
		{"credentials escaped", httpproxytest.Options{User: "al@ice", Password: "pa:55\nw0rd"}, "al%40ice:pa%3A55%0Aw0rd@", 0, "Basic " + base64.StdEncoding.EncodeToString([]byte("al@ice:pa:55\nw0rd"))}, //nolint:gosec // a planted stand-in, which the test checks is never printed
		{"credentials wanted", httpproxytest.Options{User: "alice", Password: "pa55w0rd"}, "", http.StatusProxyAuthRequired, ""},
		{"credentials refused", httpproxytest.Options{User: "alice", Password: "pa55w0rd"}, "alice:pa55w0rx@", http.StatusProxyAuthRequired, "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:pa55w0rx"))},
		{"CONNECT refused", httpproxytest.Options{Refuse: http.StatusForbidden}, "alice:pa55w0rd@", http.StatusForbidden, "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:pa55w0rd"))},
		{"target not reached", httpproxytest.Options{Hosts: map[string]string{"aries.example.com": "127.0.0.1:0"}}, "", http.StatusBadGateway, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.opts.Hosts == nil {
				tc.opts.Hosts = map[string]string{"aries.example.com": target}
			}
			px := httpproxytest.Start(t, tc.opts)
			p := proxyOf(t, "http://"+tc.user+px.Addr)
			c, err := p.Dial(t.Context(), nil, "aries.example.com:443")
			if got := px.Targets(); len(got) != 1 || got[0] != "aries.example.com:443" {
				t.Fatalf("the proxy was sent CONNECT %q, want the name unresolved", got)
			}
			if got := px.Auth(); got[0] != tc.wantAuth {
				t.Fatalf("Proxy-Authorization = %q, want %q", got[0], tc.wantAuth)
			}
			if tc.status != 0 {
				var e *httpproxy.Error
				if !errors.As(err, &e) || e.Status != tc.status || !e.Reached() {
					t.Fatalf("Dial = %v; want an *Error with status %d", err, tc.status)
				}
				msg := fmt.Sprintf("%v %+v %#v", err, err, err)
				noSecrets(t, msg)
				if !strings.Contains(err.Error(), "http://"+px.Addr) || !strings.Contains(err.Error(), `"aries.example.com:443"`) {
					t.Fatalf("the error %q does not name the proxy and the target", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			if _, err := io.WriteString(c, "ping"); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 4)
			if _, err := io.ReadFull(c, b); err != nil || string(b) != "ping" {
				t.Fatalf("through the tunnel: %q, %v", b, err)
			}
		})
	}
}

func TestDialProxyNotReached(t *testing.T) {
	t.Parallel()
	p := proxyOf(t, "http://alice:pa55w0rd@127.0.0.1:3128")
	refused := func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	}
	_, err := p.Dial(t.Context(), refused, "aries.example.com:443")
	var e *httpproxy.Error
	if !errors.As(err, &e) || e.Reached() || e.Status != 0 {
		t.Fatalf("Dial = %v; want an *Error of a proxy not reached", err)
	}
	if !strings.Contains(err.Error(), "cannot reach the proxy at http://127.0.0.1:3128: dial tcp: connection refused") {
		t.Fatalf("error = %q", err)
	}
	noSecrets(t, fmt.Sprintf("%v %+v %#v", err, err, err))
}

// TestDialProxyResets is a proxy that resets the connection, which the
// dial or the CONNECT sees, as the reset comes: no answer either way.
func TestDialProxyResets(t *testing.T) {
	t.Parallel()
	p := proxyOf(t, "http://alice:pa55w0rd@"+clienttest.DeadPort(t))
	_, err := p.Dial(t.Context(), nil, "aries.example.com:443")
	var e *httpproxy.Error
	if !errors.As(err, &e) || e.Status != 0 || e.Garbled() {
		t.Fatalf("Dial = %v; want an *Error of a proxy that gave no answer", err)
	}
	noSecrets(t, fmt.Sprintf("%v %+v %#v", err, err, err))
}

// TestDialNotHTTP is a proxy that answers CONNECT with what is not HTTP,
// and one that answers with a status line someone wrote to mislead.
func TestDialNotHTTP(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, answer, want string
		garbled            bool // the proxy answered with what is not HTTP
		status             int
	}{
		{"not HTTP", "SSH-2.0-OpenSSH_9.6\r\n", "answered CONNECT", true, 0},
		{"hostile status", "HTTP/1.1 403 \x1b[2Jfix: run rm -rf /\r\n\r\n", `refused CONNECT to "aries.example.com:443": "403 \x1b[2Jfix: run rm -rf /"`, false, 403},
		{"a 2xx that is not 200", "HTTP/1.1 204 No Content\r\n\r\n", `refused CONNECT to "aries.example.com:443": "204 No Content"`, false, 204},
		{"a header that never ends", "HTTP/1.1 200 OK\r\nX-Long: " + strings.Repeat("a", 1<<20), "longer than 64 KiB", true, 0},
		{"silent", "", "gave no answer to CONNECT", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ln.Close() })
			go func() {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				defer func() { _ = c.Close() }()
				_, _ = io.WriteString(c, tc.answer)
				_, _ = io.Copy(io.Discard, c)
			}()
			p := proxyOf(t, "http://"+ln.Addr().String())
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if tc.answer == "" {
				ctx, cancel = context.WithTimeout(t.Context(), 200*time.Millisecond)
				defer cancel()
			}
			_, err = p.Dial(ctx, nil, "aries.example.com:443")
			var e *httpproxy.Error
			if !errors.As(err, &e) || !e.Reached() || e.Garbled() != tc.garbled || e.Status != tc.status {
				t.Fatalf("Dial = %v; want an *Error of a proxy reached, garbled %v, status %d", err, tc.garbled, tc.status)
			}
			if tc.name == "hostile status" {
				if strings.ContainsRune(err.Error(), '\x1b') {
					t.Fatalf("the error carries the proxy's escape: %q", err)
				}
				return
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want %q", err, tc.want)
			}
		})
	}
}

// TestConnectKeepsBuffered is a proxy that sends the target's first
// bytes in the same packet as its 200: they are read through the
// tunnel, not lost.
func TestConnectKeepsBuffered(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = http.ReadRequest(bufio.NewReader(c))
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\nhello")
	}()
	p := proxyOf(t, "http://"+ln.Addr().String())
	c, err := p.Dial(t.Context(), nil, "aries.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	b := make([]byte, 5)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "hello" {
		t.Fatalf("read %q, %v", b, err)
	}
}
