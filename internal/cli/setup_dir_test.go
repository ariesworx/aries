package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/guard"
)

// `aries setup claude-code --global --dir DIR` (docs/design/setup.md §6):
// at user scope, the MCP entry, the hooks and the guard, each running
// aries with -C DIR, and the coarse copy of DIR's policy; --check and
// --remove read the same entries, and a second write changes nothing.
func TestSetupGlobalDir(t *testing.T) {
	t.Parallel()
	root, sub := repoWithConfig(t)
	writeFile(t, filepath.Join(root, guard.File), "version: 1\ndeny:\n  - run: gh pr merge\n    fix: merges are the coordinator's\n")
	home := t.TempDir()
	settingsPath := filepath.Join(home, ".claude", "settings.json")
	// The person's own deny rules: one an earlier aries retired in a
	// project's settings, and one the policy's coarse copy holds too.
	const mine = `{"permissions": {"deny": ["Bash(gh api *)", "Bash(gh pr merge *)"]}}`
	writeFile(t, settingsPath, mine)

	// Printed, nothing is written, and the snippets carry -C.
	code, out, errb := runIn(t, home, "-C", sub, "setup", "claude-code", "--global", "--dir", root)
	if code != ExitOK || !strings.Contains(out, "aries -C "+root+" prime --hook") || !strings.Contains(out, "--dir "+root+" --write") {
		t.Fatalf("print: exit %d\n%s%s", code, out, errb)
	}
	if len(snapshot(t, home)) != 1 {
		t.Fatal("printing wrote a file")
	}
	if code, _, errb := runIn(t, home, "setup", "claude-code", "--global", "--dir", root, "--check"); code != ExitFailure ||
		!strings.Contains(errb, "fix: run `aries setup claude-code --global --dir "+root+" --write`") {
		t.Fatalf("check before write: exit %d %s", code, errb)
	}

	// --dir is relative to -C: "." here is the checkout.
	code, out, errb = runIn(t, home, "-C", root, "setup", "claude-code", "--global", "--dir", ".", "--write")
	if code != ExitOK || strings.Count(out, ": added\n") != 4 || !strings.Contains(out, "every Claude Code session") {
		t.Fatalf("write: exit %d\n%s%s", code, out, errb)
	}
	first := snapshot(t, home)
	var mcp struct {
		Servers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(first[filepath.Join(home, ".claude.json")]), &mcp); err != nil {
		t.Fatal(err)
	}
	if s := mcp.Servers["aries"]; s.Command != "aries" || !slices.Equal(s.Args, []string{"-C", root, "mcp"}) || s.Env["ARIES_HARNESS"] != "claude-code" {
		t.Errorf("~/.claude.json's aries entry = %+v, want aries -C %s mcp", s, root)
	}
	settings := first[settingsPath]
	for _, want := range []string{"aries -C " + root + " prime --hook", "aries -C " + root + " usage --hook",
		"out=$(aries -C " + root + " guard --hook)", `"Bash(gh pr merge *)"`, `"Bash(gh api *)"`} {
		if !strings.Contains(settings, want) {
			t.Errorf("~/.claude/settings.json lacks %q:\n%s", want, settings)
		}
	}
	if strings.Contains(settings, `"allow"`) {
		t.Errorf("~/.claude/settings.json holds an allow rule:\n%s", settings)
	}
	if len(snapshot(t, root)) != 2 {
		t.Errorf("--global --dir wrote into the checkout: %v", snapshot(t, root))
	}

	code, out, _ = runIn(t, home, "setup", "claude-code", "--global", "--dir", root, "--write")
	if code != ExitOK || strings.Count(out, ": unchanged\n") != 4 {
		t.Fatalf("second write: exit %d %s", code, out)
	}
	sameFiles(t, first, snapshot(t, home))
	if code, out, errb := runIn(t, home, "setup", "claude-code", "--global", "--dir", root, "--check"); code != ExitOK || strings.Count(out, ": registered\n") != 4 {
		t.Fatalf("check: exit %d %s %s", code, out, errb)
	}
	// Plain --global is not this setup: its check names what differs.
	if code, _, errb := runIn(t, home, "setup", "claude-code", "--global", "--check"); code != ExitFailure || !strings.Contains(errb, ".claude.json") {
		t.Errorf("check without --dir: exit %d %s", code, errb)
	}

	code, out, errb = runIn(t, home, "setup", "claude-code", "--global", "--dir", root, "--remove")
	if code != ExitOK || strings.Count(out, ": removed\n") != 4 {
		t.Fatalf("remove: exit %d\n%s%s", code, out, errb)
	}
	for path, body := range snapshot(t, home) {
		if strings.Contains(body, root) {
			t.Errorf("%s still holds aries's parts after --remove:\n%s", path, body)
		}
	}
	// permissions.deny is the person's: --remove leaves it, and names
	// what it left.
	left := snapshot(t, home)[settingsPath]
	for _, want := range []string{`"Bash(gh api *)"`, `"Bash(gh pr merge *)"`} {
		if !strings.Contains(left, want) {
			t.Errorf("--remove took %s out of the person's settings:\n%s", want, left)
		}
	}
	if !strings.Contains(errb, "permissions.deny") || !strings.Contains(errb, "Bash(gh pr merge *)") {
		t.Errorf("--remove's stderr = %q, want the deny rules it left named", errb)
	}
}

