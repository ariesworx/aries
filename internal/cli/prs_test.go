package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/dispatch"
	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/merges"
	"github.com/ariesworx/aries/internal/proto"
)

func TestPrsUsage(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"prs"}, "prs needs merges"},
		{[]string{"prs", "queue"}, `unknown prs action "queue"`},
		{[]string{"prs", "merges", "x12"}, `"x12" is not a pull request's number`},
		{[]string{"prs", "merges", "--queue"}, "flag provided but not defined: -queue"},
	} {
		code, _, stderr := runCLI(t, append([]string{"-C", empty}, tc.args...)...)
		if code != ExitUsage || !strings.Contains(stderr, tc.want) {
			t.Errorf("aries %s: exit %d, %q; want a usage error with %q", strings.Join(tc.args, " "), code, stderr, tc.want)
		}
	}
	if !strings.Contains(helpText(t, "prs"), "usage: aries "+prsUsage) {
		t.Errorf("help prs does not give its usage")
	}
}

type fakeForge struct {
	open []forge.Change
	err  error
	// down, when set, is what Required returns for every pull request.
	down error
}

func (f *fakeForge) Open(context.Context) ([]forge.Change, error) { return f.open, f.err }
func (f *fakeForge) Required(_ context.Context, n int) ([]merges.Check, error) {
	if f.down != nil {
		return nil, f.down
	}
	if n == 3 {
		return nil, errors.New("gh pr checks: HTTP 502")
	}
	return []merges.Check{{Name: "test", Required: true, Conclusion: forge.Pass}}, nil
}
func (f *fakeForge) Files(context.Context, int) ([]merges.Change, error) { return nil, nil }

type fakeMergeStore struct{}

func (fakeMergeStore) Show(_ context.Context, id string) (proto.ShowResult, error) {
	return proto.ShowResult{}, errors.New("no issue " + id)
}
func (fakeMergeStore) Comments(context.Context, string) ([]proto.Comment, error) { return nil, nil }

// mergeVerdicts reads each open pull request and its issue, filters to
// the numbers asked, and holds a number that is not open.
func TestMergeVerdicts(t *testing.T) {
	t.Parallel()
	rules, err := merges.Load([]byte("version: 1\nclasses:\n  docs:\n    checks: green\n    paths:\n      allow: [\"docs/**\"]\n  epic:\n    checks: green\n    epic: approved\n    paths:\n      deny: [\"internal/proto/**\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeForge{open: []forge.Change{
		{Number: 1, Base: "main", Branch: "docs/ar-a1b2c3d4-guide", Files: []forge.File{{Path: "docs/a.md"}}},
		{Number: 2, Base: "main", Branch: "fix/ar-b1b2c3d4-bug", Files: []forge.File{{Path: "internal/cli/cli.go"}}},
		{Number: 3, Base: "main", Branch: "fix/no-issue", Files: []forge.File{{Path: "docs/a.md"}}},
	}}
	ctx := context.Background()
	c := merges.Context{Base: "main"}
	vs, err := mergeVerdicts(ctx, f, fakeMergeStore{}, rules, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range vs {
		got = append(got, v.String())
	}
	want := []string{
		"queue docs",
		"hold docs paths: internal/cli/cli.go (not allowed); epic epic: issue ar-b1b2c3d4 unreadable: no issue ar-b1b2c3d4",
		"hold docs checks: unreadable: gh pr checks: HTTP 502; epic checks: unreadable: gh pr checks: HTTP 502",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("verdicts\n got: %q\nwant: %q", got, want)
	}
	vs, err = mergeVerdicts(ctx, f, fakeMergeStore{}, rules, c, []int{2, 9})
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0].Number != 2 || vs[1].Number != 9 || vs[1].String() != "hold read: not an open pull request" {
		t.Errorf("filtered verdicts: %+v", vs)
	}
	if _, err := mergeVerdicts(ctx, &fakeForge{err: errors.New("gh: not signed in")}, fakeMergeStore{}, rules, c, nil); err == nil {
		t.Error("an unreadable list: no error")
	}
}

