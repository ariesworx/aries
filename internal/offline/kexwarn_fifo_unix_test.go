//go:build unix

package offline

import (
	"syscall"
	"testing"
)

// makeFIFO makes a FIFO at path, which a read would block on.
func makeFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}
