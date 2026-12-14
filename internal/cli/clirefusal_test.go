package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// refusedCLI is in the refusal of the session cli under an agent harness.
const refusedCLI = "does not take a person's session cli"

// An agent that clears its harness's session id, or names cli, must not
// act as the person whose key it holds: under an agent harness aries
// refuses the session cli before it dials. A terminal excuses only a
// weak signal (CLAUDECODE), which a person's IDE terminal carries; a
// strong one (a marker, a harness's session id, ARIES_HARNESS) is
// refused at a terminal too, since an agent's shell may run under a
// pseudo-terminal. A case not refused gets past the refusal to the
// connection, which fails for want of a server in its config
// (ar-dsy6ictw).
func TestCLIFallbackRefusedUnderAHarness(t *testing.T) {
	t.Parallel()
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
		{name: "cli asked for by name", env: map[string]string{"ARIES_SESSION": "cli", "CLAUDECODE": "1"}, refused: true},
		{name: "cli asked for at a person's terminal", env: map[string]string{"ARIES_SESSION": "cli", "CLAUDECODE": "1"}, person: true},
		{name: "cli asked for beside a harness id, at a pty", env: map[string]string{"ARIES_SESSION": "cli", "CLAUDE_CODE_SESSION_ID": "cc-1"}, person: true, refused: true},
		{name: "cli asked for under a marker, at a pty", env: map[string]string{"ARIES_SESSION": "cli", "GEMINI_CLI": "1"}, person: true, refused: true},
		{name: "Codex's sandbox", env: map[string]string{"CODEX_SANDBOX": "seatbelt"}, refused: true},
		{name: "Windsurf's Cascade at a terminal", env: map[string]string{"WINDSURF_CASCADE_TERMINAL": "1"}, person: true, refused: true},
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
				got := strings.Contains(errb.String(), refusedCLI)
				if got != tc.refused {
					t.Fatalf("refused = %v, want %v; stderr %q", got, tc.refused, errb.String())
				}
				if tc.refused && !strings.Contains(errb.String(), "fix: a person: run this in your own terminal; an agent: use the aries MCP tools") {
					t.Errorf("no fix: %q", errb.String())
				}
			})
		}
	}
}

// refusedCI is in the refusal of the session ci under an agent harness.
const refusedCI = "does not take a CI job's session ci there"

// An agent must not report as a CI job from its own shell either:
// under a strong harness signal, ARIES_SESSION=ci is refused before
// aries dials, at a terminal or not, unless CI=true, as a CI runner and
// claude-code-action set it. A weak signal, or no harness, keeps ci. A
// case not refused gets past the refusal to the connection, which fails
// for want of a server in its config (ar-uxpapn76).
func TestCISessionRefusedUnderAHarness(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		env     map[string]string
		person  bool
		refused bool
	}{
		{name: "a Claude Code session", env: map[string]string{"ARIES_SESSION": "ci", "CLAUDE_CODE_SESSION_ID": "cc-1"}, refused: true},
		{name: "a Claude Code cloud session at a pty", env: map[string]string{"ARIES_SESSION": "ci", "CLAUDE_CODE_REMOTE": "true"}, person: true, refused: true},
		{name: "a marker", env: map[string]string{"ARIES_SESSION": "ci", "GEMINI_CLI": "1"}, refused: true},
		{name: "claude-code-action", env: map[string]string{"ARIES_SESSION": "ci", "CI": "true", "GITHUB_ACTIONS": "true",
			"CLAUDECODE": "1", "CLAUDE_CODE_ENTRYPOINT": "sdk-ts", "CLAUDE_CODE_SESSION_ID": "cc-1"}},
		{name: "CLAUDECODE alone, weak", env: map[string]string{"ARIES_SESSION": "ci", "CLAUDECODE": "1"}},
		{name: "a CI job", env: map[string]string{"CI": "true"}},
		{name: "a person's shell", env: map[string]string{"ARIES_SESSION": "ci"}},
	}
	for _, tc := range tests {
		for _, args := range [][]string{{"gate", "pass", "ar-x"}, {"show", "ar-x"}} {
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
				if strings.Contains(errb.String(), refusedCLI) {
					t.Fatalf("cli refused, want ci: %q", errb.String())
				}
				got := strings.Contains(errb.String(), refusedCI)
				if got != tc.refused {
					t.Fatalf("refused = %v, want %v; stderr %q", got, tc.refused, errb.String())
				}
				if tc.refused && !strings.Contains(errb.String(), "fix: an agent: use the aries MCP tools") {
					t.Errorf("no fix: %q", errb.String())
				}
			})
		}
	}
}

