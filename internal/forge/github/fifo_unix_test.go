//go:build unix

package github

import (
	"path/filepath"
	"syscall"
	"testing"
)

// A hosts.yml that is a FIFO lists no host, and the read returns rather
// than blocking on it.
func TestHostListedFIFO(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "hosts.yml"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if hostListed(dir, "git.example.com") {
		t.Error("a FIFO lists a host")
	}
}
