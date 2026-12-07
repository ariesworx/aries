package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/ariesworx/aries/internal/proto"
)

// SessionEnv lists the environment variables that name the harness session,
// most specific first. ARIES_SESSION is set by hand or by a harness's
// MCP config. The others are each harness's own, set for the commands
// its agent runs, each unique to a session or thread (docs/agents.md,
// Sessions): Claude Code's CLAUDE_CODE_SESSION_ID (CLAUDE_SESSION_ID is
// its older spelling), Codex's CODEX_THREAD_ID (not CODEX_SESSION_ID,
// which a thread's subagents share), GitHub Copilot CLI's
// COPILOT_AGENT_SESSION_ID, OpenCode's OPENCODE_SESSION_ID and Goose's
// AGENT_SESSION_ID. A harness that sets none may still mark its commands
// (AgentMarkers).
var SessionEnv = []string{"ARIES_SESSION", "CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID",
	"CODEX_THREAD_ID", "COPILOT_AGENT_SESSION_ID", "OPENCODE_SESSION_ID", "AGENT_SESSION_ID"}

// SessionFromEnv returns the first non-empty variable of SessionEnv, or ""
// to let the server assign a session id. A harness's variable whose value
// is CLISession or proto.CISession is passed over: only ARIES_SESSION, set
// by hand, names a person's or a CI job's session, and a variable as
// generic as AGENT_SESSION_ID may be some other tool's.
func SessionFromEnv(getenv func(string) string) string {
	for i, k := range SessionEnv {
		v := getenv(k)
		if v == "" || i > 0 && (v == CLISession || v == proto.CISession) {
			continue
		}
		return v
	}
	return ""
}

// AgentEnv is the marker `aries setup` writes into a harness's static
// environment for the commands its agent runs, where the harness has
// one, set to the harness's name; a person may set it in a wrapper of
// their own for a harness that has none.
const AgentEnv = "ARIES_AGENT"

// AgentMarker is an environment variable a harness sets, to any value,
// for the commands its agent runs and never in a terminal a person
// types in. Harness names the session's harness; "" takes it from the
// variable's value.
type AgentMarker struct{ Env, Harness string }

// AgentMarkers are the markers that say an agent runs this process,
// read in order where no SessionEnv variable is set: aries's own, then
// each harness's as its vendor documents it or its source sets it, then
// AI_AGENT, which several harnesses set to their own name. CLAUDECODE is
// not one: Claude Code's IDE extensions set it in a person's terminals
// too. docs/agents.md lists markers seen but not documented, which are
// not read.
var AgentMarkers = []AgentMarker{
	{Env: AgentEnv},
	{Env: "GEMINI_CLI", Harness: "gemini"},
	{Env: "CURSOR_AGENT", Harness: "cursor"},
	{Env: "COPILOT_AGENT", Harness: "copilot"},
	{Env: "CLINE_ACTIVE", Harness: "cline"},
	{Env: "ROO_ACTIVE", Harness: "roo"},
	{Env: "AI_AGENT"},
}

// AgentSessionPrefix begins the session of a command an agent marker
// marks.
const AgentSessionPrefix = "agent-"

// maxAgentName bounds the harness's name in an agent's session.
const maxAgentName = 40

// AgentSession returns the session of a command that the first marker of
// AgentMarkers set marks: "agent-" and the harness's name, lowercase
// letters, digits and hyphens. It is the same for every command of that
// harness on the machine, so a claim one command takes is the next one's
// too, and it is never CLISession, so the server refuses a person's act
// from it. It returns "" when no marker is set. Any value counts: a
// marker set by mistake costs a person the session cli, which a refusal's
// fix names, and never gives an agent that session.
func AgentSession(getenv func(string) string) string {
	for _, m := range AgentMarkers {
		v := getenv(m.Env)
		if v == "" {
			continue
		}
		name := m.Harness
		if name == "" {
			name = agentName(v)
		}
		return AgentSessionPrefix + name
	}
	return ""
}

