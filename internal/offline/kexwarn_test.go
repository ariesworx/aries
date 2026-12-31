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

// The warning is due once a day for each server, the record holds no
// host's text, is 0600 in a directory of the user's own, and remembers at
// most maxKexWarned servers.
func TestKexWarnDue(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "data")
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	const a, b = "aries.example.com:443", "ssh.example.com:22"
	for _, tc := range []struct {
		server string
		at     time.Duration
		want   bool
	}{
		{a, 0, true},
		{a, time.Minute, false},
		{b, time.Minute, true},
		{a, 23 * time.Hour, false},
		{a, 24 * time.Hour, true},
		{a, 25 * time.Hour, false},
		// A clock put back does not silence it.
		{a, -time.Hour, true},
	} {
		if got := KexWarnDue(root, tc.server, now.Add(tc.at)); got != tc.want {
			t.Errorf("KexWarnDue(%s, +%s) = %v; want %v", tc.server, tc.at, got, tc.want)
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
		KexWarnDue(root, fmt.Sprintf("s%d.example.com:22", i), now.Add(time.Duration(i)*time.Second))
	}
	var w kexWarned
	if b, err := os.ReadFile(p); err != nil || json.Unmarshal(b, &w) != nil { //nolint:gosec // the test's own file
		t.Fatalf("read the record: %v", err)
	}
	if len(w.At) != maxKexWarned {
		t.Errorf("the record holds %d servers; want %d", len(w.At), maxKexWarned)
	}
	// The newest are kept: the last one is still silent.
	if KexWarnDue(root, fmt.Sprintf("s%d.example.com:22", 2*maxKexWarned-1), now.Add(time.Hour)) {
		t.Error("the newest server was dropped from the record")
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
		if !KexWarnDue(root, "aries.example.com:443", now) {
			t.Errorf("call %d: an open directory silenced the warning", i+1)
		}
	}
	if _, err := os.Stat(filepath.Join(root, kexWarnFile)); err == nil {
		t.Error("a record was written in an open directory")
	}
	if !KexWarnDue("", "aries.example.com:443", now) {
		t.Error("no data directory silenced the warning")
	}
}
