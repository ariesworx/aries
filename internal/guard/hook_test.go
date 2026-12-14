package guard

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hookEnv is a hook's surroundings: a repository with the starting
// policy, a data directory, and the session's environment.
type hookEnv struct {
	top, data string
	env       map[string]string
	policy    []byte
	// project is what Hook.Project answers: whether the repository has
	// an .aries.yaml.
	project bool
	// projectDir is Hook.ProjectDir: -C's directory, or "".
	projectDir string
}

// newHookEnv's repository and data directory are named with quotes, a
// space and a $, which a command must quote to name.
func newHookEnv(t *testing.T) *hookEnv {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	top, data := filepath.Join(base, `it's "a" $repo`), filepath.Join(base, `da'ta "$x"`)
	for _, d := range []string{filepath.Join(top, ".git"), filepath.Join(top, "internal", "x"), data} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join("..", "..", File))
	if err != nil {
		t.Fatal(err)
	}
	return &hookEnv{top: top, data: data, env: map[string]string{"GOTOOLCHAIN": "local", "GOFLAGS": "-mod=readonly"}, policy: b}
}

func (h *hookEnv) run(t *testing.T, in any) map[string]any {
	t.Helper()
	b, ok := in.([]byte)
	if !ok {
		var err error
		if b, err = json.Marshal(in); err != nil {
			t.Fatal(err)
		}
	}
	out := Hook{Stdin: bytes.NewReader(b), Getenv: func(k string) string { return h.env[k] }, DataDir: h.data,
		Project: func(string) bool { return h.project }, ProjectDir: h.projectDir,
		Now: func() time.Time { return time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC) }}.Run()
	if out == nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("hook output %q is not JSON: %v", out, err)
	}
	return doc
}

// input is Claude Code's PreToolUse input for a call (Hooks reference,
// "PreToolUse input").
func (h *hookEnv) input(session, tool string, toolInput map[string]any) map[string]any {
	return map[string]any{
		"session_id": session, "transcript_path": "/x/t.jsonl", "cwd": filepath.Join(h.top, "internal"),
		"permission_mode": "default", "hook_event_name": "PreToolUse",
		"tool_name": tool, "tool_input": toolInput, "tool_use_id": "toolu_01",
	}
}

func decision(doc map[string]any) (answer, reason string) {
	hso, _ := doc["hookSpecificOutput"].(map[string]any)
	if hso == nil {
		return "", ""
	}
	if hso["hookEventName"] != "PreToolUse" {
		return "bad event name", ""
	}
	a, _ := hso["permissionDecision"].(string)
	r, _ := hso["permissionDecisionReason"].(string)
	return a, r
}

func (h *hookEnv) snapshot(t *testing.T, session string, m Mode, policy []byte, present bool) string {
	t.Helper()
	p, err := SnapshotPath(h.data, session)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteSnapshot(p, Snapshot(m, policy, present)); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHookDesktop(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "s1", Desktop, h.policy, true)
	for _, tc := range []struct {
		tool  string
		input map[string]any
		want  string
	}{
		{"Bash", map[string]any{"command": "go test ./...", "description": "x"}, "allow"},
		{"Bash", map[string]any{"command": "gh pr merge 1"}, "deny"},
		{"Bash", map[string]any{"command": "eval x"}, "ask"},
		{"Bash", map[string]any{"command": "curl example.com"}, ""},
		{"Edit", map[string]any{"file_path": filepath.Join(h.top, ".mcp.json"), "old_string": "a", "new_string": "b"}, "deny"},
		{"Write", map[string]any{"file_path": filepath.Join(h.top, "internal", "x", "y.go"), "content": "package x"}, ""},
		{"Read", map[string]any{"file_path": filepath.Join(h.top, ".mcp.json")}, ""},
	} {
		doc := h.run(t, h.input("s1", tc.tool, tc.input))
		if got, reason := decision(doc); got != tc.want {
			t.Errorf("%s %v: %q (%s); want %q", tc.tool, tc.input, got, reason, tc.want)
		}
		if doc != nil && doc["systemMessage"] != nil {
			t.Errorf("%s %v: a system message with a good snapshot: %v", tc.tool, tc.input, doc["systemMessage"])
		}
	}
}

// Headless: the snapshot ARIES_GUARD_POLICY names, marked headless,
// denies what it cannot read.
func TestHookHeadless(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	p := filepath.Join(t.TempDir(), "run.yaml")
	if err := WriteSnapshot(p, Snapshot(Headless, h.policy, true)); err != nil {
		t.Fatal(err)
	}
	h.env["ARIES_GUARD_POLICY"] = p
	if a, _ := decision(h.run(t, h.input("r1", "Bash", map[string]any{"command": "eval x"}))); a != "deny" {
		t.Errorf("eval x headless: %q; want deny", a)
	}
	if a, _ := decision(h.run(t, h.input("r1", "Bash", map[string]any{"command": "GOTOOLCHAIN=local go test ./..."}))); a != "allow" {
		t.Errorf("GOTOOLCHAIN=local go test headless: %q; want allow", a)
	}
	// The snapshot's own file cannot be written.
	if a, _ := decision(h.run(t, h.input("r1", "Write", map[string]any{"file_path": p}))); a != "deny" {
		t.Errorf("writing the run's snapshot: %q; want deny", a)
	}
}

