package client

import (
	"strings"

	"github.com/ariesworx/aries/internal/proto"
)

// Input is everything the session rule may read. It does no I/O: the
// caller supplies what it learned from the process, a file or a tool
// call. Getenv may be nil, which reads nothing.
type Input struct {
	// Getenv reads the process environment.
	Getenv func(string) string
	// Recorded is a session id another process of this user wrote for
	// this machine's one cloud-agent run. It is used only when
	// AllowRecorded is set, and only when this process is not some
	// other harness.
	Recorded      string
	AllowRecorded bool
	// Run is this process's agent-run token (RunToken), 16 hex digits,
	// or "" when the platform cannot name the run. RunBound is the
	// session id a hook stored for that token when the hook had the
	// harness's own id.
	Run, RunBound string
	// Meta is a session id a tool call's metadata carried (Codex's
	// threadId). It is not an environment variable.
	Meta string
}

// Result is the session and harness Identity chose, and which rule won.
// Source is an environment variable's name, or meta, recorded, bound,
// run, marker, ci or cli.
type Result struct {
	Session string
	Harness string
	Source  string
}

// harnessOfEnv is the harness a session variable names, when
// ARIES_HARNESS is unset. AGENT_SESSION_ID is not here: the name is
// generic, and a marker says which harness it was. A switch, not a
// map: a package-level map is allocated in every process, and the
// init budget counts it (cmd/aries TestInitAllocations).
func harnessOfEnv(key string) string {
	switch key {
	case "CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID":
		return "claude-code"
	case "CODEX_THREAD_ID":
		return "codex"
	case "CURSOR_CONVERSATION_ID":
		return "cursor"
	case "GEMINI_SESSION_ID":
		return "gemini"
	case "COPILOT_AGENT_SESSION_ID":
		return "copilot"
	case "OPENCODE_SESSION_ID":
		return "opencode"
	default:
		return ""
	}
}

// Identity decides the session and the harness of one process.
//
// The session is the first of these that is a session id (one line, at
// most 255 characters, of letters, digits and . _ : -):
//
//  1. ARIES_SESSION, which may be cli or ci.
//  2. A harness's own id, in SessionEnv's order. cli and ci are passed
//     over: only ARIES_SESSION names those.
//  3. Meta, a tool call's thread id, the same way. With no harness yet,
//     it is Codex's.
//  4. Recorded, when the caller asked and this process is Cursor's or
//     not yet any harness. An empty harness becomes cursor: the file is
//     that vendor's conversation.
//  5. RunBound, the id a hook stored for this run, when a harness marks
//     the process.
//  6. agent-HARNESS- and Run, when a harness marks the process and Run
//     is a run token. Two runs of one harness are two sessions; one run
//     is one session.
//  7. agent-HARNESS, when a harness marks the process and the run cannot
//     be named. Every such command on the machine shares it.
//  8. ci, where CI=true.
//  9. cli, a person's terminal.
//
// A value that is not a session id is skipped, and the next rule is
// used. ARIES_HARNESS, when set, is the harness whatever else is.
func Identity(in Input) Result {
	getenv := in.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	harness := harnessFrom(getenv)

	if v := getenv("ARIES_SESSION"); ValidSessionID(v) {
		return Result{Session: v, Harness: harness, Source: "ARIES_SESSION"}
	}
	for _, key := range SessionEnv[1:] {
		v := getenv(key)
		if !usableSession(v) {
			continue
		}
		h := harness
		if getenv("ARIES_HARNESS") == "" {
			if named := harnessOfEnv(key); named != "" {
				h = named
			}
		}
		return Result{Session: v, Harness: h, Source: key}
	}
	if usableSession(in.Meta) {
		h := harness
		if getenv("ARIES_HARNESS") == "" && h == "" {
			h = "codex"
		}
		return Result{Session: in.Meta, Harness: h, Source: "meta"}
	}
	if in.AllowRecorded && usableSession(in.Recorded) && (harness == "" || harness == "cursor") {
		h := harness
		if h == "" {
			h = "cursor"
		}
		return Result{Session: in.Recorded, Harness: h, Source: "recorded"}
	}
	name, marked := markerName(getenv)
	if !marked {
		if raw := getenv("ARIES_HARNESS"); raw != "" {
			name, marked = agentName(raw), true
		}
	}
	if marked && usableSession(in.RunBound) {
		return Result{Session: in.RunBound, Harness: harness, Source: "bound"}
	}
	if marked && validRun(in.Run) {
		h := harness
		if h == "" {
			h = name
		}
		return Result{Session: AgentSessionPrefix + name + "-" + in.Run, Harness: h, Source: "run"}
	}
	if marked {
		h := harness
		if h == "" {
			h = name
		}
		return Result{Session: AgentSessionPrefix + name, Harness: h, Source: "marker"}
	}
	if getenv("CI") == "true" {
		return Result{Session: proto.CISession, Harness: harness, Source: "ci"}
	}
	return Result{Session: CLISession, Harness: harness, Source: "cli"}
}

