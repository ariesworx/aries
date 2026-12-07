package client

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

func TestSessionFromEnv(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"none", nil, ""},
		{"claude code", map[string]string{"CLAUDE_CODE_SESSION_ID": "cc-1"}, "cc-1"},
		{"older claude spelling", map[string]string{"CLAUDE_SESSION_ID": "c-1"}, "c-1"},
		{"claude code over older", map[string]string{"CLAUDE_SESSION_ID": "c-1", "CLAUDE_CODE_SESSION_ID": "cc-1"}, "cc-1"},
		{"aries wins", map[string]string{"ARIES_SESSION": "ar-1", "CLAUDE_CODE_SESSION_ID": "cc-1"}, "ar-1"},
		{"codex", map[string]string{"CODEX_THREAD_ID": "th-1", "CODEX_SESSION_ID": "root-1"}, "th-1"},
		{"codex's root session is not read", map[string]string{"CODEX_SESSION_ID": "root-1"}, ""},
		{"copilot cli", map[string]string{"COPILOT_AGENT_SESSION_ID": "cp-1"}, "cp-1"},
		{"opencode", map[string]string{"OPENCODE_SESSION_ID": "oc-1"}, "oc-1"},
		{"goose", map[string]string{"AGENT_SESSION_ID": "20261207_5"}, "20261207_5"},
		{"aries wins over codex", map[string]string{"ARIES_SESSION": "ar-1", "CODEX_THREAD_ID": "th-1"}, "ar-1"},
		{"aries wins over goose", map[string]string{"ARIES_SESSION": "ar-1", "AGENT_SESSION_ID": "g-1"}, "ar-1"},
		{"a marker is no session id", map[string]string{"GEMINI_CLI": "1", "ARIES_AGENT": "aider"}, ""},
		// Only ARIES_SESSION, set by hand, may name a person's or a CI
		// job's session: a harness's variable that does is passed over.
		{"a harness's cli is passed over", map[string]string{"AGENT_SESSION_ID": "cli"}, ""},
		{"a harness's ci is passed over", map[string]string{"CODEX_THREAD_ID": "ci"}, ""},
		{"to the next harness's id", map[string]string{"CLAUDE_CODE_SESSION_ID": "cli", "CODEX_THREAD_ID": "th-1"}, "th-1"},
		{"aries may name cli", map[string]string{"ARIES_SESSION": "cli", "CODEX_THREAD_ID": "th-1"}, "cli"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := SessionFromEnv(func(k string) string { return tc.env[k] }); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// Without a harness's session, a person's aries takes the session cli and a
// CI job's, where CI=true as GitHub Actions and GitLab CI set it, ci.
func TestDefaultSession(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"a terminal", nil, proto.CLISession},
		{"a CI job", map[string]string{"CI": "true"}, proto.CISession},
		{"CI set to something else", map[string]string{"CI": "1"}, proto.CLISession},
		{"a harness in a CI job", map[string]string{"CI": "true", "CLAUDE_CODE_SESSION_ID": "cc-1"}, "cc-1"},
		{"named by hand in a CI job", map[string]string{"CI": "true", "ARIES_SESSION": "deploy"}, "deploy"},
		{"codex's thread", map[string]string{"CODEX_THREAD_ID": "th-1"}, "th-1"},
		{"aries setup's marker", map[string]string{"ARIES_AGENT": "codex"}, "agent-codex"},
		{"gemini cli", map[string]string{"GEMINI_CLI": "1"}, "agent-gemini"},
		{"cursor", map[string]string{"CURSOR_AGENT": "1"}, "agent-cursor"},
		{"vs code's agent", map[string]string{"AI_AGENT": "github_copilot_vscode_agent", "COPILOT_AGENT": "1"}, "agent-copilot"},
		{"cline", map[string]string{"CLINE_ACTIVE": "true"}, "agent-cline"},
		{"roo code", map[string]string{"ROO_ACTIVE": "true"}, "agent-roo"},
		{"the cross-vendor marker", map[string]string{"AI_AGENT": "Some Agent/2.0"}, "agent-some-agent-2-0"},
		{"a marker with nothing to name", map[string]string{"AI_AGENT": "!!"}, "agent-unknown"},
		{"aries setup's marker first", map[string]string{"ARIES_AGENT": "aider", "GEMINI_CLI": "1"}, "agent-aider"},
		{"a session id over a marker", map[string]string{"CLAUDE_CODE_SESSION_ID": "cc-1", "AI_AGENT": "claude"}, "cc-1"},
		{"aries wins over a marker", map[string]string{"ARIES_SESSION": "ar-1", "GEMINI_CLI": "1"}, "ar-1"},
		{"a marker in a CI job", map[string]string{"CI": "true", "CURSOR_AGENT": "1"}, "agent-cursor"},
		// Claude Code's IDE extensions set CLAUDECODE in the terminals a
		// person types in, so it alone says nothing.
		{"CLAUDECODE alone is a person", map[string]string{"CLAUDECODE": "1"}, proto.CLISession},
		{"an unknown marker is a person", map[string]string{"WINDSURF_CASCADE_TERMINAL": "1"}, proto.CLISession},
		{"a harness's cli falls through to its marker", map[string]string{"AGENT_SESSION_ID": "cli", "AI_AGENT": "goose"}, "agent-goose"},
		{"a harness's ci falls through to cli", map[string]string{"OPENCODE_SESSION_ID": "ci"}, proto.CLISession},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DefaultSession(func(k string) string { return tc.env[k] }); got != tc.want {
				t.Errorf("DefaultSession(%v) = %q, want %q", tc.env, got, tc.want)
			}
		})
	}
}

