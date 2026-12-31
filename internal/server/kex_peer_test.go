package server

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/oidc"
	"github.com/ariesworx/aries/internal/oidc/oidctest"
	"github.com/ariesworx/aries/internal/pqtls"
)

// Under login: key_exchange: hybrid, the default from R2 (docs/design/
// pqc.md §5.3), a sign-in provider or a workload platform whose TLS
// offers no hybrid (TLS 1.2 alone) fails its handshake, and the server says why
// with a fix naming the setting and its opt-out (rule 11), not "retry";
// under any, or for another failure, it says nothing of the sort.
func TestPeerKexFix(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t, oidctest.Classical())
	secret := t.TempDir() + "/client-secret"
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
	for name, err := range map[string]error{"the sign-in's code exchange": signInErr, "the workload's token": workloadErr} {
		if !errors.Is(err, oidc.ErrUnavailable) {
			t.Fatalf("%s = %v; want ErrUnavailable", name, err)
		}
		for _, kex := range []string{"", pqtls.Hybrid} {
			fix := peerKexFix(kex, err)
			for _, want := range []string{"X25519MLKEM768", "login: key_exchange: any", pqtls.Removal} {
				if !strings.Contains(fix, want) {
					t.Errorf("%s under %q: fix %q does not say %q", name, kex, fix, want)
				}
			}
		}
		if fix := peerKexFix(pqtls.Any, err); fix != "" {
			t.Errorf("%s under any: fix %q; want none", name, fix)
		}
	}
	if fix := peerKexFix(pqtls.Hybrid, oidc.ErrUnavailable); fix != "" {
		t.Errorf("another failure: fix %q; want none", fix)
	}
}