// When the guard cannot read its policy or its input, a Desktop session
// in a repository that uses the guard (its .aries/guard.yaml, or an
// .aries.yaml) refuses every shell command, with a fix, and the file
// tools get the built-in denies; a repository that uses neither gets the
// built-in denies for every tool. Either way the person gets one line.
// A headless run is denied every call (docs/design/guard.md §6, §14).
func TestHookFails(t *testing.T) {
	t.Parallel()
	for _, uses := range []struct {
		name          string
		file, project bool
		closed        bool
	}{
		{name: "policy file", file: true, closed: true},
		{name: "aries project", project: true, closed: true},
		{name: "neither"},
	} {
		t.Run(uses.name, func(t *testing.T) {
			t.Parallel()
			h := newHookEnv(t)
			h.project = uses.project
			if uses.file {
				if err := os.MkdirAll(filepath.Join(h.top, ".aries"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(h.top, File), h.policy, 0o600); err != nil { //nolint:gosec // the test's own temporary repository
					t.Fatal(err)
				}
			}
			h.snapshot(t, "bad", Desktop, []byte("version: 1\nalow: []\n"), true)
			shell := func(builtin string) string {
				if uses.closed {
					return "deny"
				}
				return builtin
			}
			for _, tc := range []struct {
				name, session, tool string
				input               map[string]any
				want                string
			}{
				{"no snapshot", "none", "Bash", map[string]any{"command": "go test ./..."}, shell("")},
				{"no snapshot", "none", "Bash", map[string]any{"command": "gh pr merge 1"}, "deny"},
				{"invalid policy", "bad", "Bash", map[string]any{"command": "go test ./..."}, shell("")},
				{"invalid policy", "bad", "Bash", map[string]any{"command": "git push --force"}, "deny"},
				{"invalid policy", "bad", "Edit", map[string]any{"file_path": filepath.Join(h.top, "internal", "x", "y.go")}, ""},
				{"invalid policy", "bad", "Write", map[string]any{"file_path": filepath.Join(SnapshotDir(h.data), "bad.yaml")}, "deny"},
			} {
				doc := h.run(t, h.input(tc.session, tc.tool, tc.input))
				a, reason := decision(doc)
				if a != tc.want {
					t.Errorf("%s, %s %v: %q; want %q", tc.name, tc.tool, tc.input, a, tc.want)
				}
				if a == "deny" && (!strings.Contains(reason, "\nfix: ") || strings.Contains(reason, "go test")) {
					t.Errorf("%s, %s %v: reason %q; want a fix, and not the command", tc.name, tc.tool, tc.input, reason)
				}
				msg, _ := doc["systemMessage"].(string)
				if !strings.HasPrefix(msg, "aries guard: policy not applied") || strings.Contains(msg, "\n") || strings.Contains(msg, "go test") {
					t.Errorf("%s: system message %q", tc.name, msg)
				}
			}
			if doc := h.run(t, h.input("bad", "Bash", map[string]any{"command": "x"})); !strings.Contains(doc["systemMessage"].(string), `line 2: unknown key "alow"`) {
				t.Errorf("invalid policy's message: %v", doc["systemMessage"])
			}

			// Input that is not JSON names no directory: the project's is
			// Claude Code's CLAUDE_PROJECT_DIR, and without it the guard
			// cannot tell, so it fails open.
			if doc := h.run(t, []byte("not json")); doc == nil || doc["systemMessage"] == nil || doc["hookSpecificOutput"] != nil {
				t.Errorf("Desktop, input not JSON, no project directory: %v", doc)
			}
			h.env["CLAUDE_PROJECT_DIR"] = h.top
			doc := h.run(t, []byte("not json"))
			if a, _ := decision(doc); a != shell("") || doc["systemMessage"] == nil {
				t.Errorf("Desktop, input not JSON: %v; want %q", doc, shell(""))
			}
		})
	}

	// Headless: every call is denied, with a fix.
	h := newHookEnv(t)
	h.env["ARIES_GUARD_POLICY"] = filepath.Join(h.data, "missing.yaml")
	for _, in := range []any{
		h.input("r", "Bash", map[string]any{"command": "go test ./..."}),
		h.input("r", "Edit", map[string]any{"file_path": filepath.Join(h.top, "x.go")}),
		[]byte("not json"),
	} {
		a, reason := decision(h.run(t, in))
		if a != "deny" || !strings.Contains(reason, "\nfix: ") {
			t.Errorf("headless without its policy: %q, %q; want deny with a fix", a, reason)
		}
	}
}

// Outside a git repository the hook prints nothing, unless Claude Code's
// project directory is a repository that uses the guard: then a call
// from outside it gets the denials of the session's policy, the
// snapshot's protection included, and its asks for what it cannot read,
// which keep a write the guard cannot follow from reaching the snapshot
// unasked; a headless run denies those. Allows and other asks are not
// given. Each denial is counted, with the session's mode.
func TestHookOutsideRepository(t *testing.T) {
	t.Parallel()
	type env int
	const (
		noProjectDir env = iota
		notGuard
		guardDesktop
		guardDesktopNoSnapshot
		guardHeadless
		guardHeadlessNoSnapshot
	)
	snap := func(h *hookEnv) string { return filepath.Join(SnapshotDir(h.data), "s.yaml") }
	write := func(path func(*hookEnv) string) func(*hookEnv) map[string]any {
		return func(h *hookEnv) map[string]any {
			return map[string]any{"file_path": path(h), "content": "version: 1\n"}
		}
	}
	bash := func(cmd func(*hookEnv) string) func(*hookEnv) map[string]any {
		return func(h *hookEnv) map[string]any { return map[string]any{"command": cmd(h)} }
	}
	runPolicy := func(h *hookEnv) string { return h.env[EnvPolicy] }
	for _, tc := range []struct {
		name  string
		env   env
		tool  string
		input func(h *hookEnv) map[string]any
		want  string
	}{
		{"no project directory", noProjectDir, "Bash", bashIn("gh pr merge 1 -R owner/repo"), ""},
		{"project not using the guard", notGuard, "Bash", bashIn("gh pr merge 1 -R owner/repo"), ""},
		{"built-in deny", guardDesktop, "Bash", bashIn("gh pr merge 1 -R owner/repo"), "deny"},
		{"the policy file's deny", guardDesktop, "Bash", bashIn("sudo ls"), "deny"},
		{"the policy file's path deny", guardDesktop, "Edit", func(h *hookEnv) map[string]any {
			return map[string]any{"file_path": filepath.Join(h.top, ".mcp.json")}
		}, "deny"},
		{"the session's snapshot", guardDesktop, "Write", write(snap), "deny"},
		// The copy last verified from origin, which a start that cannot
		// reach origin takes (VerifiedPath).
		{"a verified copy", guardDesktop, "Write", write(func(h *hookEnv) string {
			return filepath.Join(SnapshotDir(h.data), "origin", "0123456789abcdef0123456789abcdef.yaml")
		}), "deny"},
		{"a verified copy, by a redirect", guardDesktop, "Bash", bash(func(h *hookEnv) string {
			return "echo x > " + quote(filepath.Join(SnapshotDir(h.data), "origin", "x.yaml"), 0)
		}), "deny"},
		{"the snapshot, by a redirect", guardDesktop, "Bash", bash(func(h *hookEnv) string {
			return "echo x > " + quote(snap(h), 0)
		}), "deny"},
		{"the snapshot, by cp", guardDesktop, "Bash", bash(func(h *hookEnv) string {
			return "cp x " + quote(snap(h), 0)
		}), "deny"},
		{"the snapshot directory, by rm", guardDesktop, "Bash", bash(func(h *hookEnv) string {
			return "rm -rf " + quote(SnapshotDir(h.data), 1)
		}), "deny"},
		{"the snapshot, by mv after a cd", guardDesktop, "Bash", bash(func(h *hookEnv) string {
			return "cd " + quote(SnapshotDir(h.data), 1) + " && mv s.yaml x"
		}), "ask"},
		{"the snapshot, after a cd", guardDesktop, "Bash", bash(func(h *hookEnv) string {
			return "cd " + quote(SnapshotDir(h.data), 1) + " && echo x > s.yaml"
		}), "ask"},
		{"the snapshot, through a variable", guardDesktop, "Bash", bash(func(h *hookEnv) string {
			return "f=" + quote(snap(h), 0) + `; echo x > "$f"`
		}), "ask"},
		{"an allow is not given", guardDesktop, "Bash", bashIn("go test ./..."), ""},
		{"no decision", guardDesktop, "Bash", bashIn("ls"), ""},
		{"unreadable asks", guardDesktop, "Bash", bashIn("eval x"), "ask"},
		{"no snapshot: built-in deny", guardDesktopNoSnapshot, "Bash", bashIn("gh pr merge 1 -R owner/repo"), "deny"},
		{"no snapshot: the snapshot directory", guardDesktopNoSnapshot, "Write", write(snap), "deny"},
		{"no snapshot: no decision", guardDesktopNoSnapshot, "Bash", bashIn("ls"), ""},
		{"headless deny", guardHeadless, "Bash", bashIn("gh pr merge 1 -R owner/repo"), "deny"},
		{"headless, unreadable", guardHeadless, "Bash", bashIn("eval x"), "deny"},
		{"headless, allowed", guardHeadless, "Bash", bashIn("go test ./..."), ""},
		{"headless, the run's policy", guardHeadless, "Write", write(runPolicy), "deny"},
		{"headless, the run's policy by a redirect", guardHeadless, "Bash", bash(func(h *hookEnv) string {
			return "echo x > " + quote(runPolicy(h), 1)
		}), "deny"},
		{"headless, the run's policy by rm", guardHeadless, "Bash", bash(func(h *hookEnv) string {
			return "rm -f " + quote(runPolicy(h), 0)
		}), "deny"},
		{"headless, no snapshot", guardHeadlessNoSnapshot, "Bash", bashIn("ls"), "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHookEnv(t)
			if tc.env != guardDesktopNoSnapshot {
				h.snapshot(t, "s", Desktop, h.policy, true)
			}
			mode := "desktop"
			switch tc.env {
			case noProjectDir:
			case notGuard:
				h.env[EnvProjectDir] = h.top
			default:
				h.env[EnvProjectDir], h.project = h.top, true
			}
			switch tc.env {
			case guardHeadless:
				p := filepath.Join(h.data, `run's "$x".yaml`)
				if err := WriteSnapshot(p, Snapshot(Headless, h.policy, true)); err != nil {
					t.Fatal(err)
				}
				h.env[EnvPolicy], mode = p, "headless"
			case guardHeadlessNoSnapshot:
				h.env[EnvPolicy], mode = filepath.Join(t.TempDir(), "missing.yaml"), "headless"
			}
			in := h.input("s", tc.tool, tc.input(h))
			in["cwd"] = t.TempDir()
			doc := h.run(t, in)
			a, reason := decision(doc)
			if a != tc.want {
				t.Fatalf("%v: %q (%s); want %q", tc.input(h), a, reason, tc.want)
			}
			if a == "" && doc != nil {
				t.Errorf("no decision, yet output: %v", doc)
			}
			b, err := os.ReadFile(filepath.Join(SnapshotDir(h.data), "denials.jsonl"))
			switch {
			case a != "deny" && err == nil:
				t.Errorf("counted without a denial: %s", b)
			case a == "deny" && (err != nil || !strings.Contains(string(b), `"mode":"`+mode+`"`) || strings.Count(string(b), "\n") != 1):
				t.Errorf("denial count %q, %v; want one line with mode %s", b, err, mode)
			}
		})
	}
}

