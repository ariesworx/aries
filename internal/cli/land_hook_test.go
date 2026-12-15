package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// land --hook reports a refusal on one line, its fix once: the refusal
// is a proto.Error whose Error() already carries the fix, so the hook
// prints its message and its fix, not Error() and the fix again
// (ar-hv3mdakk).
func TestLandHookPrintsFixOnce(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	tests := []struct {
		name    string
		env     map[string]string
		refusal string
		fix     string
	}{
		{name: "cli under an agent harness", env: map[string]string{"CLAUDECODE": "1"},
			refusal: refusedCLI, fix: "a person: run this in your own terminal; an agent: use the aries MCP tools"},
		{name: "ci under an agent harness", env: map[string]string{"ARIES_SESSION": "ci", "CLAUDE_CODE_SESSION_ID": "cc-1"},
			refusal: refusedCI, fix: "an agent: use the aries MCP tools"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			git := func(args ...string) {
				t.Helper()
				c := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Alice", "-c", "user.email=alice@example.com"}, args...)...) //nolint:gosec // test fixture
				if out, err := c.CombinedOutput(); err != nil {
					t.Fatalf("git %s: %v\n%s", args[0], err, out)
				}
			}
			git("init", "-q", "-b", "main")
			git("commit", "-q", "--allow-empty", "-m", "init")
			if err := os.WriteFile(filepath.Join(repo, ".aries.yaml"), []byte("project: x\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			var out, errb bytes.Buffer
			code := Run(t.Context(), []string{"-C", repo, "--no-queue", "land", "--hook", "--branch", "main"}, Env{Stdout: &out, Stderr: &errb, Version: "v0.3.0",
				Getenv:      func(k string) string { return tc.env[k] },
				UserHomeDir: func() (string, error) { return home, nil },
				Person:      func() bool { return false }})
			if code != ExitOK {
				t.Fatalf("exit %d, want %d (a hook exits 0)\nstderr %q", code, ExitOK, errb.String())
			}
			said := errb.String()
			if !strings.HasPrefix(said, "aries land: ") || strings.Count(said, "\n") != 1 || !strings.Contains(said, tc.refusal) {
				t.Fatalf("stderr %q, want one line `aries land: ` with the refusal %q", said, tc.refusal)
			}
			if n := strings.Count(said, tc.fix); n != 1 {
				t.Errorf("the fix %q is printed %d times, want once: %q", tc.fix, n, said)
			}
			if !strings.Contains(said, " (fix: "+tc.fix) || !strings.HasSuffix(said, ")\n") {
				t.Errorf("stderr %q, want the fix as ` (fix: %s…)`", said, tc.fix)
			}
		})
	}
}
