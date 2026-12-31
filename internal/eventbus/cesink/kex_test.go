package cesink

import (
	"bytes"
	"crypto/tls"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/pqtls"
)

// Under events: key_exchange: hybrid, the default (docs/design/pqc.md
// §5.3), a target whose TLS offers no post-quantum hybrid fails at
// once, with no retry, and events.post_failed names the setting and
// its opt-out (rule 11).
func TestHybridRefusesClassicalTarget(t *testing.T) {
	t.Parallel()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	srv.TLS = &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil { //nolint:gosec // G306: a CA bundle is public
		t.Fatal(err)
	}
	var b bytes.Buffer
	m := newMetrics()
	s := openTest(t, Config{URL: srv.URL, CAFile: ca, Retries: DefaultRetries, Timeout: 10 * time.Second, Metrics: m, Log: slog.New(slog.NewTextHandler(&b, nil)),
		TLS: func(c *tls.Config) { pqtls.Default.Apply(c) }, Hybrid: true})
	s.Publish(t.Context(), reqEvent("show"))
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The message is a string literal (internal/logs), so its date is
	// held to pqtls.Removal here.
	for _, want := range []string{"event=events.post_failed", "events: key_exchange: any", "X25519MLKEM768", "setting=events", pqtls.Removal} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("log %q does not say %q", b.String(), want)
		}
	}
	if m.get(m.posts, PostRetried) != 0 || m.get(m.posts, PostError) != 1 {
		t.Errorf("posts = %v, want one attempt, an error, no retry", m.posts)
	}
}
