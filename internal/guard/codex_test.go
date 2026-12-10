package guard

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// codexInput is Codex's PreToolUse input for a call: Claude Code's shape,
// with the patch as tool_input.command for apply_patch
// (docs/codex-cli-setup.md, Guard).
func (h *hookEnv) codexInput(session, tool, command string) map[string]any {
	return map[string]any{
		"session_id": session, "turn_id": "turn-1", "transcript_path": "/x/rollout.jsonl",
		"cwd": filepath.Join(h.top, "internal"), "model": "m", "permission_mode": "default",
		"hook_event_name": "PreToolUse", "tool_name": tool, "tool_use_id": "call_1",
		"tool_input": map[string]any{"command": command},
	}
}

// codexAnswer is a Codex hook's decision: "" when it printed nothing.
// Codex's guard prints a denial alone, in hookSpecificOutput and nothing
// else, so that no field Codex might not take makes it malformed, which
// would let the call run.
func codexAnswer(t *testing.T, doc map[string]any) (answer, reason string) {
	t.Helper()
	if doc == nil {
		return "", ""
	}
	for k := range doc {
		if k != "hookSpecificOutput" {
			t.Errorf("codex output has %q: %v; want hookSpecificOutput alone", k, doc)
		}
	}
	answer, reason = decision(doc)
	if answer != "deny" {
		t.Errorf("codex output decides %q: %v; the guard only denies there", answer, doc)
	}
	return answer, reason
}

func codexPatch(lines ...string) string {
	return strings.Join(append(append([]string{"*** Begin Patch"}, lines...), "*** End Patch"), "\n") + "\n"
}

// Codex's shell and patch calls get the policy's denies, and nothing
// else: an allow would be read as Codex's own approval, and an ask is
// ignored there, so neither is printed and Codex's sandbox and approval
// policy decide. A command the guard cannot read, which Claude Code asks
// about, is denied: Codex would run it unasked under full-auto or
// never-approve. A patch run through the shell is read as a patch.
func TestHookCodex(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "thread-1", Desktop, h.policy, true)
	abs := filepath.Join(h.top, ".mcp.json")
	for _, tc := range []struct {
		name, tool, command, want string
	}{
		{"merge", "Bash", "gh pr merge 1", "deny"},
		{"allowed", "Bash", "go test ./...", ""},
		{"unreadable", "Bash", "eval x", "deny"},
		{"no decision", "Bash", "curl example.com", ""},
		{"patch protected", "apply_patch", codexPatch("*** Update File: ../.mcp.json", "@@", "-a", "+b"), "deny"},
		{"patch absolute", "apply_patch", codexPatch("*** Add File: "+abs, "+{}"), "deny"},
		{"patch delete", "apply_patch", codexPatch("*** Delete File: ../.mcp.json"), "deny"},
		{"patch move onto", "apply_patch", codexPatch("*** Update File: x/y.go", "*** Move to: ../.mcp.json", "@@", "-a", "+b"), "deny"},
		{"patch second file", "apply_patch", codexPatch("*** Add File: x/z.go", "+package x", "*** Update File: ../.mcp.json", "@@", "-a", "+b"), "deny"},
		{"patch crlf", "apply_patch", strings.ReplaceAll(codexPatch("*** Update File: ../.mcp.json", "@@", "-a", "+b"), "\n", "\r\n"), "deny"},
		{"patch ordinary", "apply_patch", codexPatch("*** Update File: x/y.go", "@@", "-a", "+b"), ""},
		{"patch as Edit", "Edit", codexPatch("*** Update File: ../.mcp.json", "@@", "-a", "+b"), "deny"},
		{"patch as Write", "Write", codexPatch("*** Add File: ../.mcp.json", "+{}"), "deny"},
		{"patch with no file", "apply_patch", codexPatch(), ""},
		{"mcp tool", "mcp__aries__show", "", ""},
		{"patch led by a vertical tab", "apply_patch", codexPatch("\v*** Update File: ../.mcp.json", "@@", "-a", "+b"), "deny"},
		{"patch led by a form feed", "apply_patch", codexPatch("\f*** Add File: ../.mcp.json", "+{}"), "deny"},
		{"patch led by a no-break space", "apply_patch", codexPatch("\u00a0*** Add File: ../.mcp.json", "+{}"), "deny"},
		{"patch through the shell", "Bash", "apply_patch <<'EOF'\n" + codexPatch("*** Add File: ../.mcp.json", "+{}") + "EOF\n", "deny"},
		{"patch through the shell, ordinary", "Bash", "apply_patch <<'EOF'\n" + codexPatch("*** Add File: x/z.go", "+package x") + "EOF\n", ""},
		{"applypatch through the shell", "Bash", "applypatch <<'EOF'\n" + codexPatch("*** Update File: ../.mcp.json", "@@", "-a", "+b") + "EOF\n", "deny"},
	} {
		got, reason := codexAnswer(t, h.runHarness(t, "codex", h.codexInput("thread-1", tc.tool, tc.command)))
		if got != tc.want {
			t.Errorf("%s: %q (%s); want %q", tc.name, got, reason, tc.want)
		}
		if tc.want == "deny" && !strings.Contains(reason, "\nfix: ") {
			t.Errorf("%s: reason %q; want a fix", tc.name, reason)
		}
		if tc.name == "unreadable" && (!strings.Contains(reason, "cannot be read") || strings.Contains(reason, "Allow it")) {
			t.Errorf("unreadable: reason %q; want the refusal, not the ask's wording", reason)
		}
	}
}

