package server

import (
	"bytes"
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/pqtls"
)

// login: key_exchange and events: key_exchange are read, hybrid by
// default from R2, under crypto: profile.
func TestResolveSettingsPeerKeyExchange(t *testing.T) {
	t.Parallel()
	s, err := resolveFile(t, "")
	if err != nil || s.Login.KeyExchange != "hybrid" || s.Events.KeyExchange != "hybrid" || s.Login.Profile != "nist" || s.Events.Profile != "nist" {
		t.Fatalf("the defaults: login %q/%q, events %q/%q, %v; want hybrid and nist", s.Login.KeyExchange, s.Login.Profile, s.Events.KeyExchange, s.Events.Profile, err)
	}
	const provider = "  providers:\n    - name: corp\n      kind: oidc\n      issuer: https://sso.example.com/realms/example\n      client_id: aries\n"
	s, err = resolveFile(t, "crypto:\n  profile: cnsa2\nlogin:\n  key_exchange: hybrid\n"+provider+"events:\n  url: https://events.example.com/\n  key_exchange: hybrid\n")
	if err != nil || s.Login.KeyExchange != "hybrid" || s.Events.KeyExchange != "hybrid" || s.Login.Profile != "cnsa2" || s.Events.Profile != "cnsa2" {
		t.Fatalf("hybrid under cnsa2: login %q/%q, events %q/%q, %v", s.Login.KeyExchange, s.Login.Profile, s.Events.KeyExchange, s.Events.Profile, err)
	}
	for body, want := range map[string]string{
		"login:\n  key_exchange: pq\n":  `login: key_exchange: "pq"`,
		"events:\n  key_exchange: no\n": `events: key_exchange: "no"`,
		// Set with nothing to apply to.
		"login:\n  key_exchange: hybrid\n":  "applies to nothing",
		"events:\n  key_exchange: hybrid\n": "the event sink is off",
	} {
		if _, err := resolveFile(t, body); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "fix:") {
			t.Errorf("ResolveSettings(%q) = %v; want an error naming %s, with a fix", body, err, want)
		}
	}
}

// PeerTLS warns of each classical group a peer negotiated once, naming
// the setting and the group and never the peer, under any; under hybrid
// a classical peer is refused at the handshake.
func TestPeerTLS(t *testing.T) {
	t.Parallel()
	classical := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	classical.TLS = &tls.Config{CurvePreferences: []tls.CurveID{tls.CurveP256}} //nolint:gosec // httptest sets the version
	classical.StartTLS()
	t.Cleanup(classical.Close)
	get := func(edit func(*tls.Config)) error {
		tr := classical.Client().Transport.(*http.Transport).Clone()
		edit(tr.TLSClientConfig)
		t.Cleanup(tr.CloseIdleConnections)
		resp, err := (&http.Client{Transport: tr}).Get(classical.URL)
		if err == nil {
			_ = resp.Body.Close()
			tr.CloseIdleConnections()
		}
		return err
	}
	var b bytes.Buffer
	edit := PeerTLS("events", "any", "nist", slog.New(slog.NewJSONHandler(&b, nil)))
	for range 3 {
		if err := get(edit); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(b.String(), `"event":"tls.peer_classical"`); n != 1 {
		t.Errorf("warned %d times; want once: %s", n, b.String())
	}
	// The log message is a string literal (internal/logs), so its date
	// is held to pqtls.Removal here.
	for _, s := range []string{`"setting":"events"`, `"group":"CurveP256"`, "fix:", `"level":"WARN"`, pqtls.Removal} {
		if !strings.Contains(b.String(), s) {
			t.Errorf("the warning lacks %s: %s", s, b.String())
		}
	}
	if strings.Contains(b.String(), "127.0.0.1") {
		t.Errorf("the warning names the peer: %s", b.String())
	}
	if err := get(PeerTLS("events", "hybrid", "nist", slog.New(slog.NewJSONHandler(&b, nil)))); err == nil {
		t.Error("a hybrid client reached a classical peer")
	}
	cfg := &tls.Config{}
	PeerTLS("login", "hybrid", "cnsa2", nil)(cfg)
	if !slices.Equal(cfg.CurvePreferences, []tls.CurveID{tls.SecP384r1MLKEM1024, tls.MLKEM1024}) || cfg.MinVersion != tls.VersionTLS13 {
		t.Errorf("hybrid under cnsa2: %v, %x", cfg.CurvePreferences, cfg.MinVersion)
	}
}