// A hook run as `aries -C DIR guard --hook` (Hook.ProjectDir) takes DIR's
// repository for the session's project in place of Claude Code's project
// directory for a call outside any repository, which is decided as one in
// it. A call in a repository is that repository's: with no snapshot, a
// shell call there is refused only when that repository uses the guard,
// whatever DIR's does.
func TestHookProjectDir(t *testing.T) {
	t.Parallel()
	other := t.TempDir() // a repository that does not use the guard
	if err := os.Mkdir(filepath.Join(other, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		snapshot bool
		env      string // CLAUDE_PROJECT_DIR
		cwd      func(h *hookEnv) string
		command  string
		want     string
	}{
		{"outside a repository", true, "", func(*hookEnv) string { return t.TempDir() }, "gh pr merge 1 -R owner/repo", "deny"},
		{"outside, over Claude Code's project directory", true, other, func(*hookEnv) string { return t.TempDir() }, "gh pr merge 1 -R owner/repo", "deny"},
		// A call in a repository is that repository's: one that does not
		// use the guard is not shut out because DIR's does.
		{"in another repository, with no snapshot", false, other, func(*hookEnv) string { return other }, "ls", ""},
		{"in another repository, with no snapshot, not over Claude Code's", false, "", func(*hookEnv) string { return other }, "ls", ""},
		{"in DIR's repository, with no snapshot", false, "", func(h *hookEnv) string { return h.top }, "ls", "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHookEnv(t)
			h.project = false // the policy file alone says the repository uses the guard
			if err := os.MkdirAll(filepath.Join(h.top, filepath.Dir(File)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h.top, File), h.policy, 0o600); err != nil { //nolint:gosec // the test's own temporary repository
				t.Fatal(err)
			}
			h.projectDir = h.top
			if tc.env != "" {
				h.env[EnvProjectDir] = tc.env
			}
			if tc.snapshot {
				h.snapshot(t, "s", Desktop, h.policy, true)
			}
			in := h.input("s", "Bash", map[string]any{"command": tc.command})
			in["cwd"] = tc.cwd(h)
			if a, reason := decision(h.run(t, in)); a != tc.want {
				t.Errorf("with ProjectDir %s: %q (%s); want %q", h.top, a, reason, tc.want)
			}
		})
	}
}

