package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/pqtls"
	"github.com/ariesworx/aries/internal/server"
)

// ariesd warns at start while the HTTPS listener's key_exchange is any
// with TLS at ariesd, and while crypto: profile: cnsa2 has SSH on, which
// cannot meet it (docs/design/pqc.md §5.3, PQ-0b); of nothing else.
func TestWarnKeyExchange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		transports []string
		mode, kex  string
		profile    string
		want       []string
	}{
		// R2: hybrid is the default, and any the opt-out that warns.
		{"the default", []string{"https"}, "files", "", "nist", nil},
		{"any, the opt-out", []string{"https"}, "files", "any", "nist", []string{`"event":"tls.key_exchange_any"`}},
		{"hybrid", []string{"https"}, "files", "hybrid", "nist", nil},
		{"behind a proxy", []string{"https"}, "proxy", "", "nist", nil},
		{"SSH alone", []string{"ssh"}, "", "any", "nist", nil},
		{"cnsa2 with SSH", []string{"https", "ssh"}, "acme", "hybrid", "cnsa2", []string{`"event":"crypto.profile_ssh"`}},
		{"cnsa2 with HTTPS alone", []string{"https"}, "acme", "hybrid", "cnsa2", nil},
		{"cnsa2 behind a proxy", []string{"https"}, "proxy", "", "cnsa2", []string{`"event":"crypto.profile_proxy"`}},
		{"any and cnsa2 with SSH", []string{"https", "ssh"}, "files", "any", "cnsa2", []string{`"event":"tls.key_exchange_any"`, `"event":"crypto.profile_ssh"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var s server.Settings
			s.Transports = tc.transports
			s.HTTPS.TLS.Mode, s.HTTPS.TLS.KeyExchange, s.HTTPS.TLS.Profile = tc.mode, tc.kex, tc.profile
			s.Crypto.Profile = tc.profile
			var b bytes.Buffer
			warnKeyExchange(t.Context(), slog.New(slog.NewJSONHandler(&b, nil)), s)
			got := strings.Count(b.String(), `"event":`)
			if got != len(tc.want) {
				t.Errorf("logged %d warnings, want %d: %s", got, len(tc.want), b.String())
			}
			for _, w := range tc.want {
				// The message is a string literal (internal/logs): its date
				// is held to pqtls.Removal here.
				if w == `"event":"tls.key_exchange_any"` && !strings.Contains(b.String(), pqtls.Removal) {
					t.Errorf("the warning does not name %s: %s", pqtls.Removal, b.String())
				}
				if !strings.Contains(b.String(), w) || !strings.Contains(b.String(), "fix:") || !strings.Contains(b.String(), `"level":"WARN"`) {
					t.Errorf("want a warning %s with a fix; logged %s", w, b.String())
				}
			}
		})
	}
}
