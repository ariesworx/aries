//go:build unix

package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/exectest"
)

// The bound kills the transport git started with it: an ssh that never
// answers (here the checkout's core.sshCommand, a script that records
// its process and sleeps) is gone once ReadRemoteFile returns, not left
// running beside the session (ownGroup).
func TestReadRemoteFileKillsTransport(t *testing.T) {
	t.Parallel()
	_, clone := newOrigin(t, "version: 1\n")
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := filepath.Join(dir, "ssh")
	if err := exectest.WriteFile(script, []byte("#!/bin/sh\necho $$ > '"+pidFile+"'\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	repoGit(t, clone, "config", "core.sshCommand", script)

	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := ReadRemoteFile(ctx, clone, "ssh://git@example.com/example.git", "", ".aries/guard.yaml"); err == nil {
		t.Fatal("ReadRemoteFile over an ssh that never answers did not fail")
	}
	b, err := os.ReadFile(pidFile) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatalf("the transport never started: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		if gone(pid) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the transport, process %d, outlived ReadRemoteFile", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// gone reports whether process pid has ended: there is none, or it is a
// zombie waiting for a parent that does not reap it.
func gone(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return true
	}
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")) //nolint:gosec // a process's status, read
	if err != nil {
		return false
	}
	_, after, ok := strings.Cut(string(b), ") ")
	return ok && strings.HasPrefix(after, "Z")
}
