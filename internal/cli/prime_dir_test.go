package cli

import (
	"bytes"
	"encoding/json"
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
// writes, says nothing in a session in DIR whose own settings run prime
// already: prime runs once (docs/design/setup.md §6). Anywhere else, or
// without those settings, it primes.
func TestPrimeHookOnceInTheCheckout(t *testing.T) {
	t.Parallel()
	root, sub := repoWithConfig(t)
	if code, out, errb := runIn(t, t.TempDir(), "-C", root, "setup", "claude-code", "--write"); code != ExitOK {
		t.Fatalf("setup: exit %d %s %s", code, out, errb)
	}
	bare, bareSub := repoWithConfig(t) // no hooks of its own
	tests := []struct {
		name   string
		args   []string
		cwd    string
		silent bool
	}{
		{"in the checkout, whose settings prime", []string{"-C", root}, sub, true},
		{"at the checkout's top", []string{"-C", root}, root, true},
		{"outside the checkout", []string{"-C", root}, t.TempDir(), false},
		{"in a checkout whose settings do not prime", []string{"-C", bare}, bareSub, false},
		{"the project's own hook, with no -C", nil, sub, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, errb := primeHook(t, hookIn(t, tc.cwd, nil), tc.args...)
			if code != ExitOK || errb != "" {
				t.Fatalf("exit %d, stderr %q", code, errb)
			}
			if tc.silent != (out == "") {
				t.Errorf("aries %v prime --hook from %s printed %q; want silence %v", tc.args, tc.cwd, out, tc.silent)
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
	if want := guard.Snapshot(guard.Desktop, []byte(policy), true); !bytes.Equal(b, want) {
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
