package guard

import (
	"path/filepath"
	"strings"
	"testing"
)

// geminiAnswer is a Gemini CLI BeforeTool response's decision, or "" when
// the hook printed nothing or no decision. reason is the agent's text,
// system the line for the person.
func geminiAnswer(t *testing.T, doc map[string]any) (decision, reason, system string) {
	t.Helper()
	if doc == nil {
		return "", "", ""
	}
	decision, _ = doc["decision"].(string)
	reason, _ = doc["reason"].(string)
	system, _ = doc["systemMessage"].(string)
	for k := range doc {
		switch k {
		case "decision", "reason", "systemMessage":
		default:
			t.Errorf("unexpected key %q in %v", k, doc)
		}
	}
	return decision, reason, system
}

// Gemini CLI's BeforeTool payloads get the policy's denials in Gemini's
// shape, and nothing else: an allow or an ask is no decision, so Gemini's
// own approval decides. Tools other than run_shell_command, write_file
// and replace, the aries MCP tools among them, are left alone.
func TestHookGemini(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.snapshot(t, "gem-1", Desktop, h.policy, true)
	tool := func(name string, input map[string]any) map[string]any {
		return map[string]any{
			"hook_event_name": "BeforeTool", "session_id": "gem-1", "timestamp": "2026-12-10T12:00:00Z",
			"transcript_path": "/tmp/t.json", "cwd": filepath.Join(h.top, "internal"),
			"tool_name": name, "tool_input": input,
		}
	}
	shell := func(cmd string) map[string]any { return tool("run_shell_command", map[string]any{"command": cmd}) }
	mcp := filepath.Join(h.top, ".mcp.json")
	goFile := filepath.Join(h.top, "internal", "x", "y.go")
	for _, tc := range []struct {
		name string
		in   any
		want string
	}{
		{"merge", shell("gh pr merge 1"), "deny"},
		{"allowed is no decision", shell("go test ./..."), ""},
		{"ask is no decision", shell("eval x"), ""},
		{"no decision", shell("curl example.com"), ""},
		{"write protected", tool("write_file", map[string]any{"file_path": mcp, "content": "x"}), "deny"},
		{"write relative", tool("write_file", map[string]any{"file_path": "../.mcp.json", "content": "x"}), "deny"},
		{"replace protected", tool("replace", map[string]any{"file_path": mcp, "old_string": "a", "new_string": "b"}), "deny"},
		{"write ordinary", tool("write_file", map[string]any{"file_path": goFile, "content": "package x"}), ""},
		{"read protected", tool("read_file", map[string]any{"file_path": mcp}), ""},
		{"aries tool", tool("mcp_aries_start", map[string]any{"id": "ar-a1b2"}), ""},
		{"other event", map[string]any{"hook_event_name": "AfterTool", "session_id": "gem-1", "cwd": h.top,
			"tool_name": "run_shell_command", "tool_input": map[string]any{"command": "gh pr merge 1"}}, ""},
	} {
		doc := h.runHarness(t, "gemini", tc.in)
		got, reason, _ := geminiAnswer(t, doc)
		if got != tc.want {
			t.Errorf("%s: %q (%v); want %q", tc.name, got, doc, tc.want)
		}
		if tc.want == "deny" && !strings.Contains(reason, "\nfix: ") {
			t.Errorf("%s: reason %q; want a fix", tc.name, reason)
		}
		if tc.want == "" && doc != nil {
			t.Errorf("%s: printed %v; want nothing", tc.name, doc)
		}
	}
}

// Without a snapshot, Gemini's hook fails the way Claude Code's does: a
// repository that uses the guard denies a shell command, and one that
// does not only says so. Bad input does too. A headless run denies every
// call. The project directory may be GEMINI_PROJECT_DIR alone.
func TestHookGeminiFails(t *testing.T) {
	t.Parallel()
	h := newHookEnv(t)
	h.project = true
	shell := map[string]any{"hook_event_name": "BeforeTool", "session_id": "none", "cwd": h.top,
		"tool_name": "run_shell_command", "tool_input": map[string]any{"command": "go test ./..."}}
	doc := h.runHarness(t, "gemini", shell)
	got, reason, system := geminiAnswer(t, doc)
	if got != "deny" || !strings.Contains(system, "aries guard: policy not applied") || !strings.Contains(reason, "aries setup gemini --write") {
		t.Errorf("no snapshot in an aries project: %v", doc)
	}

	h.project = false
	doc = h.runHarness(t, "gemini", shell)
	got, _, system = geminiAnswer(t, doc)
	if got != "" || !strings.Contains(system, "policy not applied") || strings.Contains(system, "go test") {
		t.Errorf("no snapshot, repository uses no guard: %v; want no decision and one line", doc)
	}
	merge := map[string]any{"hook_event_name": "BeforeTool", "session_id": "none", "cwd": h.top,
		"tool_name": "run_shell_command", "tool_input": map[string]any{"command": "gh pr merge 1"}}
	if got, _, _ = geminiAnswer(t, h.runHarness(t, "gemini", merge)); got != "deny" {
		t.Errorf("built-in deny with no snapshot: %q; want deny", got)
	}

	h.project = true
	delete(h.env, "CLAUDE_PROJECT_DIR")
	h.env["GEMINI_PROJECT_DIR"] = h.top
	bad := h.runHarness(t, "gemini", []byte("not json"))
	got, reason, system = geminiAnswer(t, bad)
	if got != "deny" || !strings.Contains(system, "policy not applied") || !strings.Contains(reason, "aries setup gemini --write") {
		t.Errorf("bad input, project dir from GEMINI_PROJECT_DIR: %v", bad)
	}

	h.env["ARIES_GUARD_POLICY"] = filepath.Join(h.data, "missing.yaml")
	for _, in := range []any{shell, []byte("not json")} {
		got, reason, _ = geminiAnswer(t, h.runHarness(t, "gemini", in))
		if got != "deny" || !strings.Contains(reason, "\nfix: ") {
			t.Errorf("headless: %q %q; want deny with a fix", got, reason)
		}
	}
}
