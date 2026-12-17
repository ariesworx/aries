package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxInput bounds the hook's input; a command past the parser's limit is
// unreadable anyway.
const maxInput = 1 << 20

// Hook is one run of `aries guard --hook`: the call's JSON on Stdin, its
// decision as JSON from Run. Harness selects that JSON. Empty and
// "claude-code" are Claude Code's PreToolUse decision. "cursor" is
// Cursor's permission decision for beforeShellExecution, preToolUse and
// beforeReadFile (docs/design/guard.md §9). "codex" is Codex's
// PreToolUse, which only denies (codex.go). "gemini" is Gemini CLI's
// BeforeTool decision, deny only.
type Hook struct {
	Stdin  io.Reader
	Getenv func(string) string
	// DataDir is aries's data directory, where snapshots and the count of
	// denials are kept; "" when there is none.
	DataDir string
	// Project reports whether the repository whose top is dir is an
	// Aries project, one with an .aries.yaml; nil for none. With the
	// policy file, it says whether the repository uses the guard
	// (UsesGuard).
	Project func(dir string) bool
	// ProjectDir is the directory of the session's project when the hook
	// was given one (`aries -C DIR guard --hook`, as `aries setup
	// --global --dir` writes it). Empty takes the harness's project
	// directory (projectDir). It decides what is not in a repository: a
	// call outside any, and input that cannot be read. A call in a
	// repository is that repository's, but for the project's path denies
	// and its policy file, which deny a write to the project from another
	// repository too (Call.ProjectTop).
	ProjectDir string
	Now        func() time.Time
	// Getwd is the process's working directory, os.Getwd when nil. A hook
	// payload whose cwd is missing or relative is decided there
	// (workDir): the hook process runs in the session's directory.
	Getwd func() (string, error)
	// Harness is the hook's output shape: "" and "claude-code" for Claude
	// Code, "cursor" for Cursor, "codex" for Codex, "gemini" for Gemini CLI.
	Harness string
}

// EnvProjectDir is the variable Claude Code sets for a hook to the
// project's directory (Hooks reference, "Reference scripts by path").
// Cursor sets the same name as an alias of CURSOR_PROJECT_DIR.
const EnvProjectDir = "CLAUDE_PROJECT_DIR"

// EnvCursorProjectDir is the variable Cursor sets for a hook to the
// workspace root (hooks reference, "Environment variables").
const EnvCursorProjectDir = "CURSOR_PROJECT_DIR"

// hookInput is the part of Claude Code's PreToolUse input the guard
// reads (Hooks reference, "PreToolUse input").
type hookInput struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		Command      string `json:"command"`
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	} `json:"tool_input"`
}

// hookOutput is the decision (Hooks reference, "PreToolUse decision
// control" and "JSON output").
type hookOutput struct {
	Specific      *specific `json:"hookSpecificOutput,omitempty"`
	SystemMessage string    `json:"systemMessage,omitempty"`
}

type specific struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
}

// Run decides the call on Stdin and returns the JSON to print, or nil
// to print nothing (no decision, or not in a git repository). It never
// fails. When it cannot read its policy or its input, a headless run gets
// a denial; a Desktop session in a repository that uses the guard
// (UsesGuard) gets a denial of every shell command, and the built-in
// denies for the file tools, whose paths Claude Code's own rules match
// exactly; one in a repository that does not gets the built-in denies.
// A Desktop session also gets a line saying so (docs/design/guard.md §6,
// §14). Cursor's harness prints a decision for the same answers, and a
// no-decision is {"continue":true} rather than silence: a permission
// hook that prints nothing is a failure when the hook entry fails closed.
func (h Hook) Run() []byte {
	if h.Harness == "codex" {
		return h.codexRun()
	}
	v, msg := h.decide(h.read())
	switch {
	case h.cursor():
		return cursorOut(v, msg)
	case h.gemini():
		return geminiOut(v, msg)
	}
	return h.out(v, msg)
}

