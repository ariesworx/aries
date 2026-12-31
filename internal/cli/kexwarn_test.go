package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/offline"
)

// An ordinary command's warning of a classical key exchange is shown
// once a day for each server, by the record in ARIES_DATA_DIR: the
// second one prints nothing, and a day later it prints again. A hook
// prints none (docs/design/pqc.md §5.3, the maintainer's option C).
func TestKexWarnOnceADay(t *testing.T) {
	t.Parallel()
	data := filepath.Join(t.TempDir(), "data")
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	home := t.TempDir()
	env := func(stderr *bytes.Buffer) Env {
		return Env{Stderr: stderr, GOOS: "linux",
			Getenv: func(k string) string {
				if k == offline.EnvDataDir {
					return data
				}
				return ""
			},
			UserHomeDir: func() (string, error) { return home, nil },
			Hostname:    func() (string, error) { return "m", nil },
			Now:         func() time.Time { return now }}
	}
	w := client.Warning{Transport: "ssh", KeyExchange: "curve25519-sha256", Server: "aries.example.com:22",
		Text: "the SSH key exchange with aries.example.com:22 is curve25519-sha256, not post-quantum"}
	warn := func() string {
		t.Helper()
		var b bytes.Buffer
		r := &runner{env: env(&b)}
		opts := r.clientOptions()
		if opts.Warn == nil {
			t.Fatal("an ordinary command has no warning")
		}
		opts.Warn(w)
		return b.String()
	}
	if got := warn(); !strings.Contains(got, "aries: the SSH key exchange") {
		t.Fatalf("the first command printed %q; want the warning", got)
	}
	if got := warn(); got != "" {
		t.Errorf("a second command the same day printed %q; want nothing", got)
	}
	now = now.Add(24 * time.Hour)
	if got := warn(); !strings.Contains(got, "aries: the SSH key exchange") {
		t.Errorf("a command a day later printed %q; want the warning again", got)
	}
	var b bytes.Buffer
	hook := &runner{env: env(&b), hook: true}
	if opts := hook.clientOptions(); opts.Warn != nil {
		t.Error("a hook's command warns on stderr")
	}
}
