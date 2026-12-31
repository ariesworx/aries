package doctor

import (
	"crypto/tls"
	"strings"
	"testing"
)

// reach names TLS's group and warns on a classical one, and access, over
// SSH, names SSH's exchange the same way (docs/design/pqc.md §5.2).
func TestKeyExchangeNamed(t *testing.T) {
	t.Parallel()
	t.Run("TLS hybrid", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.serveHTTPS()
		r, _, _ := f.run()
		check{status: OK, found: []string{"direct: TCP and TLS (X25519MLKEM768)"}}.test(t, r, "reach")
	})
	t.Run("TLS classical, any", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.curves, f.kex = []tls.CurveID{tls.X25519}, "any"
		f.serveHTTPS()
		r, _, _ := f.run()
		check{status: Warn, found: []string{"direct: TCP and TLS (X25519, no post-quantum hybrid)"}, fixes: []string{"admin retry"}}.test(t, r, "reach")
		check{status: OK}.test(t, r, "access")
	})
	// R2: hybrid, the default, refuses the classical server at the
	// first request, with the fix naming key_exchange.
	t.Run("TLS classical, the default", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.curves = []tls.CurveID{tls.X25519}
		f.serveHTTPS()
		r, text, _ := f.run()
		check{status: Warn, found: []string{"(X25519, no post-quantum hybrid, refused under server.key_exchange: hybrid)"}}.test(t, r, "reach")
		if !strings.Contains(text, "server.key_exchange: any") {
			t.Errorf("doctor's report does not name the opt-out:\n%s", text)
		}
	})
	t.Run("SSH hybrid", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.serveSSH()
		f.access.KeyExchange = "mlkem768x25519-sha256"
		r, _, _ := f.run()
		check{status: OK, found: []string{"(mlkem768x25519-sha256)"}}.test(t, r, "access")
	})
	t.Run("SSH classical", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.serveSSH()
		f.access.KeyExchange = "curve25519-sha256"
		r, _, _ := f.run()
		check{status: Warn, found: []string{"(curve25519-sha256, no post-quantum hybrid)"}, fixes: []string{"admin retry"}}.test(t, r, "access")
	})
}
