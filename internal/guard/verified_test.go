package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A verified copy reads back as written, with or without a policy, and
// one that is not refuses.
func TestVerified(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)
	const commit = "0123456789abcdef0123456789abcdef01234567"
	for _, present := range []bool{true, false} {
		b := Verified(at, commit, []byte("version: 1\n"), present)
		pol, ok, got, err := ReadVerified(b)
		if err != nil || ok != present || !got.Equal(at) {
			t.Fatalf("ReadVerified(%q) = %q, %v, %v, %v", b, pol, ok, got, err)
		}
		if want := map[bool]string{true: "version: 1\n", false: ""}[present]; string(pol) != want {
			t.Errorf("policy = %q, want %q", pol, want)
		}
	}
	for _, bad := range []string{
		"", "version: 1\n",
		verifiedMagic + "policy=present\n",
		verifiedMagic + "at=2026-12-14T09:30:00Z\n",
		verifiedMagic + "at=yesterday policy=none\n",
		verifiedMagic + "at=2026-12-14T09:30:00Z policy=none extra=1\n",
	} {
		if _, _, _, err := ReadVerified([]byte(bad)); err == nil {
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