func TestPrintMerges(t *testing.T) {
	t.Parallel()
	rules, err := merges.Load([]byte("version: 1\nclasses:\n  e:\n    checks: green\n    opener: {harness: [claude-code-desktop]}\n    paths:\n      deny: [x]\n"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r := &runner{env: Env{Stdout: &out}}
	r.printMerges(mergesDoc{Rule: &mergesRule{Source: ".aries/merges.yaml at origin/main", Version: 1, SHA256: rules.SHA},
		PRs: []merges.Verdict{
			{Number: 7, Queue: true, Class: "docs"},
			{Number: 8, Holds: []merges.Reason{{Condition: "floor", Detail: "go.mod (dependency files)"}}},
			{Number: 9, Holds: []merges.Reason{{Condition: "paths", Detail: "\x1b[31mevil.md cannot be classified"}}},
		}}, rules)
	for _, w := range []string{
		"rule .aries/merges.yaml at origin/main, version 1, sha256 " + rules.SHA[:12] + "\n",
		"queue #7 docs\n",
		"hold #8 floor: go.mod (dependency files)\n",
		"the opener is unverified",
	} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("printed %q, want %q in it", out.String(), w)
		}
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Errorf("printed a control character: %q", out.String())
	}
	out.Reset()
	r.printMerges(mergesDoc{}, nil)
	if want := "no rule: .aries/merges.yaml is not on the default branch; every pull request is held\nno open pull request\n"; out.String() != want {
		t.Errorf("no rule printed %q, want %q", out.String(), want)
	}
	out.Reset()
	r.printMerges(mergesDoc{Capped: true}, nil)
	if !strings.Contains(out.String(), "read the first 200 open pull requests the forge listed") {
		t.Errorf("a capped list printed %q; want it said", out.String())
	}
}

// countOpen counts what the forge's list returned, so that a list that
// reached forge.MaxOpen is said to have.
func TestCountOpen(t *testing.T) {
	t.Parallel()
	c := &countOpen{Forge: &fakeForge{open: make([]forge.Change, forge.MaxOpen)}}
	if _, err := c.Open(t.Context()); err != nil || c.n != forge.MaxOpen {
		t.Errorf("countOpen counted %d, %v; want %d", c.n, err, forge.MaxOpen)
	}
}

