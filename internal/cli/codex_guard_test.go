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

// guard --hook=codex reads Codex's PreToolUse input and prints a denial
// alone: an allow or no decision prints nothing, which Codex reads as no
// decision, so its own approval policy stands. A command the guard
// cannot read is denied, not asked about.
func TestGuardHookCodex(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	if err := os.Mkdir(filepath.Join(top, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	pol, err := os.ReadFile(filepath.Join("..", "..", guard.File))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := guard.SnapshotPath(data, "thread-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.WriteSnapshot(snap, guard.Snapshot(guard.Desktop, pol, true)); err != nil {
		t.Fatal(err)
	}
	run := func(tool, cmd string) (int, string) {
		in, _ := json.Marshal(map[string]any{"session_id": "thread-1", "cwd": top, "hook_event_name": "PreToolUse",
			"tool_name": tool, "tool_input": map[string]any{"command": cmd}})
		var out, errb bytes.Buffer
		code := Run(t.Context(), []string{"guard", "--hook=codex"}, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb,
			Getenv: func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }})
		if errb.Len() > 0 {
			t.Errorf("%q: stderr %q", cmd, errb.String())
		}
		return code, out.String()
	}
	if code, out := run("Bash", "gh pr merge 1"); code != ExitOK || !strings.Contains(out, `"permissionDecision":"deny"`) ||
		strings.Contains(out, `"systemMessage"`) || strings.Contains(out, `"permission":`) {
		t.Errorf("gh pr merge: %d %q", code, out)
	}
	for _, c := range [][2]string{{"Bash", "go test ./..."}, {"Bash", "curl example.com"},
		{"apply_patch", "*** Begin Patch\n*** Update File: a.go\n@@\n-a\n+b\n*** End Patch\n"}} {
		if code, out := run(c[0], c[1]); code != ExitOK || out != "" {
			t.Errorf("%s %q: %d %q; want nothing", c[0], c[1], code, out)
		}
	}
	for _, c := range [][2]string{{"apply_patch", "*** Begin Patch\n*** Update File: .mcp.json\n@@\n-a\n+b\n*** End Patch\n"},
		{"Bash", "eval x"}} {
		if code, out := run(c[0], c[1]); code != ExitOK || !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("%s %q: %d %q; want deny", c[0], c[1], code, out)
		}
	}
}

// Codex's SessionStart takes the guard's snapshot, as Claude Code's does,
// under the hook's session_id, which a PreToolUse hook of the same
// session gives too. A guard call with no snapshot yet (SessionStart not
// trusted in /hooks, or a source outside its matcher) takes it from
// origin, never from the worktree the agent can edit.
func TestCodexGuardSnapshot(t *testing.T) {
	t.Parallel()
	pol, err := os.ReadFile(filepath.Join("..", "..", guard.File))
	if err != nil {
		t.Fatal(err)
	}
	repo, data := gitRepo(t), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".aries.yaml"), []byte(testConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "add", ".aries.yaml")
	writeFile(t, filepath.Join(repo, guard.File), string(pol))
	gitTest(t, repo, "add", guard.File)
	gitTest(t, repo, "commit", "-q", "-m", "first")
	gitTest(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	writeFile(t, filepath.Join(repo, guard.File), "version: 1\n")
	getenv := func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }
	want := guard.PinOrigin(guard.Snapshot(guard.Desktop, pol, true), repo, nil, nil)

	t.Run("prime", func(t *testing.T) {
		in, _ := json.Marshal(map[string]string{"session_id": "019b0000-0000-7000-8000-000000000001", "cwd": repo,
			"hook_event_name": "SessionStart", "source": "startup"})
		var out, errb bytes.Buffer
		if code := Run(t.Context(), []string{"prime", "--hook=codex"}, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb,
			Getenv: getenv, Version: "v0.3.0"}); code != ExitOK || errb.Len() > 0 {
			t.Fatalf("exit %d, stderr %q, stdout %q", code, errb.String(), out.String())
		}
		path, _ := guard.SnapshotPath(data, "019b0000-0000-7000-8000-000000000001")
		b, err := os.ReadFile(path) //nolint:gosec // the test's own data directory
		if err != nil {
			t.Fatalf("no snapshot: %v", err)
		}
		if !bytes.Equal(b, want) {
			t.Fatalf("snapshot =\n%s\nwant origin's policy", b)
		}
	})

	t.Run("guard without SessionStart", func(t *testing.T) {
		call := func(cmd string) string {
			in, _ := json.Marshal(map[string]any{"session_id": "019b0000-0000-7000-8000-000000000002", "cwd": repo,
				"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
			var out, errb bytes.Buffer
			code := Run(t.Context(), []string{"guard", "--hook=codex"}, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb, Getenv: getenv})
			if code != ExitOK || errb.Len() > 0 {
				t.Fatalf("%q: exit %d stderr %q", cmd, code, errb.String())
			}
			return out.String()
		}
		if out := call("go test ./..."); out != "" {
			t.Fatalf("go test: %q; want nothing, from origin's policy", out)
		}
		path, _ := guard.SnapshotPath(data, "019b0000-0000-7000-8000-000000000002")
		b, err := os.ReadFile(path) //nolint:gosec // the test's own data directory
		if err != nil {
			t.Fatalf("no snapshot: %v", err)
		}
		if !bytes.Equal(b, want) {
			t.Fatalf("snapshot read the worktree:\n%s", b)
		}
		if out := call("gh pr merge 1"); !strings.Contains(out, `"permissionDecision":"deny"`) {
			t.Errorf("merge after the snapshot: %q", out)
		}
	})
}
