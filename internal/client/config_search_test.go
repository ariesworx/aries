package client

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOfferedKeysSkipped pins that OfferedKeys says which default
// identity files it skipped, and why, as whoami does after a dial.
func TestOfferedKeysSkipped(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := sshDir(t, home)
	if err := os.WriteFile(filepath.Join(dir, "id_rsa"), []byte("not a key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ed := newKeyPair(t)
	ed.write(t, dir, "id_ed25519", "", false)
	o, err := OfferedKeys(&Config{Root: t.TempDir()}, func(string) string { return "" }, nil, func() (string, error) { return home, nil })
	if err != nil {
		t.Fatalf("OfferedKeys = %v", err)
	}
	if len(o.Keys) != 1 || o.Keys[0].Fingerprint != ed.fingerprint() {
		t.Errorf("OfferedKeys keys = %+v, want %s alone", o.Keys, ed.fingerprint())
	}
	if len(o.Skipped) != 1 || !strings.Contains(o.Skipped[0], "id_rsa") {
		t.Errorf("OfferedKeys skipped = %q, want id_rsa", o.Skipped)
	}
}

// TestFetchServerInfoDate pins that FetchServerInfo keeps the server's
// Date header, which `aries doctor` compares with this machine's clock.
func TestFetchServerInfoDate(t *testing.T) {
	t.Parallel()
	_, cfg := newFakeAS(t)
	info, err := FetchServerInfo(t.Context(), cfg)
	if err != nil {
		t.Fatalf("FetchServerInfo = %v", err)
	}
	if d := time.Since(info.Date); info.Date.IsZero() || d < -time.Minute || d > time.Minute {
		t.Errorf("FetchServerInfo's Date = %v, want the server's %s header, about now", info.Date, http.CanonicalHeaderKey("date"))
	}
}

// TestFindConfigSearch pins what FindConfig says of its search, beside
// what LoadConfig returns: the file it found, or where the search stopped
// and why, which `aries doctor` reports.
func TestFindConfigSearch(t *testing.T) {
	t.Parallel()
	body := "project: " + testProject + "\nserver:\n  host: aries.example.com\n  host_key: " + testFpr + "\n"
	tests := []struct {
		name          string
		dirs, configs []string
		bad           string // a config written group-writable, refused by the loader
		run           string
		found         string // relative to top; "" for none
		stop, why     string
	}{
		{name: "found above", dirs: []string{"repo/.git", "repo/a"}, configs: []string{"repo"}, run: "repo/a", found: "repo/.aries.yaml"},
		{name: "stopped at the repository's top", dirs: []string{"repo/.git", "repo/a"}, run: "repo/a", stop: "repo", why: WhyRepoTop},
		{name: "stopped at home", dirs: []string{"home/proj"}, run: "home/proj", stop: "home", why: WhyHome},
		{name: "a refused file is found", dirs: []string{"repo/.git"}, bad: "repo", run: "repo", found: "repo/.aries.yaml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := t.TempDir()
			for _, d := range tc.dirs {
				if err := os.MkdirAll(filepath.Join(top, d), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, c := range tc.configs {
				if err := os.WriteFile(filepath.Join(top, c, ConfigFile), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.bad != "" {
				path := filepath.Join(top, tc.bad, ConfigFile)
				if err := os.WriteFile(path, []byte("project: [\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, s, err := findConfig(filepath.Join(top, tc.run), filepath.Join(top, "home"))
			if tc.found != "" {
				if want := filepath.Join(top, tc.found); s.Found != want || s.Stop != "" {
					t.Errorf("findConfig(%s) search = %+v, %v; want found %s", tc.run, s, err, want)
				}
				return
			}
			if !errors.Is(err, ErrNoConfig) || s.Found != "" || s.Stop != filepath.Join(top, tc.stop) || s.Why != tc.why {
				t.Errorf("findConfig(%s) = %+v, %v; want not found, stopped at %s, %q", tc.run, s, err, tc.stop, tc.why)
			}
		})
	}
}
