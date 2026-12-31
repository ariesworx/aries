package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/oidc"
	"github.com/ariesworx/aries/internal/oidc/oidctest"
	"github.com/ariesworx/aries/internal/pqtls"
)

// Under login: key_exchange: hybrid, the default from R2 (docs/design/
// pqc.md §5.3), a sign-in provider or a workload platform whose TLS
// offers no hybrid (TLS 1.2 alone) fails its handshake, and the server
// says why with a fix naming the setting and its opt-out (rule 11), not
// "retry"; under any, or for another failure, it says nothing of the
// sort.
func TestPeerKexFix(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t, oidctest.Classical())
	secret := filepath.Join(t.TempDir(), "client-secret")
	if err := os.WriteFile(secret, []byte(oidctest.Secret), 0o600); err != nil {
		t.Fatal(err)
	}
	hybridTLS := PeerTLS("login", "", pqtls.NIST, nil) // the default
	p, err := oidc.Open(oidc.Settings{Name: "corp", Kind: oidc.KindOIDC, Issuer: iss.URL, ClientID: oidctest.ClientID, ClientSecretFile: secret, CAFile: iss.CAFile},
		oidc.Options{Now: time.Now, Skew: 30 * time.Second, MaxAge: 10 * time.Minute, Refetch: time.Minute, TLS: hybridTLS})
	if err != nil {
		t.Fatal(err)
	}
	_, signInErr := p.Exchange(t.Context(), "code", "verifier", "https://aries.example.com/auth/callback")
	w, err := oidc.OpenWorkload(oidc.WorkloadSettings{Name: "github-actions", Kind: oidc.KindGitHubActions, Issuer: iss.URL, CAFile: iss.CAFile},
		"https://aries.example.com", oidc.Options{Now: time.Now, Skew: 30 * time.Second, MaxAge: time.Minute, Refetch: time.Minute, TLS: hybridTLS})
	if err != nil {
		t.Fatal(err)
	}
	_, workloadErr := w.Verify(t.Context(), iss.Sign(map[string]any{"iss": iss.URL}), "jkt")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"the sign-in's code exchange", signInErr},
		{"the workload's token", workloadErr},
	} {
		if !errors.Is(tc.err, oidc.ErrUnavailable) {
			t.Fatalf("%s = %v; want ErrUnavailable", tc.name, tc.err)
		}
		for _, kex := range []string{"", pqtls.Hybrid} {
			fix := peerKexFix(kex, tc.err)
			for _, want := range []string{"X25519MLKEM768", "login: key_exchange: any", pqtls.Removal} {
				if !strings.Contains(fix, want) {
					t.Errorf("%s under %q: fix %q does not say %q", tc.name, kex, fix, want)
				}
			}
		}
		if fix := peerKexFix(pqtls.Any, tc.err); fix != "" {
			t.Errorf("%s under any: fix %q; want none", tc.name, fix)
		}
	}
	if fix := peerKexFix(pqtls.Hybrid, oidc.ErrUnavailable); fix != "" {
		t.Errorf("another failure: fix %q; want none", fix)
	}
}

// A person's first sign-in at a provider with no post-quantum hybrid
// fails where discovery runs, at the start of the flow: the browser is
// sent back with the fix naming login: key_exchange: any, not "retry"
// (rule 11), and the line logged says the same.
func TestSignInStartRefusesClassicalProvider(t *testing.T) {
	t.Parallel()
	w := newSignInWorldOf(t, []oidctest.Option{oidctest.Classical()}, Limits{},
		func(_ *oidctest.Issuer, _ *oidc.Settings, l *Login) { l.KeyExchange = pqtls.Hybrid }, nil, nil, nil)
	back := w.browse(t, w.authorizeURL(newAttempt(t)))
	why := back.Get("error_description")
	if back.Get("error") != "temporarily_unavailable" {
		t.Errorf("error = %q (%s); want temporarily_unavailable", back.Get("error"), why)
	}
	for _, want := range []string{"no post-quantum key exchange", "login: key_exchange: any", "X25519MLKEM768", pqtls.Removal} {
		if !strings.Contains(why, want) {
			t.Errorf("error_description %q does not say %q", why, want)
		}
	}
	if strings.Contains(why, "retry") {
		t.Errorf("error_description %q says retry", why)
	}
}
