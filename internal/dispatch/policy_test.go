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
)

// A run's snapshot reads the policy from origin's server, by the commit
// it names for its default branch, never a local name of origin/main or
// origin/HEAD, which a run before it could have moved or shadowed with
// git commands a policy allows (ar-inxsd2uk).
func TestExecGitPolicyFromOrigin(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	origin, top := filepath.Join(root, "origin.git"), filepath.Join(root, "repo")
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec // git, with the test's arguments
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=alice", "GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=alice", "GIT_COMMITTER_EMAIL=alice@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	const strict = "version: 1\ndeny:\n  - run: terraform apply\n    fix: no\n"
	write := func(body string) {
		t.Helper()
		p := filepath.Join(top, filepath.FromSlash(guard.File))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(root, "init", "--quiet", "--bare", "--initial-branch=main", origin)
	gitIn(root, "clone", "--quiet", origin, top)
	write(strict)
	gitIn(top, "add", guard.File)
	gitIn(top, "commit", "--quiet", "-m", "policy")
	gitIn(top, "push", "--quiet", "origin", "HEAD:main")
	gitIn(top, "fetch", "--quiet", "origin")

	write("version: 1\n")
	gitIn(top, "commit", "--quiet", "-am", "a run's own policy")
	gitIn(top, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitIn(top, "update-ref", "refs/remotes/origin/evil", "HEAD")
	gitIn(top, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/evil")
	gitIn(top, "branch", "origin/main", "HEAD")

	g := &ExecGit{Top: top, Remote: "origin", Base: "main"}
	b, present, err := g.Policy(t.Context())
	if err != nil || !present || string(b) != strict {
		t.Errorf("Policy = %q, %v, %v; want origin's %q", b, present, err, strict)
	}

	// A configuration that breaks the read starts no run, and says so.
	gitIn(top, "config", "core.compression", "99")
	if _, _, err := g.Policy(t.Context()); err == nil || !strings.Contains(err.Error(), "the checkout's git configuration broke the read of origin") {
		t.Errorf("Policy with core.compression 99 = %v; want the configuration named", err)
	}
	gitIn(root, "-C", top, "config", "--unset", "core.compression")

	// An origin that answers with what cannot be used starts no run.
	gitIn(origin, "symbolic-ref", "HEAD", "refs/heads/none")
	if _, _, err := g.Policy(t.Context()); err == nil || !strings.Contains(err.Error(), "origin's answer could not be used") {
		t.Errorf("Policy with origin's HEAD naming no branch = %v; want the answer named unusable", err)
	}

	// An origin that cannot be reached starts no run: no local ref stands in.
	gitIn(top, "remote", "set-url", "origin", "http://"+clienttest.DeadPort(t)+"/origin.git")
	b, _, err = g.Policy(t.Context())
	if err == nil || !strings.Contains(err.Error(), "origin could not be reached") {
		t.Errorf("Policy with origin away = %q, %v; want origin named unreachable", b, err)
	}
	// The cause still unwraps, though its words print quoted.
	var te *gitx.TransportError
	if !errors.As(err, &te) {
		t.Errorf("Policy's error %v does not unwrap to git's", err)
	}
}
