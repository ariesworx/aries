package dispatch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/merges"
)

// GH's Open lists the open PRs, maps each to its issue by its commits'
// trailer before its branch, leaves out forks, and reads required checks
// only for a PR an issue names that does not conflict.
func TestGHOpen(t *testing.T) {
	t.Parallel()
	list := `[
 {"number":7,"url":"https://example.com/pr/7","headRefName":"feature/ar-1-x","headRefOid":"aaa","mergeable":"CONFLICTING","labels":[],"commits":[{"messageHeadline":"x","messageBody":"why\n\nAries: ar-1"}],"isCrossRepository":false},
 {"number":8,"url":"https://example.com/pr/8","headRefName":"fix/ar-2-y","headRefOid":"bbb","mergeable":"MERGEABLE","labels":[{"name":"dispatch:rework"}],"commits":[{"messageHeadline":"y","messageBody":""}],"isCrossRepository":false},
 {"number":9,"url":"https://example.com/pr/9","headRefName":"feature/ar-3-z","headRefOid":"ccc","mergeable":"MERGEABLE","labels":[],"commits":[{"messageHeadline":"z","messageBody":"Aries: ar-4"}],"isCrossRepository":true},
 {"number":10,"url":"https://example.com/pr/10","headRefName":"main-copy","headRefOid":"ddd","mergeable":"UNKNOWN","labels":[],"commits":[],"isCrossRepository":false}
]`
	var asked []string
	run := func(_ context.Context, _, name string, args ...string) ([]byte, error) {
		asked = append(asked, name+" "+strings.Join(args, " "))
		switch {
		case args[0] == "pr" && args[1] == "list":
			return []byte(list), nil
		case args[0] == "pr" && args[1] == "checks" && args[2] == "8":
			return []byte(`[{"name":"test","bucket":"fail"},{"name":"lint","bucket":"pass"}]`), errors.New("exit status 1")
		}
		return nil, errors.New("unexpected")
	}
	prs, err := (&GH{Dir: t.TempDir(), Run: run}).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]OpenPR{}
	for _, pr := range prs {
		got[pr.Number] = pr
	}
	if _, ok := got[9]; ok || len(prs) != 3 {
		t.Errorf("prs = %+v; want 7, 8 and 10, without the fork", prs)
	}
	if pr := got[7]; pr.Issue != "ar-1" || pr.Mergeable != MergeConflicting || pr.Checks != "" || pr.Head != "aaa" {
		t.Errorf("PR 7 = %+v", pr)
	}
	if pr := got[8]; pr.Issue != "ar-2" || pr.Checks != ChecksFail || !slices.Contains(pr.Labels, ReworkLabel) {
		t.Errorf("PR 8 = %+v", pr)
	}
	if pr := got[10]; pr.Mergeable != MergeUnknown {
		t.Errorf("PR 10 = %+v", pr)
	}
	for _, a := range asked {
		if strings.Contains(a, "checks 7") {
			t.Errorf("read the checks of a conflicted PR: %s", a)
		}
		if strings.HasPrefix(a, "gh api") || strings.HasPrefix(a, "gh pr merge") {
			t.Errorf("gh was asked to %s", a)
		}
	}
}

func TestRequiredRollup(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		checks []merges.Check
		want   string
		down   bool
	}{
		{name: "none", want: ""},
		{name: "passed and skipped", checks: []merges.Check{{Bucket: "pass"}, {Bucket: "skipping"}}, want: ChecksPass},
		{name: "one pending", checks: []merges.Check{{Bucket: "pass"}, {Bucket: "pending"}}, want: ChecksPending},
		{name: "a failure beats pending", checks: []merges.Check{{Bucket: "pending"}, {Bucket: "fail"}}, want: ChecksFail},
		{name: "canceled in the queue", checks: []merges.Check{{Bucket: "cancel", Link: queuedJob}}, want: ChecksInfra},
		{name: "canceled after its steps began", checks: []merges.Check{{Bucket: "cancel", Link: startedJob}}, want: ChecksFail},
		{name: "canceled, another app's check", checks: []merges.Check{{Bucket: "cancel", Link: otherApp}}, want: ChecksFail},
		{name: "canceled, the forge down", checks: []merges.Check{{Bucket: "cancel", Link: downJob}}, down: true},
		{name: "infra and a failure", checks: []merges.Check{{Bucket: "cancel", Link: queuedJob}, {Bucket: "fail"}}, want: ChecksFail},
		{name: "infra and pending", checks: []merges.Check{{Bucket: "cancel", Link: queuedJob}, {Bucket: "pending"}}, want: ChecksPending},
	}
	for _, tc := range tests {
		got, err := requiredRollup(tc.checks, fakeJobs)
		if forge.IsUnavailable(err) != tc.down || got != tc.want {
			t.Errorf("%s: requiredRollup = %q, %v; want %q (unavailable %v)", tc.name, got, err, tc.want, tc.down)
		}
	}
}

