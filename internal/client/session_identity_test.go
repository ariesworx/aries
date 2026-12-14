package client

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// Identity is the one rule for which session and harness a process runs
// as. Two agents of one harness under one principal are two sessions;
// a person's terminal, with no agent marker, stays cli.
func TestIdentity(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 255)
	tooLong := strings.Repeat("a", 256)
	tests := []struct {
		name string
		in   Input
		want Result
	}{
		{name: "a person's terminal",
			want: Result{Session: proto.CLISession, Source: "cli"}},
		{name: "CLAUDECODE alone is still a person",
			in:   Input{Getenv: idEnv("CLAUDECODE", "1")},
			want: Result{Session: proto.CLISession, Harness: "claude-code", Source: "cli"}},
		{name: "an unknown marker is a person",
			in:   Input{Getenv: idEnv("WINDSURF_CASCADE_TERMINAL", "1")},
			want: Result{Session: proto.CLISession, Source: "cli"}},
		{name: "a CI job",
			in:   Input{Getenv: idEnv("CI", "true")},
			want: Result{Session: proto.CISession, Source: "ci"}},
		{name: "CI set to something else",
			in:   Input{Getenv: idEnv("CI", "1")},
			want: Result{Session: proto.CLISession, Source: "cli"}},

		{name: "ARIES_SESSION wins",
			in:   Input{Getenv: idEnv("ARIES_SESSION", "ar-1", "CLAUDE_CODE_SESSION_ID", "cc-1", "CURSOR_CONVERSATION_ID", "bc-1")},
			want: Result{Session: "ar-1", Harness: "claude-code", Source: "ARIES_SESSION"}},
		{name: "ARIES_SESSION may name cli",
			in:   Input{Getenv: idEnv("ARIES_SESSION", "cli", "CODEX_THREAD_ID", "th-1")},
			want: Result{Session: "cli", Harness: "codex", Source: "ARIES_SESSION"}},
		{name: "ARIES_SESSION may name ci",
			in:   Input{Getenv: idEnv("ARIES_SESSION", "ci", "CI", "true")},
			want: Result{Session: "ci", Source: "ARIES_SESSION"}},
		{name: "an invalid ARIES_SESSION falls through",
			in:   Input{Getenv: idEnv("ARIES_SESSION", "has space", "CLAUDE_CODE_SESSION_ID", "cc-1")},
			want: Result{Session: "cc-1", Harness: "claude-code", Source: "CLAUDE_CODE_SESSION_ID"}},
		{name: "an overlong ARIES_SESSION falls through",
			in:   Input{Getenv: idEnv("ARIES_SESSION", tooLong, "CODEX_THREAD_ID", "th-1")},
			want: Result{Session: "th-1", Harness: "codex", Source: "CODEX_THREAD_ID"}},

		{name: "claude code",
			in:   Input{Getenv: idEnv("CLAUDE_CODE_SESSION_ID", "cc-1")},
			want: Result{Session: "cc-1", Harness: "claude-code", Source: "CLAUDE_CODE_SESSION_ID"}},
		{name: "older claude spelling",
			in:   Input{Getenv: idEnv("CLAUDE_SESSION_ID", "c-1")},
			want: Result{Session: "c-1", Harness: "claude-code", Source: "CLAUDE_SESSION_ID"}},
		{name: "claude code over the older spelling",
			in:   Input{Getenv: idEnv("CLAUDE_SESSION_ID", "c-1", "CLAUDE_CODE_SESSION_ID", "cc-1")},
			want: Result{Session: "cc-1", Harness: "claude-code", Source: "CLAUDE_CODE_SESSION_ID"}},
		{name: "codex thread, not the shared root",
			in:   Input{Getenv: idEnv("CODEX_THREAD_ID", "th-1", "CODEX_SESSION_ID", "root-1")},
			want: Result{Session: "th-1", Harness: "codex", Source: "CODEX_THREAD_ID"}},
		{name: "codex's root session is not read",
			in:   Input{Getenv: idEnv("CODEX_SESSION_ID", "root-1")},
			want: Result{Session: proto.CLISession, Source: "cli"}},
		{name: "cursor conversation",
			in:   Input{Getenv: idEnv("CURSOR_CONVERSATION_ID", "bc-01234567-89ab-cdef-0123-456789abcdef", "CURSOR_AGENT", "1")},
			want: Result{Session: "bc-01234567-89ab-cdef-0123-456789abcdef", Harness: "cursor", Source: "CURSOR_CONVERSATION_ID"}},
		{name: "gemini session when the shell has it",
			in:   Input{Getenv: idEnv("GEMINI_SESSION_ID", "g-1", "GEMINI_CLI", "1")},
			want: Result{Session: "g-1", Harness: "gemini", Source: "GEMINI_SESSION_ID"}},
		{name: "copilot cli",
			in:   Input{Getenv: idEnv("COPILOT_AGENT_SESSION_ID", "cp-1")},
			want: Result{Session: "cp-1", Harness: "copilot", Source: "COPILOT_AGENT_SESSION_ID"}},
		{name: "opencode",
			in:   Input{Getenv: idEnv("OPENCODE_SESSION_ID", "oc-1")},
			want: Result{Session: "oc-1", Harness: "opencode", Source: "OPENCODE_SESSION_ID"}},
		{name: "goose",
			in:   Input{Getenv: idEnv("AGENT_SESSION_ID", "20261207_5")},
			want: Result{Session: "20261207_5", Source: "AGENT_SESSION_ID"}},
		{name: "a harness id of 255 characters",
			in:   Input{Getenv: idEnv("CLAUDE_CODE_SESSION_ID", long)},
			want: Result{Session: long, Harness: "claude-code", Source: "CLAUDE_CODE_SESSION_ID"}},
		{name: "a harness id of cli is passed over",
			in:   Input{Getenv: idEnv("AGENT_SESSION_ID", "cli", "AI_AGENT", "goose")},
			want: Result{Session: "agent-goose", Harness: "goose", Source: "marker"}},
		{name: "a harness id of ci is passed over",
			in:   Input{Getenv: idEnv("CODEX_THREAD_ID", "ci")},
			want: Result{Session: proto.CLISession, Source: "cli"}},
		{name: "an invalid harness id falls through to the run",
			in:   Input{Getenv: idEnv("CURSOR_CONVERSATION_ID", "bc bad", "CURSOR_AGENT", "1"), Run: "0123456789abcdef"},
			want: Result{Session: "agent-cursor-0123456789abcdef", Harness: "cursor", Source: "run"}},
		{name: "a newline is not an id",
			in:   Input{Getenv: idEnv("GEMINI_SESSION_ID", "g-1\nmore", "GEMINI_CLI", "1")},
			want: Result{Session: "agent-gemini", Harness: "gemini", Source: "marker"}},
		{name: "claude before codex before cursor before gemini",
			in: Input{Getenv: idEnv(
				"GEMINI_SESSION_ID", "g-1",
				"CURSOR_CONVERSATION_ID", "bc-1",
				"CODEX_THREAD_ID", "th-1",
				"CLAUDE_CODE_SESSION_ID", "cc-1",
			)},
			want: Result{Session: "cc-1", Harness: "claude-code", Source: "CLAUDE_CODE_SESSION_ID"}},
		{name: "cursor before gemini",
			in:   Input{Getenv: idEnv("GEMINI_SESSION_ID", "g-1", "CURSOR_CONVERSATION_ID", "bc-1")},
			want: Result{Session: "bc-1", Harness: "cursor", Source: "CURSOR_CONVERSATION_ID"}},
		{name: "ARIES_HARNESS wins over the id's vendor",
			in:   Input{Getenv: idEnv("ARIES_HARNESS", "codex", "CLAUDE_CODE_SESSION_ID", "cc-1", "CLAUDECODE", "1")},
			want: Result{Session: "cc-1", Harness: "codex", Source: "CLAUDE_CODE_SESSION_ID"}},
		{name: "ARIES_AGENT before another marker",
			in:   Input{Getenv: idEnv("ARIES_AGENT", "aider", "GEMINI_CLI", "1")},
			want: Result{Session: "agent-aider", Harness: "aider", Source: "marker"}},
		{name: "vs code's marker",
			in:   Input{Getenv: idEnv("AI_AGENT", "github_copilot_vscode_agent", "COPILOT_AGENT", "1")},
			want: Result{Session: "agent-copilot", Harness: "copilot", Source: "marker"}},
		{name: "a marker with nothing to name",
			in:   Input{Getenv: idEnv("AI_AGENT", "!!")},
			want: Result{Session: "agent-unknown", Harness: "unknown", Source: "marker"}},

		{name: "metadata thread id when the environment has none",
			in:   Input{Meta: "th-9"},
			want: Result{Session: "th-9", Harness: "codex", Source: "meta"}},
		{name: "an environment id beats metadata",
			in:   Input{Getenv: idEnv("CODEX_THREAD_ID", "th-1"), Meta: "th-9"},
			want: Result{Session: "th-1", Harness: "codex", Source: "CODEX_THREAD_ID"}},
		{name: "metadata of cli is passed over",
			in:   Input{Meta: "cli"},
			want: Result{Session: proto.CLISession, Source: "cli"}},
		{name: "invalid metadata falls through",
			in:   Input{Meta: "not an id", Getenv: idEnv("CURSOR_AGENT", "1"), Run: "0123456789abcdef"},
			want: Result{Session: "agent-cursor-0123456789abcdef", Harness: "cursor", Source: "run"}},

		{name: "recorded conversation for a process with no id",
			in:   Input{AllowRecorded: true, Recorded: "bc-1"},
			want: Result{Session: "bc-1", Harness: "cursor", Source: "recorded"}},
		{name: "recorded is not used unless the caller asks",
			in:   Input{Recorded: "bc-1", Getenv: idEnv("CURSOR_AGENT", "1")},
			want: Result{Session: "agent-cursor", Harness: "cursor", Source: "marker"}},
		{name: "a person's terminal ignores a recorded id",
			in:   Input{Recorded: "bc-1"},
			want: Result{Session: proto.CLISession, Source: "cli"}},
		{name: "recorded loses to another harness",
			in:   Input{AllowRecorded: true, Recorded: "bc-1", Getenv: idEnv("GEMINI_CLI", "1")},
			want: Result{Session: "agent-gemini", Harness: "gemini", Source: "marker"}},
		{name: "recorded loses to claude-code",
			in:   Input{AllowRecorded: true, Recorded: "bc-1", Getenv: idEnv("CLAUDECODE", "1", "CLAUDE_CODE_SESSION_ID", "cc-1")},
			want: Result{Session: "cc-1", Harness: "claude-code", Source: "CLAUDE_CODE_SESSION_ID"}},
		{name: "an invalid recorded id is ignored",
			in:   Input{AllowRecorded: true, Recorded: "../bc"},
			want: Result{Session: proto.CLISession, Source: "cli"}},
		{name: "cursor MCP with a harness and a recorded id",
			in:   Input{AllowRecorded: true, Recorded: "bc-1", Getenv: idEnv("ARIES_HARNESS", "cursor")},
			want: Result{Session: "bc-1", Harness: "cursor", Source: "recorded"}},

		{name: "a hook's id for this run beats the hash",
			in:   Input{Getenv: idEnv("GEMINI_CLI", "1"), Run: "0123456789abcdef", RunBound: "g-real"},
			want: Result{Session: "g-real", Harness: "gemini", Source: "bound"}},
		{name: "a run token makes one session for the run",
			in:   Input{Getenv: idEnv("CURSOR_AGENT", "1"), Run: "0123456789abcdef"},
			want: Result{Session: "agent-cursor-0123456789abcdef", Harness: "cursor", Source: "run"}},
		{name: "no run token keeps the shared marker session",
			in:   Input{Getenv: idEnv("GEMINI_CLI", "1")},
			want: Result{Session: "agent-gemini", Harness: "gemini", Source: "marker"}},
		{name: "a junk run token is not a suffix",
			in:   Input{Getenv: idEnv("CURSOR_AGENT", "1"), Run: "../etc"},
			want: Result{Session: "agent-cursor", Harness: "cursor", Source: "marker"}},
		{name: "ARIES_HARNESS alone is an agent, not cli",
			in:   Input{Getenv: idEnv("ARIES_HARNESS", "cursor"), Run: "0123456789abcdef"},
			want: Result{Session: "agent-cursor-0123456789abcdef", Harness: "cursor", Source: "run"}},
		{name: "a marker in a CI job",
			in:   Input{Getenv: idEnv("CI", "true", "CURSOR_AGENT", "1"), Run: "0123456789abcdef"},
			want: Result{Session: "agent-cursor-0123456789abcdef", Harness: "cursor", Source: "run"}},
		{name: "a harness in a CI job",
			in:   Input{Getenv: idEnv("CI", "true", "CLAUDE_CODE_SESSION_ID", "cc-1")},
			want: Result{Session: "cc-1", Harness: "claude-code", Source: "CLAUDE_CODE_SESSION_ID"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.in.Getenv == nil {
				tc.in.Getenv = idEnv()
			}
			if got := Identity(tc.in); got != tc.want {
				t.Errorf("Identity() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Two agents of one harness, one principal, are two sessions. The same
// run is the same session, so a later command keeps a claim the first took.
func TestConcurrentAgentsGetDistinctSessions(t *testing.T) {
	t.Parallel()
	cursor := func(id string) Result {
		return Identity(Input{Getenv: idEnv("CURSOR_AGENT", "1", "CURSOR_CONVERSATION_ID", id)})
	}
	a, b := cursor("bc-aaa"), cursor("bc-bbb")
	if a.Session == b.Session || a.Harness != "cursor" || b.Harness != "cursor" {
		t.Fatalf("conversation ids = %+v, %+v; want two cursor sessions", a, b)
	}
	gemini := func(run string) Result {
		return Identity(Input{Getenv: idEnv("GEMINI_CLI", "1"), Run: run})
	}
	c, d := gemini("0123456789abcdef"), gemini("fedcba9876543210")
	again := gemini("0123456789abcdef")
	if c.Session == d.Session || c.Session != again.Session || !strings.HasPrefix(c.Session, "agent-gemini-") || !strings.Contains(c.Session, "0123456789abcdef") {
		t.Fatalf("runs = %q and %q, again %q; want the two runs distinct and one run stable", c.Session, d.Session, again.Session)
	}
	person := Identity(Input{Recorded: "bc-1", Run: "0123456789abcdef"})
	if person.Session != proto.CLISession {
		t.Fatalf("person = %+v, want cli", person)
	}
}

func TestValidSessionID(t *testing.T) {
	t.Parallel()
	ok := []string{"a", "cli", "ci", "bc-01234567-89ab-cdef-0123-456789abcdef", "A.b_c:d-e", strings.Repeat("a", 255)}
	bad := []string{"", " ", "has space", "a/b", "a\nb", "../x", strings.Repeat("a", 256), "ü", "a\x00b"}
	for _, s := range ok {
		if !ValidSessionID(s) {
			t.Errorf("ValidSessionID(%q) = false, want true", s)
		}
	}
	for _, s := range bad {
		if ValidSessionID(s) {
			t.Errorf("ValidSessionID(%q) = true, want false", s)
		}
	}
}

// DefaultSession is Identity for this process's run, so a marker with no
// harness id is stable across commands and not the shared agent-HARNESS.
func TestDefaultSessionUsesTheRun(t *testing.T) {
	t.Parallel()
	getenv := idEnv("CURSOR_AGENT", "1")
	a, b := DefaultSession(getenv), DefaultSession(getenv)
	want := Identity(Input{Getenv: getenv, Run: RunToken()}).Session
	if a != b || a != want {
		t.Fatalf("DefaultSession() = %q then %q, Identity = %q", a, b, want)
	}
	token := RunToken()
	switch {
	case token != "" && a != "agent-cursor-"+token:
		t.Fatalf("DefaultSession() = %q, want agent-cursor-%s", a, token)
	case token == "" && a != "agent-cursor":
		t.Fatalf("DefaultSession() = %q, want agent-cursor", a)
	}
}

func idEnv(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

// An agent harness's process is refused the session cli however it came
// to it: its own session id unset or spoiled, ARIES_SESSION=cli, or a
// command that chooses cli itself (land, pull-job). A terminal excuses
// only a weak signal, one a person's IDE terminal may carry: an agent's
// shell may run under a pseudo-terminal. A process no harness runs keeps
// cli (ar-dsy6ictw).
func TestSessionRefusalCLI(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		env    []string
		person bool
		chosen string // the session the command chose; "" is Identity's
		signal string // "" when cli is allowed
	}{
		{name: "a person's shell", env: nil},
		{name: "a person's shell at a terminal", env: nil, person: true},
		{name: "an unknown variable", env: []string{"SOME_EDITOR_TERMINAL", "1"}},
		{name: "CLAUDECODE at a person's terminal", env: []string{"CLAUDECODE", "1"}, person: true},
		{name: "CLAUDECODE, session id unset", env: []string{"CLAUDECODE", "1"}, signal: "CLAUDECODE"},
		{name: "Claude Code's entrypoint", env: []string{"CLAUDE_CODE_ENTRYPOINT", "cli"}, signal: "CLAUDE_CODE_ENTRYPOINT"},
		{name: "a Claude Code cloud session", env: []string{"CLAUDE_CODE_REMOTE", "true"}, signal: "CLAUDE_CODE_REMOTE"},
		{name: "a session id set to cli", env: []string{"CLAUDE_CODE_SESSION_ID", "cli"}, signal: "CLAUDE_CODE_SESSION_ID"},
		{name: "a session id that is not one", env: []string{"CODEX_THREAD_ID", "has space"}, signal: "CODEX_THREAD_ID"},
		{name: "Goose's session set to ci", env: []string{"AGENT_SESSION_ID", "ci"}, signal: "AGENT_SESSION_ID"},
		{name: "a spoiled id at a terminal", env: []string{"CLAUDE_CODE_SESSION_ID", "cli"}, person: true, signal: "CLAUDE_CODE_SESSION_ID"},
		{name: "ARIES_SESSION=cli beside a harness id at a terminal", env: []string{"ARIES_SESSION", "cli", "CLAUDE_CODE_SESSION_ID", "cc-1"}, person: true, signal: "CLAUDE_CODE_SESSION_ID"},
		{name: "ARIES_SESSION=cli under a marker at a terminal", env: []string{"ARIES_SESSION", "cli", "CURSOR_AGENT", "1"}, person: true, signal: "CURSOR_AGENT"},
		{name: "ARIES_HARNESS at a terminal", env: []string{"ARIES_SESSION", "cli", "ARIES_HARNESS", "gemini"}, person: true, signal: "ARIES_HARNESS"},
		{name: "a strong signal named before a weak one", env: []string{"CLAUDECODE", "1", "CODEX_SANDBOX", "seatbelt"}, person: true, signal: "CODEX_SANDBOX"},
		{name: "a Claude Code cloud session at a terminal", env: []string{"CLAUDE_CODE_REMOTE", "true"}, person: true, signal: "CLAUDE_CODE_REMOTE"},
		{name: "Claude Code's entrypoint at a terminal", env: []string{"CLAUDE_CODE_ENTRYPOINT", "claude-vscode"}, person: true},
		{name: "Windsurf's Cascade", env: []string{"WINDSURF_CASCADE_TERMINAL", "1"}, signal: "WINDSURF_CASCADE_TERMINAL"},
		{name: "Windsurf's Cascade at a terminal", env: []string{"WINDSURF_CASCADE_TERMINAL", "1"}, person: true, signal: "WINDSURF_CASCADE_TERMINAL"},
		{name: "Junie", env: []string{"JUNIE_DATA", "/home/alice/.junie"}, person: true, signal: "JUNIE_DATA"},
		{name: "Amp's thread", env: []string{"AMP_CURRENT_THREAD_ID", "T-1"}, person: true, signal: "AMP_CURRENT_THREAD_ID"},
		{name: "AGENT=amp", env: []string{"AGENT", "amp"}, person: true, signal: "AGENT=amp"},
		{name: "AGENT=Amp, any case", env: []string{"AGENT", "Amp"}, signal: "AGENT=amp"},
		{name: "AGENT set to something else", env: []string{"AGENT", "smith"}},
		{name: "Kiro's terminal, no terminal", env: []string{"TERM_PROGRAM", "kiro"}, signal: "TERM_PROGRAM=kiro"},
		{name: "Kiro's terminal, a person", env: []string{"TERM_PROGRAM", "kiro"}, person: true},
		{name: "another TERM_PROGRAM", env: []string{"TERM_PROGRAM", "vscode"}},
		{name: "Amazon Q, no terminal", env: []string{"AWS_EXECUTION_ENV", "AmazonQ-For-CLI"}, signal: "AWS_EXECUTION_ENV"},
		{name: "CloudShell, a person", env: []string{"AWS_EXECUTION_ENV", "CloudShell"}, person: true},
		{name: "Codex's sandbox at a terminal", env: []string{"CODEX_SANDBOX", "seatbelt"}, person: true, signal: "CODEX_SANDBOX"},
		{name: "ARIES_SESSION=cli under CLAUDECODE", env: []string{"ARIES_SESSION", "cli", "CLAUDECODE", "1"}, signal: "CLAUDECODE"},
		{name: "ARIES_SESSION=cli beside a harness id", env: []string{"ARIES_SESSION", "cli", "CLAUDE_CODE_SESSION_ID", "cc-1"}, signal: "CLAUDE_CODE_SESSION_ID"},
		{name: "ARIES_SESSION=cli at a person's terminal", env: []string{"ARIES_SESSION", "cli", "CLAUDECODE", "1"}, person: true},
		{name: "ARIES_SESSION=cli with no harness", env: []string{"ARIES_SESSION", "cli"}},
		{name: "ARIES_SESSION names a real session", env: []string{"ARIES_SESSION", "s-1", "CLAUDECODE", "1"}},
		{name: "land under a harness", env: []string{"CLAUDE_CODE_SESSION_ID", "cc-1"}, chosen: "cli", signal: "CLAUDE_CODE_SESSION_ID"},
		{name: "a scheduled pull job", env: []string{"HOME", "/home/alice"}, chosen: "cli"},
		{name: "Codex's sandbox", env: []string{"CODEX_SANDBOX", "seatbelt"}, signal: "CODEX_SANDBOX"},
		{name: "Codex's sandbox with no network", env: []string{"CODEX_SANDBOX_NETWORK_DISABLED", "1"}, signal: "CODEX_SANDBOX_NETWORK_DISABLED"},
		{name: "a CI job under CLAUDECODE", env: []string{"CI", "true", "CLAUDECODE", "1"}},
		{name: "a harness id is not cli", env: []string{"CLAUDE_CODE_SESSION_ID", "cc-1", "CLAUDECODE", "1"}},
		{name: "a marker is not cli", env: []string{"GEMINI_CLI", "1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			getenv := idEnv(tc.env...)
			session := tc.chosen
			if session == "" {
				session = Identity(Input{Getenv: getenv}).Session
			}
			err := SessionRefusal(session, getenv, tc.person, "")
			if tc.signal == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("cli was not refused")
			}
			pe := err.Refusal
			if pe.Code != proto.CodeForbidden {
				t.Errorf("code %q, want forbidden", pe.Code)
			}
			if !strings.Contains(pe.Message, "("+tc.signal+" is set)") {
				t.Errorf("message %q does not name %s", pe.Message, tc.signal)
			}
			if !strings.Contains(pe.Fix, "MCP tools") || !strings.Contains(pe.Fix, "own terminal") {
				t.Errorf("fix %q", pe.Fix)
			}
			if !strings.Contains(pe.Fix, "ARIES_SESSION=cli is refused under an agent harness") {
				t.Errorf("fix %q does not say that ARIES_SESSION=cli is refused", pe.Fix)
			}
			for i := 1; i < len(tc.env); i += 2 {
				if v := tc.env[i]; len(v) > 4 && strings.Contains(pe.Message, v) {
					t.Errorf("message %q quotes the value %q", pe.Message, v)
				}
			}
		})
	}
}

// With no environment to read, aries cannot tell a person from an agent,
// and refuses cli and ci; the refusal is a SessionRefusedError and a
// *proto.Error.
func TestSessionRefusalWithNoEnvironment(t *testing.T) {
	t.Parallel()
	if err := SessionRefusal(proto.CISession, nil, true, ""); err == nil || err.Session != proto.CISession {
		t.Errorf("ci with no environment = %v, want refused", err)
	}
	err := SessionRefusal(CLISession, nil, true, "")
	if err == nil {
		t.Fatal("cli was not refused with no environment")
	}
	var pe *proto.Error
	if !errors.As(error(err), &pe) || pe.Code != proto.CodeForbidden {
		t.Errorf("refusal %v is not a forbidden *proto.Error", err)
	}
	var cr *SessionRefusedError
	if !errors.As(fmt.Errorf("dial: %w", err), &cr) {
		t.Errorf("a wrapped refusal is not a SessionRefusedError")
	}
	if SessionRefusal("s-1", nil, false, "") != nil {
		t.Error("a session other than cli or ci was refused")
	}
}

// strongSignals is every variable HarnessSignal calls strong, with a
// value that counts, and the name the refusal gives it.
func strongSignals() [][3]string {
	out := [][3]string{{"ARIES_HARNESS", "gemini", "ARIES_HARNESS"}}
	for _, m := range AgentMarkers {
		out = append(out, [3]string{m.Env, "1", m.Env})
	}
	for _, key := range SessionEnv[1:] {
		out = append(out, [3]string{key, "s-1", key})
	}
	for _, v := range harnessVars {
		if !v.strong {
			continue
		}
		val, name := "1", v.env
		if v.value != "" {
			val, name = v.value, v.env+"="+v.value
		}
		out = append(out, [3]string{v.env, val, name})
	}
	return out
}

// An agent harness's process is refused the session ci outside a CI
// job: ARIES_SESSION=ci under a strong signal, at a terminal or not,
// unless CI=true. A weak signal, which a person's terminal may carry,
// does not refuse it, nor does a process no harness runs. With CI=true
// ci stands under any signal, as claude-code-action runs: Claude Code's
// variables beside GitHub Actions' (ar-uxpapn76). It is a speed bump: an
// agent can set CI=true too, and the store's rule is the wall
// (ar-76dxjnsz).
func TestSessionRefusalCI(t *testing.T) {
	t.Parallel()
	type tcase struct {
		name   string
		env    []string
		person bool
		signal string // "" when ci is allowed
	}
	var tests []tcase
	for _, s := range strongSignals() {
		for _, person := range []bool{false, true} {
			at := ""
			if person {
				at = " at a terminal"
			}
			tests = append(tests,
				tcase{name: s[2] + at, env: []string{"ARIES_SESSION", "ci", s[0], s[1]}, person: person, signal: s[2]},
				tcase{name: s[2] + at + ", CI=true", env: []string{"ARIES_SESSION", "ci", "CI", "true", s[0], s[1]}, person: person},
				tcase{name: s[2] + at + ", CI=1", env: []string{"ARIES_SESSION", "ci", "CI", "1", s[0], s[1]}, person: person, signal: s[2]},
			)
		}
	}
	tests = append(tests,
		tcase{name: "no harness", env: []string{"ARIES_SESSION", "ci"}},
		tcase{name: "no harness, CI=true", env: []string{"ARIES_SESSION", "ci", "CI", "true"}},
		tcase{name: "CLAUDECODE, weak", env: []string{"ARIES_SESSION", "ci", "CLAUDECODE", "1"}},
		tcase{name: "Claude Code's entrypoint, weak", env: []string{"ARIES_SESSION", "ci", "CLAUDE_CODE_ENTRYPOINT", "cli"}},
		tcase{name: "Kiro's terminal, weak", env: []string{"ARIES_SESSION", "ci", "TERM_PROGRAM", "kiro"}},
		tcase{name: "Amazon Q, weak", env: []string{"ARIES_SESSION", "ci", "AWS_EXECUTION_ENV", "AmazonQ-For-CLI"}},
		tcase{name: "a strong signal named before a weak one", env: []string{"ARIES_SESSION", "ci", "CLAUDECODE", "1", "CODEX_SANDBOX", "seatbelt"}, signal: "CODEX_SANDBOX"},
		tcase{name: "claude-code-action", env: []string{"ARIES_SESSION", "ci", "CI", "true", "GITHUB_ACTIONS", "true",
			"CLAUDECODE", "1", "CLAUDE_CODE_ENTRYPOINT", "sdk-ts", "CLAUDE_CODE_SESSION_ID", "cc-1"}},
		tcase{name: "claude-code-action, its session id cleared", env: []string{"CI", "true", "GITHUB_ACTIONS", "true",
			"CLAUDECODE", "1", "CLAUDE_CODE_ENTRYPOINT", "sdk-ts"}},
		tcase{name: "a harness's id is not ci", env: []string{"CLAUDE_CODE_SESSION_ID", "cc-1", "CODEX_SANDBOX", "seatbelt"}},
	)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			getenv := idEnv(tc.env...)
			session := Identity(Input{Getenv: getenv}).Session
			err := SessionRefusal(session, getenv, tc.person, "")
			if tc.signal == "" {
				if err != nil {
					t.Fatalf("session %q refused: %v", session, err)
				}
				return
			}
			if session != proto.CISession {
				t.Fatalf("session %q, want ci", session)
			}
			if err == nil {
				t.Fatal("ci was not refused")
			}
			if err.Session != proto.CISession || err.Signal != tc.signal {
				t.Errorf("refused session %q signal %q, want ci %q", err.Session, err.Signal, tc.signal)
			}
			pe := err.Refusal
			if pe.Code != proto.CodeForbidden {
				t.Errorf("code %q, want forbidden", pe.Code)
			}
			if !strings.Contains(pe.Message, "("+tc.signal+" is set)") || !strings.Contains(pe.Message, "session ci") {
				t.Errorf("message %q does not name %s and ci", pe.Message, tc.signal)
			}
			if !strings.Contains(pe.Fix, "MCP tools") || !strings.Contains(pe.Fix, "ARIES_SESSION=ci is refused under an agent harness") {
				t.Errorf("fix %q", pe.Fix)
			}
			for i := 1; i < len(tc.env); i += 2 {
				if v := tc.env[i]; len(v) > 4 && strings.Contains(pe.Message+pe.Fix, v) {
					t.Errorf("refusal %q quotes the value %q", pe.Message, v)
				}
			}
		})
	}
}
