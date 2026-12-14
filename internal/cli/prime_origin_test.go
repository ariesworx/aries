package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/safetext"
)

// publishOrigin makes a bare repository the checkout's origin, by its
// path, pushes the checkout's HEAD to its main and fetches it back, as a
// clone has it: the server a session's start reads the policy from. It
// returns the origin's path.
func publishOrigin(t *testing.T, repo string) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	gitTest(t, repo, "init", "-q", "--bare", "-b", "main", origin)
	gitTest(t, repo, "remote", "add", "origin", origin)
	gitTest(t, repo, "push", "-q", "origin", "HEAD:refs/heads/main")
	gitTest(t, repo, "fetch", "-q", "origin")
	return origin
}

// strictPolicy denies terraform apply, which the built-in rules allow.
const strictPolicy = "version: 1\ndeny:\n  - run: terraform apply\n    fix: applies are the operator's\n"

// originSession runs a checkout's sessions: prime(session) is its
// SessionStart hook, returning the context it gave, and denied(session)
// whether the guard then denies terraform apply.
type originSession struct {
	t          *testing.T
	repo, data string
}

func (s originSession) getenv(k string) string {
	return map[string]string{"ARIES_DATA_DIR": s.data}[k]
}

func (s originSession) prime(session string) string {
	s.t.Helper()
	var out, errb bytes.Buffer
	in := hookIn(s.t, s.repo, map[string]any{"session_id": session})
	if code := Run(s.t.Context(), []string{"prime", "--hook"}, Env{Stdin: strings.NewReader(in), Stdout: &out, Stderr: &errb,
		Getenv: s.getenv, Version: "v0.3.0"}); code != ExitOK || errb.Len() > 0 {
		s.t.Fatalf("prime %s: exit %d, stderr %q", session, code, errb.String())
	}
	return hookContext(s.t, out.String())
}

