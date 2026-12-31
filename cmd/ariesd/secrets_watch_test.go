package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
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
	for name := range files {
		if _, err := os.Lstat(filepath.Join(vol, name)); err != nil {
			if err := os.Symlink(filepath.Join("..data", name), filepath.Join(vol, name)); err != nil {
				t.Fatal(err)
			}
		}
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

// watched is a watch a test runs, in a synctest bubble: the copies'
// directory, the watch's output, and its interval.
type watched struct {
	to          string
	c           *secretCopies
	out, errOut *lockedBuffer
	cancel      context.CancelFunc
	done        chan struct{}
}

const testInterval = 20 * time.Millisecond

// startWatch copies the named files of vol into a new directory, then
// watches them every testInterval. hook, if set, runs after each read.
func startWatch(t *testing.T, vol string, names []string, hook func(*secretCopies, int)) *watched {
	t.Helper()
	w := &watched{to: filepath.Join(t.TempDir(), "secrets"), out: &lockedBuffer{}, errOut: &lockedBuffer{}, done: make(chan struct{})}
	var srcs []string
	for _, n := range names {
		srcs = append(srcs, filepath.Join(vol, n))
	}
	w.c = &secretCopies{env: adminEnv{stdout: w.out, stderr: w.errOut}, to: w.to, srcs: srcs, names: names}
	bodies, whole, err := w.c.read()
	if err != nil || !whole {
		t.Fatalf("first read: %v (whole %v)", err, whole)
	}
	root, err := privateDir(w.to)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	w.c.root = root
	if err := w.c.write(bodies); err != nil {
		t.Fatal(err)
	}
	if hook != nil {
		w.c.onRead = func(i int) { hook(w.c, i) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	go func() {
		defer close(w.done)
		w.c.watch(ctx, testInterval)
	}()
	t.Cleanup(w.stop)
	return w
}

// stop ends the watch and waits for it.
func (w *watched) stop() {
	w.cancel()
	<-w.done
}

// passes lets n intervals go by on the bubble's clock.
func passes(n int) {
	time.Sleep(time.Duration(n)*testInterval + testInterval/2)
	synctest.Wait()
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
	synctest.Test(t, func(t *testing.T) {
		vol := secretVolume(t, map[string]string{"tls.key": "first"})
		w := startWatch(t, vol, []string{"tls.key"}, nil)
		updateVolume(t, vol, "11", map[string]string{"tls.key": "renewed"})
		passes(1)
		w.stop()
		copied := filepath.Join(w.to, "tls.key")
		if got := contents(t, copied); got != "renewed" {
			t.Fatalf("after a renewal the copy holds %q, want %q", got, "renewed")
		}
		fi, err := os.Stat(copied)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("the renewed copy is mode %v, want 0600", fi.Mode().Perm())
		}
		if n := strings.Count(w.out.String(), "copied "); n != 2 {
			t.Errorf("stdout says copied %d times, want 2 (the first copy and the renewal):\n%s", n, w.out)
		}
	})
}

// Unchanged sources write nothing: ..data names the same pass after
// many intervals.
func TestSecretsWatchUnchangedWritesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		vol := secretVolume(t, map[string]string{"tls.key": "same"})
		w := startWatch(t, vol, []string{"tls.key"}, nil)
		before, err := os.Readlink(filepath.Join(w.to, "..data"))
		if err != nil {
			t.Fatal(err)
		}
		passes(10)
		w.stop()
		after, err := os.Readlink(filepath.Join(w.to, "..data"))
		if err != nil {
			t.Fatal(err)
		}
		if before != after {
			t.Errorf("an unchanged source made a new pass: ..data was %s, is %s", before, after)
		}
		if n := strings.Count(w.out.String(), "copied "); n != 1 {
			t.Errorf("stdout says copied %d times, want 1:\n%s", n, w.out)
		}
		if w.errOut.String() != "" {
			t.Errorf("stderr: %s", w.errOut)
		}
	})
}