// ValidSessionID reports whether s is a session id the client will send
// on its own: one line of at most 255 characters, from letters, digits
// and the four marks . _ : -.
func ValidSessionID(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}

// usableSession is a harness's id: a session id, and not cli or ci,
// which only ARIES_SESSION may name.
func usableSession(s string) bool {
	return ValidSessionID(s) && s != CLISession && s != proto.CISession
}

// validRun reports whether s is a run token: 16 hex digits.
func validRun(s string) bool {
	if len(s) != 16 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || (c > '9' && c < 'a') || c > 'f' {
			return false
		}
	}
	return true
}

// markerName is the harness label of the first agent marker that is
// set, from AgentMarkers. The bool is false when none is.
func markerName(getenv func(string) string) (string, bool) {
	for _, m := range AgentMarkers {
		v := getenv(m.Env)
		if v == "" {
			continue
		}
		if m.Harness != "" {
			return m.Harness, true
		}
		return agentName(v), true
	}
	return "", false
}

// harnessFrom names the harness: ARIES_HARNESS, else the harness of the
// first usable session variable, else a marker's label, else claude-code
// where CLAUDECODE=1.
func harnessFrom(getenv func(string) string) string {
	if h := getenv("ARIES_HARNESS"); h != "" {
		return h
	}
	for _, key := range SessionEnv[1:] {
		if !usableSession(getenv(key)) {
			continue
		}
		if h := harnessOfEnv(key); h != "" {
			return h
		}
	}
	// CLAUDECODE before a marker: an IDE extension sets it in a terminal
	// that may also carry another harness's marker, and the harness
	// name followed Claude Code first.
	if getenv("CLAUDECODE") == "1" {
		return "claude-code"
	}
	if name, ok := markerName(getenv); ok {
		return name
	}
	return ""
}

// harnessVar is a variable read only to refuse cli and ci
// (SessionRefusal): one a
// harness sets for its agent's commands that is no marker, since its
// vendor does not document it or a person's terminal may have it too.
// value, when set, is the one value that counts, matched without case;
// "" counts any. A strong one refuses cli even at a terminal.
type harnessVar struct {
	env, value string
	strong     bool
}

// harnessVars are those variables, the maintainer's decisions of 14 Dec
// 2026 (ar-dsy6ictw). Strong: Claude Code's cloud session, which no
// person types in; Codex's sandbox; Windsurf's Cascade terminal; Junie's
// data directory; Amp's thread and AGENT=amp. Weak, kept by a person at
// a terminal: CLAUDECODE and CLAUDE_CODE_ENTRYPOINT, which Claude Code's
// IDE extensions set in a person's terminals; Kiro's TERM_PROGRAM,
// which its terminals have whoever types; and AWS_EXECUTION_ENV, which
// Amazon Q Developer CLI sets and AWS sets in CloudShell, Lambda and
// ECS too. An array, not a slice or a map, so that it costs nothing at
// init (cmd/aries TestInitAllocations).
var harnessVars = [...]harnessVar{
	{env: "CLAUDE_CODE_REMOTE", strong: true},
	{env: "CODEX_SANDBOX", strong: true},
	{env: "CODEX_SANDBOX_NETWORK_DISABLED", strong: true},
	{env: "WINDSURF_CASCADE_TERMINAL", strong: true},
	{env: "JUNIE_DATA", strong: true},
	{env: "AMP_CURRENT_THREAD_ID", strong: true},
	{env: "AGENT", value: "amp", strong: true},
	{env: "CLAUDECODE"},
	{env: "CLAUDE_CODE_ENTRYPOINT"},
	{env: "TERM_PROGRAM", value: "kiro"},
	{env: "AWS_EXECUTION_ENV"},
}

// HarnessSignal names the variable that says an agent harness runs this
// process, and whether it is strong: a terminal does not tell a person
// apart under it. Strong: ARIES_HARNESS, an agent marker, any SessionEnv
// harness variable (ARIES_SESSION is not one) and the strong ones of
// harnessVars. Weak: the rest of harnessVars. A strong one is named
// before any weak one; "" when none is set. A variable that counts by
// its value is named with it, as AGENT=amp.
func HarnessSignal(getenv func(string) string) (name string, strong bool) {
	if getenv("ARIES_HARNESS") != "" {
		return "ARIES_HARNESS", true
	}
	for _, m := range AgentMarkers {
		if getenv(m.Env) != "" {
			return m.Env, true
		}
	}
	for _, key := range SessionEnv[1:] {
		if getenv(key) != "" {
			return key, true
		}
	}
	weak := ""
	for _, v := range harnessVars {
		got := getenv(v.env)
		if got == "" || (v.value != "" && !strings.EqualFold(got, v.value)) {
			continue
		}
		name := v.env
		if v.value != "" {
			name += "=" + v.value
		}
		if v.strong {
			return name, true
		}
		if weak == "" {
			weak = name
		}
	}
	return weak, false
}