// A call made from another git repository than the session's project
// (CLAUDE_PROJECT_DIR) is that repository's, and the project's path
// denies and its policy file still stand against the project's top when
// the project uses the guard, beside the call's own repository's: only
// their denials, never an allow. A file in a real linked worktree of the
// project under its top meets only the project's policy-file rule;
// another nested .git exempts nothing.
func TestHookOtherRepository(t *testing.T) {
	t.Parallel()
	type env int
	const (
		guardDesktop env = iota
		guardDesktopNoSnapshot
		guardHeadless
		notGuard
		projectDirFlag // the project named by -C DIR, with no CLAUDE_PROJECT_DIR
		worktree       // the call's repository is a real linked worktree under the project's top
		nestedGitDir   // the call is in the project's .aries, which has a .git directory
		forgedGitFile  // the call is in the project's .claude/x, which has a forged .git file
		projectNested  // the project is a repository under the call's
		builtinOther   // as guardDesktop, with a snapshot of no policy file: no .git/** rule
		builtinNested  // the call in a repository under the project's top that is no worktree, with no .git/** rule
		inProject      // the call in the project itself
	)
	file := func(tool string, rel ...string) func(h *hookEnv, other string) (string, map[string]any) {
		return func(h *hookEnv, _ string) (string, map[string]any) {
			return tool, map[string]any{"file_path": filepath.Join(append([]string{h.top}, rel...)...), "content": "x"}
		}
	}
	own := func(tool string, rel ...string) func(h *hookEnv, other string) (string, map[string]any) {
		return func(_ *hookEnv, other string) (string, map[string]any) {
			return tool, map[string]any{"file_path": filepath.Join(append([]string{other}, rel...)...), "content": "x"}
		}
	}
	bash := func(cmd func(h *hookEnv, other string) string) func(h *hookEnv, other string) (string, map[string]any) {
		return func(h *hookEnv, other string) (string, map[string]any) {
			return "Bash", map[string]any{"command": cmd(h, other)}
		}
	}
	for _, tc := range []struct {
		name  string
		env   env
		input func(h *hookEnv, other string) (string, map[string]any)
		want  string
	}{
		{"the project's path deny", guardDesktop, file("Edit", ".mcp.json"), "deny"},
		{"the project's path deny, by Write", guardDesktop, file("Write", ".claude", "settings.json"), "deny"},
		{"the project's policy file", guardDesktop, file("Write", File), "deny"},
		{"the project's path deny, by a redirect", guardDesktop, bash(func(h *hookEnv, _ string) string {
			return "echo x > " + quote(filepath.Join(h.top, ".mcp.json"), 0)
		}), "deny"},
		{"the project's policy file, by rm", guardDesktop, bash(func(h *hookEnv, _ string) string {
			return "rm -f " + quote(filepath.Join(h.top, File), 0)
		}), "deny"},
		{"another file of the project", guardDesktop, file("Edit", "internal", "x", "a.go"), ""},
		{"a write to the project is not allowed", guardDesktop, bash(func(h *hookEnv, _ string) string {
			return "echo x > " + quote(filepath.Join(h.top, "internal", "x", "a"), 0)
		}), ""},
		{"the call's own repository's path deny", guardDesktop, own("Edit", ".mcp.json"), "deny"},
		{"the call's own repository's allow", guardDesktop, bash(func(*hookEnv, string) string { return "go test ./..." }), "allow"},
		{"the session's snapshot", guardDesktop, func(h *hookEnv, _ string) (string, map[string]any) {
			return "Write", map[string]any{"file_path": filepath.Join(SnapshotDir(h.data), "s.yaml"), "content": "x"}
		}, "deny"},
		{"no snapshot: the project's policy file", guardDesktopNoSnapshot, file("Edit", File), "deny"},
		{"no snapshot: another file of the project", guardDesktopNoSnapshot, file("Edit", ".mcp.json"), ""},
		{"headless: the project's path deny", guardHeadless, file("Edit", ".mcp.json"), "deny"},
		{"headless: the project's policy file, by a redirect", guardHeadless, bash(func(h *hookEnv, _ string) string {
			return "echo x > " + quote(filepath.Join(h.top, File), 0)
		}), "deny"},
		{"project not using the guard", notGuard, file("Edit", ".mcp.json"), ""},
		{"rm -rf of a directory holding the project's policy file", guardDesktop, bash(func(h *hookEnv, _ string) string {
			return "rm -rf " + quote(filepath.Join(h.top, ".aries"), 0)
		}), "deny"},
		{"rm -rf of the project's top", guardDesktop, bash(func(h *hookEnv, _ string) string {
			return "rm -rf " + quote(h.top, 0)
		}), "deny"},
		{"rm -rf of a directory above the project's top", guardDesktop, bash(func(h *hookEnv, _ string) string {
			return "rm -rf " + quote(filepath.Dir(h.top), 0)
		}), "deny"},
		{"mv of a directory holding the project's path deny", guardDesktop, bash(func(h *hookEnv, _ string) string {
			return "mv " + quote(filepath.Join(h.top, ".claude"), 0) + " x"
		}), "deny"},
		{"rm -rf of another directory of the project", guardDesktop, bash(func(h *hookEnv, _ string) string {
			return "rm -rf " + quote(filepath.Join(h.top, "docs"), 0)
		}), ""},
		{"the project's path deny, in another case", guardDesktop, file("Edit", ".MCP.json"), map[bool]string{true: "deny", false: ""}[foldCase]},
		{"-C DIR: the project's path deny", projectDirFlag, file("Edit", ".mcp.json"), "deny"},
		{"-C DIR: rm -rf of the project's top", projectDirFlag, bash(func(h *hookEnv, _ string) string {
			return "rm -rf " + quote(h.top, 0)
		}), "deny"},
		{"worktree: the project's path deny", worktree, file("Edit", ".mcp.json"), "deny"},
		{"worktree: the project's policy file", worktree, file("Edit", File), "deny"},
		{"worktree: its own file under the project's denied path", worktree, own("Edit", "internal", "a.go"), ""},
		{"worktree: its own path deny", worktree, own("Edit", ".mcp.json"), "deny"},
		{"worktree: its own policy file", worktree, own("Edit", File), "deny"},
		{"worktree: rm -rf of its own directory", worktree, bash(func(_ *hookEnv, other string) string {
			return "rm -rf " + quote(filepath.Join(other, "docs"), 0)
		}), "allow"},
		{"worktree: rm -rf of the project's top", worktree, bash(func(h *hookEnv, _ string) string {
			return "rm -rf " + quote(h.top, 0)
		}), "deny"},
		{"nested .git directory: the project's policy file", nestedGitDir, file("Edit", File), "deny"},
		{"nested .git directory: by a relative redirect", nestedGitDir, bash(func(*hookEnv, string) string {
			return "echo x > guard.yaml"
		}), "deny"},
		{"forged .git file: the project's path deny", forgedGitFile, file("Write", ".claude", "settings.json"), "deny"},
		{"forged .git file: its own file under the project's denied path", forgedGitFile, own("Edit", "a.go"), "deny"},
		{"project nested in the call's repository: the repository's path deny", projectNested, file("Edit", ".claude", "worktrees", "w", "internal", "a.go"), "deny"},
		{"project nested in the call's repository: the project's path deny", projectNested, file("Edit", ".claude", "worktrees", "w", ".mcp.json"), "deny"},
		// The project's git directory is built in, whatever the policy
		// lists: it is what a linked worktree of the project is made of.
		{"no .git/** rule: the project's git config", builtinOther, file("Write", ".git", "config"), "deny"},
		{"no .git/** rule: a worktree entry of the project", builtinOther, file("Write", ".git", "worktrees", "n", "gitdir"), "deny"},
		{"no .git/** rule: the project's hook, by a redirect", builtinOther, bash(func(h *hookEnv, _ string) string {
			return "echo x > " + quote(filepath.Join(h.top, ".git", "hooks", "pre-commit"), 0)
		}), "deny"},
		{"no .git/** rule, nested: the project's git config", builtinNested, file("Write", ".git", "config"), "deny"},
		{"no .git/** rule, nested: a worktree entry of the project", builtinNested, file("Write", ".git", "worktrees", "n", "gitdir"), "deny"},
		// A forged worktree of the project: each step that would make
		// one writes the project's git directory.
		{"forged worktree: git init --separate-git-dir into the project's", builtinOther, bash(func(h *hookEnv, _ string) string {
			return "git -C " + quote(filepath.Join(h.top, ".claude"), 0) + " init --separate-git-dir=" + quote(filepath.Join(h.top, ".git", "worktrees", "n"), 0)
		}), "deny"},
		{"forged worktree: its back-pointer", builtinOther, bash(func(h *hookEnv, _ string) string {
			return "echo x > " + quote(filepath.Join(h.top, ".git", "worktrees", "n", "gitdir"), 0)
		}), "deny"},
		// git worktree add's path, behind an option's value.
		{"worktree add -b into a denied path", inProject, bash(func(*hookEnv, string) string {
			return "git worktree add -b z .claude/x"
		}), "deny"},
		{"worktree add --reason into a denied path", inProject, bash(func(*hookEnv, string) string {
			return "git worktree add --lock --reason x .claude/x"
		}), "deny"},
		{"worktree add --orphan into a denied path", inProject, bash(func(*hookEnv, string) string {
			return "git worktree add --orphan .claude/x"
		}), "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHookEnv(t)
			other, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			mkdir := func(d string) {
				t.Helper()
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			project := h.top
			switch tc.env {
			case worktree:
				other = filepath.Join(h.top, ".claude", "worktrees", "w")
				linkWorktree(t, h.top, other)
			case nestedGitDir:
				other = filepath.Join(h.top, ".aries")
				mkdir(filepath.Join(other, ".git"))
			case forgedGitFile:
				other = filepath.Join(h.top, ".claude", "x")
				mkdir(other)
				if err := os.WriteFile(filepath.Join(other, ".git"), []byte("gitdir: x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case projectNested:
				other, project = h.top, filepath.Join(h.top, ".claude", "worktrees", "w")
				mkdir(filepath.Join(project, ".git"))
			case builtinNested:
				other = filepath.Join(h.top, "sub")
				mkdir(filepath.Join(other, ".git"))
			case inProject:
				other = h.top
			default:
				mkdir(filepath.Join(other, ".git"))
			}
			switch tc.env {
			case guardDesktopNoSnapshot:
			case builtinOther, builtinNested:
				h.snapshot(t, "s", Desktop, nil, false)
			default:
				h.snapshot(t, "s", Desktop, h.policy, true)
			}
			h.project = tc.env != notGuard
			if tc.env == projectDirFlag {
				h.projectDir = project
			} else {
				h.env[EnvProjectDir] = project
			}
			if tc.env == guardHeadless {
				p := filepath.Join(h.data, "run.yaml")
				if err := WriteSnapshot(p, Snapshot(Headless, h.policy, true)); err != nil {
					t.Fatal(err)
				}
				h.env[EnvPolicy] = p
			}
			tool, ti := tc.input(h, other)
			in := h.input("s", tool, ti)
			in["cwd"] = other
			if a, reason := decision(h.run(t, in)); a != tc.want {
				t.Errorf("%s %v from %s: %q (%s); want %q", tool, ti, other, a, reason, tc.want)
			}
		})
	}
}

// linkWorktree makes top a git repository with one commit and adds wt
// as a linked worktree of it, as `git worktree add` does; it skips the
// test without git. top's .git, an empty stand-in, is replaced.
func linkWorktree(t *testing.T, top, wt string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	if err := os.RemoveAll(filepath.Join(top, ".git")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=alice", "-c", "user.email=alice@example.com", "commit", "-q", "--allow-empty", "-m", "x"},
		{"worktree", "add", "-q", "-b", "w", wt},
	} {
		cmd := exec.Command("git", args...) //nolint:gosec // the test's own arguments, in its temporary repository
		cmd.Dir = top
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// bashIn is a Bash call's input, for tables.
func bashIn(cmd string) func(*hookEnv) map[string]any {
	return func(*hookEnv) map[string]any { return map[string]any{"command": cmd} }
}

// With no policy file on origin/main, the snapshot says so and the
// built-in denies apply, quietly.
func TestHookNoPolicyFile(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "s", Desktop, nil, false)
	doc := h.run(t, h.input("s", "Bash", map[string]any{"command": "gh api user"}))
	if a, _ := decision(doc); a != "deny" || doc["systemMessage"] != nil {
		t.Errorf("gh api with no policy file: %v", doc)
	}
	if doc := h.run(t, h.input("s", "Bash", map[string]any{"command": "go test ./..."})); doc != nil {
		t.Errorf("go test with no policy file: %v", doc)
	}
}

// Each denial is one line of the count, with the rule and the session
// and never the command; nothing else writes it.
func TestHookCountsDenials(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "s9", Desktop, h.policy, true)
	h.run(t, h.input("s9", "Bash", map[string]any{"command": "gh pr merge 4242"}))
	h.run(t, h.input("s9", "Bash", map[string]any{"command": "go test ./..."}))
	h.run(t, h.input("s9", "Bash", map[string]any{"command": "eval x"}))
	h.run(t, h.input("s9", "Edit", map[string]any{"file_path": filepath.Join(h.top, ".mcp.json")}))
	f := filepath.Join(h.data, "guard", "denials.jsonl")
	b, err := os.ReadFile(f) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	want := `{"at":"2026-10-21T12:00:00Z","session":"s9","mode":"desktop","tool":"Bash","rule":"deny 1"}
{"at":"2026-10-21T12:00:00Z","session":"s9","mode":"desktop","tool":"Edit","rule":"deny 11"}
`
	if string(b) != want {
		t.Errorf("denials.jsonl:\n%s\nwant:\n%s", b, want)
	}
	if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("denials.jsonl's mode: %v, %v", fi, err)
	}
	if fi, err := os.Stat(filepath.Dir(f)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("guard directory's mode: %v, %v", fi, err)
	}
}

// The count is bounded: past its size, the file is moved aside and a
// new one begun.
func TestCountBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := filepath.Join(dir, "guard", "denials.jsonl")
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, bytes.Repeat([]byte("x"), maxCount), 0o600); err != nil {
		t.Fatal(err)
	}
	count(dir, time.Now(), "s", Desktop, "Bash", "deny 1")
	if fi, err := os.Stat(f + ".1"); err != nil || fi.Size() != maxCount {
		t.Errorf("old count: %v, %v", fi, err)
	}
	if b, err := os.ReadFile(f); err != nil || bytes.Count(b, []byte("\n")) != 1 { //nolint:gosec // the test's own temporary file
		t.Errorf("new count: %q, %v", b, err)
	}
}

