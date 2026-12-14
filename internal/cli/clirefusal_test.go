package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An agent that clears its harness's session id must not act as the
// person whose key it holds: under an agent harness, with no terminal,
// aries refuses the fallback session cli before it dials. A person's
// shell, outside any harness or at a terminal inside one, keeps cli,
// and gets as far as the connection (ar-dsy6ictw).
func TestCLIFallbackRefusedUnderAHarness(t *testing.T) {
	t.Parallel()
	const refused = "does not take a person's session cli"
	tests := []struct {
		name    string
		env     map[string]string
		person  bool
		refused bool
	}{
		{name: "CLAUDECODE with its session id unset", env: map[string]string{"CLAUDECODE": "1"}, refused: true},
		{name: "a harness id set to cli", env: map[string]string{"CLAUDE_CODE_SESSION_ID": "cli", "CLAUDECODE": "1"}, refused: true},
		{name: "a person in an IDE's terminal", env: map[string]string{"CLAUDECODE": "1"}, person: true},
		{name: "a person's shell", env: map[string]string{}},
		{name: "a person's script", env: map[string]string{}, person: false},
		{name: "cli asked for by name", env: map[string]string{"ARIES_SESSION": "cli", "CLAUDECODE": "1"}},
	}
	for _, tc := range tests {
		for _, args := range [][]string{{"gate", "pass", "ar-x"}, {"start", "--force", "ar-x"}, {"show", "ar-x"}} {
			t.Run(tc.name+"/"+args[0], func(t *testing.T) {
				t.Parallel()
				repo := t.TempDir()
				if err := os.WriteFile(filepath.Join(repo, ".aries.yaml"), []byte("project: x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				home := t.TempDir()
				var out, errb bytes.Buffer
				code := Run(t.Context(), append([]string{"-C", repo, "--no-queue"}, args...), Env{Stdout: &out, Stderr: &errb, Version: "v0.3.0",
					Getenv:      func(k string) string { return tc.env[k] },
					UserHomeDir: func() (string, error) { return home, nil },
					Person:      func() bool { return tc.person }})
				if code != ExitFailure {
					t.Fatalf("exit %d, want %d; stderr %q", code, ExitFailure, errb.String())
				}
				got := strings.Contains(errb.String(), refused)
				if got != tc.refused {
					t.Fatalf("refused = %v, want %v; stderr %q", got, tc.refused, errb.String())
				}
				if tc.refused && !strings.Contains(errb.String(), "fix: an agent uses the aries MCP tools") {
					t.Errorf("no fix: %q", errb.String())
				}
			})
		}
	}
}