// agentName reduces a marker's value to lowercase letters, digits and
// single hyphens, at most maxAgentName bytes; "unknown" when nothing is
// left.
func agentName(v string) string {
	var b strings.Builder
	hyphen := false
	for _, c := range strings.ToLower(v) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			if hyphen && b.Len() > 0 {
				b.WriteByte('-')
			}
			hyphen = false
			b.WriteRune(c)
		default:
			hyphen = true
		}
		if b.Len() >= maxAgentName {
			break
		}
	}
	name := strings.TrimRight(b.String()[:min(b.Len(), maxAgentName)], "-")
	if name == "" {
		return "unknown"
	}
	return name
}

// DefaultSession returns the session a command runs in: the harness's
// (SessionFromEnv); else, where an agent marker is set, the agent's
// (AgentSession); else, where CI=true, as GitHub Actions and GitLab CI
// set it, CISession, a CI job's; else CLISession, a person's terminal.
func DefaultSession(getenv func(string) string) string {
	if s := SessionFromEnv(getenv); s != "" {
		return s
	}
	if s := AgentSession(getenv); s != "" {
		return s
	}
	if getenv("CI") == "true" {
		return proto.CISession
	}
	return CLISession
}

// The environment variables that carry a W3C trace context into a
// process, by the OpenTelemetry convention for environment carriers.
const (
	TraceparentEnv = "TRACEPARENT"
	TracestateEnv  = "TRACESTATE"
)

// TraceFromEnv returns the trace context the process was started with,
// from TRACEPARENT and TRACESTATE, or the zero value when there is none
// or it is not a valid one ([proto.ParseTraceContext]): the environment
// is checked as a request frame is, and what does not parse is not sent.
func TraceFromEnv(getenv func(string) string) proto.TraceContext {
	tc, _ := proto.ParseTraceContext(getenv(TraceparentEnv), getenv(TracestateEnv))
	return tc
}

// traceKey is the context key of a call's own trace context.
type traceKey struct{}

// WithTrace returns ctx carrying tc for the calls made under it: a
// [Conn.Call] under the returned context sends tc on its request in
// place of the connection's own ([Options.Trace]). It is how a process
// that serves many pieces of work on one connection, as `aries mcp` does,
// gives each its caller's trace. The zero value carries nothing, so the
// connection's is sent.
func WithTrace(ctx context.Context, tc proto.TraceContext) context.Context {
	if tc == (proto.TraceContext{}) {
		return ctx
	}
	return context.WithValue(ctx, traceKey{}, tc)
}

// TraceFrom returns the trace context [WithTrace] put on ctx.
func TraceFrom(ctx context.Context) (proto.TraceContext, bool) {
	tc, ok := ctx.Value(traceKey{}).(proto.TraceContext)
	return tc, ok
}

// HarnessFromEnv names the agent harness this process runs under, as an
// `aries setup` agent name, for the agents registry: ARIES_HARNESS (which
// setup writes into every MCP config) wins; else CLAUDECODE=1 means
// claude-code and GEMINI_CLI=1 means gemini, the markers those harnesses
// set for the commands they run; else "".
func HarnessFromEnv(getenv func(string) string) string {
	switch {
	case getenv("ARIES_HARNESS") != "":
		return getenv("ARIES_HARNESS")
	case getenv("CLAUDECODE") == "1":
		return "claude-code"
	case getenv("GEMINI_CLI") == "1":
		return "gemini"
	}
	return ""
}

// CLISession is the session of a person's own `aries` commands: one per
// principal and machine, so a claim taken in one command is the same
// session's in the next. The server lets only this session renew every
// session's claims (`aries away`).
const CLISession = proto.CLISession

// NewSessionID returns a random session id, "m-" and 16 hex digits, for a
// process that runs without a harness session id.
func NewSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	return "m-" + hex.EncodeToString(b[:])
}