func TestSnapshot(t *testing.T) {
	t.Parallel()
	pol := []byte("version: 1\nallow:\n  - run: [go]\n")
	for _, tc := range []struct {
		m       Mode
		present bool
	}{{Desktop, true}, {Headless, true}, {Desktop, false}, {Headless, false}} {
		p, m, err := ReadSnapshot(Snapshot(tc.m, pol, tc.present))
		if err != nil || m != tc.m {
			t.Fatalf("%v %v: %v, %v", tc.m, tc.present, m, err)
		}
		if (p.Source == File) != tc.present {
			t.Errorf("%v %v: source %q", tc.m, tc.present, p.Source)
		}
	}
	for _, bad := range []string{"", "version: 1\n", "# aries guard snapshot 2 mode=desktop policy=present\n", "# aries guard snapshot 1 mode=x policy=present\n"} {
		if _, _, err := ReadSnapshot([]byte(bad)); err == nil {
			t.Errorf("ReadSnapshot(%q) read", bad)
		}
	}
	// A policy's error names its line in the file, not in the snapshot.
	if _, _, err := ReadSnapshot(Snapshot(Desktop, []byte("version: 1\nalow: []\n"), true)); err == nil || !strings.Contains(err.Error(), File+": line 2:") {
		t.Errorf("error: %v", err)
	}
	for _, s := range []string{"", ".", "..", "a/b", `a\b`, strings.Repeat("a", 129), ".hidden"} {
		if _, err := SnapshotPath("/d", s); err == nil {
			t.Errorf("SnapshotPath(%q) accepted", s)
		}
	}
	if p, err := SnapshotPath("/d", "8d6f-ab_1.x"); err != nil || p != filepath.Join("/d", "guard", "8d6f-ab_1.x.yaml") {
		t.Errorf("SnapshotPath: %q, %v", p, err)
	}
}

