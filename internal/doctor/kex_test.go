package doctor

import (
	"crypto/tls"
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
	t.Run("TLS classical", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.curves = []tls.CurveID{tls.X25519}
		f.serveHTTPS()
		r, _, _ := f.run()
		check{status: Warn, found: []string{"direct: TCP and TLS (X25519, no post-quantum hybrid)"}, fixes: []string{"admin retry"}}.test(t, r, "reach")
		check{status: OK}.test(t, r, "access")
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
