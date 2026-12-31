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
		{"", "", Policy{KeyExchange: Any, Profile: NIST}, ""},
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

func TestAllowed(t *testing.T) {
	t.Parallel()
	hybrid := Policy{KeyExchange: Hybrid, Profile: NIST}
	cnsa := Policy{KeyExchange: Hybrid, Profile: CNSA2}
	anyp := Policy{KeyExchange: Any, Profile: NIST}
	for _, tc := range []struct {
		p    Policy
		id   tls.CurveID
		want bool
	}{
		{hybrid, tls.X25519MLKEM768, true},
		{hybrid, tls.X25519, false},
		{hybrid, tls.MLKEM1024, false},
		{cnsa, tls.SecP384r1MLKEM1024, true},
		{cnsa, tls.MLKEM1024, true},
		{cnsa, tls.X25519MLKEM768, false},
		{anyp, tls.X25519, true},
		{anyp, tls.CurveP256, true},
	} {
		if got := tc.p.Allowed(tc.id); got != tc.want {
			t.Errorf("%+v.Allowed(%v) = %v; want %v", tc.p, tc.id, got, tc.want)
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

// Client tells of a classical group once for each group, however many
// handshakes negotiate it, and of no hybrid.
func TestClientOnClassical(t *testing.T) {
	t.Parallel()
	cert := selfSigned(t)
	var (
		mu  sync.Mutex
		got []tls.CurveID
	)
	ccfg := &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a test of the key exchange alone
	Default.Client(ccfg, func(id tls.CurveID) {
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
	if !slices.Equal(got, []tls.CurveID{tls.X25519, tls.CurveP256}) {
		t.Errorf("told of %v; want X25519 and P-256, once each", got)
	}
}

func TestRefused(t *testing.T) {
	t.Parallel()
	if Refused(errors.New("dial tcp: connection refused")) {
		t.Error("a dial error is not a key exchange refusal")
	}
	if !Refused(tls.AlertError(40)) || !Refused(tls.AlertError(70)) {
		t.Error("handshake_failure and protocol_version alerts are a key exchange refusal")
	}
	if !Refused(&net.OpError{Op: "remote error", Err: tls.AlertError(40)}) {
		t.Error("a wrapped alert is a key exchange refusal")
	}
	if Refused(&net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}) {
		t.Error("a remote bad_certificate is not a key exchange refusal")
	}
	if Refused(tls.AlertError(42)) {
		t.Error("bad_certificate is not a key exchange refusal")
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