// Without a snapshot, Codex's guard fails closed as far as Codex lets
// it: a repository that uses the guard denies a shell command, naming
// Codex's setup, and one that does not prints nothing. Bad input in a
// repository Codex's hook names nothing of decides nothing. A headless
// run denies every call it can read and every one it cannot.
func TestHookCodexFails(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.project = true
	shell := h.codexInput("none", "Bash", "go test ./...")
	got, reason := codexAnswer(t, h.runHarness(t, "codex", shell))
	if got != "deny" || !strings.Contains(reason, "aries setup codex --write") {
		t.Errorf("no snapshot in an aries project: %q %q", got, reason)
	}
	if got, _ := codexAnswer(t, h.runHarness(t, "codex", h.codexInput("none", "apply_patch",
		codexPatch("*** Update File: x/y.go", "@@", "-a", "+b")))); got != "" {
		t.Errorf("no snapshot, an ordinary patch: %q; want no decision (the built-in denies)", got)
	}

	h.project = false
	if got, _ := codexAnswer(t, h.runHarness(t, "codex", shell)); got != "" {
		t.Errorf("no snapshot, repository uses no guard: %q; want nothing", got)
	}
	if got, _ := codexAnswer(t, h.runHarness(t, "codex", h.codexInput("none", "Bash", "gh pr merge 1"))); got != "deny" {
		t.Errorf("built-in deny with no snapshot: %q; want deny", got)
	}

	h.project = true
	h.projectDir = h.top
	if got, reason := codexAnswer(t, h.runHarnessDir(t, "codex", []byte("not json"))); got != "deny" ||
		!strings.Contains(reason, "aries setup codex --write") {
		t.Errorf("bad input, -C names an aries project: %q %q", got, reason)
	}

	// A call with no cwd, or a relative one, is judged from the project
	// directory, the hook's own: Codex runs a hook in the session's.
	h.snapshot(t, "thread-2", Desktop, h.policy, true)
	for _, cwd := range []string{"", "internal"} {
		in := h.codexInput("thread-2", "apply_patch", codexPatch("*** Update File: .mcp.json", "@@", "-a", "+b"))
		in["cwd"] = cwd
		if got, _ := codexAnswer(t, h.runHarnessDir(t, "codex", in)); got != "deny" {
			t.Errorf("patch of .mcp.json with cwd %q: %q; want deny", cwd, got)
		}
	}

	h.env["ARIES_GUARD_POLICY"] = filepath.Join(h.data, "missing.yaml")
	for _, in := range []any{shell, []byte("not json")} {
		got, reason := codexAnswer(t, h.runHarnessDir(t, "codex", in))
		if got != "deny" || !strings.Contains(reason, "\nfix: ") {
			t.Errorf("headless: %q %q; want deny with a fix", got, reason)
		}
	}
}

func TestPatchPaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, patch string
		want        []string
	}{
		{"none", "", nil},
		{"each header", codexPatch("*** Add File: a", "+x", "*** Delete File: /abs/b", "*** Update File: c", "*** Move to: d", "@@", "-x", "+y"),
			[]string{"/w/a", "/abs/b", "/w/c", "/w/d"}},
		{"indented and crlf", "*** Begin Patch\r\n  *** Update File: e f\r\n*** End Patch\r\n", []string{"/w/e f"}},
		{"unicode spaces", "*** Begin Patch\n\v\u00a0*** Add File: a \u00a0\n\f*** Delete File: b\n*** End Patch\n", []string{"/w/a", "/w/b"}},
		{"heredoc", "apply_patch <<'EOF'\n" + codexPatch("*** Add File: g", "+x") + "EOF\n", []string{"/w/g"}},
		{"a line that only looks like one", codexPatch("*** Update File: h", "@@", "+*** Add File: i"), []string{"/w/h"}},
		{"empty name", codexPatch("*** Add File: ", "+x"), nil},
	} {
		if got := patchPaths(tc.patch, "/w"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q; want %q", tc.name, got, tc.want)
		}
	}
}

// runHarnessDir is runHarness with Hook.ProjectDir, -C's directory.
func (h *hookEnv) runHarnessDir(t *testing.T, harness string, in any) map[string]any {
	t.Helper()
	b, ok := in.([]byte)
	if !ok {
		var err error
		if b, err = json.Marshal(in); err != nil {
			t.Fatal(err)
		}
	}
	out := Hook{Stdin: bytes.NewReader(b), Getenv: func(k string) string { return h.env[k] }, DataDir: h.data,
		Project: func(string) bool { return h.project }, ProjectDir: h.projectDir, Harness: harness,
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
