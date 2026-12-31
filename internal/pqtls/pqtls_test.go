package pqtls

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kex, profile string
		want         Policy
		err          string
	}{
		// R2 (PQ-11): hybrid is the default, any the opt-out.
		{"", "", Policy{KeyExchange: Hybrid, Profile: NIST}, ""},
		{"any", "", Policy{KeyExchange: Any, Profile: NIST}, ""},
		{"hybrid", "", Policy{KeyExchange: Hybrid, Profile: NIST}, ""},
		{"any", "cnsa2", Policy{KeyExchange: Any, Profile: CNSA2}, ""},
		{"hybrid", "nist", Policy{KeyExchange: Hybrid, Profile: NIST}, ""},
		{"Hybrid", "", Policy{}, `key_exchange: "Hybrid" is not hybrid or any`},
		{"pq", "", Policy{}, "fix: set it to hybrid"},
		{"", "cnsa", Policy{}, `profile: "cnsa" is not nist or cnsa2`},
	} {
		got, err := Parse(tc.kex, tc.profile)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("Parse(%q, %q) = %v; want an error with %q", tc.kex, tc.profile, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("Parse(%q, %q) = %+v, %v; want %+v", tc.kex, tc.profile, got, err, tc.want)
		}
	}
}

func TestGroups(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		p    Policy
		want []tls.CurveID
		min  uint16
	}{
		// any, nist: Go's defaults, untouched.
		{Policy{KeyExchange: Any, Profile: NIST}, nil, 0},
		{Policy{KeyExchange: Hybrid, Profile: NIST}, []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024}, tls.VersionTLS13},
		{Policy{KeyExchange: Hybrid, Profile: CNSA2}, []tls.CurveID{tls.SecP384r1MLKEM1024, tls.MLKEM1024}, tls.VersionTLS13},
		{Policy{KeyExchange: Any, Profile: CNSA2}, []tls.CurveID{tls.SecP384r1MLKEM1024, tls.MLKEM1024, tls.CurveP384, tls.CurveP521, tls.X25519, tls.CurveP256}, 0},
	} {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		tc.p.Apply(cfg)
		if !slices.Equal(cfg.CurvePreferences, tc.want) {
			t.Errorf("%+v: CurvePreferences = %v; want %v", tc.p, cfg.CurvePreferences, tc.want)
		}
		want := cmpMin(tc.min)
		if cfg.MinVersion != want {
			t.Errorf("%+v: MinVersion = %x; want %x", tc.p, cfg.MinVersion, want)
		}
	}
}

func cmpMin(m uint16) uint16 {
	if m == 0 {
		return tls.VersionTLS12
	}
	return m
}

func TestPostQuantum(t *testing.T) {
	t.Parallel()
	for id, want := range map[tls.CurveID]bool{
		tls.X25519MLKEM768: true, tls.SecP256r1MLKEM768: true, tls.SecP384r1MLKEM1024: true, tls.MLKEM1024: true,
		tls.X25519: false, tls.CurveP256: false, tls.CurveP384: false, tls.CurveP521: false, 0: false,
	} {
		if got := PostQuantum(id); got != want {
			t.Errorf("PostQuantum(%v) = %v; want %v", id, got, want)
		}
	}
}

// TestHandshake holds what Apply sets to what crypto/tls negotiates: a
// hybrid client and a classical server do not meet, and two hybrid ends
// negotiate a hybrid.
func TestHandshake(t *testing.T) {
	t.Parallel()
	cert := selfSigned(t)
	classical := &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}}
	for _, tc := range []struct {
		name           string
		server, client Policy
		serverCfg      *tls.Config
		want           tls.CurveID
		fails          bool
	}{
		{name: "hybrid both", server: Policy{Hybrid, NIST}, client: Policy{Hybrid, NIST}, want: tls.X25519MLKEM768},
		{name: "any both", server: Policy{Any, NIST}, client: Policy{Any, NIST}, want: tls.X25519MLKEM768},
		{name: "cnsa2 both", server: Policy{Hybrid, CNSA2}, client: Policy{Hybrid, CNSA2}, want: tls.SecP384r1MLKEM1024},
		{name: "hybrid client, classical server", client: Policy{Hybrid, NIST}, serverCfg: classical, fails: true},
		{name: "hybrid server, classical client", server: Policy{Hybrid, NIST}, client: Policy{Any, NIST}, fails: false, want: tls.X25519MLKEM768},
		{name: "any client, classical server", client: Policy{Any, NIST}, serverCfg: classical, want: tls.X25519},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scfg := tc.serverCfg
			if scfg == nil {
				scfg = &tls.Config{}
				p := tc.server
				if p.KeyExchange == "" {
					p = Policy{Any, NIST}
				}
				p.Apply(scfg)
			} else {
				scfg = scfg.Clone()
			}
			scfg.Certificates = []tls.Certificate{cert}
			ccfg := &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a test of the key exchange alone
			tc.client.Apply(ccfg)
			got, err := handshake(t, scfg, ccfg)
			if tc.fails {
				if err == nil {
					t.Fatalf("handshake negotiated %v; want a failure", got)
				}
				if !Refused(err) {
					t.Fatalf("Refused(%v) = false; want true", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("handshake = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// TestHybridRefusesClassicalClient: a hybrid listener refuses a client
// that offers no hybrid.
func TestHybridRefusesClassicalClient(t *testing.T) {
	t.Parallel()
	scfg := &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}}
	Policy{Hybrid, NIST}.Apply(scfg)
	ccfg := &tls.Config{InsecureSkipVerify: true, CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256}} //nolint:gosec // a test of the key exchange alone
	if got, err := handshake(t, scfg, ccfg); err == nil || !Refused(err) {
		t.Fatalf("handshake = %v, %v; want a refusal", got, err)
	}
	ccfg = &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12} //nolint:gosec // a test of the key exchange alone
	if got, err := handshake(t, scfg, ccfg); err == nil {
		t.Fatalf("TLS 1.2 handshake negotiated %v; want a refusal", got)
	}
}

// Client tells of each handshake that negotiated a classical group, and
// of no hybrid.
func TestClientOnClassical(t *testing.T) {
	t.Parallel()
	cert := selfSigned(t)
	var (
		mu  sync.Mutex
		got []tls.CurveID
	)
	ccfg := &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a test of the key exchange alone
	Policy{KeyExchange: Any, Profile: NIST}.Client(ccfg, func(id tls.CurveID) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, id)
	})
	for _, groups := range [][]tls.CurveID{nil, {tls.X25519}, {tls.X25519}, {tls.CurveP256}, nil, {tls.X25519}} {
		scfg := &tls.Config{Certificates: []tls.Certificate{cert}, CurvePreferences: groups}
		if _, err := handshake(t, scfg, ccfg); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, []tls.CurveID{tls.X25519, tls.X25519, tls.CurveP256, tls.X25519}) {
		t.Errorf("told of %v; want each classical handshake", got)
	}
}