// read parses Stdin as the harness's hook payload and returns the call
// in Claude Code's shape, or the reason it could not.
func (h Hook) read() (hookInput, error) {
	b, err := io.ReadAll(io.LimitReader(h.Stdin, maxInput+1))
	switch {
	case err != nil:
		return hookInput{}, err
	case len(b) > maxInput:
		return hookInput{}, errors.New("the hook's input is larger than 1 MiB")
	}
	switch {
	case h.cursor():
		return cursorCall(b)
	case h.gemini():
		return geminiCall(b, h.projectDir(), h.workDir)
	}
	var in hookInput
	if err = json.Unmarshal(b, &in); err != nil {
		if h.Harness == "codex" {
			return hookInput{}, errors.New("the hook's input is not Codex's PreToolUse JSON")
		}
		return hookInput{}, errors.New("the hook's input is not Claude Code's PreToolUse JSON")
	}
	return in, nil
}

// decide is the answer for a call already read, and the line for the
// person when the policy was not applied. A call outside a repository
// that gets no decision comes back as the zero verdict and an empty
// message, which out prints as nothing.
func (h Hook) decide(in hookInput, err error) (Verdict, string) {
	headless := h.Getenv(EnvPolicy) != ""
	if err != nil {
		msg := "aries guard: policy not applied: " + err.Error()
		switch {
		case headless:
			return failClosed(err), ""
		case h.UsesGuard(Top(h.projectDir())):
			return h.shellClosed(err), msg
		}
		return Verdict{}, msg
	}
	in.Cwd = h.workDir(in.Cwd)
	top := Top(in.Cwd)
	if top == "" {
		return h.outside(in)
	}
	pol, mode, protected, perr := h.policy(in.SessionID, headless)
	c := Call{Tool: in.ToolName, Command: in.ToolInput.Command, FilePath: in.ToolInput.FilePath,
		Cwd: in.Cwd, Top: top, Repo: Origin(top), RepoOthers: OtherRemotes(top), GitLab: GitLabOrigin(top), Getenv: h.Getenv, Protected: protected}
	c.Push, c.PushDefault = SessionPushOrigin(top, Top(h.projectDir()), h.Getenv)
	if c.FilePath == "" {
		c.FilePath = in.ToolInput.NotebookPath
	}
	// A call from another repository than the project's still meets the
	// project's path denies and its policy file there, and only those:
	// what it is allowed is its own repository's.
	if pt := Top(h.projectDir()); pt != "" && pt != top && h.UsesGuard(pt) {
		c.ProjectTop = pt
	}
	var v Verdict
	msg := ""
	switch {
	case perr != nil && mode == Headless:
		v = failClosed(perr)
	case perr != nil:
		msg = "aries guard: policy not applied: " + perr.Error()
		// A call in a repository is that repository's to fail closed,
		// never ProjectDir's: -C names the project only for a call made
		// outside any repository (outside).
		if c.Tool == "Bash" && h.UsesGuard(top) {
			v = h.shellClosed(perr)
		} else {
			v = BuiltinPolicy().Decide(c, Desktop)
		}
	default:
		v = pol.Decide(c, mode)
	}
	if v.Answer == Deny && h.DataDir != "" {
		count(h.DataDir, h.now(), in.SessionID, mode, in.ToolName, v.Rule)
	}
	return v, msg
}

// outside decides a call made outside any git repository: nothing,
// unless Claude Code's project directory is a repository that uses the
// guard. Then the session's policy decides it, as for a call in that
// repository with the snapshot protected, and its denials stand: the
// built-in denies (`gh pr merge 1 -R owner/repo` from /tmp), the policy
// file's, its path denies of files in the repository, a write to the
// session's snapshot, and in a headless run what cannot be read. So does
// a Desktop session's ask for what it cannot read: that ask is what
// keeps a write the guard cannot follow (`cd DIR && echo x > s.yaml`,
// a path in a variable) from reaching the snapshot unasked. Its allows
// and its other asks are the repository's, not given to a call made
// outside it. A policy that cannot be read gives the built-in denies,
// and a headless run's a denial of every call (failClosed).
func (h Hook) outside(in hookInput) (Verdict, string) {
	top := Top(h.projectDir())
	if !h.UsesGuard(top) {
		return Verdict{}, ""
	}
	pol, mode, protected, perr := h.policy(in.SessionID, h.Getenv(EnvPolicy) != "")
	c := Call{Tool: in.ToolName, Command: in.ToolInput.Command, FilePath: in.ToolInput.FilePath,
		Cwd: in.Cwd, Top: top, Repo: Origin(top), RepoOthers: OtherRemotes(top), GitLab: GitLabOrigin(top), Getenv: h.Getenv, Protected: protected}
	c.Push, c.PushDefault = PushOrigin(top, h.Getenv)
	if c.FilePath == "" {
		c.FilePath = in.ToolInput.NotebookPath
	}
	var v Verdict
	switch {
	case perr != nil && mode == Headless:
		v = failClosed(perr)
	case perr != nil:
		v = BuiltinPolicy().Decide(c, Desktop)
	default:
		v = pol.Decide(c, mode)
	}
	switch {
	case v.Answer == Ask && v.Rule == "unreadable":
		return v, ""
	case v.Answer != Deny:
		return Verdict{}, ""
	}
	if h.DataDir != "" {
		count(h.DataDir, h.now(), in.SessionID, mode, in.ToolName, v.Rule)
	}
	return v, ""
}

