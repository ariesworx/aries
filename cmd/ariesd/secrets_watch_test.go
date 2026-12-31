package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// updateVolume swaps a Secret volume's files as kubelet does: a new
// timestamped directory, and ..data replaced by a rename, so a reader
// sees the old files or the new.
func updateVolume(t *testing.T, vol, stamp string, files map[string]string) {
	t.Helper()
	ts := filepath.Join(vol, "..2026_12_31_"+stamp)
	if err := os.Mkdir(ts, 0o755); err != nil { //nolint:gosec // kubelet's mode for a Secret volume's directory
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(ts, name), []byte(body), 0o440); err != nil { //nolint:gosec // a Secret's file under fsGroup
			t.Fatal(err)
		}
	}
	tmp := filepath.Join(vol, "..data_tmp")
	if err := os.Symlink(filepath.Base(ts), tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(vol, "..data")); err != nil {
		t.Fatal(err)
	}
}

// lockedBuffer is a writer the watch loop and the test share.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// startWatch copies vol's tls.key into a new directory, then watches it
// every 20ms until the test ends. It returns the copy's path, the
// watch's stdout and stderr, and a function that stops the watch and
// waits for it to return.
func startWatch(t *testing.T, vol string) (string, *lockedBuffer, *lockedBuffer, func()) {
	t.Helper()
	to := filepath.Join(t.TempDir(), "secrets")
	srcs := []string{filepath.Join(vol, "tls.key")}
	bodies, err := readSecrets(srcs)
	if err != nil {
		t.Fatal(err)
	}
	root, err := privateDir(to)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	out, errOut := &lockedBuffer{}, &lockedBuffer{}
	c := &secretCopies{env: adminEnv{stdout: out, stderr: errOut}, root: root, to: to, srcs: srcs, names: []string{"tls.key"}, last: make([][]byte, 1)}
	if err := c.write(bodies); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.watch(ctx, 20*time.Millisecond)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the watch did not return within 5s of its cancellation")
		}
	}
	t.Cleanup(stop)
	return filepath.Join(to, "tls.key"), out, errOut, stop
}

func contents(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A renewal: kubelet swaps the Secret's files, and the watch replaces
// the copy, 0600 as the first was.
func TestSecretsWatchPicksUpChange(t *testing.T) {
	t.Parallel()
	vol := secretVolume(t, map[string]string{"tls.key": "first"})
	copied, out, _, _ := startWatch(t, vol)
	updateVolume(t, vol, "11", map[string]string{"tls.key": "renewed"})
	waitFor(t, "the renewed key's copy", func() bool { return contents(t, copied) == "renewed" })
	fi, err := os.Stat(copied)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("the renewed copy is mode %v, want 0600", fi.Mode().Perm())
	}
	if n := strings.Count(out.String(), "copied "); n != 2 {
		t.Errorf("stdout says copied %d times, want 2 (the first copy and the renewal):\n%s", n, out)
	}
}

// Unchanged sources write nothing: the copy is the same file after many
// passes.
func TestSecretsWatchUnchangedWritesNothing(t *testing.T) {
	t.Parallel()
	vol := secretVolume(t, map[string]string{"tls.key": "same"})
	copied, out, errOut, stop := startWatch(t, vol)
	before, err := os.Stat(copied)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // ten passes
	stop()
	after, err := os.Stat(copied)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("an unchanged source's copy was written again")
	}
	if n := strings.Count(out.String(), "copied "); n != 1 {
		t.Errorf("stdout says copied %d times, want 1:\n%s", n, out)
	}
	if errOut.String() != "" {
		t.Errorf("stderr: %s", errOut)
	}
}

// A bad update (the key gone from the new files) is logged and keeps the
// last copy; the next good one is copied.
func TestSecretsWatchKeepsLastOnBadUpdate(t *testing.T) {
	t.Parallel()
	vol := secretVolume(t, map[string]string{"tls.key": "good"})
	copied, _, errOut, _ := startWatch(t, vol)
	updateVolume(t, vol, "12", map[string]string{"other": "x"})
	waitFor(t, "a logged failure", func() bool { return strings.Contains(errOut.String(), "kept the last copies") })
	if got := contents(t, copied); got != "good" {
		t.Errorf("after a bad update the copy holds %q, want the last good one", got)
	}
	for line := range strings.Lines(errOut.String()) {
		if !strings.HasPrefix(line, "secrets copy: kept the last copies: ") {
			t.Errorf("stderr line %q is not the watch's fixed line", line)
		}
	}
	updateVolume(t, vol, "13", map[string]string{"tls.key": "fixed"})
	waitFor(t, "the fixed key's copy", func() bool { return contents(t, copied) == "fixed" })
}

// --watch is bounded, and a watch ends cleanly when its context does, as
// at the sidecar's SIGTERM.
func TestSecretsWatchFlag(t *testing.T) {
	t.Parallel()
	vol := secretVolume(t, map[string]string{"tls.key": "k"})
	for _, d := range []string{"10ms", "2h", "-1s"} {
		_, _, err := runSecrets("copy", "--watch", d, "--to", filepath.Join(t.TempDir(), "s"), filepath.Join(vol, "tls.key"))
		if _, ok := err.(usageError); !ok { //nolint:errorlint // secretsCmd returns it unwrapped
			t.Errorf("--watch %s: %v, want a usage error", d, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- secretsCmd(ctx, adminEnv{stdout: &lockedBuffer{}, stderr: &lockedBuffer{}},
			[]string{"copy", "--watch", "1s", "--to", filepath.Join(t.TempDir(), "s"), filepath.Join(vol, "tls.key")})
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("a canceled watch returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a canceled watch did not return within 5s")
	}
}