// The command a fix gives with --dir is one the shell reads back as it
// was: a directory with a space or a quote is quoted.
func TestSetupGlobalDirFixQuoted(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "it's my app")
	writeFile(t, filepath.Join(root, ".aries.yaml"), testConfig)
	code, _, errb := runIn(t, t.TempDir(), "setup", "claude-code", "--global", "--dir", root, "--check")
	want := "fix: run `aries setup claude-code --global --dir '" + strings.ReplaceAll(root, "'", `'\''`) + "' --write`"
	if code != ExitFailure || !strings.Contains(errb, want) {
		t.Errorf("check: exit %d\n%s\nwant %s", code, errb, want)
	}
}

// --remove takes out what --dir wrote even when the checkout is gone, and
// plain --global --remove takes out the -C guard hook too.
func TestSetupGlobalDirRemove(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"with --dir, the checkout gone", []string{"--dir", ""}},
		{"plain --global", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, _ := repoWithConfig(t)
			home := t.TempDir()
			if code, out, errb := runIn(t, home, "setup", "claude-code", "--global", "--dir", root, "--write"); code != ExitOK {
				t.Fatalf("write: exit %d\n%s%s", code, out, errb)
			}
			if err := os.RemoveAll(root); err != nil {
				t.Fatal(err)
			}
			args := []string{"-C", t.TempDir(), "setup", "claude-code", "--global", "--remove"}
			if tc.args != nil {
				args = append(args, "--dir", root)
			}
			code, out, errb := runIn(t, home, args...)
			if code != ExitOK {
				t.Fatalf("aries %v: exit %d\n%s%s", args, code, out, errb)
			}
			for path, body := range snapshot(t, home) {
				if strings.Contains(body, root) || strings.Contains(body, "--hook") || strings.Contains(body, `"mcp"`) {
					t.Errorf("%s still holds aries's parts after aries %v:\n%s", path, args, body)
				}
			}
		})
	}
}

// --dir names one checkout for Claude Code's user scope: it needs
// --global and claude-code, and a directory holding the checkout's
// .aries.yaml.
func TestSetupGlobalDirRefusals(t *testing.T) {
	t.Parallel()
	root, sub := repoWithConfig(t)
	empty := t.TempDir()
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"without --global", []string{"setup", "claude-code", "--dir", root}, ExitUsage, "--dir needs --global"},
		{"another agent", []string{"setup", "codex", "--global", "--dir", root}, ExitUsage, "--dir is for claude-code"},
		{"--all", []string{"setup", "--all", "--global", "--dir", root}, ExitUsage, "--dir is for claude-code"},
		{"no .aries.yaml", []string{"setup", "claude-code", "--global", "--dir", empty, "--write"}, ExitFailure, ".aries.yaml not found"},
		{"not the checkout's top", []string{"setup", "claude-code", "--global", "--dir", sub, "--write"}, ExitFailure, "--dir " + root},
		{"no such directory", []string{"setup", "claude-code", "--global", "--dir", filepath.Join(empty, "gone"), "--write"}, ExitFailure, "not a directory"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			code, _, errb := runIn(t, home, append([]string{"-C", sub}, tc.args...)...)
			if code != tc.code || !strings.Contains(errb, tc.want) || !strings.Contains(errb, "fix: ") {
				t.Errorf("%v: exit %d, want %d with %q and a fix\n%s", tc.args, code, tc.code, tc.want, errb)
			}
			if files := snapshot(t, home); len(files) != 0 {
				t.Errorf("a refused setup wrote %v", files)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(root, ".claude")); err == nil {
		t.Error("a refused setup wrote into the checkout")
	}
}
