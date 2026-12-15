package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A verified copy reads back as written, with or without a policy, only
// for the origin url it was read from; one that is not refuses.
func TestVerified(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)
	const (
		commit = "0123456789abcdef0123456789abcdef01234567"
		url    = "https://github.com/example/example.git"
	)
	for _, present := range []bool{true, false} {
		b := Verified(at, url, commit, []byte("version: 1\n"), present)
		pol, ok, got, err := ReadVerified(b, url)
		if err != nil || ok != present || !got.Equal(at) {
			t.Fatalf("ReadVerified(%q) = %q, %v, %v, %v", b, pol, ok, got, err)
		}
		if want := map[bool]string{true: "version: 1\n", false: ""}[present]; string(pol) != want {
			t.Errorf("policy = %q, want %q", pol, want)
		}
		if _, _, _, err := ReadVerified(b, "https://github.com/example/other.git"); err == nil {
			t.Errorf("ReadVerified for another origin's url did not fail")
		}
	}
	const head = verifiedMagic + "url=" + "68747470733a2f2f6769746875622e636f6d2f6578616d706c652f6578616d706c652e676974"
	for _, bad := range []string{
		"", "version: 1\n",
		verifiedMagic + "at=2026-12-14T09:30:00Z policy=present\n",
		head + " policy=present\n",
		head + " at=2026-12-14T09:30:00Z\n",
		head + " at=yesterday policy=none\n",
		head + " at=2026-12-14T09:30:00Z policy=none extra=1\n",
		verifiedMagic + "url=zz at=2026-12-14T09:30:00Z policy=none\n",
	} {
		if _, _, _, err := ReadVerified([]byte(bad), url); err == nil {
			t.Errorf("ReadVerified(%q) did not fail", bad)
		}
	}
}

// Every worktree of a checkout shares one verified copy, under the
// snapshots' directory; a directory with no git directory has none.
func TestVerifiedPath(t *testing.T) {
	t.Parallel()
	data, top := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(top, ".git", "worktrees", "wt"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(top, ".git", "worktrees", "wt", "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(top, ".git", "worktrees", "wt")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, ok := VerifiedPath(data, top)
	if !ok || !strings.HasPrefix(p, SnapshotDir(data)+string(filepath.Separator)) {
		t.Fatalf("VerifiedPath = %q, %v; want one under %s", p, ok, SnapshotDir(data))
	}
	if q, ok := VerifiedPath(data, wt); !ok || q != p {
		t.Errorf("worktree's VerifiedPath = %q, %v; want the checkout's %q", q, ok, p)
	}
	if _, ok := VerifiedPath(data, t.TempDir()); ok {
		t.Errorf("VerifiedPath of a directory with no git directory is ok")
	}
}

// The policy of a session whose origin configuration is refused loads,
// and denies every write to a file in the checkout and every git push,
// over the built-in denies.
func TestRefusedPolicy(t *testing.T) {
	t.Parallel()
	p, _, err := ReadSnapshot(Snapshot(Desktop, RefusedPolicy(), true))
	if err != nil {
		t.Fatal(err)
	}
	top := t.TempDir()
	for _, tc := range []struct {
		name string
		call Call
	}{
		{"Edit", Call{Tool: "Edit", Top: top, Cwd: top, FilePath: filepath.Join(top, "main.go")}},
		{"Write a new file", Call{Tool: "Write", Top: top, Cwd: top, FilePath: filepath.Join(top, "docs", "new.md")}},
		{"a redirect", Call{Tool: "Bash", Top: top, Cwd: top, Command: "echo x > main.go"}},
		{"git push", Call{Tool: "Bash", Top: top, Cwd: top, Command: "git push -u origin HEAD"}},
		{"git checkout -- FILE", Call{Tool: "Bash", Top: top, Cwd: top, Command: "git checkout -- main.go"}},
		{"git rm", Call{Tool: "Bash", Top: top, Cwd: top, Command: "git rm main.go"}},
	} {
		if v := p.Decide(tc.call, Desktop); v.Answer != Deny {
			t.Errorf("%s: %+v, want deny", tc.name, v)
		}
	}
	if v := p.Decide(Call{Tool: "Bash", Top: top, Cwd: top, Command: "go test ./..."}, Desktop); v.Answer == Deny {
		t.Errorf("go test: %+v; want only writes and pushes denied", v)
	}
}
