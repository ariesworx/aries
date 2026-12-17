package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/oidc"
	"github.com/ariesworx/aries/internal/oidc/oidctest"
)

// TestReloadProviders: at a SIGHUP each provider reads its files again
// and logs one line, whether it took them or kept the ones it had.
func TestReloadProviders(t *testing.T) {
	t.Parallel()
	iss := oidctest.New(t)
	clk := newClock()
	open := func(name, secret string) *oidc.Provider {
		t.Helper()
		p, err := oidc.Open(oidc.Settings{Name: name, Kind: oidc.KindOIDC, Issuer: iss.URL + "/" + name, ClientID: oidctest.ClientID,
			ClientSecretFile: secret, CAFile: iss.CAFile}, oidc.Options{Now: clk.now, Skew: 30 * time.Second, MaxAge: 10 * time.Minute, Refetch: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	dir := t.TempDir()
	good, gone := filepath.Join(dir, "corp-secret"), filepath.Join(dir, "lab-secret")
	for _, f := range []string{good, gone} {
		if err := os.WriteFile(f, []byte(oidctest.Secret), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ps := []*oidc.Provider{open("corp", good), open("lab", gone)}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		ps      []*oidc.Provider
		failed  int
		lines   []string // event provider, in order
		inError string   // in the failed line's err
	}{
		{"no provider", nil, 0, nil, ""},
		{"one that reads, one that does not", ps, 1,
			[]string{string(logs.SignInProviderReloaded) + " corp", string(logs.SignInProviderReloadFailed) + " lab"}, "client_secret_file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&buf, nil))
			if failed := reloadProviders(t.Context(), log, tc.ps, ""); failed != tc.failed {
				t.Errorf("reloadProviders failed %d, want %d", failed, tc.failed)
			}
			var got []string
			for l := range strings.Lines(buf.String()) {
				var line map[string]any
				if err := json.Unmarshal([]byte(l), &line); err != nil {
					t.Fatalf("line %q: %v", l, err)
				}
				got = append(got, line["event"].(string)+" "+line["provider"].(string))
				switch line["event"] {
				case string(logs.SignInProviderReloaded):
					if line["level"] != "INFO" {
						t.Errorf("%s at %v, want INFO", line["event"], line["level"])
					}
				case string(logs.SignInProviderReloadFailed):
					if e, _ := line["err"].(string); line["level"] != "ERROR" || !strings.Contains(e, tc.inError) || !strings.Contains(e, "fix:") {
						t.Errorf("%s at %v, err %q; want ERROR, naming %s, with a fix", line["event"], line["level"], e, tc.inError)
					}
				}
			}
			if strings.Join(got, "\n") != strings.Join(tc.lines, "\n") {
				t.Errorf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.lines, "\n"))
			}
		})
	}
}
