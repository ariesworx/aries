//go:build unix

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestSecretsCopyRefusesUnix holds the refusals that need a FIFO, a
// file this user cannot read, or a directory another user owns.
func TestSecretsCopyRefusesUnix(t *testing.T) {
	t.Parallel()
	t.Run("a FIFO", func(t *testing.T) {
		t.Parallel()
		vol := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(vol, "tls.key"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Refused before the open, which would block on a FIFO with no
		// writer.
		assertRefused(t, filepath.Join(t.TempDir(), "secrets"), []string{filepath.Join(vol, "tls.key")}, false, "not a regular file")
	})
	t.Run("a file this user cannot read", func(t *testing.T) {
		t.Parallel()
		if os.Getuid() == 0 {
			t.Skip("root reads every file")
		}
		vol := t.TempDir()
		src := filepath.Join(vol, "tls.key")
		if err := os.WriteFile(src, []byte("k"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(src, 0); err != nil {
			t.Fatal(err)
		}
		assertRefused(t, filepath.Join(t.TempDir(), "secrets"), []string{src}, false, "fsGroup")
	})
	t.Run("a destination another user owns", func(t *testing.T) {
		t.Parallel()
		if os.Getuid() != 0 {
			t.Skip("only root can give a directory to another user")
		}
		to := filepath.Join(t.TempDir(), "secrets")
		if err := os.Mkdir(to, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(to, 65534, 65534); err != nil {
			t.Fatal(err)
		}
		vol := secretVolume(t, map[string]string{"tls.key": "k"})
		assertRefused(t, to, []string{filepath.Join(vol, "tls.key")}, false, "another user's")
	})
}
