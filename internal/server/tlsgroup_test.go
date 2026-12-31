package server

import (
	"crypto/tls"
	"testing"
	"time"
)

// The HTTPS listener counts each TLS handshake it completes by the group
// it negotiated, and the status report says how many were classical
// (docs/design/pqc.md §5.2): a Go client's default is the hybrid
// X25519MLKEM768, and a client that offers only X25519 is classical.
func TestTLSHandshakesByGroup(t *testing.T) {
	t.Parallel()
	tel, m := measured(t, false)
	cfg := Config{Telemetry: tel, AuthorizedKeys: handFile(t, bridgeLine(t, "alice", "alice"))}
	_, pool := listenHTTPS(t, &cfg, nil)
	s, _ := newServerConfig(t, cfg, nil)
	serving(t, s)
	addr := cfg.HTTPS.Listener.Addr().String()
	for _, curves := range [][]tls.CurveID{nil, nil, {tls.X25519}} {
		c, err := tls.Dial("tcp", addr, &tls.Config{ServerName: "127.0.0.1", RootCAs: pool, MinVersion: tls.VersionTLS12, CurvePreferences: curves})
		if err != nil {
			t.Fatalf("TLS with curves %v: %v", curves, err)
		}
		_ = c.Close()
	}
	checkSoon(t, m, []want{
		{"aries.https.tls_handshakes.completed", []string{"group", "x25519mlkem768"}, 2},
		{"aries.https.tls_handshakes.completed", []string{"group", "x25519"}, 1},
	})
	deadline := time.Now().Add(patience)
	for {
		h := s.transportsStatus().HTTPS
		if h.TLSHandshakes == 3 && h.TLSClassical == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status: %d TLS handshakes, %d classical; want 3, 1", h.TLSHandshakes, h.TLSClassical)
		}
		time.Sleep(time.Millisecond)
	}
}