func TestRefused(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]bool{
		errors.New("dial tcp: connection refused"):                                                     false,
		&net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")}:                    true,
		&net.OpError{Op: "remote error", Err: errors.New("tls: protocol version not supported")}:       true,
		&net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}:                      false,
		fmt.Errorf("tls: %w", errors.New("tls: server selected unsupported protocol version 303")):     true,
		errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"): false,
		// Wrapped twice with %w, as oidc wraps a fetch's error beside its
		// own sentinel: errors.Unwrap returns nil for such an error, so
		// the walk takes Unwrap() []error too.
		fmt.Errorf("%w: %w", errors.New("unavailable"), fmt.Errorf("get: %w", errors.New("tls: server selected unsupported protocol version 303"))): true,
		fmt.Errorf("%w: %w", errors.New("unavailable"), &net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")}):                true,
		fmt.Errorf("%w: %w", errors.New("unavailable"), errors.New("dial tcp: connection refused")):                                                 false,
	} {
		if got := Refused(err); got != want {
			t.Errorf("Refused(%v) = %v; want %v", err, got, want)
		}
	}
}

// Refused holds to what crypto/tls gives a hybrid client in real
// handshakes: a Go server of TLS 1.2 alone, which alerts, and a server
// that ignores the TLS 1.3-only hello and answers with TLS 1.2's
// ServerHello, as a legacy server or a middlebox does, which the client
// refuses itself.
func TestRefusedByHandshake(t *testing.T) {
	t.Parallel()
	hybrid := &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a test of the key exchange alone
	Policy{Hybrid, NIST}.Apply(hybrid)
	old := &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}, MaxVersion: tls.VersionTLS12} //nolint:gosec // the old server under test
	if got, err := handshake(t, old, hybrid); err == nil || !Refused(err) {
		t.Errorf("against a TLS 1.2 server: %v, %v; want Refused", got, err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	var wg sync.WaitGroup
	wg.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		// Read the ClientHello's record, then answer with a TLS 1.2
		// ServerHello that has no supported_versions.
		hdr := make([]byte, 5)
		if _, err := io.ReadFull(c, hdr); err != nil {
			return
		}
		if _, err := io.ReadFull(c, make([]byte, int(hdr[3])<<8|int(hdr[4]))); err != nil {
			return
		}
		// A ServerHello of 38 bytes: version, 32 bytes of random, no
		// session id, a suite, no compression; 42 with its header.
		body := append([]byte{0x03, 0x03}, make([]byte, 32)...)
		body = append(body, 0x00, 0xc0, 0x2f, 0x00)
		hs := append([]byte{0x02, 0x00, 0x00, 38}, body...)
		_, _ = c.Write(append([]byte{0x16, 0x03, 0x03, 0x00, 42}, hs...))
		_, _ = io.Copy(io.Discard, c)
	})
	defer wg.Wait()
	nc, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c := tls.Client(nc, hybrid)
	err = c.HandshakeContext(t.Context())
	_ = c.Close()
	if err == nil || !Refused(err) {
		t.Errorf("against a server answering TLS 1.2: %v; want Refused", err)
	}
}

// handshake runs one TLS handshake over loopback TCP (net.Pipe has no
// buffer, and a HelloRetryRequest's writes cross on it) and returns the
// group the client saw negotiated.
func handshake(t *testing.T, scfg, ccfg *tls.Config) (tls.CurveID, error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a, err := ln.Accept()
		if err != nil {
			return
		}
		s := tls.Server(a, scfg)
		_ = s.HandshakeContext(ctx)
		_ = s.Close()
	}()
	b, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	c := tls.Client(b, ccfg)
	err = c.HandshakeContext(ctx)
	id := c.ConnectionState().CurveID
	_ = c.Close()
	_ = b.Close()
	wg.Wait()
	return id, err
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "aries.example.com"},
		DNSNames: []string{"aries.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
}
