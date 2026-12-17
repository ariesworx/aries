//go:build unix

package guard

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A FIFO given as sftp's batch file, or swapped in for one, is denied
// without the guard waiting for a writer to open it.
func TestSFTPBatchFIFO(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "batch.txt")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- sftpBatchFile(fifo) }()
	select {
	case why := <-done:
		if !strings.Contains(why, "not a regular file") {
			t.Errorf("sftpBatchFile(fifo) = %q; want not a regular file", why)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sftpBatchFile blocked on a FIFO")
	}
}
