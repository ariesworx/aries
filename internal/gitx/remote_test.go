package gitx

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
)

// newOrigin makes a bare repository whose main holds a commit with the
// file .aries/guard.yaml (body), and a clone of it, and returns both.
func newOrigin(t *testing.T, body string) (origin, clone string) {
	t.Helper()
	work := newRepo(t)
	commit(t, work, body, ".aries/guard.yaml")
	origin = filepath.Join(t.TempDir(), "origin.git")
	repoGit(t, work, "init", "-q", "--bare", "-b", "main", origin)
	repoGit(t, work, "push", "-q", origin, "main:refs/heads/main")
	clone = filepath.Join(t.TempDir(), "clone")
	repoGit(t, work, "clone", "-q", origin, clone)
	return origin, clone
}

// ReadRemoteFile reads the file from the commit origin's server names
// now, whatever the checkout's refs say: an agent can move or shadow
// every local name of origin/main with the git commands a policy
// allows, but not the commit a hash names (ar-inxsd2uk).
func TestReadRemoteFile(t *testing.T) {
	t.Parallel()
	const strict = "version: 1\ndeny:\n  - run: terraform apply\n    fix: no\n"
	origin, clone := newOrigin(t, strict)
	want := repoGit(t, origin, "rev-parse", "refs/heads/main")

	// Every local route to the name origin/main, and to the commit's
	// contents, now leads to the agent's own policy.
	write(t, clone, ".aries/guard.yaml", "version: 1\n")
	repoGit(t, clone, "commit", "-q", "-am", "the agent's policy")
	evil := repoGit(t, clone, "rev-parse", "HEAD")
	repoGit(t, clone, "update-ref", "refs/remotes/origin/main", evil)
	repoGit(t, clone, "update-ref", "refs/remotes/origin/evil", evil)
	repoGit(t, clone, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/evil")
	repoGit(t, clone, "branch", "origin/main", evil)
	repoGit(t, clone, "tag", "origin/main", evil)
	repoGit(t, clone, "replace", want, evil)

	got, err := ReadRemoteFile(t.Context(), clone, origin, "", ".aries/guard.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if got.Branch != "main" || got.Commit != want || !got.Present || string(got.Data) != strict {
		t.Errorf("ReadRemoteFile = %+v; want main at %s with origin's policy", got, want)
	}

	// A branch named reads that branch, as the server has it.
	if got, err := ReadRemoteFile(t.Context(), clone, origin, "main", ".aries/guard.yaml"); err != nil || got.Commit != want || string(got.Data) != strict {
		t.Errorf("ReadRemoteFile of main = %+v, %v", got, err)
	}
	if _, err := ReadRemoteFile(t.Context(), clone, origin, "none", ".aries/guard.yaml"); err == nil {
		t.Errorf("ReadRemoteFile of a branch origin lacks did not fail")
	}
	if got, err := ReadRemoteFile(t.Context(), clone, origin, "", ".aries/none.yaml"); err != nil || got.Present || got.Data != nil {
		t.Errorf("ReadRemoteFile of a file origin lacks = %+v, %v; want none", got, err)
	}
}

// ReadRemoteCommit names the commit origin's server has for its default
// branch, and FileAt reads a file of it by its hash, whatever the
// checkout's refs and replace refs say, so that a dispatcher's run takes
// its base, its policy and its model labels from one commit no local
// route can move (ar-h4nr66as).
func TestReadRemoteCommitAndFileAt(t *testing.T) {
	t.Parallel()
	const strict = "version: 1\ndeny:\n  - run: terraform apply\n    fix: no\n"
	origin, clone := newOrigin(t, strict)
	want := repoGit(t, origin, "rev-parse", "refs/heads/main")

	write(t, clone, ".aries/guard.yaml", "version: 1\n")
	repoGit(t, clone, "commit", "-q", "-am", "the agent's policy")
	evil := repoGit(t, clone, "rev-parse", "HEAD")
	repoGit(t, clone, "fetch", "-q", ".", "HEAD:refs/remotes/origin/main")
	repoGit(t, clone, "update-ref", "refs/remotes/origin/evil", evil)
	repoGit(t, clone, "remote", "set-head", "origin", "evil")
	repoGit(t, clone, "branch", "origin/main", evil)
	repoGit(t, clone, "tag", "origin/main", evil)
	repoGit(t, clone, "replace", want, evil)
	refs := repoGit(t, clone, "for-each-ref")

	got, err := ReadRemoteCommit(t.Context(), clone, origin, "")
	if err != nil || got.Branch != "main" || got.Commit != want {
		t.Fatalf("ReadRemoteCommit = %+v, %v; want main at %s", got, err, want)
	}
	data, present, err := FileAt(t.Context(), clone, got.Commit, ".aries/guard.yaml")
	if err != nil || !present || string(data) != strict {
		t.Errorf("FileAt = %q, %v, %v; want origin's %q, not the replacement's", data, present, err, strict)
	}
	if _, present, err := FileAt(t.Context(), clone, got.Commit, ".aries/none.yaml"); err != nil || present {
		t.Errorf("FileAt of a file the commit lacks = %v, %v; want none", present, err)
	}
	for _, rev := range []string{"origin/main", "HEAD", "-p", ""} {
		if _, _, err := FileAt(t.Context(), clone, rev, ".aries/guard.yaml"); err == nil {
			t.Errorf("FileAt of %q, a name and not a hash, did not fail", rev)
		}
	}
	if got, err := ReadRemoteCommit(t.Context(), clone, origin, "main"); err != nil || got.Commit != want {
		t.Errorf("ReadRemoteCommit of main = %+v, %v", got, err)
	}
	if after := repoGit(t, clone, "for-each-ref"); after != refs {
		t.Errorf("refs after ReadRemoteCommit =\n%s\nwant unchanged\n%s", after, refs)
	}
}

// A commit the checkout lacks is fetched from the url, and no ref, not
// even FETCH_HEAD, is written.
func TestReadRemoteFileFetches(t *testing.T) {
	t.Parallel()
	origin, clone := newOrigin(t, "version: 1\n")
	work := newRepo(t)
	repoGit(t, work, "fetch", "-q", origin, "main")
	repoGit(t, work, "reset", "-q", "--hard", "FETCH_HEAD")
	commit(t, work, "version: 1\n# newer\n", ".aries/guard.yaml")
	repoGit(t, work, "push", "-q", origin, "HEAD:refs/heads/main")
	want := repoGit(t, origin, "rev-parse", "refs/heads/main")

	refs := repoGit(t, clone, "for-each-ref")
	got, err := ReadRemoteFile(t.Context(), clone, origin, "", ".aries/guard.yaml")
	if err != nil || got.Commit != want || string(got.Data) != "version: 1\n# newer\n" {
		t.Fatalf("ReadRemoteFile = %+v, %v; want the newer commit %s", got, err, want)
	}
	if after := repoGit(t, clone, "for-each-ref"); after != refs {
		t.Errorf("refs after ReadRemoteFile =\n%s\nwant unchanged\n%s", after, refs)
	}
	if _, err := git(t.Context(), clone, "rev-parse", "--verify", "--quiet", "FETCH_HEAD"); err == nil {
		t.Errorf("ReadRemoteFile wrote FETCH_HEAD")
	}
}

// An origin that cannot be reached, or one that never answers, fails,
// and a hung one within the context's time.
func TestReadRemoteFileUnreachable(t *testing.T) {
	t.Parallel()
	_, clone := newOrigin(t, "version: 1\n")
	if _, err := ReadRemoteFile(t.Context(), clone, filepath.Join(t.TempDir(), "none.git"), "", ".aries/guard.yaml"); err == nil {
		t.Errorf("ReadRemoteFile of a missing origin did not fail")
	}
	for _, url := range []string{"", "-uorigin", "--upload-pack=touch x"} {
		if _, err := ReadRemoteFile(t.Context(), clone, url, "", ".aries/guard.yaml"); err == nil {
			t.Errorf("ReadRemoteFile of %q did not fail", url)
		}
	}
	if _, err := ReadRemoteFile(t.Context(), clone, "ext::sh -c touch% x", "", ".aries/guard.yaml"); err == nil {
		t.Errorf("ReadRemoteFile over ext:: did not fail")
	}

	hung := "git://" + clienttest.SilentPort(t) + "/origin.git"
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := ReadRemoteFile(ctx, clone, hung, "", ".aries/guard.yaml"); err == nil {
		t.Fatalf("ReadRemoteFile of an origin that never answers did not fail")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("ReadRemoteFile of a hung origin took %v; want it bounded by the context", d)
	}
}