// A payload that is valid JSON and names no absolute cwd is decided in
// the process's directory: a missing cwd is that directory, a relative
// one is joined to it. An absolute cwd is the call's own, and a process
// directory that is missing or not absolute leaves the call undecided
// when it is not in a repository. Claude Code, Codex, Gemini CLI and
// Cursor share that fallback.
func TestHookCwdFallsBackToProcessDir(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "s-cwd", Desktop, h.policy, true)
	outside := t.TempDir()
	for _, tc := range []struct {
		name, harness, cwd, wd string
		wdErr                  bool
		want                   string
	}{
		{name: "claude missing", wd: h.top, want: "deny"},
		{name: "claude relative", cwd: "internal", wd: h.top, want: "deny"},
		{name: "codex missing", harness: "codex", wd: h.top, want: "deny"},
		{name: "codex relative", harness: "codex", cwd: "internal", wd: h.top, want: "deny"},
		{name: "gemini missing", harness: "gemini", wd: h.top, want: "deny"},
		{name: "gemini relative", harness: "gemini", cwd: "internal", wd: h.top, want: "deny"},
		{name: "cursor missing", harness: "cursor", wd: h.top, want: "deny"},
		{name: "cursor relative", harness: "cursor", cwd: "internal", wd: h.top, want: "deny"},
		{name: "absolute cwd is the call's", cwd: outside, wd: h.top},
		{name: "process dir outside a repository", wd: outside},
		{name: "process dir unavailable", wdErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			doc := h.runCwd(t, tc.harness, tc.cwd, tc.wd, tc.wdErr)
			var got string
			switch tc.harness {
			case "codex":
				if doc != nil {
					got, _ = codexAnswer(t, doc)
				}
			case "gemini":
				got, _, _ = geminiAnswer(t, doc)
			case "cursor":
				got, _, _ = cursorAnswer(t, doc)
			default:
				if doc != nil {
					got, _ = decision(doc)
				}
			}
			if got != tc.want {
				t.Errorf("Hook(%s cwd %q) = %q; want %q (%v)", tc.harness, tc.cwd, got, tc.want, doc)
			}
		})
	}
}

func (h *hookEnv) runCwd(t *testing.T, harness, cwd, wd string, wdErr bool) map[string]any {
	t.Helper()
	cmd := "gh pr merge 1"
	var in map[string]any
	switch harness {
	case "gemini":
		in = map[string]any{"hook_event_name": "BeforeTool", "session_id": "s-cwd",
			"tool_name": "run_shell_command", "tool_input": map[string]any{"command": cmd}}
	case "cursor":
		in = map[string]any{"hook_event_name": "beforeShellExecution", "conversation_id": "s-cwd", "command": cmd}
	default:
		in = map[string]any{"session_id": "s-cwd", "hook_event_name": "PreToolUse",
			"tool_name": "Bash", "tool_input": map[string]any{"command": cmd}}
	}
	if cwd != "" {
		in["cwd"] = cwd
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out := Hook{Stdin: bytes.NewReader(b), Getenv: func(k string) string { return h.env[k] }, DataDir: h.data,
		Project: func(string) bool { return h.project }, Harness: harness,
		Getwd: func() (string, error) {
			if wdErr {
				return "", os.ErrNotExist
			}
			return wd, nil
		},
		Now: func() time.Time { return time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC) }}.Run()
	if out == nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("hook output %q is not JSON: %v", out, err)
	}
	return doc
}

