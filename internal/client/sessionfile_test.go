package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCloudSessionFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if got := ReadCloudSession(home); got != "" {
		t.Fatalf("ReadCloudSession(empty) = %q, want empty", got)
	}
	if err := WriteCloudSession(home, "bc-1"); err != nil {
		t.Fatal(err)
	}
	path := CloudSessionPath(home)
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("mode = %s, want 0600 and not a symlink", fi.Mode())
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil || dir.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode = %v, %v, want 0700", dir.Mode(), err)
	}
	if got := ReadCloudSession(home); got != "bc-1" {
		t.Fatalf("ReadCloudSession() = %q, want bc-1", got)
	}
	if err := WriteCloudSession(home, "cli"); err == nil {
		t.Fatal("WriteCloudSession(cli) succeeded, want a refusal")
	}
	if err := WriteCloudSession(home, "not an id"); err == nil {
		t.Fatal("WriteCloudSession(invalid) succeeded, want a refusal")
	}
	if got := ReadCloudSession(home); got != "bc-1" {
		t.Fatalf("after a refused write = %q, want bc-1", got)
	}

	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the test loosens the mode
		t.Fatal(err)
	}
	if got := ReadCloudSession(home); got != "" {
		t.Fatalf("a group-readable file = %q, want empty", got)
	}
	if err := os.Chmod(path, 0o600); err != nil { //nolint:gosec // the test restores the mode
		t.Fatal(err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "elsewhere"), path); err != nil {
		t.Fatal(err)
	}
	if got := ReadCloudSession(home); got != "" {
		t.Fatalf("a symlink = %q, want empty", got)
	}
	if err := os.WriteFile(filepath.Join(home, "elsewhere"), []byte("bc-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadCloudSession(home); got != "" {
		t.Fatalf("a symlink to a file = %q, want empty", got)
	}
}

func TestRunSessionFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	run := RunToken()
	if run == "" {
		t.Fatal("RunToken() empty")
	}
	if err := WriteRunSession(home, run, "g-1"); err != nil {
		t.Fatal(err)
	}
	id := LoadIdentity(idEnv("GEMINI_CLI", "1"), home, LoadOptions{})
	if id.Session != "g-1" || id.Source != "bound" || id.Harness != "gemini" {
		t.Fatalf("LoadIdentity = %+v, want the hook's id", id)
	}
	if err := WriteCloudSession(home, "bc-9"); err != nil {
		t.Fatal(err)
	}
	mcp := LoadIdentity(idEnv(), home, LoadOptions{AllowRecorded: true})
	if mcp.Session != "bc-9" || mcp.Source != "recorded" || mcp.Harness != "cursor" {
		t.Fatalf("mcp = %+v, want the recorded conversation", mcp)
	}
	person := LoadIdentity(idEnv(), home, LoadOptions{})
	if person.Session != CLISession {
		t.Fatalf("person = %+v, want cli", person)
	}
	if err := WriteRunSession(home, "not-a-token", "g-1"); err == nil {
		t.Fatal("WriteRunSession(bad token) succeeded")
	}
}
