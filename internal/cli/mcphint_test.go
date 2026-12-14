package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// showHint does not tell the agent to use the tool: where the tools are
// not loaded, the CLI is the agent's fallback (docs/design/setup.md §4).
const showHint = "hint: if the aries MCP tools are loaded, the MCP tool `show` does this with no permission prompt and typed results\n"

// An agent that runs a command the MCP has a tool for, in a shell, is told
// on stderr, in one line, which tool does the same (ar-rzedonot). The
// hint comes from the harness's variables, with stdout not a terminal;
// --json, a hook, a terminal and a command with no tool get none.
func TestMCPHint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		term bool
		want bool // the hint is on stderr
	}{
		{"claude code's session", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, []string{"show", "ar-a1b2"}, false, true},
		{"the harness named", map[string]string{"ARIES_HARNESS": "codex"}, []string{"show", "ar-a1b2"}, false, true},
		{"claude code's marker", map[string]string{"CLAUDECODE": "1"}, []string{"show", "ar-a1b2"}, false, true},
		{"codex's thread", map[string]string{"CODEX_THREAD_ID": "th-1"}, []string{"show", "ar-a1b2"}, false, true},
		{"cursor's marker", map[string]string{"CURSOR_AGENT": "1"}, []string{"show", "ar-a1b2"}, false, true},
		{"a person's shell", nil, []string{"show", "ar-a1b2"}, false, false},
		{"a terminal", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, []string{"show", "ar-a1b2"}, true, false},
		{"--json", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, []string{"--json", "show", "ar-a1b2"}, false, false},
		{"a command with no tool", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, []string{"version"}, false, false},
		{"a command only a person's machine runs", map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}, []string{"outbox"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newAway(t)
			a.reachedAs(t, "alice")
			a.keptAs(t, "alice")
			for k, v := range tc.env {
				a.env[k] = v
			}
			// CLAUDECODE with no session id is refused cli unless a person
			// is at the terminal (ar-dsy6ictw): here a person in an IDE's
			// terminal whose output goes to a pipe, who gets the hint.
			person := tc.term || tc.name == "claude code's marker"
			var out, errb bytes.Buffer
			code := Run(t.Context(), append([]string{"-C", a.repo}, tc.args...), Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
				Getenv: func(k string) string { return a.env[k] }, Hostname: func() (string, error) { return "laptop", nil },
				Now: func() time.Time { return a.now }, Version: "v0.3.0", GOOS: "linux", Terminal: func() bool { return tc.term },
				Person: func() bool { return person }})
			if code != ExitOK {
				t.Fatalf("aries %s = exit %d, %q", strings.Join(tc.args, " "), code, errb.String())
			}
			if got := strings.Contains(errb.String(), showHint); got != tc.want {
				t.Errorf("aries %s: hint on stderr = %v, want %v\nstderr %q", strings.Join(tc.args, " "), got, tc.want, errb.String())
			}
			if n := strings.Count(errb.String(), "hint:"); n > 1 {
				t.Errorf("stderr has %d hints: %q", n, errb.String())
			}
			if tc.args[0] == "--json" {
				var doc map[string]any
				if err := json.Unmarshal(out.Bytes(), &doc); err != nil || strings.Contains(errb.String(), "hint:") {
					t.Errorf("--json = %q (%v), stderr %q; want one document and no hint", out.String(), err, errb.String())
				}
			}
		})
	}
}

// A hook's stderr stays as it was, whatever the harness sets: prime --hook
// prints one JSON document, and the hint is not part of it.
func TestMCPHintNotInAHook(t *testing.T) {
	t.Parallel()
	a := newAway(t)
	a.reachedAs(t, "alice")
	a.keptAs(t, "alice")
	a.env["CLAUDE_CODE_SESSION_ID"] = "s-1"
	code, out, errb := a.run(t, "prime", "--hook")
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != ExitOK || strings.Contains(errb, "hint:") {
		t.Errorf("prime --hook = exit %d, %q (%v), stderr %q; want one JSON document and no hint", code, out, err, errb)
	}
}

// A command that fails prints no hint: its fix stays the last thing the
// agent reads, and advice would follow a refusal.
func TestMCPHintNotAfterAFailure(t *testing.T) {
	t.Parallel()
	a := newAway(t)
	a.reachedAs(t, "alice")
	a.env["CLAUDE_CODE_SESSION_ID"] = "s-1"
	code, _, errb := a.run(t, "show", "ar-zzzz")
	if code == ExitOK || strings.Contains(errb, "hint:") {
		t.Errorf("aries show of an issue never read = exit %d, %q; want a failure and no hint", code, errb)
	}
}

// --force is a person's or an admin's act the MCP tools cannot make
// (close --force, start --force), so a command given it gets no hint,
// where the same command without it does.
func TestMCPHintSilentWithForce(t *testing.T) {
	t.Parallel()
	c := lookup("close")
	for _, tc := range []struct {
		args []string
		want bool
	}{{[]string{"ar-a1b2"}, true}, {[]string{"ar-a1b2", "--force"}, false}} {
		var errb bytes.Buffer
		r := &runner{env: Env{Stderr: &errb, Terminal: func() bool { return false },
			Getenv: func(k string) string { return map[string]string{"CLAUDE_CODE_SESSION_ID": "s-1"}[k] }}}
		r.mcpHint(c, tc.args)
		if got := strings.Contains(errb.String(), "hint: if the aries MCP tools are loaded, the MCP tool `close` does this"); got != tc.want {
			t.Errorf("close %v: hint = %v (%q), want %v", tc.args, got, errb.String(), tc.want)
		}
	}
}
