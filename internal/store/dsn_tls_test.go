package store

import (
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// linkOf says TCP from TLS, and with TLS names its group, which Go's
// default makes the hybrid. pgtest's Postgres listens on a unix socket
// alone, so TestDBStats covers that link and this the other two.
func TestLinkOf(t *testing.T) {
	t.Parallel()
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	l := srv.Listener
	plain, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plain.Close() })
	if link, group := linkOf(plain); link != LinkTCP || group != "" {
		t.Errorf("linkOf(TCP) = %q, %q; want %q, none", link, group, LinkTCP)
	}
	tc, err := tls.Dial("tcp", l.Addr().String(), &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}) //nolint:gosec // a certificate made for this test
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tc.Close() })
	if link, group := linkOf(tc); link != LinkTLS || group != "X25519MLKEM768" {
		t.Errorf("linkOf(TLS) = %q, %q; want %q, X25519MLKEM768", link, group, LinkTLS)
	}
}

// ParseDSN says whether a DSN reaches Postgres over the network, and
// with which sslmode (docs/design/pqc.md §5.2): a host on loopback or a
// unix socket's directory is not the network.
func TestParseDSNOverNetwork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		dsn     string
		network bool
		sslmode string
	}{
		{"postgres://aries@db.example.com/aries", true, ""},
		{"postgres://aries@db.example.com:5432/aries?sslmode=verify-full", true, "verify-full"},
		{"postgres://aries@192.0.2.10/aries?sslmode=require", true, "require"},
		{"postgres://aries@[2001:db8::1]:5432/aries", true, ""},
		{"postgres://aries@localhost/aries", false, ""},
		{"postgres://aries@127.0.0.1:5432/aries", false, ""},
		{"postgres://aries@[::1]/aries", false, ""},
		{"postgres://aries@/aries?host=/var/run/postgresql", false, ""},
		{"postgres://aries@/aries", false, ""},
		{"postgres://aries@localhost/aries?host=db.example.com", true, ""},
		{"postgres://aries@db.example.com/aries?host=/run/postgresql", false, ""},
	} {
		d, err := ParseDSN(tc.dsn)
		if err != nil {
			t.Fatalf("ParseDSN(%s): %v", tc.dsn, err)
		}
		if d.OverNetwork != tc.network || d.SSLMode != tc.sslmode {
			t.Errorf("ParseDSN(%s) = over network %v, sslmode %q; want %v, %q", tc.dsn, d.OverNetwork, d.SSLMode, tc.network, tc.sslmode)
		}
	}
}