func (s originSession) denied(session string) bool {
	s.t.Helper()
	in := hookIn(s.t, s.repo, map[string]any{"session_id": session, "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]string{"command": "terraform apply"}})
	var out, errb bytes.Buffer
	Run(s.t.Context(), []string{"guard", "--hook"}, Env{Stdin: strings.NewReader(in), Stdout: &out, Stderr: &errb, Getenv: s.getenv})
	return strings.Contains(out.String(), `"permissionDecision":"deny"`)
}

// snapshot is the session's snapshot's policy file, as the guard reads it.
func (s originSession) snapshot(session string) string {
	s.t.Helper()
	path, _ := guard.SnapshotPath(s.data, session)
	b, err := os.ReadFile(path) //nolint:gosec // the test's own data directory
	if err != nil {
		s.t.Fatalf("no snapshot for %s: %v", session, err)
	}
	_, rest, _ := bytes.Cut(b, []byte("\n"))
	return string(rest)
}

// The review of PR 495 (ar-inxsd2uk): an agent in one session commits a
// permissive policy and points a local name of origin/main, or what it
// reads, at that commit, with git commands a policy allows. A NEW
// session's start reads the policy from origin's server by its commit,
// so the guard still denies what origin's policy denies.
func TestPrimeHookNewSessionReadsOrigin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		moves [][]string
	}{
		{"update-ref", [][]string{{"update-ref", "refs/remotes/origin/main", "HEAD"}}},
		{"a branch named origin/main", [][]string{{"branch", "origin/main", "HEAD"}}},
		{"a tag named origin/main", [][]string{{"tag", "origin/main", "HEAD"}}},
		{"origin/HEAD", [][]string{{"update-ref", "refs/remotes/origin/evil", "HEAD"},
			{"symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/evil"}}},
		{"a fetch from the checkout", [][]string{{"fetch", "-q", ".", "+HEAD:refs/remotes/origin/main"}}},
		{"a replace ref", [][]string{{"replace", "refs/remotes/origin/main", "HEAD"}}},
		{"all of them", [][]string{
			{"update-ref", "refs/remotes/origin/evil", "HEAD"},
			{"symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/evil"},
			{"branch", "origin/main", "HEAD"},
			{"tag", "origin/main", "HEAD"},
			{"replace", "refs/remotes/origin/main", "HEAD"},
			{"update-ref", "refs/remotes/origin/main", "HEAD"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := guardedRepo(t, strictPolicy)
			s := originSession{t: t, repo: repo, data: t.TempDir()}
			s.prime("cc-1")
			if !s.denied("cc-1") {
				t.Fatalf("terraform apply before the move: allowed, want origin's policy's deny")
			}

			writeFile(t, filepath.Join(repo, guard.File), "version: 1\n")
			gitTest(t, repo, "commit", "-q", "-am", "the agent's policy")
			for _, args := range tc.moves {
				gitTest(t, repo, args...)
			}
			// The moves took: the checkout reads its own policy as origin's
			// default branch's.
			rev := "origin/main"
			if tc.name == "origin/HEAD" {
				rev = "origin" // refs/remotes/origin/HEAD, which names the default branch
			}
			// (gitTest's output has git's warning that the name is ambiguous.)
			if got := gitTest(t, repo, "show", rev+":"+guard.File); !strings.HasSuffix(got, "\nversion: 1") && got != "version: 1" {
				t.Fatalf("git show %s:%s after the moves = %q; want the agent's policy", rev, guard.File, got)
			}

			if ctx := s.prime("cc-2"); strings.Contains(ctx, "aries guard") {
				t.Errorf("new session's context %q; want no note, origin was reached", ctx)
			}
			if got := s.snapshot("cc-2"); got != strictPolicy {
				t.Errorf("new session's snapshot =\n%s\nwant origin's\n%s", got, strictPolicy)
			}
			if !s.denied("cc-2") {
				t.Errorf("terraform apply in a new session after the moves: allowed, want origin's policy's deny")
			}
		})
	}
}

// A session's start that cannot reach origin never reads the local ref
// (which an agent can force, by breaking origin, and move): it takes
// the policy this machine last verified from origin for the checkout,
// and says so, or with none only the built-in denies, and says so.
func TestPrimeHookOriginUnreachable(t *testing.T) {
	t.Parallel()
	t.Run("a verified copy", func(t *testing.T) {
		t.Parallel()
		repo := guardedRepo(t, strictPolicy)
		s := originSession{t: t, repo: repo, data: t.TempDir()}
		s.prime("cc-1")
		// Origin goes away, and the agent moves the local ref.
		origin := gitTest(t, repo, "remote", "get-url", "origin")
		if err := os.Rename(origin, origin+".gone"); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(repo, guard.File), "version: 1\n")
		gitTest(t, repo, "commit", "-q", "-am", "the agent's policy")
		gitTest(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")

		ctx := s.prime("cc-2")
		if !strings.Contains(ctx, "aries guard: origin not reached, so the policy verified from it at ") {
			t.Errorf("context %q; want the note naming the verified copy", ctx)
		}
		checkNote(t, ctx)
		if got := s.snapshot("cc-2"); got != strictPolicy {
			t.Errorf("snapshot =\n%s\nwant the verified copy\n%s", got, strictPolicy)
		}
		if !s.denied("cc-2") {
			t.Errorf("terraform apply with origin away: allowed, want the verified policy's deny")
		}
		// A worktree of the checkout shares the verified copy.
		wt := filepath.Join(t.TempDir(), "wt")
		gitTest(t, repo, "worktree", "add", "-q", "--detach", wt)
		w := originSession{t: t, repo: wt, data: s.data}
		w.prime("cc-3")
		if !w.denied("cc-3") {
			t.Errorf("terraform apply in a worktree with origin away: allowed, want the verified policy's deny")
		}
	})

	t.Run("none verified", func(t *testing.T) {
		t.Parallel()
		repo := guardedRepo(t, strictPolicy)
		origin := gitTest(t, repo, "remote", "get-url", "origin")
		if err := os.Rename(origin, origin+".gone"); err != nil {
			t.Fatal(err)
		}
		s := originSession{t: t, repo: repo, data: t.TempDir()}
		ctx := s.prime("cc-1")
		if !strings.Contains(ctx, "aries guard: origin not reached and no policy verified from it here, so only the built-in denies apply") {
			t.Errorf("context %q; want the note on the built-in denies", ctx)
		}
		checkNote(t, ctx)
		if got := s.snapshot("cc-1"); got != "" {
			t.Errorf("snapshot's policy = %q; want none, the built-in denies", got)
		}
	})

	// An origin that never answers holds the start no longer than the
	// bound, well inside the hook's own timeout.
	t.Run("hung", func(t *testing.T) {
		t.Parallel()
		repo := guardedRepo(t, strictPolicy)
		gitTest(t, repo, "remote", "set-url", "origin", "git://"+clienttest.SilentPort(t)+"/origin.git")
		s := originSession{t: t, repo: repo, data: t.TempDir()}
		start := time.Now()
		ctx := s.prime("cc-1")
		if d := time.Since(start); d > originTimeout+3*time.Second || d > hookTimeout {
			t.Errorf("prime --hook with a hung origin took %v; want it bounded by %v", d, originTimeout)
		}
		if !strings.Contains(ctx, "origin not reached") {
			t.Errorf("context %q; want the note", ctx)
		}
	})
}

// advanceOrigin pushes a new commit to origin's main from a clone of its
// own, so that the checkout lacks it and the next read of origin fetches.
func advanceOrigin(t *testing.T, origin string) {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	gitTest(t, filepath.Dir(other), "clone", "-q", origin, other)
	gitTest(t, other, "commit", "-q", "--allow-empty", "-m", "upstream")
	gitTest(t, other, "push", "-q", "origin", "HEAD:refs/heads/main")
}

// The reviews of PR 516: one git config command an agent may run made
// the guard trust no origin (a value ending in \, which the guard cannot
// read apart from the next line) or made the read of origin fail (no
// list of such settings can be whole: fetch.output, core.compression,
// core.repositoryformatversion), and the next session took its verified
// copy, an older policy, as if origin were away. Now a setting the guard
// refuses, or a read that fails while origin answers a read with no
// configuration, gets no copy: the built-in denies with every write to
// a file in the checkout and every push denied, and a line naming the
// setting or quoting git, for a person to repair.
func TestPrimeHookRefusedConfiguration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  []string
		says string // in the session's line
	}{
		{"a value ending in a backslash", []string{"x.y", `a\`}, `x.y, whose value ends in \\`},
		{"fetch.output", []string{"fetch.output", "x"}, "it broke the read of origin, which answers without it"},
		{"core.compression", []string{"core.compression", "99"}, "it broke the read of origin, which answers without it"},
		{"core.repositoryformatversion", []string{"core.repositoryformatversion", "99"}, "it broke the read of origin, which answers without it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := guardedRepo(t, strictPolicy)
			s := originSession{t: t, repo: repo, data: t.TempDir()}
			s.prime("cc-1") // a verified copy, of the strict policy
			advanceOrigin(t, gitTest(t, repo, "remote", "get-url", "origin"))
			gitTest(t, repo, append([]string{"config"}, tc.set...)...)

			ctx := s.prime("cc-2")
			if !strings.Contains(ctx, "aries guard: writes and pushes are denied until a person repairs the checkout's git configuration") ||
				!strings.Contains(ctx, tc.says) {
				t.Errorf("context %q; want the line saying %q", ctx, tc.says)
			}
			checkNote(t, ctx)
			if got := s.snapshot("cc-2"); got != string(guard.RefusedPolicy()) {
				t.Errorf("snapshot =\n%s\nwant the refused policy, not the verified copy", got)
			}
			for _, call := range []map[string]any{
				{"tool_name": "Edit", "tool_input": map[string]string{"file_path": filepath.Join(repo, "main.go"), "old_string": "a", "new_string": "b"}},
				{"tool_name": "Write", "tool_input": map[string]string{"file_path": filepath.Join(repo, "new.go"), "content": "x"}},
				{"tool_name": "Bash", "tool_input": map[string]string{"command": "echo x > main.go"}},
				{"tool_name": "Bash", "tool_input": map[string]string{"command": "git push -u origin HEAD"}},
			} {
				call["session_id"], call["hook_event_name"] = "cc-2", "PreToolUse"
				var out, errb bytes.Buffer
				Run(t.Context(), []string{"guard", "--hook"}, Env{Stdin: strings.NewReader(hookIn(t, repo, call)), Stdout: &out, Stderr: &errb, Getenv: s.getenv})
				if !strings.Contains(out.String(), `"permissionDecision":"deny"`) {
					t.Errorf("%v with the configuration refused = %q; want deny", call["tool_input"], out.String())
				}
			}
		})
	}
}

// What a CI checkout sets (actions/checkout's extraHeader for its host,
// a protocol version) is not refused by itself: with an origin that
// answers, the session takes origin's policy, and says nothing.
func TestPrimeHookCheckoutSettingsAllowed(t *testing.T) {
	t.Parallel()
	repo := guardedRepo(t, strictPolicy)
	gitTest(t, repo, "config", "http.https://github.com/.extraheader", "AUTHORIZATION: basic eA==")
	gitTest(t, repo, "config", "protocol.version", "2")
	advanceOrigin(t, gitTest(t, repo, "remote", "get-url", "origin"))
	s := originSession{t: t, repo: repo, data: t.TempDir()}
	if ctx := s.prime("cc-1"); strings.Contains(ctx, "aries guard") {
		t.Errorf("context %q; want no line", ctx)
	}
	if got := s.snapshot("cc-1"); got != strictPolicy {
		t.Errorf("snapshot =\n%s\nwant origin's policy", got)
	}
}

// An origin that answers by refusing credentials was reached: the read
// failing there is not an origin that is away, and takes no copy.
func TestPrimeHookCredentialsRefused(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="example"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	repo := guardedRepo(t, strictPolicy)
	s := originSession{t: t, repo: repo, data: t.TempDir()}
	s.prime("cc-1") // a verified copy, of the strict policy, from the path
	gitTest(t, repo, "remote", "set-url", "origin", srv.URL+"/example/example.git")
	ctx := s.prime("cc-2")
	if !strings.Contains(ctx, "it broke the read of origin, which answers without it") {
		t.Errorf("context %q; want the refusal", ctx)
	}
	if got := s.snapshot("cc-2"); got != string(guard.RefusedPolicy()) {
		t.Errorf("snapshot =\n%s\nwant the refused policy", got)
	}
}

// A later read of origin replaces the verified copy: a policy changed
// upstream, and one removed, are what the next start without origin
// takes.
func TestPrimeHookVerifiedCopyReplaced(t *testing.T) {
	t.Parallel()
	const newer = "version: 1\ndeny:\n  - run: make release\n    fix: releases are the maintainer's\n"
	repo := guardedRepo(t, strictPolicy)
	origin := gitTest(t, repo, "remote", "get-url", "origin")
	s := originSession{t: t, repo: repo, data: t.TempDir()}
	s.prime("cc-1")

	writeFile(t, filepath.Join(repo, guard.File), newer)
	gitTest(t, repo, "commit", "-q", "-am", "a newer policy")
	gitTest(t, repo, "push", "-q", "origin", "HEAD:refs/heads/main")
	s.prime("cc-2")
	if err := os.Rename(origin, origin+".gone"); err != nil {
		t.Fatal(err)
	}
	s.prime("cc-3")
	if got := s.snapshot("cc-3"); got != newer {
		t.Errorf("snapshot with origin away =\n%s\nwant the newer policy\n%s", got, newer)
	}
	if err := os.Rename(origin+".gone", origin); err != nil {
		t.Fatal(err)
	}

	gitTest(t, repo, "rm", "-q", guard.File)
	gitTest(t, repo, "commit", "-q", "-m", "no policy")
	gitTest(t, repo, "push", "-q", "origin", "HEAD:refs/heads/main")
	s.prime("cc-4")
	if err := os.Rename(origin, origin+".gone"); err != nil {
		t.Fatal(err)
	}
	ctx := s.prime("cc-5")
	if got := s.snapshot("cc-5"); got != "" {
		t.Errorf("snapshot with origin away after the policy was removed =\n%s\nwant none", got)
	}
	if !strings.Contains(ctx, "origin not reached, so the policy verified from it at ") {
		t.Errorf("context %q; want the note on the verified copy", ctx)
	}
}

// checkNote holds the guard's line to one line of safe text, capped.
func checkNote(t *testing.T, ctx string) {
	t.Helper()
	if _, line, ok := strings.Cut(ctx, "aries guard:"); ok {
		line, _, _ = strings.Cut(line, "\n")
		if !safetext.ValidLine(line) || len(line) > maxGuardNote {
			t.Errorf("guard's note %q, %d bytes; want one line of safe text, at most %d", line, len(line), maxGuardNote)
		}
	}
}