// A bad update (the key gone from the new files) is logged and keeps the
// last copy; the next good one is copied.
func TestSecretsWatchKeepsLastOnBadUpdate(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		vol := secretVolume(t, map[string]string{"tls.key": "good"})
		w := startWatch(t, vol, []string{"tls.key"}, nil)
		copied := filepath.Join(w.to, "tls.key")
		updateVolume(t, vol, "12", map[string]string{"other": "x"})
		passes(1)
		if !strings.Contains(w.errOut.String(), "copy failed; will retry") {
			t.Fatalf("a bad update logged %q, want the watch's fixed line", w.errOut)
		}
		if got := contents(t, copied); got != "good" {
			t.Errorf("after a bad update the copy holds %q, want the last good one", got)
		}
		for line := range strings.Lines(w.errOut.String()) {
			if !strings.HasPrefix(line, "secrets copy: copy failed; will retry: ") {
				t.Errorf("stderr line %q is not the watch's fixed line", line)
			}
		}
		updateVolume(t, vol, "13", map[string]string{"tls.key": "fixed"})
		passes(1)
		if got := contents(t, copied); got != "fixed" {
			t.Errorf("after a good update the copy holds %q, want %q", got, "fixed")
		}
	})
}

// A kubelet update between the reads of a certificate and its key is
// never copied as a mixed pair: that pass is dropped, and the next reads
// the whole update.
func TestSecretsWatchNoTornPair(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		vol := secretVolume(t, map[string]string{"tls.crt": "crt-1", "tls.key": "key-1"})
		swapped := false
		w := startWatch(t, vol, []string{"tls.crt", "tls.key"}, func(_ *secretCopies, i int) {
			if i == 0 && !swapped {
				swapped = true
				updateVolume(t, vol, "14", map[string]string{"tls.crt": "crt-2", "tls.key": "key-2"})
			}
		})
		// Every pass the watch writes is checked as it is published.
		var mixed []string
		check := func() {
			crt, key := contents(t, filepath.Join(w.to, "tls.crt")), contents(t, filepath.Join(w.to, "tls.key"))
			if crt[len(crt)-1] != key[len(key)-1] {
				mixed = append(mixed, crt+"+"+key)
			}
		}
		for range 5 {
			passes(1)
			check()
		}
		w.stop()
		if !swapped {
			t.Fatal("the hook never ran")
		}
		if len(mixed) > 0 {
			t.Errorf("the copies held mixed pairs: %q", mixed)
		}
		if got := contents(t, filepath.Join(w.to, "tls.key")); got != "key-2" {
			t.Errorf("after the update the key's copy holds %q, want key-2", got)
		}
		// Both files at the start, and both at the update: never one alone.
		if n := strings.Count(w.out.String(), "copied "); n != 4 {
			t.Errorf("stdout says copied %d times, want 4:\n%s", n, w.out)
		}
	})
}

// --watch is bounded; a watch makes its first copy before it waits, and
// ends cleanly when its context does, as at the sidecar's SIGTERM.
func TestSecretsWatchFlag(t *testing.T) {
	t.Parallel()
	vol := secretVolume(t, map[string]string{"tls.key": "k"})
	for _, d := range []string{"10ms", "2h", "-1s"} {
		_, _, err := runSecrets("copy", "--watch", d, "--to", filepath.Join(t.TempDir(), "s"), filepath.Join(vol, "tls.key"))
		if _, ok := err.(usageError); !ok { //nolint:errorlint // secretsCmd returns it unwrapped
			t.Errorf("--watch %s: %v, want a usage error", d, err)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		to := filepath.Join(t.TempDir(), "s")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- secretsCmd(ctx, adminEnv{stdout: &lockedBuffer{}, stderr: &lockedBuffer{}},
				[]string{"copy", "--watch", "1s", "--to", to, filepath.Join(vol, "tls.key")})
		}()
		synctest.Wait()
		if got := contents(t, filepath.Join(to, "tls.key")); got != "k" {
			t.Errorf("before its first interval the watch's copy holds %q, want k", got)
		}
		cancel()
		if err := <-done; err != nil {
			t.Errorf("a canceled watch returned %v, want nil", err)
		}
	})
}
