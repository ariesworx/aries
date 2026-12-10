package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/agentsetup"
)

// A repository with no .aries/guard.yaml has the guard on its built-in
// denies alone, which decide nothing of a command it cannot read. Setup of
// the harness that installs the guard says so on stderr, once, with the fix,
// whether it prints, writes or checks; --check still passes when everything
// is in place, since the missing file is a finding and not a fault. The
// warning is not made for a harness without the guard, for --global, which
// installs none, for --remove, nor for a repository that has the file.
func TestSetupWarnsWithoutGuardPolicy(t *testing.T) {
	t.Parallel()
	const (
		warning = "aries: warning: "
		fixLine = "fix: add .aries/guard.yaml"
	)
	tests := []struct {
		name string
		args []string
		// policy is what to put at .aries/guard.yaml first: "" for none,
		// "dir" for a directory, else file content.
		policy string
		want   int // times the warning is printed
		code   int
	}{
		{name: "print", args: []string{"claude-code"}, want: 1},
		{name: "write", args: []string{"claude-code", "--write"}, want: 1},
		{name: "all", args: []string{"--all", "--write"}, want: 1},
		{name: "json", args: []string{"--json", "claude-code", "--write"}, want: 1},
		{name: "print with a policy", args: []string{"claude-code"}, policy: "version: 1\n"},
		{name: "write with a policy", args: []string{"claude-code", "--write"}, policy: "version: 1\n"},
		{name: "codex", args: []string{"codex", "--write"}, want: codexWarns},
		{name: "harness with no guard", args: []string{"gemini", "--write"}},
		{name: "global", args: []string{"claude-code", "--global", "--write"}},
		{name: "remove", args: []string{"claude-code", "--remove"}},
		{name: "unreadable policy", args: []string{"claude-code", "--write"}, policy: "dir", code: ExitFailure},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, sub := repoWithConfig(t)
			switch tc.policy {
			case "":
			case "dir":
				if err := os.MkdirAll(filepath.Join(root, ".aries", "guard.yaml"), 0o700); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.Mkdir(filepath.Join(root, ".aries"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, ".aries", "guard.yaml"), []byte(tc.policy), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			args := append([]string{"-C", sub, "setup"}, tc.args...)
			code, out, errb := runIn(t, t.TempDir(), args...)
			if code != tc.code {
				t.Fatalf("aries %s = exit %d\n%s%s; want %d", strings.Join(args, " "), code, out, errb, tc.code)
			}
			if got := strings.Count(errb, warning); got != tc.want {
				t.Errorf("aries %s printed the warning %d times, want %d:\n%s", strings.Join(args, " "), got, tc.want, errb)
			}
			if tc.want > 0 {
				for _, s := range []string{"built-in", "cannot read", fixLine, "docs/design/guard.md", "aries guard --check"} {
					if !strings.Contains(errb, s) {
						t.Errorf("aries %s: stderr lacks %q:\n%s", strings.Join(args, " "), s, errb)
					}
				}
			}
			if tc.want == 0 && strings.Contains(errb, "built-in denies alone") {
				t.Errorf("aries %s warned of a missing policy:\n%s", strings.Join(args, " "), errb)
			}
			if strings.Contains(strings.Join(tc.args, " "), "--json") {
				var doc any
				if err := json.Unmarshal([]byte(out), &doc); err != nil {
					t.Errorf("--json stdout is not one document: %v\n%s", err, out)
				}
			}
		})
	}
}

// --check reports the missing policy as a finding and keeps its exit
// status: 0 when everything is in place, and the same failure as before
// when something is not, with the warning in either case.
func TestSetupCheckReportsMissingGuardPolicy(t *testing.T) {
	t.Parallel()
	root, sub := repoWithConfig(t)
	home := t.TempDir()
	code, out, errb := runIn(t, home, "-C", sub, "setup", "claude-code", "--check")
	if code != ExitFailure || !strings.Contains(errb, "fix: run `aries setup claude-code --write`") ||
		strings.Count(errb, "aries: warning: ") != 1 {
		t.Fatalf("check before write: exit %d\n%s%s; want the failure and one warning", code, out, errb)
	}
	if code, out, errb := runIn(t, home, "-C", sub, "setup", "claude-code", "--write"); code != ExitOK {
		t.Fatalf("write: exit %d\n%s%s", code, out, errb)
	}
	code, out, errb = runIn(t, home, "-C", sub, "setup", "claude-code", "--check")
	if code != ExitOK || strings.Count(out, ": registered\n") != 4 || strings.Count(errb, "aries: warning: ") != 1 {
		t.Fatalf("check without a policy: exit %d\n%s%s; want 0, everything registered, and one warning", code, out, errb)
	}
	if err := os.Mkdir(filepath.Join(root, ".aries"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".aries", "guard.yaml"), []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The coarse copy of the policy's denies is what the file now renders,
	// so a settings file written without it is no longer complete: the
	// check says that, and no longer the warning.
	_, _, errb = runIn(t, home, "-C", sub, "setup", "claude-code", "--check")
	if strings.Contains(errb, "aries: warning: ") {
		t.Errorf("check with a policy warned:\n%s", errb)
	}
}

// codexWarns is how often setup codex warns of a missing policy: once
// while it installs the guard (agentsetup.CodexGuardHooksEnabled).
var codexWarns = map[bool]int{true: 1}[agentsetup.CodexGuardHooksEnabled]
