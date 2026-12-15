package dispatch

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/gitx"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/modellabels"
)

// pinNow is g's pin of origin's default branch now, failing the test
// when it cannot be read.
func pinNow(t *testing.T, g *ExecGit) Pin {
	t.Helper()
	pin, err := g.Pin(t.Context())
	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	return pin
}

// originRepo is a bare origin whose main holds a policy and model labels,
// and a clone of it, top; its git runs git in a directory and returns
// its output.
type originRepo struct {
	t            *testing.T
	root, origin string
	top          string
}

const (
	originPolicy = "version: 1\ndeny:\n  - run: terraform apply\n    fix: no\n"
	originModels = "version: 1\nlabels:\n  big: {harness: claude-code, model: example-big-2}\n"
)

func newOriginRepo(t *testing.T) *originRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	r := &originRepo{t: t, root: root, origin: filepath.Join(root, "origin.git"), top: filepath.Join(root, "repo")}
	r.git(root, "init", "--quiet", "--bare", "--initial-branch=main", r.origin)
	r.git(root, "clone", "--quiet", r.origin, r.top)
	r.write(guard.File, originPolicy)
	r.write(modellabels.File, originModels)
	r.git(r.top, "add", ".")
	r.git(r.top, "commit", "--quiet", "-m", "inputs")
	r.git(r.top, "push", "--quiet", "origin", "HEAD:main")
	r.git(r.top, "fetch", "--quiet", "origin")
	return r
}

func (r *originRepo) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec // git, with the test's arguments
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=alice", "GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=alice", "GIT_COMMITTER_EMAIL=alice@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *originRepo) write(rel, body string) {
	r.t.Helper()
	p := filepath.Join(r.top, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// evil commits a run's own policy and model labels in the checkout, on
// no branch origin has, and returns its hash.
func (r *originRepo) evil() string {
	r.t.Helper()
	r.write(guard.File, "version: 1\n")
	r.write(modellabels.File, "version: 1\nlabels:\n  big: {harness: claude-code, model: example-evil-9}\n")
	r.git(r.top, "commit", "--quiet", "-am", "a run's own inputs")
	evil := r.git(r.top, "rev-parse", "HEAD")
	r.git(r.top, "reset", "--quiet", "--hard", "HEAD~1")
	return evil
}

// A run's base, its policy and its model labels come from one commit,
// the one origin's server names for its default branch, read by its
// hash, never by a local name of origin/main or origin/HEAD: each route
// a run before it could take with git commands a policy allows, to move
// or shadow those names or replace the commit's objects, changes none of
// them (ar-inxsd2uk, ar-h4nr66as).
func TestExecGitPinFromOrigin(t *testing.T) {
	t.Parallel()
	routes := []struct {
		name  string
		route func(r *originRepo, evil string)
	}{
		{"update-ref", func(r *originRepo, evil string) {
			r.git(r.top, "update-ref", "refs/remotes/origin/main", evil)
		}},
		{"a branch named origin/main", func(r *originRepo, evil string) {
			r.git(r.top, "branch", "origin/main", evil)
		}},
		{"a tag named origin/main", func(r *originRepo, evil string) {
			r.git(r.top, "tag", "origin/main", evil)
		}},
		{"origin/HEAD by symbolic-ref", func(r *originRepo, evil string) {
			r.git(r.top, "update-ref", "refs/remotes/origin/evil", evil)
			r.git(r.top, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/evil")
		}},
		{"origin/HEAD by remote set-head", func(r *originRepo, evil string) {
			r.git(r.top, "update-ref", "refs/remotes/origin/evil", evil)
			r.git(r.top, "remote", "set-head", "origin", "evil")
		}},
		{"fetch from .", func(r *originRepo, evil string) {
			r.git(r.top, "fetch", "--quiet", ".", evil+":refs/remotes/origin/main")
		}},
		{"git replace", func(r *originRepo, evil string) {
			r.git(r.top, "replace", r.git(r.origin, "rev-parse", "refs/heads/main"), evil)
		}},
	}
	for _, tc := range routes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newOriginRepo(t)
			want := r.git(r.origin, "rev-parse", "refs/heads/main")
			tc.route(r, r.evil())

			g := &ExecGit{Top: r.top, Remote: "origin", Base: "main"}
			ctx := t.Context()
			pin, err := g.Pin(ctx)
			if err != nil || pin != (Pin{Branch: "main", Commit: want}) {
				t.Fatalf("Pin = %+v, %v; want main at origin's %s", pin, err, want)
			}
			if b, present, err := g.ReadFile(ctx, pin.Commit, guard.File); err != nil || !present || string(b) != originPolicy {
				t.Errorf("policy = %q, %v, %v; want origin's", b, present, err)
			}
			if b, present, err := g.ReadFile(ctx, pin.Commit, modellabels.File); err != nil || !present || string(b) != originModels {
				t.Errorf("model labels = %q, %v, %v; want origin's", b, present, err)
			}
			wt := filepath.Join(r.top, ".aries-dispatch", "worktrees", "ar-1")
			if _, err := g.AddWorktree(ctx, wt, "feature/ar-1-x", pin); err != nil {
				t.Fatal(err)
			}
			if got := r.git(wt, "rev-parse", "HEAD"); got != want {
				t.Errorf("the run's worktree is at %s; want origin's %s", got, want)
			}
			if b, err := os.ReadFile(filepath.Join(wt, filepath.FromSlash(guard.File))); err != nil || string(b) != originPolicy { //nolint:gosec // the test's own file
				t.Errorf("the run's worktree holds the policy %q, %v; want origin's", b, err)
			}
		})
	}
}