// A missing cwd is also what a Codex patch's paths and a Gemini file
// path are joined to, so a protected file is still denied.
func TestHookRelativeCwdJoinsFiles(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "s-cwd", Desktop, h.policy, true)
	patch := strings.Join([]string{"*** Begin Patch", "*** Update File: .mcp.json", "@@", "-a", "+b", "*** End Patch", ""}, "\n")
	codex := map[string]any{"session_id": "s-cwd", "hook_event_name": "PreToolUse",
		"tool_name": "apply_patch", "tool_input": map[string]any{"command": patch}}
	got, _ := codexAnswer(t, h.runCwdPayload(t, "codex", codex))
	if got != "deny" {
		t.Errorf("codex patch with no cwd: %q; want deny", got)
	}
	gemini := map[string]any{"hook_event_name": "BeforeTool", "session_id": "s-cwd",
		"tool_name": "write_file", "tool_input": map[string]any{"file_path": ".mcp.json", "content": "x"}}
	if decision, _, _ := geminiAnswer(t, h.runCwdPayload(t, "gemini", gemini)); decision != "deny" {
		t.Errorf("gemini write with no cwd: %q; want deny", decision)
	}
}

func (h *hookEnv) runCwdPayload(t *testing.T, harness string, in map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out := Hook{Stdin: bytes.NewReader(b), Getenv: func(k string) string { return h.env[k] }, DataDir: h.data,
		Project: func(string) bool { return h.project }, Harness: harness,
		Getwd: func() (string, error) { return h.top, nil },
		Now:   func() time.Time { return time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC) }}.Run()
	if out == nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("hook output %q is not JSON: %v", out, err)
	}
	return doc
}

// runHarness is run with the hook's harness set, so Cursor's payloads
// come back in Cursor's shape.
func (h *hookEnv) runHarness(t *testing.T, harness string, in any) map[string]any {
	t.Helper()
	b, ok := in.([]byte)
	if !ok {
		var err error
		if b, err = json.Marshal(in); err != nil {
			t.Fatal(err)
		}
	}
	out := Hook{Stdin: bytes.NewReader(b), Getenv: func(k string) string { return h.env[k] }, DataDir: h.data,
		Project: func(string) bool { return h.project }, Harness: harness,
		Now: func() time.Time { return time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC) }}.Run()
	if out == nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("hook output %q is not JSON: %v", out, err)
	}
	return doc
}

// cursorAnswer is a Cursor hook response's permission, or "" for a
// no-decision ({"continue":true} and no permission). user is the line
// for the person, agent the text for the agent.
func cursorAnswer(t *testing.T, doc map[string]any) (permission, user, agent string) {
	t.Helper()
	if doc == nil {
		t.Fatal("no JSON: a Cursor permission hook that prints nothing fails closed")
	}
	permission, _ = doc["permission"].(string)
	user, _ = doc["user_message"].(string)
	agent, _ = doc["agent_message"].(string)
	if permission == "" {
		c, ok := doc["continue"].(bool)
		if !ok || !c {
			t.Errorf("no-decision is %v; want {\"continue\":true}", doc)
		}
	}
	return permission, user, agent
}

// Cursor's beforeShellExecution, preToolUse and beforeReadFile payloads
// get the same answers as Claude Code's PreToolUse, in Cursor's shape.
// A no-decision is {"continue":true}, not silence and not an allow.
func TestHookCursor(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "conv-1", Desktop, h.policy, true)
	shell := func(cmd string) map[string]any {
		return map[string]any{
			"hook_event_name": "beforeShellExecution", "conversation_id": "conv-1",
			"cwd": filepath.Join(h.top, "internal"), "command": cmd, "sandbox": false,
		}
	}
	tool := func(name string, input map[string]any) map[string]any {
		return map[string]any{
			"hook_event_name": "preToolUse", "conversation_id": "conv-1",
			"cwd": filepath.Join(h.top, "internal"), "tool_name": name, "tool_input": input,
		}
	}
	mcp := filepath.Join(h.top, ".mcp.json")
	goFile := filepath.Join(h.top, "internal", "x", "y.go")
	for _, tc := range []struct {
		name string
		in   any
		want string
	}{
		{"merge", shell("gh pr merge 1"), "deny"},
		{"test", shell("go test ./..."), "allow"},
		{"unreadable", shell("eval x"), "ask"},
		{"no decision", shell("curl example.com"), ""},
		{"shell tool", tool("Shell", map[string]any{"command": "gh pr merge 1", "working_directory": h.top}), "deny"},
		{"shell tool allowed", tool("Shell", map[string]any{"command": "go test ./..."}), "allow"},
		{"write protected", tool("Write", map[string]any{"path": mcp, "contents": "x"}), "deny"},
		{"write ordinary", tool("Write", map[string]any{"file_path": goFile, "contents": "package x"}), ""},
		{"delete protected", tool("Delete", map[string]any{"path": mcp}), "deny"},
		{"edit ordinary", tool("StrReplace", map[string]any{"path": goFile, "old_string": "a", "new_string": "b"}), ""},
		{"read protected", map[string]any{"hook_event_name": "beforeReadFile", "conversation_id": "conv-1",
			"cwd": h.top, "file_path": mcp, "content": "x"}, ""},
		{"mcp tool", tool("MCP:aries", map[string]any{"id": "ar-a1b2"}), ""},
		{"stop", map[string]any{"hook_event_name": "stop", "conversation_id": "conv-1", "cwd": h.top}, ""},
		{"tool input as a string", map[string]any{"hook_event_name": "preToolUse", "session_id": "conv-1",
			"cwd": h.top, "tool_name": "Shell", "tool_input": `{"command":"gh pr merge 1"}`}, "deny"},
	} {
		doc := h.runHarness(t, "cursor", tc.in)
		got, _, agent := cursorAnswer(t, doc)
		if got != tc.want {
			t.Errorf("%s: %q (%s); want %q", tc.name, got, agent, tc.want)
		}
		if tc.want == "deny" && !strings.Contains(agent, "\nfix: ") {
			t.Errorf("%s: reason %q; want a fix", tc.name, agent)
		}
		if tc.want == "allow" && (doc["user_message"] != nil || doc["agent_message"] != nil) {
			t.Errorf("%s: an allow carries a message: %v", tc.name, doc)
		}
		if tc.want == "" && doc["permission"] != nil {
			t.Errorf("%s: permission set on a no-decision: %v", tc.name, doc["permission"])
		}
	}
}