// projectDir is the session's project directory. ProjectDir, from -C,
// wins. Otherwise Claude Code's variable, and for Cursor or Gemini CLI,
// whose hooks get it as an alias, their own when it is unset.
func (h Hook) projectDir() string {
	if h.ProjectDir != "" {
		return h.ProjectDir
	}
	if d := h.Getenv(EnvProjectDir); d != "" {
		return d
	}
	switch {
	case h.cursor():
		return h.Getenv(EnvCursorProjectDir)
	case h.gemini():
		return h.Getenv(EnvGeminiProjectDir)
	}
	return ""
}

func (h Hook) cursor() bool { return h.Harness == "cursor" }

// workDir is the directory the call runs in. An absolute cwd is that
// directory. A missing or relative cwd is the process's absolute
// directory, with a relative cwd joined to it, so a payload that omits
// cwd is still decided in the checkout the hook process is in. A process
// directory that cannot be read, or is not absolute, leaves cwd as the
// payload sent it, and Top then finds no repository.
func (h Hook) workDir(cwd string) string {
	if filepath.IsAbs(cwd) {
		return cwd
	}
	wd, err := h.getwd()
	if err != nil || !filepath.IsAbs(wd) {
		return cwd
	}
	if cwd == "" {
		return wd
	}
	return filepath.Join(wd, cwd)
}

func (h Hook) getwd() (string, error) {
	if h.Getwd != nil {
		return h.Getwd()
	}
	return os.Getwd()
}

func (h Hook) gemini() bool { return h.Harness == "gemini" }

// UsesGuard reports whether the repository whose top is top uses the
// guard: it has the policy file, or it is an Aries project (Project).
// One that does neither has no policy for the guard to fail to read, so
// a Desktop session there is never shut out by it; "" uses none.
func (h Hook) UsesGuard(top string) bool {
	if top == "" {
		return false
	}
	if fi, err := os.Stat(filepath.Join(top, File)); err == nil && fi.Mode().IsRegular() {
		return true
	}
	return h.Project != nil && h.Project(top)
}

// policy reads the session's snapshot: the one EnvPolicy names, else the
// session's under the data directory. It returns the directories and
// files no call may write, and the session's mode, which is headless
// when EnvPolicy is set even if its snapshot cannot be read.
func (h Hook) policy(session string, headless bool) (*Policy, Mode, []string, error) {
	var protected []string
	if h.DataDir != "" {
		protected = append(protected, SnapshotDir(h.DataDir))
	}
	mode := Desktop
	if headless {
		mode = Headless
	}
	path := h.Getenv(EnvPolicy)
	if path != "" {
		protected = append(protected, path)
	} else {
		if h.DataDir == "" {
			return nil, mode, protected, errors.New("aries has no data directory to keep the session's snapshot in")
		}
		var err error
		if path, err = SnapshotPath(h.DataDir, session); err != nil {
			return nil, mode, protected, err
		}
	}
	b, err := os.ReadFile(path) //nolint:gosec // the session's own snapshot, in aries's data directory or where the dispatcher put it
	if errors.Is(err, os.ErrNotExist) {
		return nil, mode, protected, errors.New("no snapshot of the policy for this session: start a new session, whose `aries prime --hook` takes one")
	}
	if err != nil {
		return nil, mode, protected, errors.New("the session's snapshot of the policy cannot be read")
	}
	p, m, err := ReadSnapshot(b)
	if headless {
		m = Headless
	}
	return p, m, protected, err
}

func (h Hook) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// failClosed is a headless run's denial when the guard cannot decide.
func failClosed(err error) Verdict {
	return Verdict{Answer: Deny, Rule: "unavailable",
		Reason: "aries guard: the guard could not read its policy, so nothing runs: " + err.Error() + ".\n" +
			"fix: stop, and hand off saying the guard could not read its policy; the dispatcher's log has more."}
}