// SessionRefusedError is the client's refusal of the session cli or ci
// under an agent harness (SessionRefusal). It wraps the *proto.Error
// the CLI prints, which errors.As finds, and tells a caller that nothing
// was dialed. Session is the session refused, cli or ci; Signal is the
// variable HarnessSignal named, "" with no environment. Ancestor is the
// harness HarnessAncestor found among the process's ancestors, when it,
// and no variable, refused cli.
type SessionRefusedError struct {
	Refusal  *proto.Error
	Session  string
	Signal   string
	Ancestor string
}

func (e *SessionRefusedError) Error() string { return e.Refusal.Error() }

// Unwrap returns the refusal as a *proto.Error.
func (e *SessionRefusedError) Unwrap() error { return e.Refusal }

// cliRefusalFix is the refusal of cli's fix: for a person, and for an
// agent.
const cliRefusalFix = "a person: run this in your own terminal; an agent: use the aries MCP tools and leave the harness's session id as it set it; ARIES_SESSION=cli is refused under an agent harness"

// ciRefusalFix is the refusal of ci's fix. It names no way past the
// refusal: a CI job's report belongs in its workflow, not an agent's
// shell.
const ciRefusalFix = "an agent: use the aries MCP tools and leave the harness's session id as it set it; a CI job reports from its workflow, not an agent's shell; ARIES_SESSION=ci is refused under an agent harness outside a CI job"

// SessionRefusal refuses a process an agent harness runs the two
// sessions an agent must not take: a person's, cli, and a CI job's, ci,
// outside a CI job. Any other session is not refused; nil when the
// session stands.
//
// cli is refused however the process came to it: Identity's fallback,
// when an agent unsets its harness's session id or sets it to cli;
// ARIES_SESSION=cli; or a command that chooses cli itself (`aries land`,
// `aries pull-job`). An agent must not act as the person whose key it
// holds (ar-dsy6ictw). person says a terminal is at the process's
// standard input or error. That usually means a person, but Cursor,
// Gemini CLI, Copilot's agent mode and Codex can run an agent's shell
// under a pseudo-terminal, so it excuses only a weak signal
// (HarnessSignal), which a person's IDE terminal may carry.
//
// ancestor is the CLI harness among the process's ancestors
// ([HarnessAncestor]), "" when none was found or none was looked for.
// A harness there refuses cli whatever the environment and the terminal
// say: `env -i` leaves no variable, and a pseudo-terminal the agent
// made looks like a person (ar-p4dnz5v4). A variable that refuses is
// named before it. It does not bear on ci.
//
// ci is refused under a strong signal, at a terminal or not, unless
// CI=true, as a CI job's runner sets it: claude-code-action runs Claude
// Code with CI=true and keeps ci. A weak signal does not refuse it. The
// ci `aries land` chooses has CI=true already ([DefaultSession]), so
// only ARIES_SESSION=ci is refused. This is a speed bump: an agent can
// set CI=true too (ar-uxpapn76); the store's rule is the wall.
//
// getenv nil reads no environment at all, and fails closed for both.
// The message names the variable, never its value.
func SessionRefusal(session string, getenv func(string) string, person bool, ancestor string) *SessionRefusedError {
	switch session {
	case CLISession:
		if getenv == nil {
			return &SessionRefusedError{Session: session, Refusal: proto.Errf(proto.CodeForbidden, cliRefusalFix,
				"aries has no environment to read, so cannot tell a person from an agent harness, and does not take a person's session cli")}
		}
		sig, strong := HarnessSignal(getenv)
		if sig != "" && (!person || strong) {
			return &SessionRefusedError{Session: session, Signal: sig, Refusal: proto.Errf(proto.CodeForbidden, cliRefusalFix,
				"aries runs under an agent harness ("+sig+" is set) and does not take a person's session cli there")}
		}
		if ancestor == "" {
			return nil
		}
		return &SessionRefusedError{Session: session, Ancestor: ancestor, Refusal: proto.Errf(proto.CodeForbidden, cliRefusalFix,
			"aries runs under an agent harness (an ancestor process is "+ancestor+") and does not take a person's session cli there")}
	case proto.CISession:
		if getenv == nil {
			return &SessionRefusedError{Session: session, Refusal: proto.Errf(proto.CodeForbidden, ciRefusalFix,
				"aries has no environment to read, so cannot tell a CI job from an agent harness, and does not take the session ci")}
		}
		sig, strong := HarnessSignal(getenv)
		if !strong || getenv("CI") == "true" {
			return nil
		}
		return &SessionRefusedError{Session: session, Signal: sig, Refusal: proto.Errf(proto.CodeForbidden, ciRefusalFix,
			"aries runs under an agent harness ("+sig+" is set) outside a CI job, and does not take a CI job's session ci there")}
	}
	return nil
}
