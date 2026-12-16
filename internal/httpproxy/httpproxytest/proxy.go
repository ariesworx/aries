// Package httpproxytest is an HTTP CONNECT proxy in process, for tests
// of aries's route through one (internal/httpproxy): with or without
// credentials, refusing CONNECT, or terminating TLS as a proxy that
// inspects it does.
package httpproxytest

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Options say how the proxy behaves.
type Options struct {
	// User and Password, when User is set, are the credentials the
	// proxy wants in Proxy-Authorization; it answers 407 to any other.
	User, Password string
	// Refuse, when set, is the status the proxy answers every CONNECT
	// with.
	Refuse int
	// Hosts maps a host name to the address the proxy dials for it, as
	// the proxy's own resolver would; a name not listed is dialed as it
	// is. A test names its server by a name only the proxy knows, which
	// shows that the name was resolved at the proxy.
	Hosts map[string]string
	// Terminate, when set, has the proxy terminate the client's TLS with
	// this configuration, its own certificate, and open its own TLS to
	// the target with Upstream, as a proxy that inspects TLS does.
	Terminate *tls.Config
	// Upstream is the TLS configuration of the proxy's own connection to
	// the target when it terminates TLS. Its ServerName is set to the
	// target's host.
	Upstream *tls.Config
}

// Proxy is a running proxy.
type Proxy struct {
	// URL is the proxy's URL for HTTPS_PROXY, with the credentials of
	// Options in its userinfo.
	URL string
	// Addr is the proxy's host and port.
	Addr string

	opts Options
	ln   net.Listener
	mu   sync.Mutex
	seen []string
	auth []string
}

// Start starts a proxy on loopback, stopped when the test ends.
func Start(t testing.TB, opts Options) *Proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{Addr: ln.Addr().String(), opts: opts, ln: ln}
	u := &url.URL{Scheme: "http", Host: p.Addr}
	if opts.User != "" {
		u.User = url.UserPassword(opts.User, opts.Password)
	}
	p.URL = u.String()
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			wg.Go(func() { p.serve(ctx, c, func(up net.Conn) { mu.Lock(); conns = append(conns, up); mu.Unlock() }) })
		}
	})
	return p
}

// Targets are the targets of the CONNECTs the proxy was sent, in order.
func (p *Proxy) Targets() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.seen)
}

// Auth are the Proxy-Authorization headers of the CONNECTs, in order.
func (p *Proxy) Auth() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.auth)
}

func (p *Proxy) serve(ctx context.Context, c net.Conn, track func(net.Conn)) {
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	p.mu.Lock()
	p.seen = append(p.seen, req.Host)
	p.auth = append(p.auth, req.Header.Get("Proxy-Authorization"))
	p.mu.Unlock()
	answer := func(status int) {
		_, _ = io.WriteString(c, "HTTP/1.1 "+strconv.Itoa(status)+" "+http.StatusText(status)+"\r\nContent-Length: 0\r\n\r\n")
	}
	if req.Method != http.MethodConnect {
		answer(http.StatusMethodNotAllowed)
		return
	}
	if p.opts.User != "" {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(p.opts.User+":"+p.opts.Password))
		if req.Header.Get("Proxy-Authorization") != want {
			_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"test\"\r\nContent-Length: 0\r\n\r\n")
			return
		}
	}
	if p.opts.Refuse != 0 {
		answer(p.opts.Refuse)
		return
	}
	host, _, err := net.SplitHostPort(req.Host)
	if err != nil {
		answer(http.StatusBadRequest)
		return
	}
	addr := req.Host
	if a, ok := p.opts.Hosts[host]; ok {
		addr = a
	}
	var d net.Dialer
	up, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		answer(http.StatusBadGateway)
		return
	}
	track(up)
	defer func() { _ = up.Close() }()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	var down io.ReadWriter = struct {
		io.Reader
		io.Writer
	}{br, c}
	if p.opts.Terminate != nil {
		tc := tls.Server(&buffered{Conn: c, r: br}, p.opts.Terminate)
		if err := tc.HandshakeContext(ctx); err != nil {
			return
		}
		cfg := p.opts.Upstream.Clone()
		cfg.ServerName = host
		cfg.NextProtos = []string{"http/1.1"}
		uc := tls.Client(up, cfg)
		if err := uc.HandshakeContext(ctx); err != nil {
			return
		}
		down, up = tc, uc
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, down); done <- struct{}{} }()
	go func() { _, _ = io.Copy(down, up); done <- struct{}{} }()
	<-done
	_ = c.Close()
	_ = up.Close()
	<-done
}

// Certificate is a certificate for names, self-signed, as a proxy that
// inspects TLS presents one of its own CA, and that certificate in PEM,
// for a client that is to trust it.
func Certificate(t testing.TB, names ...string) (tls.Certificate, string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "inspecting proxy"}, DNSNames: names,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		NotBefore:   time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// buffered is a connection whose reads start with what r buffered.
type buffered struct {
	net.Conn
	r *bufio.Reader
}

func (b *buffered) Read(p []byte) (int, error) { return b.r.Read(p) }