// GH reads a canceled required check's job with gh run view, once, and
// counts it infra when the job ran no step; a forge down for that read
// fails the list.
func TestGHCanceledJob(t *testing.T) {
	t.Parallel()
	list := `[{"number":8,"url":"https://example.com/pr/8","headRefName":"fix/ar-2-y","headRefOid":"bbb","mergeable":"MERGEABLE","labels":[],"commits":[],"isCrossRepository":false}]`
	for _, tc := range []struct {
		name, jobs string
		down       bool
		want       string
	}{
		{name: "queued", jobs: `{"jobs":[{"databaseId":7,"steps":[]}]}`, want: ChecksInfra},
		{name: "started", jobs: `{"jobs":[{"databaseId":7,"steps":[{"status":"completed","conclusion":"success"}]}]}`, want: ChecksFail},
		{name: "down", down: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var views []string
			run := func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
				switch {
				case args[0] == "pr" && args[1] == "list":
					return []byte(list), nil
				case args[0] == "pr" && args[1] == "checks":
					return []byte(`[{"name":"test","bucket":"cancel","link":"https://example.com/o/r/actions/runs/5/job/7"}]`), errors.New("exit status 1")
				case args[0] == "run" && args[1] == "view":
					views = append(views, strings.Join(args, " "))
					if tc.down {
						return nil, &forge.ExitError{Err: errors.New("exit status 1"), Stderr: "HTTP 502: Bad Gateway"}
					}
					return []byte(tc.jobs), nil
				}
				return nil, errors.New("unexpected")
			}
			noWait := forge.Policy{Attempts: 1}
			prs, err := (&GH{Dir: t.TempDir(), Run: run, Policy: noWait}).Open(t.Context())
			if tc.down {
				if !forge.IsUnavailable(err) {
					t.Errorf("Open = %v, want unavailable", err)
				}
				return
			}
			if err != nil || len(prs) != 1 || prs[0].Checks != tc.want {
				t.Errorf("Open = %+v, %v; want checks %q", prs, err, tc.want)
			}
			if len(views) != 1 || views[0] != "run view --job 7 --json jobs" {
				t.Errorf("gh was asked %q, want one run view --job 7 --json jobs", views)
			}
		})
	}
}

// A rework resumes the run's own session rather than naming a new one.
func TestClaudeArgvResume(t *testing.T) {
	t.Parallel()
	c := &Claude{Aries: "aries"}
	sp := Spec{Session: "0f6e5c1a-0000-4000-8000-000000000001", Model: "claude-opus-5-5", Dir: "/repo/wt", Capacity: 4, Lease: 10 * time.Minute, Resume: true}
	line := strings.Join(c.Argv(sp), " ")
	if !strings.Contains(line, "claude -p --resume "+sp.Session) || strings.Contains(line, "--session-id") {
		t.Errorf("argv = %s", line)
	}
}

// Comment posts the body on stdin, from the dispatcher's own session.
func TestExecComment(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is started as a program by its path")
	}
	env, record := standin(t)
	e := &Exec{Aries: testBinary(t), Dir: t.TempDir(), Environ: env, Session: "dispatch-1"}
	if err := e.Comment(t.Context(), "ar-1", "rework: pr=7\n\nwhy"); err != nil {
		t.Fatal(err)
	}
	got := records(t, record)
	if len(got) != 1 || !slices.Equal(got[0].Args, []string{"comment", "ar-1", "-"}) || got[0].Session != "dispatch-1" || got[0].Stdin != "rework: pr=7\n\nwhy" {
		t.Errorf("aries was started as %+v", got)
	}
}

