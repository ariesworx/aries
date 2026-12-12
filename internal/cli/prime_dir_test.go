package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/guard"
)

// hookIn is a hook's stdin for session cc-1 in cwd.
func hookIn(t *testing.T, cwd string, more map[string]any) string {
	t.Helper()
	in := map[string]any{"session_id": "cc-1", "cwd": cwd, "hook_event_name": "SessionStart"}
	for k, v := range more {
		in[k] = v
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// `aries -C DIR prime --hook`, the user-scope hook `setup --global --dir`
// writes, says nothing in a session whose project directory is DIR, whose
// own settings run prime already: prime runs once (docs/design/setup.md
// §6). Claude Code reads a project's settings from the directory the
// session started in (CLAUDE_PROJECT_DIR, else the hook's cwd), so a
// session started in DIR/sub runs DIR/sub's, not DIR's, and is primed by
// the user-scope hook.
func TestPrimeHookOnceInTheCheckout(t *testing.T) {
	t.Parallel()
	root, sub := repoWithConfig(t)
	if code, out, errb := runIn(t, t.TempDir(), "-C", root, "setup", "claude-code", "--write"); code != ExitOK {
		t.Fatalf("setup: exit %d %s %s", code, out, errb)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	bare, bareSub := repoWithConfig(t) // no hooks of its own
	// other runs prime with -C of another directory: DIR's settings do not
	// prime for it.
	other := t.TempDir()
	writeFile(t, filepath.Join(other, ".aries.yaml"), testConfig)
	writeFile(t, filepath.Join(other, ".claude", "settings.json"),
		`{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "aries -C /elsewhere prime --hook"}]}]}}`)
	tests := []struct {
		name       string
		args       []string
		cwd        string
		projectDir string // CLAUDE_PROJECT_DIR
		silent     bool
	}{
		{"at the checkout's top", []string{"-C", root}, root, "", true},
		{"in the checkout, started there", []string{"-C", root}, sub, root, true},
		{"through a link to the checkout", []string{"-C", link}, root, "", true},
		{"in the checkout, started in a subdirectory", []string{"-C", root}, sub, "", false},
		{"at the top, started in a subdirectory", []string{"-C", root}, root, sub, false},
		{"outside the checkout", []string{"-C", root}, t.TempDir(), "", false},
		{"in a checkout whose settings do not prime", []string{"-C", bare}, bareSub, "", false},
		{"in a checkout whose settings prime another", []string{"-C", other}, other, "", false},
		{"the project's own hook, with no -C", nil, sub, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out, errb bytes.Buffer
			getenv := func(k string) string { return map[string]string{guard.EnvProjectDir: tc.projectDir}[k] }
			code := Run(t.Context(), append(tc.args, "prime", "--hook"), Env{Stdin: strings.NewReader(hookIn(t, tc.cwd, nil)),
				Stdout: &out, Stderr: &errb, Getenv: getenv, Version: "v0.3.0"})
			if code != ExitOK || errb.Len() != 0 {
				t.Fatalf("exit %d, stderr %q", code, errb.String())
			}
			if tc.silent != (out.Len() == 0) {
				t.Errorf("aries %v prime --hook from %s, %s=%q, printed %q; want silence %v", tc.args, tc.cwd, guard.EnvProjectDir, tc.projectDir, out.String(), tc.silent)
			}
		})
	}
}

// With -C, the session's snapshot of the guard's policy is the checkout's
// origin's, wherever the session's directory is, and the guard decides a
// call made outside any repository by it, as the checkout's project.
func TestGuardWithDir(t *testing.T) {
	t.Parallel()
	repo, data, elsewhere := gitRepo(t), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".aries.yaml"), []byte(testConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	policy := "version: 1\ndeny:\n  - run: gh pr merge\n    fix: merges are the coordinator's\n"
	writeFile(t, filepath.Join(repo, guard.File), policy)
	gitTest(t, repo, "add", ".aries.yaml", guard.File)
	gitTest(t, repo, "commit", "-q", "-m", "first")
	gitTest(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	getenv := func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }
	run := func(stdin string, args ...string) string {
		var out, errb bytes.Buffer
		if code := Run(t.Context(), args, Env{Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb, Getenv: getenv, Version: "v0.3.0"}); code != ExitOK || errb.Len() > 0 {
			t.Fatalf("aries %v: exit %d, stderr %q", args, code, errb.String())
		}
		return out.String()
	}

	run(hookIn(t, elsewhere, nil), "-C", repo, "prime", "--hook")
	path, _ := guard.SnapshotPath(data, "cc-1")
	b, err := os.ReadFile(path) //nolint:gosec // the test's own data directory
	if err != nil {
		t.Fatalf("no snapshot from aries -C %s prime --hook in %s: %v", repo, elsewhere, err)
	}
	if want := guard.PinOrigin(guard.Snapshot(guard.Desktop, []byte(policy), true), repo, nil, nil); !bytes.Equal(b, want) {
		t.Errorf("snapshot =\n%s\nwant the checkout's policy\n%s", b, want)
	}

	call := hookIn(t, elsewhere, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]string{"command": "gh pr merge 1 -R example/example"}})
	if out := run(call, "-C", repo, "guard", "--hook"); !strings.Contains(out, `"permissionDecision":"deny"`) {
		t.Errorf("aries -C %s guard --hook outside any repository = %q, want the checkout's policy to deny", repo, out)
	}
	if out := run(call, "guard", "--hook"); out != "" {
		t.Errorf("aries guard --hook outside any repository, with no -C = %q, want no decision", out)
	}
}