// land and pull-job choose cli themselves, and are held to the same
// rule, through Run: refused from an agent's shell before they read or
// pull anything, kept by a scheduled job, which runs with no harness's
// variable, and by a person at a terminal (ar-dsy6ictw). pull-job clears
// Claude Code's session id itself; CLAUDECODE stays, and is refused.
func TestChosenCLIRefusedUnderAHarness(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	tests := []struct {
		name    string
		env     map[string]string
		person  bool
		refused bool
	}{
		{name: "a scheduled job", env: map[string]string{"PATH": "/usr/bin"}},
		{name: "an agent's shell", env: map[string]string{"CLAUDECODE": "1"}, refused: true},
		{name: "an agent's shell, its session id set", env: map[string]string{"CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": "cc-1"}, refused: true},
		{name: "a person in an IDE's terminal", env: map[string]string{"CLAUDECODE": "1"}, person: true},
		{name: "a marker at a pty", env: map[string]string{"CURSOR_AGENT": "1"}, person: true, refused: true},
	}
	for _, tc := range tests {
		for _, args := range [][]string{{"land"}, {"pull-job", "--run"}} {
			t.Run(tc.name+"/"+args[0], func(t *testing.T) {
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
				Run(t.Context(), append([]string{"-C", repo, "--no-queue"}, append(args, "--branch", "main")...), Env{Stdout: &out, Stderr: &errb, Version: "v0.3.0",
					Getenv:      func(k string) string { return tc.env[k] },
					UserHomeDir: func() (string, error) { return home, nil },
					Person:      func() bool { return tc.person }})
				got := strings.Contains(out.String()+errb.String(), refusedCLI)
				if got != tc.refused {
					t.Fatalf("refused = %v, want %v\nstdout %q\nstderr %q", got, tc.refused, out.String(), errb.String())
				}
			})
		}
	}
}

// land takes ci from ARIES_SESSION=ci too, and is held to the rule for
// ci: refused beside a harness's session id outside CI, kept with
// CI=true, as claude-code-action has it (ar-uxpapn76).
func TestLandCIRefusedUnderAHarness(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	tests := []struct {
		name    string
		env     map[string]string
		refused bool
	}{
		{name: "ARIES_SESSION=ci in a Claude Code session", env: map[string]string{"ARIES_SESSION": "ci", "CLAUDE_CODE_SESSION_ID": "cc-1"}, refused: true},
		{name: "ARIES_SESSION=ci in a Claude Code session with CI=true", env: map[string]string{"ARIES_SESSION": "ci", "CLAUDE_CODE_SESSION_ID": "cc-1", "CI": "true"}},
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
			code := Run(t.Context(), []string{"-C", repo, "--no-queue", "land", "--branch", "main"}, Env{Stdout: &out, Stderr: &errb, Version: "v0.3.0",
				Getenv:      func(k string) string { return tc.env[k] },
				UserHomeDir: func() (string, error) { return home, nil },
				Person:      func() bool { return false }})
			if code != ExitFailure {
				t.Fatalf("exit %d, want %d (refused, or no server to reach)\nstderr %q", code, ExitFailure, errb.String())
			}
			all := out.String() + errb.String()
			if strings.Contains(all, refusedCLI) {
				t.Fatalf("cli refused, want ci: %q", all)
			}
			if got := strings.Contains(all, refusedCI); got != tc.refused {
				t.Fatalf("refused = %v, want %v\nstdout %q\nstderr %q", got, tc.refused, out.String(), errb.String())
			}
		})
	}
}

// An agent that runs `env -i aries gate pass ID`, at a pseudo-terminal
// it made or not, leaves no variable to read and may look like a
// person; a CLI harness among the process's ancestors (Env.Ancestry)
// refuses it cli all the same. A person's terminal, an IDE's included,
// has none, and keeps cli; and with no Ancestry, as in a test, nothing
// is walked (ar-p4dnz5v4).
func TestCLIRefusedUnderAHarnessAncestor(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		env      map[string]string
		ancestor string
		nilWalk  bool
		person   bool
		refused  bool
	}{
		{name: "env -i under Claude Code", env: map[string]string{}, ancestor: "claude-code", refused: true},
		{name: "env -i at a pty under Codex", env: map[string]string{}, ancestor: "codex", person: true, refused: true},
		{name: "CLAUDECODE at a pty under Claude Code", env: map[string]string{"CLAUDECODE": "1"}, ancestor: "claude-code", person: true, refused: true},
		{name: "ARIES_SESSION=cli under Gemini CLI", env: map[string]string{"ARIES_SESSION": "cli"}, ancestor: "gemini", person: true, refused: true},
		{name: "a person's terminal", env: map[string]string{}, person: true},
		{name: "a person in an IDE's terminal", env: map[string]string{"CLAUDECODE": "1"}, person: true},
		{name: "no walk", env: map[string]string{}, nilWalk: true},
		{name: "a harness's own session", env: map[string]string{"ARIES_SESSION": "cc-1"}, ancestor: "claude-code"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			if err := os.WriteFile(filepath.Join(repo, ".aries.yaml"), []byte("project: x\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			walked := 0
			env := Env{Stdout: new(bytes.Buffer), Stderr: new(bytes.Buffer), Version: "v0.3.0",
				Getenv:      func(k string) string { return tc.env[k] },
				UserHomeDir: func() (string, error) { return home, nil },
				Person:      func() bool { return tc.person },
				Ancestry:    func() string { walked++; return tc.ancestor }}
			if tc.nilWalk {
				env.Ancestry = nil
			}
			code := Run(t.Context(), []string{"-C", repo, "--no-queue", "gate", "pass", "ar-x"}, env)
			errb := env.Stderr.(*bytes.Buffer).String()
			if code != ExitFailure {
				t.Fatalf("exit %d, want %d; stderr %q", code, ExitFailure, errb)
			}
			if got := strings.Contains(errb, refusedCLI); got != tc.refused {
				t.Fatalf("refused = %v, want %v; stderr %q", got, tc.refused, errb)
			}
			if tc.refused && tc.env["CLAUDECODE"] == "" && !strings.Contains(errb, "(an ancestor process is "+tc.ancestor+")") {
				t.Errorf("refusal does not name the harness: %q", errb)
			}
			if tc.env["ARIES_SESSION"] == "cc-1" && walked != 0 {
				t.Errorf("walked %d times for a session that is not cli", walked)
			}
		})
	}
}