// shellClosed is a Desktop session's denial of a shell command when the
// guard cannot decide in a repository that uses it: the harness's own
// rules cannot read through a wrapper, so they are no check of a shell
// command alone (coarse.go).
func (h Hook) shellClosed(err error) Verdict {
	setup := "claude-code"
	if h.Harness != "" {
		setup = h.Harness
	}
	return Verdict{Answer: Deny, Rule: "unavailable",
		Reason: "aries guard: the guard could not read its policy, so no shell command runs: " + err.Error() + ".\n" +
			"fix: stop, and tell the person: a new session takes a new snapshot of the policy, `aries guard --check` shows what is wrong with " + File + ", and `aries setup " + setup + " --write` repairs the hook."}
}

// cursorInput is the part of a Cursor hook payload the guard reads
// (hooks reference, read 10 December 2026). tool_input is an object, or
// a JSON string of one, as beforeMCPExecution sends.
type cursorInput struct {
	HookEventName  string          `json:"hook_event_name"`
	ConversationID string          `json:"conversation_id"`
	SessionID      string          `json:"session_id"`
	Cwd            string          `json:"cwd"`
	Command        string          `json:"command"`
	FilePath       string          `json:"file_path"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	WorkspaceRoots []string        `json:"workspace_roots"`
}

// cursorTool is the object tool_input carries for Shell, Write and Delete.
type cursorTool struct {
	Command      string `json:"command"`
	FilePath     string `json:"file_path"`
	Path         string `json:"path"`
	TargetFile   string `json:"target_file"`
	NotebookPath string `json:"notebook_path"`
}

// cursorCall reads a Cursor payload as Claude Code's hook input, so the
// same policy decides it. A payload that is not JSON, or a tool_input
// that is not an object, is an error and the call fails closed. An event
// the guard does not check (sessionStart, stop, an MCP tool) is a call
// with no tool, which is no decision.
func cursorCall(b []byte) (hookInput, error) {
	var in cursorInput
	if err := json.Unmarshal(b, &in); err != nil {
		return hookInput{}, errors.New("the hook's input is not Cursor's hook JSON")
	}
	h := hookInput{SessionID: in.SessionID, Cwd: in.Cwd}
	if h.SessionID == "" {
		h.SessionID = in.ConversationID
	}
	if h.Cwd == "" && len(in.WorkspaceRoots) > 0 {
		h.Cwd = in.WorkspaceRoots[0]
	}
	switch in.HookEventName {
	case "beforeShellExecution":
		h.ToolName = "Bash"
		h.ToolInput.Command = in.Command
		return h, nil
	case "beforeReadFile", "beforeTabFileRead":
		h.ToolName = "Read"
		h.ToolInput.FilePath = in.FilePath
		return h, nil
	case "preToolUse":
		return cursorToolCall(h, in)
	case "":
		switch {
		case in.ToolName != "":
			return cursorToolCall(h, in)
		case in.Command != "":
			h.ToolName = "Bash"
			h.ToolInput.Command = in.Command
			return h, nil
		case in.FilePath != "":
			h.ToolName = "Read"
			h.ToolInput.FilePath = in.FilePath
			return h, nil
		default:
			return h, nil
		}
	default:
		return h, nil
	}
}

// cursorToolCall maps preToolUse's tool onto the tools Decide knows.
// Delete is a write: a path rule is what refuses removing .mcp.json.
// Read, Grep and Glob are reads, which the policy does not deny. Anything
// else, an MCP tool included, is left to Cursor.
func cursorToolCall(h hookInput, in cursorInput) (hookInput, error) {
	ti, err := parseCursorTool(in.ToolInput)
	if err != nil {
		return hookInput{}, err
	}
	path := ti.FilePath
	if path == "" {
		path = ti.Path
	}
	if path == "" {
		path = ti.TargetFile
	}
	if path == "" {
		path = in.FilePath
	}
	switch in.ToolName {
	case "Shell", "Bash":
		h.ToolName = "Bash"
		h.ToolInput.Command = ti.Command
		if h.ToolInput.Command == "" {
			h.ToolInput.Command = in.Command
		}
	case "Write", "Delete":
		h.ToolName = "Write"
		h.ToolInput.FilePath = path
	case "Edit", "StrReplace", "MultiEdit":
		h.ToolName = "Edit"
		h.ToolInput.FilePath = path
	case "NotebookEdit":
		h.ToolName = "NotebookEdit"
		h.ToolInput.NotebookPath = ti.NotebookPath
		if h.ToolInput.NotebookPath == "" {
			h.ToolInput.NotebookPath = path
		}
	case "Read", "Grep", "Glob":
		h.ToolName = "Read"
		h.ToolInput.FilePath = path
	default:
		h.ToolName = ""
	}
	return h, nil
}

// parseCursorTool reads tool_input. An empty value is an empty object.
// A JSON string is one more document, as beforeMCPExecution sends the
// parameters. Anything else cannot be read, which fails closed.
func parseCursorTool(raw json.RawMessage) (cursorTool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return cursorTool{}, nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return cursorTool{}, errors.New("the hook's tool_input is not JSON")
		}
		raw = bytes.TrimSpace([]byte(s))
		if len(raw) == 0 {
			return cursorTool{}, nil
		}
	}
	var ti cursorTool
	if err := json.Unmarshal(raw, &ti); err != nil || raw[0] != '{' {
		return cursorTool{}, errors.New("the hook's tool_input is not a JSON object")
	}
	return ti, nil
}

// cursorOut is Cursor's permission-hook response. A no-decision is
// {"continue":true} with no permission, so the call stays under Cursor's
// own rules: permission "allow" would approve it, and printing nothing
// is a failure when the hook entry has failClosed. The reason goes to
// the agent whole; the person gets the one-line note, or the reason's
// first line.
func cursorOut(v Verdict, msg string) []byte {
	o := struct {
		Continue     *bool  `json:"continue,omitempty"`
		Permission   string `json:"permission,omitempty"`
		UserMessage  string `json:"user_message,omitempty"`
		AgentMessage string `json:"agent_message,omitempty"`
	}{}
	if v.Answer == None {
		t := true
		o.Continue = &t
	} else {
		o.Permission = string(v.Answer)
		o.AgentMessage = v.Reason
	}
	if msg != "" {
		o.UserMessage = msg
	} else if v.Answer == Deny || v.Answer == Ask {
		line, _, _ := strings.Cut(v.Reason, "\n")
		o.UserMessage = line
	}
	b, _ := json.Marshal(o) // plain strings: cannot fail
	return b
}

// out renders a verdict and a message for the person as the hook's
// JSON, or nil when there is neither.
func (h Hook) out(v Verdict, msg string) []byte {
	o := hookOutput{SystemMessage: msg}
	if v.Answer != None {
		o.Specific = &specific{HookEventName: "PreToolUse", PermissionDecision: string(v.Answer), PermissionDecisionReason: v.Reason}
	}
	if o.Specific == nil && msg == "" {
		return nil
	}
	b, _ := json.Marshal(o) // plain strings: cannot fail
	return b
}

// Top is the top of the git repository dir is in: the nearest
// directory up from it holding .git, a directory or a worktree's file,
// with its symlinks resolved; "" outside one.
func Top(dir string) string {
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	dir = resolve(filepath.Clean(dir), 0)
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}

// maxCount bounds the count of denials; past it the file is moved to
// denials.jsonl.1, replacing the one before.
const maxCount = 1 << 20

// count appends one line to the count of denials: the time, the session,
// its mode, the tool and the rule, never the command, a path or a value
// (docs/design/guard.md §7). A failure is ignored.
func count(dataDir string, now time.Time, session string, m Mode, tool, rule string) {
	if len(session) > 128 {
		session = session[:128]
	}
	line, err := json.Marshal(struct {
		At      string `json:"at"`
		Session string `json:"session"`
		Mode    string `json:"mode"`
		Tool    string `json:"tool"`
		Rule    string `json:"rule"`
	}{now.UTC().Format(time.RFC3339), session, m.String(), tool, rule})
	if err != nil {
		return
	}
	dir := SnapshotDir(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	f := filepath.Join(dir, "denials.jsonl")
	if fi, err := os.Stat(f); err == nil && fi.Size() >= maxCount {
		_ = os.Rename(f, f+".1")
	}
	w, err := os.OpenFile(f, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // aries's own data directory
	if err != nil {
		return
	}
	_, _ = w.Write(append(line, '\n'))
	_ = w.Close()
}
