package dispatch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/forge"
)

// changesFake is the forge as ForgeOf reads it: its open changes, each
// one's required checks by number (or an error), and a branch's change.
type changesFake struct {
	open     []forge.Change
	required map[int][]forge.Check
	errs     map[int]error
	branch   map[string]*forge.Change
	down     bool
	asked    []string
}

func (f *changesFake) outage(op string) error {
	return &forge.Unavailable{Op: op, Err: errors.New("HTTP 503: Service Unavailable")}
}

func (f *changesFake) Open(context.Context) ([]forge.Change, error) {
	f.asked = append(f.asked, "open")
	if f.down {
		return nil, f.outage("gh pr list")
	}
	return f.open, nil
}

func (f *changesFake) Required(_ context.Context, n int) ([]forge.Check, error) {
	f.asked = append(f.asked, "required "+strconv.Itoa(n))
	if f.down {
		return nil, f.outage("gh pr checks")
	}
	return f.required[n], f.errs[n]
}

func (f *changesFake) Change(_ context.Context, branch string) (*forge.Change, error) {
	f.asked = append(f.asked, "change "+branch)
	if f.down {
		return nil, f.outage("gh pr view")
	}
	return f.branch[branch], nil
}

// ForgeOf's Open lists the open PRs, maps each to its issue by its
// commits' trailer before its branch, leaves out forks, and reads
// required checks only for a PR an issue names that does not conflict.
func TestForgeOfOpen(t *testing.T) {
	t.Parallel()
	f := &changesFake{
		open: []forge.Change{
			{Number: 7, URL: "https://example.com/pr/7", Branch: "feature/ar-1-x", Head: "aaa", Mergeable: forge.MergeConflicting,
				Messages: []string{"x\n\nwhy\n\nAries: ar-1"}},
			{Number: 8, URL: "https://example.com/pr/8", Branch: "fix/ar-2-y", Head: "bbb", Mergeable: forge.MergeClean,
				Labels: []string{"dispatch:rework"}, Messages: []string{"y\n\n"}},
			{Number: 9, URL: "https://example.com/pr/9", Branch: "feature/ar-3-z", Head: "ccc", Mergeable: forge.MergeClean,
				Fork: true, Messages: []string{"z\n\nAries: ar-4"}},
			{Number: 10, URL: "https://example.com/pr/10", Branch: "main-copy", Head: "ddd", Mergeable: forge.MergeUnknown},
			{Number: 11, URL: "https://example.com/pr/11", Branch: "fix/ar-5-w", Head: "eee", Mergeable: forge.MergeClean},
			{Number: 12, URL: "https://example.com/pr/12", Branch: "wip", Head: "fff", Mergeable: forge.MergeClean},
		},
		required: map[int][]forge.Check{8: {{Name: "test", Conclusion: forge.Fail}, {Name: "lint", Conclusion: forge.Pass}}},
		errs:     map[int]error{11: errors.New("gh pr checks: printed what is not its JSON")},
	}
	prs, err := ForgeOf{F: f}.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]OpenPR{}
	for _, pr := range prs {
		got[pr.Number] = pr
	}
	if _, ok := got[9]; ok || len(prs) != 5 {
		t.Errorf("prs = %+v; want 7, 8, 10, 11 and 12, without the fork", prs)
	}
	if pr := got[12]; pr.Issue != "" || pr.Checks != "" {
		t.Errorf("PR 12, which no issue names = %+v", pr)
	}
	if pr := got[11]; pr.Issue != "ar-5" || pr.Checks != "" {
		t.Errorf("PR 11, whose checks could not be read = %+v; want none, for the next sweep", pr)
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
	// main-copy reads as an issue's branch (gitx.IDFromBranch), so 10's
	// checks are read too; a conflicted PR's, a fork's and wip's, which
	// no issue names, are not.
	if want := []string{"open", "required 8", "required 10", "required 11"}; !slices.Equal(f.asked, want) {
		t.Errorf("asked the forge %q; want %q: no checks of a conflicted PR, a fork or one no issue names", f.asked, want)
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

// ForgeOf passes an unreachable forge on as *forge.Unavailable: from
// Open when the list or one PR's required checks could not be read, and
// from PR. A branch with no change is no PR and no error, and a
// branch's change becomes a PR with its checks summed up.
func TestForgeOfOutage(t *testing.T) {
	t.Parallel()
	open := []forge.Change{{Number: 8, URL: "https://example.com/pr/8", Branch: "fix/ar-2-y", Head: "bbb", Mergeable: forge.MergeClean}}
	f := &changesFake{open: open, errs: map[int]error{8: &forge.Unavailable{Op: "gh run view", Err: errors.New("HTTP 502")}}}
	if _, err := (ForgeOf{F: f}).Open(t.Context()); !forge.IsUnavailable(err) {
		t.Errorf("Open with the checks' read down = %v, want unavailable", err)
	}
	down := ForgeOf{F: &changesFake{down: true}}
	if _, err := down.Open(t.Context()); !forge.IsUnavailable(err) {
		t.Errorf("Open = %v, want unavailable", err)
	}
	if _, err := down.PR(t.Context(), "fix/ar-2-y"); !forge.IsUnavailable(err) {
		t.Errorf("PR = %v, want unavailable", err)
	}
	if pr, err := (ForgeOf{F: &changesFake{}}).PR(t.Context(), "none"); pr != nil || err != nil {
		t.Errorf("PR of a branch with none = %v, %v", pr, err)
	}
	// A branch's change: its state, head and checks summed up.
	f = &changesFake{branch: map[string]*forge.Change{"fix/ar-2-y": {Number: 7, URL: "https://example.com/pr/7", State: forge.Merged,
		Head: "abc", Checks: []forge.Check{{Name: "test", Conclusion: forge.Infra}}}}}
	pr, err := ForgeOf{F: f}.PR(t.Context(), "fix/ar-2-y")
	want := &PR{Number: 7, URL: "https://example.com/pr/7", State: forge.Merged, Checks: ChecksInfra, Head: "abc"}
	if err != nil || !reflect.DeepEqual(pr, want) {
		t.Errorf("PR = %+v, %v; want %+v", pr, err, want)
	}
}