// guardedRepo is a repository with .aries.yaml and policy committed, and
// origin/main at that commit.
func guardedRepo(t *testing.T, policy string) string {
	t.Helper()
	repo := gitRepo(t)
	writeFile(t, filepath.Join(repo, ".aries.yaml"), testConfig)
	writeFile(t, filepath.Join(repo, guard.File), policy)
	gitTest(t, repo, "add", ".aries.yaml", guard.File)
	gitTest(t, repo, "commit", "-q", "-m", "first")
	gitTest(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	return repo
}

// A session started in another guarded repository runs that repository's
// own prime hook and the user-scope `aries -C DIR prime --hook`, in either
// order, and both write the session's one snapshot: it holds the session's
// repository's policy, never DIR's, and the guard, with -C or without,
// decides that repository's calls by it.
func TestGuardWithDirInAnotherRepository(t *testing.T) {
	t.Parallel()
	const (
		dirPolicy  = "version: 1\ndeny:\n  - run: make release\n    fix: releases are the maintainer's\n"
		herePolicy = "version: 1\ndeny:\n  - run: terraform apply\n    fix: applies are the operator's\n"
	)
	dir, here := guardedRepo(t, dirPolicy), guardedRepo(t, herePolicy)
	for _, order := range [][][]string{
		{{"-C", dir}, nil},
		{nil, {"-C", dir}},
	} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			t.Parallel()
			data := t.TempDir()
			getenv := func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }
			run := func(stdin string, args ...string) string {
				var out, errb bytes.Buffer
				if code := Run(t.Context(), args, Env{Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb, Getenv: getenv, Version: "v0.3.0"}); code != ExitOK || errb.Len() > 0 {
					t.Fatalf("aries %v: exit %d, stderr %q", args, code, errb.String())
				}
				return out.String()
			}
			for _, args := range order {
				run(hookIn(t, here, nil), append(args, "prime", "--hook")...)
			}
			path, _ := guard.SnapshotPath(data, "cc-1")
			b, err := os.ReadFile(path) //nolint:gosec // the test's own data directory
			if err != nil {
				t.Fatalf("no snapshot after both hooks: %v", err)
			}
			if want := guard.PinOrigin(guard.Snapshot(guard.Desktop, []byte(herePolicy), true), here, nil, nil); !bytes.Equal(b, want) {
				t.Errorf("snapshot after hooks %v in %s =\n%s\nwant that repository's policy\n%s", order, here, b, want)
			}
			bash := func(cmd string) string {
				return hookIn(t, here, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash",
					"tool_input": map[string]string{"command": cmd}})
			}
			for _, args := range [][]string{{"-C", dir}, nil} {
				if out := run(bash("terraform apply"), append(args, "guard", "--hook")...); !strings.Contains(out, `"permissionDecision":"deny"`) {
					t.Errorf("aries %v guard --hook: terraform apply in %s = %q, want its own policy's deny", args, here, out)
				}
				if out := run(bash("make release"), append(args, "guard", "--hook")...); strings.Contains(out, `"permissionDecision":"deny"`) {
					t.Errorf("aries %v guard --hook: make release in %s = %q, want no deny of %s's policy", args, here, out, dir)
				}
			}
		})
	}
}