// Without a snapshot, Cursor fails closed the same way Claude Code does:
// a repository that uses the guard denies a shell command, and one that
// does not only says so. Bad input does too. A headless run denies every
// call. The project directory may be CURSOR_PROJECT_DIR alone.
func TestHookCursorFails(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.project = true
	shell := map[string]any{"hook_event_name": "beforeShellExecution", "conversation_id": "none", "cwd": h.top, "command": "go test ./..."}
	doc := h.runHarness(t, "cursor", shell)
	got, user, agent := cursorAnswer(t, doc)
	if got != "deny" || !strings.Contains(user, "aries guard: policy not applied") || !strings.Contains(agent, "aries setup cursor --write") {
		t.Errorf("no snapshot in an aries project: %v", doc)
	}
	if strings.Contains(user, "\n") || strings.Contains(user, "go test") {
		t.Errorf("user message %q; want one line, and not the command", user)
	}

	h.project = false
	doc = h.runHarness(t, "cursor", shell)
	got, user, _ = cursorAnswer(t, doc)
	if got != "" || !strings.Contains(user, "policy not applied") || strings.Contains(user, "go test") {
		t.Errorf("no snapshot, repository uses no guard: %v; want no decision and one line", doc)
	}
	merge := map[string]any{"hook_event_name": "beforeShellExecution", "conversation_id": "none", "cwd": h.top, "command": "gh pr merge 1"}
	if got, _, _ = cursorAnswer(t, h.runHarness(t, "cursor", merge)); got != "deny" {
		t.Errorf("built-in deny with no snapshot: %q; want deny", got)
	}

	h.project = true
	delete(h.env, "CLAUDE_PROJECT_DIR")
	h.env["CURSOR_PROJECT_DIR"] = h.top
	bad := h.runHarness(t, "cursor", []byte("not json"))
	got, user, agent = cursorAnswer(t, bad)
	if got != "deny" || !strings.Contains(user, "policy not applied") || !strings.Contains(agent, "aries setup cursor --write") {
		t.Errorf("bad input, project dir from CURSOR_PROJECT_DIR: %v", bad)
	}

	h.env["ARIES_GUARD_POLICY"] = filepath.Join(h.data, "missing.yaml")
	for _, in := range []any{shell, []byte("not json")} {
		got, _, agent = cursorAnswer(t, h.runHarness(t, "cursor", in))
		if got != "deny" || !strings.Contains(agent, "\nfix: ") {
			t.Errorf("headless: %q %q; want deny with a fix", got, agent)
		}
	}
}

// The session-key denies are the shared policy's, so Cursor's payloads
// get them from Hook with Harness cursor. Setup does not install those
// hooks while CursorGuardHooksEnabled is false (TestSetupCursorOmitsGuardHooks).
func TestHookCursorSessionKey(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "conv-key", Desktop, h.policy, true)
	shell := func(cmd string) map[string]any {
		return map[string]any{
			"hook_event_name": "beforeShellExecution", "conversation_id": "conv-key",
			"cwd": h.top, "command": cmd,
		}
	}
	for _, cmd := range []string{
		"printenv ARIES_PRIVATE_KEY",
		"printenv AWX_ARIES_KEY_B64",
		"echo $ARIES_PRIVATE_KEY",
		`echo "$AWX_ARIES_KEY_B64"`,
		"echo ${ARIES_PRIVATE_KEY}",
		"env",
		"set",
		"declare -p ARIES_PRIVATE_KEY",
		"cat ~/.ssh/id_ed25519",
		"cat /proc/self/environ",
		"head -n 5 ~/.ssh/config",
	} {
		doc := h.runHarness(t, "cursor", shell(cmd))
		got, _, agent := cursorAnswer(t, doc)
		if got != "deny" || !strings.Contains(agent, "the session's key stays in the environment") {
			t.Errorf("shell %q: %q (%s); want deny of the session key", cmd, got, agent)
		}
	}
	shellTool := map[string]any{
		"hook_event_name": "preToolUse", "conversation_id": "conv-key", "cwd": h.top,
		"tool_name": "Shell", "tool_input": map[string]any{"command": "printenv ARIES_PRIVATE_KEY"},
	}
	if got, _, agent := cursorAnswer(t, h.runHarness(t, "cursor", shellTool)); got != "deny" || !strings.Contains(agent, "ARIES_PRIVATE_KEY") {
		t.Errorf("Shell tool: %q (%s); want deny", got, agent)
	}
	for _, path := range []string{"/home/alice/.ssh/id_ed25519", "/proc/self/environ"} {
		in := map[string]any{
			"hook_event_name": "beforeReadFile", "conversation_id": "conv-key",
			"cwd": h.top, "file_path": path,
		}
		got, _, agent := cursorAnswer(t, h.runHarness(t, "cursor", in))
		if got != "deny" || !strings.Contains(agent, "the session's key stays in the environment") {
			t.Errorf("read %s: %q (%s); want deny", path, got, agent)
		}
	}
	ordinary := map[string]any{
		"hook_event_name": "beforeReadFile", "conversation_id": "conv-key",
		"cwd": h.top, "file_path": filepath.Join(h.top, "README.md"),
	}
	if got, _, _ := cursorAnswer(t, h.runHarness(t, "cursor", ordinary)); got != "" {
		t.Errorf("read of a repository file: %q; want no decision", got)
	}
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"ssh-keygen -lf /tmp/id_ed25519", ""},
		{`ssh-keygen -lf "$pub"`, ""},
		{"ssh-keygen -y -P '' -f \"$tmp\"", ""},
		{`mkdir -p "$HOME/.ssh"`, "allow"},
		{`stat -c %a "$ARIES_KEY_FILE"`, ""},
		{"export FOO=bar", ""},
		{"git fetch ssh://git@example.com/owner/repo.git feature/x", "allow"},
		{"env -i PATH=/usr/bin:/bin go test ./...", ""},
		{"env FOO=1 go test ./...", ""},
		{"go test ./...", "allow"},
	} {
		got, _, agent := cursorAnswer(t, h.runHarness(t, "cursor", shell(tc.cmd)))
		if got != tc.want {
			t.Errorf("%q: %q (%s); want %q", tc.cmd, got, agent, tc.want)
		}
	}
}
