//go:build unix

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestRunProgramGrandchild pins that a child of the program that keeps
// its output open holds RunProgram no longer than runProgramWaitDelay
// after the program ends, by its deadline or by itself, and that a
// program that exited 0 still succeeds.
func TestRunProgramGrandchild(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not on PATH")
	}
	tests := []struct {
		name    string
		script  string
		timeout time.Duration
		wantErr bool
	}{
		{"killed at its deadline", `cat "$0" & exec sleep 60`, 100 * time.Millisecond, true},
		{"exits 0", `cat "$0" & exit 0`, time.Minute, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The child, cat, waits on a FIFO the test writes to at the
			// end, so that it ends before the test does.
			fifo := filepath.Join(t.TempDir(), "fifo")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), tc.timeout)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- RunProgram(ctx, "sh", "-c", tc.script, fifo) }()

			returned := false
			limit := runProgramWaitDelay + 10*time.Second
			select {
			case err := <-done:
				returned = true
				if (err != nil) != tc.wantErr {
					t.Errorf("RunProgram(sh -c %q) = %v, want an error %t", tc.script, err, tc.wantErr)
				}
			case <-time.After(limit):
				t.Errorf("RunProgram(sh -c %q) still waits for a child that holds its output after %s", tc.script, limit)
			}
			// End cat: open the FIFO's writing end, which cat reads, and
			// close it.
			w, err := os.OpenFile(fifo, os.O_WRONLY, 0) //nolint:gosec // the test's own FIFO
			if err != nil {
				t.Fatal(err)
			}
			_ = w.Close()
			if !returned {
				<-done
			}
		})
	}
}
