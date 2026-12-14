package client

import "github.com/ariesworx/aries/internal/proto"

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

// codexSandboxEnv are the variables Codex sets for the commands its
// sandbox runs. Codex does not document them, so they are no markers
// and name no session; they are read only to refuse cli, which fails
// closed (Edward's decision, ar-dsy6ictw).
var codexSandboxEnv = [...]string{"CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED"}

// HarnessSignal names the variable that says an agent harness runs this
// process: ARIES_HARNESS, an agent marker, any SessionEnv harness
// variable (ARIES_SESSION is not one), Claude Code's CLAUDECODE or
// CLAUDE_CODE_ENTRYPOINT, CLAUDE_CODE_REMOTE, its cloud session, or
// Codex's sandbox variables. "" when none is set. Claude Code's IDE
// extensions set CLAUDECODE in a person's terminals too, so it is not a
// marker: [CLIRefusal] tells that person apart by the terminal.
func HarnessSignal(getenv func(string) string) string {
	if getenv("ARIES_HARNESS") != "" {
		return "ARIES_HARNESS"
	}
	for _, m := range AgentMarkers {
		if getenv(m.Env) != "" {
			return m.Env
		}
	}
	for _, key := range SessionEnv[1:] {
		if getenv(key) != "" {
			return key
		}
	}
	for _, key := range [...]string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_REMOTE"} {
		if getenv(key) != "" {
			return key
		}
	}
	for _, key := range codexSandboxEnv {
		if getenv(key) != "" {
			return key
		}
	}
	return ""
}

// CLIRefusal refuses the session cli to a process an agent harness
// runs, however it came to be cli: Identity's fallback, when an agent
// unsets its harness's session id or sets it to cli; ARIES_SESSION=cli;
// or a command that chooses cli itself (`aries land`, `aries
// pull-job`). An agent must not act as the person whose key it holds.
// person says a terminal is at the process's standard input or error,
// which an agent's shell tool never has and a person's terminal, an
// IDE's or a desktop app's integrated one included, has. Any session
// but cli, ci among them, is not refused. The message names the
// variable, never its value. nil when cli stands.
func CLIRefusal(session string, getenv func(string) string, person bool) *proto.Error {
	if session != CLISession || person || getenv == nil {
		return nil
	}
	sig := HarnessSignal(getenv)
	if sig == "" {
		return nil
	}
	return proto.Errf(proto.CodeForbidden,
		"an agent uses the aries MCP tools, or runs aries with its harness's session id left as the harness set it; a person runs this in their own terminal; ARIES_SESSION=cli is refused under an agent harness",
		"aries runs under an agent harness ("+sig+" is set) and does not take a person's session cli there")
}
