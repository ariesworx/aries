package offline

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// due is KexWarnDue of a classical SSH warning, the common case.
func due(root, server string, now time.Time) bool {
	return KexWarnDue(root, server, "ssh", "", now)
}

// readRecord reads root's record, failing t when it is not a v1 one.
func readRecord(t *testing.T, root string) kexWarned {
	t.Helper()
	var w kexWarned
	b, err := os.ReadFile(filepath.Join(root, kexWarnFile)) //nolint:gosec // the test's own file
	if err != nil || json.Unmarshal(b, &w) != nil || w.V != kexWarnVersion {
		t.Fatalf("the record: %q, %v; want a v1 record", b, err)
	}
	return w
}

// The warning is due once a day for each server and kind of warning,
// the record holds no host's text, is 0600 in a directory of the user's
// own, and remembers at most maxKexWarned warnings.
func TestKexWarnDue(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "data")
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	const a, b = "aries.example.com:443", "ssh.example.com:22"
	for _, tc := range []struct {
		server, transport, profile string
		at                         time.Duration
		want                       bool
	}{
		{a, "ssh", "", 0, true},
		{a, "ssh", "", time.Minute, false},
		{b, "ssh", "", time.Minute, true},
		// Another warning of the same server is its own.
		{a, "ssh", "cnsa2", time.Minute, true},
		{a, "https", "", time.Minute, true},
		{a, "ssh", "cnsa2", 2 * time.Minute, false},
		{a, "ssh", "", 23 * time.Hour, false},
		{a, "ssh", "", 24 * time.Hour, true},
		{a, "ssh", "", 25 * time.Hour, false},
		// A clock put back does not silence it.
		{a, "ssh", "", -time.Hour, true},
	} {
		if got := KexWarnDue(root, tc.server, tc.transport, tc.profile, now.Add(tc.at)); got != tc.want {
			t.Errorf("KexWarnDue(%s, %s, %q, +%s) = %v; want %v", tc.server, tc.transport, tc.profile, tc.at, got, tc.want)
		}
	}
	p := filepath.Join(root, kexWarnFile)
	body, err := os.ReadFile(p) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "example.com") {
		t.Errorf("the record names a host: %s", body)
	}
	if fi, err := os.Stat(p); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("the record: %v, %v; want mode 0600", fi, err)
	}
	if fi, err := os.Stat(root); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		t.Errorf("the data directory: %v, %v; want mode 0700", fi, err)
	}
	for i := range 2 * maxKexWarned {
		due(root, fmt.Sprintf("s%d.example.com:22", i), now.Add(time.Duration(i)*time.Second))
	}
	if w := readRecord(t, root); len(w.At) != maxKexWarned {
		t.Errorf("the record holds %d warnings; want %d", len(w.At), maxKexWarned)
	}
	// The newest are kept: the last one is still silent.
	if due(root, fmt.Sprintf("s%d.example.com:22", 2*maxKexWarned-1), now.Add(time.Hour)) {
		t.Error("the newest warning was dropped from the record")
	}
}

// A record that cannot be taken for one says the warning is due, and
// is replaced by a v1 record; one aries cannot replace still says it is
// due, and a FIFO, which a read would block on, is not read.
func TestKexWarnDueBadRecord(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	const server = "aries.example.com:443"
	for _, tc := range []struct {
		name    string
		make    func(t *testing.T, path string)
		rewrite bool
	}{
		{"not JSON", func(t *testing.T, p string) { writeMode(t, p, "{not json", 0o600) }, true},
		{"another version", func(t *testing.T, p string) {
			writeMode(t, p, fmt.Sprintf(`{"v":99,"at":{%q:%q}}`, hashed("kex", server, "ssh", ""), now.Format(time.RFC3339)), 0o600)
		}, true},
		{"too large", func(t *testing.T, p string) {
			writeMode(t, p, `{"v":1,"at":{}}`+strings.Repeat(" ", maxKexWarnBytes), 0o600)
		}, true},
		{"unreadable", func(t *testing.T, p string) { writeMode(t, p, `{"v":1,"at":{}}`, 0o000) }, true},
		{"a directory", func(t *testing.T, p string) {
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a FIFO", makeFIFO, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if err := os.Chmod(root, 0o700); err != nil { //nolint:gosec // a directory: 0700 is the user's alone
				t.Fatal(err)
			}
			tc.make(t, filepath.Join(root, kexWarnFile))
			done := make(chan bool, 1)
			go func() { done <- due(root, server, now) }()
			select {
			case got := <-done:
				if !got {
					t.Fatal("KexWarnDue = false; want the warning due")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("KexWarnDue blocked on the record")
			}
			if tc.rewrite {
				if w := readRecord(t, root); len(w.At) != 1 {
					t.Errorf("the rewritten record holds %d warnings; want 1", len(w.At))
				}
			}
		})
	}
}

// writeMode writes body to path with mode.
func writeMode(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// A data directory that is not the user's alone keeps no record, and
// the warning is due every time.
func TestKexWarnDueOpenDirectory(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("modes are not checked on Windows")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil { //nolint:gosec // the mode under test
		t.Fatal(err)
	}
	now := time.Now()
	for i := range 2 {
		if !due(root, "aries.example.com:443", now) {
			t.Errorf("call %d: an open directory silenced the warning", i+1)
		}
	}
	if _, err := os.Stat(filepath.Join(root, kexWarnFile)); err == nil {
		t.Error("a record was written in an open directory")
	}
	if !due("", "aries.example.com:443", now) {
		t.Error("no data directory silenced the warning")
	}
}
