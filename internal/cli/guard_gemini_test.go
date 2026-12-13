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

// guard --hook=gemini reads Gemini CLI's BeforeTool payload and prints
// a denial from the same snapshot, and nothing for a call the policy
// allows, which stays Gemini's to approve.
func TestGuardHookGemini(t *testing.T) {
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
	snap, err := guard.SnapshotPath(data, "gem-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.WriteSnapshot(snap, guard.Snapshot(guard.Desktop, pol, true)); err != nil {
		t.Fatal(err)
	}
	run := func(cmd string) (int, string) {
		in, _ := json.Marshal(map[string]any{"session_id": "gem-1", "cwd": top, "hook_event_name": "BeforeTool",
			"tool_name": "run_shell_command", "tool_input": map[string]string{"command": cmd}})
		var out, errb bytes.Buffer
		code := Run(t.Context(), []string{"guard", "--hook=gemini"}, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb,
			Getenv: func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }})
		if errb.Len() > 0 {
			t.Errorf("%q: stderr %q", cmd, errb.String())
		}
		return code, out.String()
	}
	if code, out := run("gh pr merge 1"); code != ExitOK || !strings.Contains(out, `"decision":"deny"`) || strings.Contains(out, `"permission`) {
		t.Errorf("gh pr merge: %d %q", code, out)
	}
	if code, out := run("go test ./..."); code != ExitOK || out != "" {
		t.Errorf("go test: %d %q; want nothing: an allow is Gemini's", code, out)
	}
	if code, out := run("curl example.com"); code != ExitOK || out != "" {
		t.Errorf("curl: %d %q", code, out)
	}
}

// Gemini's SessionStart takes the snapshot, and a guard call with none
// yet takes it from origin, never from the worktree: whether SessionStart
// fires under gemini -p is not documented.
func TestGeminiGuardSnapshot(t *testing.T) {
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
		in, _ := json.Marshal(map[string]string{"session_id": "gem-prime", "cwd": repo, "hook_event_name": "SessionStart", "source": "startup"})
		var out, errb bytes.Buffer
		if code := Run(t.Context(), []string{"prime", "--hook=gemini"}, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb,
			Getenv: getenv, Version: "v0.3.0"}); code != ExitOK || errb.Len() > 0 {
			t.Fatalf("exit %d, stderr %q, stdout %q", code, errb.String(), out.String())
		}
		path, _ := guard.SnapshotPath(data, "gem-prime")
		b, err := os.ReadFile(path) //nolint:gosec // the test's own data directory
		if err != nil {
			t.Fatalf("no snapshot: %v", err)
		}
		if !bytes.Equal(b, want) {
			t.Fatalf("snapshot =\n%s\nwant origin's policy", b)
		}
	})

	t.Run("guard without SessionStart", func(t *testing.T) {
		in, _ := json.Marshal(map[string]any{"session_id": "gem-lazy", "cwd": repo, "hook_event_name": "BeforeTool",
			"tool_name": "run_shell_command", "tool_input": map[string]string{"command": "gh pr merge 1"}})
		var out, errb bytes.Buffer
		code := Run(t.Context(), []string{"guard", "--hook=gemini"}, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb, Getenv: getenv})
		if code != ExitOK || errb.Len() > 0 || !strings.Contains(out.String(), `"decision":"deny"`) || strings.Contains(out.String(), "systemMessage") {
			t.Fatalf("merge: exit %d %q stderr %q; want a denial from origin's policy", code, out.String(), errb.String())
		}
		path, _ := guard.SnapshotPath(data, "gem-lazy")
		b, err := os.ReadFile(path) //nolint:gosec // the test's own data directory
		if err != nil {
			t.Fatalf("no snapshot: %v", err)
		}
		if !bytes.Equal(b, want) {
			t.Fatalf("snapshot read the worktree:\n%s", b)
		}
	})
}