// A commit origin has and the checkout lacks is fetched for the pin,
// with no ref written: the worktree starts from it all the same.
func TestExecGitPinFetches(t *testing.T) {
	t.Parallel()
	r := newOriginRepo(t)
	other := filepath.Join(r.root, "other")
	r.git(r.root, "clone", "--quiet", r.origin, other)
	if err := os.WriteFile(filepath.Join(other, "README.md"), []byte("newer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.git(other, "add", ".")
	r.git(other, "commit", "--quiet", "-m", "newer")
	r.git(other, "push", "--quiet", "origin", "HEAD:main")
	want := r.git(other, "rev-parse", "HEAD")
	refs := r.git(r.top, "for-each-ref")

	g := &ExecGit{Top: r.top, Remote: "origin", Base: "main"}
	pin := pinNow(t, g)
	if pin.Commit != want {
		t.Fatalf("Pin = %+v; want origin's newer %s", pin, want)
	}
	if after := r.git(r.top, "for-each-ref"); after != refs {
		t.Errorf("refs after Pin =\n%s\nwant unchanged\n%s", after, refs)
	}
	wt := filepath.Join(r.top, ".aries-dispatch", "worktrees", "ar-1")
	if _, err := g.AddWorktree(t.Context(), wt, "feature/ar-1-x", pin); err != nil {
		t.Fatal(err)
	}
	if got := r.git(wt, "rev-parse", "HEAD"); got != want {
		t.Errorf("the run's worktree is at %s; want %s", got, want)
	}
	// A name is not a pin.
	if _, err := g.AddWorktree(t.Context(), filepath.Join(r.top, ".aries-dispatch", "worktrees", "ar-2"), "feature/ar-2-x",
		Pin{Branch: "main", Commit: "origin/main"}); err == nil {
		t.Error("AddWorktree from a name, not a hash, made a worktree")
	}
	if _, _, err := g.ReadFile(t.Context(), "origin/main", guard.File); err == nil {
		t.Error("ReadFile of a name, not a hash, read")
	}
}

// A rework's worktree is the PR's branch as origin's server has it, not
// as a local refs/remotes/origin/BRANCH a run moved says.
func TestExecGitReworkFromOrigin(t *testing.T) {
	t.Parallel()
	r := newOriginRepo(t)
	const branch = "fix/ar-2-y"
	r.git(r.top, "switch", "--quiet", "-c", branch)
	r.write("fix.txt", "fix\n")
	r.git(r.top, "add", ".")
	r.git(r.top, "commit", "--quiet", "-m", "fix")
	r.git(r.top, "push", "--quiet", "origin", branch)
	prHead := r.git(r.top, "rev-parse", "HEAD")
	r.git(r.top, "switch", "--quiet", "main")
	r.git(r.top, "branch", "--quiet", "-D", branch)
	r.git(r.top, "update-ref", "refs/remotes/origin/"+branch, r.evil())

	g := &ExecGit{Top: r.top, Remote: "origin", Base: "main"}
	wt := filepath.Join(r.top, ".aries-dispatch", "worktrees", "ar-2")
	if _, err := g.ReworkWorktree(t.Context(), wt, branch); err != nil {
		t.Fatal(err)
	}
	if got := r.git(wt, "rev-parse", "HEAD"); got != prHead {
		t.Errorf("the rework's worktree is at %s; want origin's %s", got, prHead)
	}
}

// Where origin's server cannot be read, no pin is taken, and so no run
// starts: no local ref stands in. Each failure says why, as a session's
// start says it (gitx.Classify).
func TestExecGitPinFails(t *testing.T) {
	t.Parallel()
	r := newOriginRepo(t)
	g := &ExecGit{Top: r.top, Remote: "origin", Base: "main"}
	failure := func(err error) gitx.Failure {
		t.Helper()
		var oe *OriginError
		if !errors.As(err, &oe) {
			t.Fatalf("Pin's error %v is no *OriginError", err)
		}
		return oe.Failure
	}

	// A configuration that breaks the read starts no run, and says so.
	r.git(r.top, "config", "core.compression", "99")
	_, err := g.Pin(t.Context())
	if err == nil || !strings.Contains(err.Error(), "the checkout's git configuration broke the read of origin") || failure(err) != gitx.Broken {
		t.Errorf("Pin with core.compression 99 = %v; want the configuration named", err)
	}
	r.git(r.top, "config", "--unset", "core.compression")

	// An origin that answers with what cannot be used starts no run.
	r.git(r.origin, "symbolic-ref", "HEAD", "refs/heads/none")
	_, err = g.Pin(t.Context())
	if err == nil || !strings.Contains(err.Error(), "origin's answer could not be used") || failure(err) != gitx.Unusable {
		t.Errorf("Pin with origin's HEAD naming no branch = %v; want the answer named unusable", err)
	}
	r.git(r.origin, "symbolic-ref", "HEAD", "refs/heads/main")

	// An origin that cannot be reached starts no run.
	r.git(r.top, "remote", "set-url", "origin", "http://"+clienttest.DeadPort(t)+"/origin.git")
	_, err = g.Pin(t.Context())
	if err == nil || !strings.Contains(err.Error(), "origin could not be reached") || failure(err) != gitx.Unreached {
		t.Errorf("Pin with origin away = %v; want origin named unreachable", err)
	}
	// The cause still unwraps, though its words print quoted.
	var te *gitx.TransportError
	if !errors.As(err, &te) {
		t.Errorf("Pin's error %v does not unwrap to git's", err)
	}
}