// An agent's session is never the session cli: no marker's value can
// name it, however it is spelled.
func TestAgentSessionIsNeverCLI(t *testing.T) {
	t.Parallel()
	for _, m := range AgentMarkers {
		for _, v := range []string{"cli", "CLI", " cli ", "1", "true", "-", strings.Repeat("x", 300)} {
			s := AgentSession(func(k string) string {
				if k == m.Env {
					return v
				}
				return ""
			})
			if s == proto.CLISession || s == proto.CISession || !strings.HasPrefix(s, AgentSessionPrefix) || len(s) > 64 {
				t.Errorf("%s=%q: AgentSession = %q, want agent-… of at most 64 bytes", m.Env, v, s)
			}
		}
	}
	if s := AgentSession(func(string) string { return "" }); s != "" {
		t.Errorf("no marker: AgentSession = %q, want empty", s)
	}
}

func TestHarnessFromEnv(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"none", nil, ""},
		{"claude code", map[string]string{"CLAUDECODE": "1"}, "claude-code"},
		{"gemini cli", map[string]string{"GEMINI_CLI": "1"}, "gemini"},
		{"only the value 1 counts", map[string]string{"CLAUDECODE": "0", "GEMINI_CLI": "yes"}, ""},
		{"claude code over gemini", map[string]string{"GEMINI_CLI": "1", "CLAUDECODE": "1"}, "claude-code"},
		{"aries wins", map[string]string{"ARIES_HARNESS": "codex", "CLAUDECODE": "1"}, "codex"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := HarnessFromEnv(func(k string) string { return tc.env[k] }); got != tc.want {
				t.Errorf("HarnessFromEnv(%v) = %q, want %q", tc.env, got, tc.want)
			}
		})
	}
}

func TestNewSessionID(t *testing.T) {
	t.Parallel()
	a, b := NewSessionID(), NewSessionID()
	if len(a) != 18 || a[:2] != "m-" || a == b {
		t.Fatalf("NewSessionID() = %q, %q; want two distinct m-<16 hex>", a, b)
	}
}

func TestTraceFromEnv(t *testing.T) {
	t.Parallel()
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	valid := proto.TraceContext{TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "00f067aa0ba902b7", Flags: "01"}
	withState := valid
	withState.State = "vendor=opaque"
	tests := []struct {
		name string
		env  map[string]string
		want proto.TraceContext
	}{
		{"none", nil, proto.TraceContext{}},
		{"a traceparent", map[string]string{"TRACEPARENT": parent}, valid},
		{"with a tracestate", map[string]string{"TRACEPARENT": parent, "TRACESTATE": "vendor=opaque"}, withState},
		{"a tracestate alone is nothing", map[string]string{"TRACESTATE": "vendor=opaque"}, proto.TraceContext{}},
		{"a bad tracestate is dropped", map[string]string{"TRACEPARENT": parent, "TRACESTATE": "two\nlines"}, valid},
		{"an invalid traceparent is not sent", map[string]string{"TRACEPARENT": "00-xyz", "TRACESTATE": "vendor=opaque"}, proto.TraceContext{}},
		{"uppercase is not valid", map[string]string{"TRACEPARENT": "00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01"}, proto.TraceContext{}},
		{"lowercase names are not read", map[string]string{"traceparent": parent}, proto.TraceContext{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := TraceFromEnv(func(k string) string { return tc.env[k] }); got != tc.want {
				t.Errorf("TraceFromEnv(%v) = %+v, want %+v", tc.env, got, tc.want)
			}
		})
	}
}