// ReworkWorktree makes a worktree on a PR's branch as the remote has it,
// not on the default branch; a clean one already there is brought up to
// the remote's branch, and one with work of its own is kept aside.
func TestExecGitReworkWorktree(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	origin, top, other := filepath.Join(root, "origin.git"), filepath.Join(root, "repo"), filepath.Join(root, "other")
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
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(root, "init", "--quiet", "--bare", "--initial-branch=main", origin)
	gitIn(root, "clone", "--quiet", origin, top)
	write(top, "README.md", "one\n")
	gitIn(top, "add", ".")
	gitIn(top, "commit", "--quiet", "-m", "first")
	gitIn(top, "push", "--quiet", "origin", "HEAD:main")
	// Someone else's PR branch, pushed from another clone.
	const branch = "fix/ar-2-y"
	gitIn(root, "clone", "--quiet", origin, other)
	gitIn(other, "switch", "--quiet", "-c", branch)
	write(other, "fix.txt", "fix\n")
	gitIn(other, "add", ".")
	gitIn(other, "commit", "--quiet", "-m", "fix")
	gitIn(other, "push", "--quiet", "origin", branch)
	prHead := gitIn(other, "rev-parse", "HEAD")

	g := &ExecGit{Top: top, Remote: "origin", Base: "main"}
	ctx := t.Context()
	wt := filepath.Join(top, ".aries-dispatch", "worktrees", "ar-2")
	if found, err := g.ReworkWorktree(ctx, wt, branch); err != nil || found != "" {
		t.Fatalf("ReworkWorktree = %q, %v", found, err)
	}
	if got := gitIn(wt, "rev-parse", "HEAD"); got != prHead {
		t.Errorf("the worktree is at %s; want the PR's head %s", got, prHead)
	}
	if got := gitIn(wt, "rev-parse", "--abbrev-ref", "HEAD"); got != branch {
		t.Errorf("the worktree is on %s", got)
	}
	if st := gitIn(top, "status", "--porcelain"); st != "" {
		t.Errorf("the checkout shows the worktrees' directory: %q", st)
	}

	// The PR moves on: a clean worktree there follows it.
	write(other, "fix.txt", "fix 2\n")
	gitIn(other, "commit", "--quiet", "-am", "fix 2")
	gitIn(other, "push", "--quiet", "origin", branch)
	if found, err := g.ReworkWorktree(ctx, wt, branch); err != nil || found != "" {
		t.Fatalf("again = %q, %v", found, err)
	}
	if got, want := gitIn(wt, "rev-parse", "HEAD"), gitIn(other, "rev-parse", "HEAD"); got != want {
		t.Errorf("the worktree stayed at %s; want %s", got, want)
	}

	// Work of its own there is kept aside, not reset.
	write(wt, "wip.txt", "mine\n")
	found, err := g.ReworkWorktree(ctx, wt, branch)
	if err != nil || !strings.Contains(found, "kept, not reset") {
		t.Fatalf("with work of its own = %q, %v", found, err)
	}
	if got, want := gitIn(wt, "rev-parse", "HEAD"), gitIn(other, "rev-parse", "HEAD"); got != want {
		t.Errorf("the new worktree is at %s; want %s", got, want)
	}

	if _, err := g.ReworkWorktree(ctx, filepath.Join(top, ".aries-dispatch", "worktrees", "ar-9"), "fix/ar-9-gone"); err == nil {
		t.Error("a branch the remote lacks gave a worktree")
	}
}

// GH's calls go through the forge's policy: an outage is retried and
// then *forge.Unavailable, from Open even when only the checks fail to
// read, and from PR; a branch with no PR is an answer, nil.
func TestGHForgeOutage(t *testing.T) {
	t.Parallel()
	noWait := forge.Policy{Attempts: 2, Sleep: func(context.Context, time.Duration) error { return nil }}
	list := `[{"number":8,"url":"https://example.com/pr/8","headRefName":"fix/ar-2-y","headRefOid":"bbb","mergeable":"MERGEABLE","labels":[],"commits":[],"isCrossRepository":false}]`
	calls := 0
	run := func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
		calls++
		switch {
		case args[1] == "list":
			return []byte(list), nil
		case args[1] == "view" && args[2] == "none":
			return nil, &forge.ExitError{Err: errors.New("exit status 1"), Stderr: `no pull requests found for branch "none"`}
		}
		return nil, &forge.ExitError{Err: errors.New("exit status 1"), Stderr: "HTTP 503: Service Unavailable"}
	}
	g := &GH{Dir: t.TempDir(), Run: run, Policy: noWait}
	if _, err := g.Open(t.Context()); !forge.IsUnavailable(err) {
		t.Errorf("Open = %v, want unavailable", err)
	}
	calls = 0
	if _, err := g.PR(t.Context(), "fix/ar-2-y"); !forge.IsUnavailable(err) || calls != 2 {
		t.Errorf("PR = %v after %d calls, want unavailable after 2", err, calls)
	}
	if pr, err := g.PR(t.Context(), "none"); pr != nil || err != nil {
		t.Errorf("PR of a branch with none = %v, %v", pr, err)
	}
}