// prs merges reads the default branch and the rule on it from origin's
// server, by the commit's hash: no local route to origin/main or
// origin/HEAD a run could take changes them, and an origin that cannot
// be read is refused, never stood in for by a local ref (ar-h4nr66as).
func TestPrsMergesRuleFromOrigin(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	origin, top := filepath.Join(root, "origin.git"), filepath.Join(root, "repo")
	git := func(dir string, args ...string) string {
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
	const merged = "version: 1\nclasses:\n  docs:\n    checks: green\n    paths:\n      allow: [\"docs/**\"]\n"
	want, err := merges.Load([]byte(merged))
	if err != nil {
		t.Fatal(err)
	}
	git(root, "init", "--quiet", "--bare", "--initial-branch=main", origin)
	git(root, "clone", "--quiet", origin, top)
	writeFile(t, filepath.Join(top, filepath.FromSlash(merges.File)), merged)
	git(top, "add", ".")
	git(top, "commit", "--quiet", "-m", "rule")
	git(top, "push", "--quiet", "origin", "HEAD:main")
	head := git(origin, "rev-parse", "refs/heads/main")
	// A run's own rule, queueing everything, behind every local route.
	writeFile(t, filepath.Join(top, filepath.FromSlash(merges.File)), "version: 1\nclasses:\n  all:\n    checks: green\n    paths:\n      allow: [\"**\"]\n")
	git(top, "commit", "--quiet", "-am", "a run's own rule")
	evil := git(top, "rev-parse", "HEAD")
	git(top, "reset", "--quiet", "--hard", "HEAD~1")
	git(top, "fetch", "--quiet", ".", evil+":refs/remotes/origin/main")
	git(top, "update-ref", "refs/remotes/origin/evil", evil)
	git(top, "remote", "set-head", "origin", "evil")
	git(top, "branch", "origin/main", evil)
	git(top, "tag", "origin/main", evil)
	git(top, "replace", head, evil)

	run := func() (int, string, string) {
		var out, errb bytes.Buffer
		code := Run(t.Context(), []string{"-C", top, "--json", "prs", "merges"}, Env{Stdout: &out, Stderr: &errb,
			Getenv: func(string) string { return "" }, Version: "v0.3.0",
			MergesForge: func(string) merges.Forge { return &fakeForge{} }})
		return code, out.String(), errb.String()
	}
	code, out, errb := run()
	if code != ExitOK {
		t.Fatalf("prs merges: exit %d\n%s\n%s", code, out, errb)
	}
	var doc mergesDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if doc.Rule == nil || doc.Rule.SHA256 != want.SHA || doc.Rule.Source != merges.File+" at main@"+head[:12] {
		t.Errorf("rule = %+v; want origin's, sha256 %s, at main@%s", doc.Rule, want.SHA, head[:12])
	}

	// An origin that cannot be reached is refused, with a fix.
	git(top, "remote", "set-url", "origin", "http://"+clienttest.DeadPort(t)+"/origin.git")
	code, out, errb = run()
	if code != ExitFailure || !strings.Contains(out+errb, "origin could not be reached") || !strings.Contains(out+errb, "try again once origin answers") {
		t.Errorf("origin away: exit %d\n%s\n%s", code, out, errb)
	}
}

// --rules reads the file named, and a file in the repository is held by
// the floor as the rule's own.
func TestLoadMergeRulesFile(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	if err := os.MkdirAll(filepath.Join(top, "ops"), 0o750); err != nil {
		t.Fatal(err)
	}
	doc := "version: 1\nclasses:\n  d:\n    checks: green\n    paths:\n      allow: [\"docs/**\"]\n"
	if err := os.WriteFile(filepath.Join(top, "ops", "m.yaml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &runner{dir: top}
	rules, rule, rel, err := loadMergeRules(context.Background(), r, &dispatch.ExecGit{Top: top}, dispatch.Pin{}, "ops/m.yaml")
	if err != nil || rules == nil || rule.Source != "ops/m.yaml" || rel != "ops/m.yaml" || len(rule.SHA256) != 64 {
		t.Fatalf("loadMergeRules = %v %+v %q %v", rules, rule, rel, err)
	}
	if err := os.WriteFile(filepath.Join(top, "ops", "bad.yaml"), []byte("version: 1\nmerge: all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loadMergeRules(context.Background(), r, &dispatch.ExecGit{Top: top}, dispatch.Pin{}, "ops/bad.yaml"); err == nil || !strings.Contains(err.Error(), `unknown key "merge"`) {
		t.Errorf("a bad file: %v", err)
	}
	if _, _, _, err := loadMergeRules(context.Background(), r, &dispatch.ExecGit{Top: top}, dispatch.Pin{}, "ops/none.yaml"); err == nil {
		t.Error("a missing file: no error")
	}
}

// TestMergeVerdictsForgeDown holds that prs merges stops at the first
// pull request whose reads meet a forge that could not be reached,
// rather than holding each as unreadable.
func TestMergeVerdictsForgeDown(t *testing.T) {
	t.Parallel()
	rules, err := merges.Load([]byte("version: 1\nclasses:\n  docs:\n    checks: green\n    paths:\n      allow: [\"docs/**\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	down := &forge.Unavailable{Op: "gh pr checks", Err: errors.New("HTTP 503")}
	f := &fakeForge{open: []forge.Change{{Number: 1, Base: "main", Branch: "docs/ar-a1b2c3d4-guide"}}, down: down}
	_, err = mergeVerdicts(t.Context(), f, fakeMergeStore{}, rules, merges.Context{Base: "main"}, nil)
	if !forge.IsUnavailable(err) {
		t.Errorf("mergeVerdicts = %v, want the forge unavailable", err)
	}
}

// TestForgeRefusal holds that a forge that was not reached is refused as
// unavailable, with a fix that says so, and any other failure with the
// command's own fix.
func TestForgeRefusal(t *testing.T) {
	t.Parallel()
	down := fmt.Errorf("gh pr list: %w", &forge.Unavailable{Op: "gh pr list", Err: errors.New("HTTP 503")})
	var pe *proto.Error
	if !errors.As(forgeRefusal(down, "check gh", "read the open pull requests"), &pe) ||
		pe.Code != proto.CodeUnavailable || pe.Fix != forge.Fix || !strings.Contains(pe.Message, "could not be reached") {
		t.Errorf("an outage is refused as %+v", pe)
	}
	if !errors.As(forgeRefusal(errors.New("gh pr list: unknown flag"), "check gh", "read"), &pe) ||
		pe.Code != proto.CodeInvalid || pe.Fix != "check gh" {
		t.Errorf("another failure is refused as %+v", pe)
	}
}
