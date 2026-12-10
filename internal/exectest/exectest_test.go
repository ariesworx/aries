package exectest_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"

	"github.com/ariesworx/aries/internal/exectest"
)

// Programs written and run at once from many goroutines all run: none
// fails with text file busy because a fork in another goroutine caught
// one while it was still open for writing (golang/go#22315). With
// os.WriteFile, some hundredths of them fail on Linux.
func TestWriteFileThenRun(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("runs shell scripts")
	}
	dir := t.TempDir()
	const goroutines, each = 8, 100
	var (
		mu    sync.Mutex
		busy  int
		other []error
		wg    sync.WaitGroup
	)
	for g := range goroutines {
		wg.Go(func() {
			for i := range each {
				p := filepath.Join(dir, fmt.Sprintf("prog-%d-%d", g, i))
				err := exectest.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o700)
				if err == nil {
					err = exec.Command(p).Run() //nolint:gosec // the program the test wrote
				}
				if err == nil {
					continue
				}
				mu.Lock()
				if errors.Is(err, syscall.ETXTBSY) {
					busy++
				} else {
					other = append(other, err)
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if busy > 0 {
		t.Errorf("%d of %d programs written by WriteFile failed to run: text file busy", busy, goroutines*each)
	}
	if err := errors.Join(other...); err != nil {
		t.Errorf("WriteFile, then run: %v", err)
	}
}

// WriteFile writes the data with the mode asked for, as os.WriteFile
// does, replacing what was there.
func TestWriteFile(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "prog")
	if err := os.WriteFile(p, []byte("old, and longer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := exectest.WriteFile(p, []byte("new\n"), 0o700); err != nil {
		t.Fatalf("WriteFile(%q) = %v, want nil", p, err)
	}
	b, err := os.ReadFile(p) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "new\n" {
		t.Errorf("WriteFile(%q, %q) left %q", p, "new\n", b)
	}
	if err := exectest.WriteFile(filepath.Join(t.TempDir(), "none", "prog"), nil, 0o700); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("WriteFile into a missing directory = %v, want not-exist", err)
	}
}
