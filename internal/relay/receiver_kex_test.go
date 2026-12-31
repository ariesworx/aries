package relay

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The receiver's TLS takes receiver.key_exchange: hybrid by default
// from R2 (docs/design/pqc.md §5.3), the ML-KEM hybrids and TLS 1.3
// alone, warning of nothing; any, the opt-out, keeps Go's groups and
// TLS 1.2 and warns at start.
func TestReceiverKeyExchange(t *testing.T) {
	t.Parallel()
	cert, key := receiverCert(t)
	hybrids := []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024}
	for _, tc := range []struct {
		name, kex string
		groups    []tls.CurveID
		version   uint16
		warns     bool
	}{
		{"the default", "", hybrids, tls.VersionTLS13, false},
		{"hybrid", "hybrid", hybrids, tls.VersionTLS13, false},
		{"any, the opt-out", "any", nil, tls.VersionTLS12, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := receiverConfig(t, "Bearer s3cret", "")
			cfg.Receiver.TLSCert, cfg.Receiver.TLSKey, cfg.Receiver.KeyExchange = cert, key, tc.kex
			var lc net.ListenConfig
			l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = l.Close() })
			var b bytes.Buffer
			rcv, err := receiverServer(t.Context(), cfg, RunEnv{ReceiverListener: l, Logger: slog.New(slog.NewTextHandler(&b, nil))}, NewReceiver(cfg, &capture{}, nil, nil))
			if err != nil {
				t.Fatalf("receiverServer = %v", err)
			}
			// Never served: what it holds is released when the test ends.
			t.Cleanup(func() { rcv.cancelBase(); _ = rcv.srv.Close() })
			if c := rcv.srv.TLSConfig; !slices.Equal(c.CurvePreferences, tc.groups) || c.MinVersion != tc.version {
				t.Errorf("groups %v, version %x; want %v, %x", c.CurvePreferences, c.MinVersion, tc.groups, tc.version)
			}
			if got := strings.Contains(b.String(), "event="+EventReceiverKeyExchangeAny); got != tc.warns {
				t.Errorf("warned %v (%s); want %v", got, b.String(), tc.warns)
			}
		})
	}
}

// receiverCert writes a self-signed certificate and its key, 0600, and
// returns their paths.
func receiverCert(t *testing.T) (cert, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "relay.example.com"},
		DNSNames: []string{"relay.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kd, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cert, key = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), 0o600); err != nil {
		t.Fatal(err)
	}
	return cert, key
}
