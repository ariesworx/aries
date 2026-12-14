package agentsetup

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// ServerName is the name the MCP server is registered under.
const ServerName = "aries"

// HarnessEnv is the variable setup sets, in the server's env, to the
// agent's Name; `aries mcp` sends it to the server (client.HarnessFromEnv).
const HarnessEnv = "ARIES_HARNESS"

// Agent is one supported harness.
type Agent struct {
	// Name is what `aries setup` takes.
	Name string
	// Title is the harness's own name.
	Title string
	// Project is the project-scoped config file, relative to the
	// repository root; it is meant to be committed.
	Project string
	// Global is the user's config file, relative to the home directory;
	// "" when the harness keeps it nowhere setup can edit portably.
	Global string
	// NoGlobal is the fix given when Global is "".
	NoGlobal string
	// Pointer is the instruction file, relative to the repository root,
	// that gets the Aries block; GlobalPointer is the home one, or "".
	Pointer, GlobalPointer string
	// Hook is the settings file, relative to the repository root, that
	// gets the SessionStart hook, and Claude Code's usage hooks;
	// GlobalHook is the home one. "" when the harness has no hook setup
	// writes.
	Hook, GlobalHook string
	// Guard is the project settings file that gets the guard's
	// PreToolUse hook and the coarse copy of the policy's denies
	// (guard.go); "" for a harness without it.
	Guard string
	// SessionEnv is the variable the harness sets to its session id for
	// the processes it starts, or "" when it sets none.
	SessionEnv string
	// ShellSession is the variable the harness sets to its session id
	// for the shell commands its agent runs, which aries reads
	// (client.SessionEnv). ShellMarker, where that variable is absent,
	// is the marker it sets for them (client.AgentMarkers). A harness
	// may set both: the id when the shell has one, and a marker for the
	// commands that do not. Both "" when it sets neither that aries
	// reads: aries run there is then the session cli, a person's, unless
	// ARIES_SESSION or ARIES_AGENT is set.
	ShellSession, ShellMarker string
	// AgentEnv is the file, relative to the repository root, whose
	// static environment for the agent's shell commands gets
	// AgentEnvVar=Name (KindEnv); GlobalAgentEnv is the home one. "" when
	// the harness has no such setting setup can edit.
	AgentEnv, GlobalAgentEnv string
	// Note is the step the person must still take that a file edit
	// cannot, such as approving the server. Setup prints it after a
	// project snippet, and after it adds a part to a project file.
	Note string
	// Start says where a session must start for the project's MCP
	// config to load, and what to do where it cannot; `aries setup
	// --check` prints it after the files it found registered. "" for a
	// harness setup has nothing to say of.
	Start string
	// Desktop marks a desktop app: one user-global MCP config at a
	// per-platform path (ConfigPath), no pointer or hook, and no working
	// directory, so each project gets its own entry (DesktopEntry). Its
	// Targets are empty; DesktopTarget is its only one.
	Desktop bool
	// AppConfig is a desktop app's config file, slash-separated,
	// relative to the platform's application data directory.
	AppConfig string

	format  format       // the MCP config's shape
	pointer pointerStyle // where the pointer goes
	hooks   []hookStyle  // how each hook is written; SessionStart's first
}

// ManualMCP reports whether the person registers the MCP server by hand,
// in the harness's settings: it has no project file setup can edit.
func (a Agent) ManualMCP() bool { return a.Project == "" && !a.Desktop }

// Steps is what the person must do that a file edit cannot: the Note
// and, where the MCP server is added by hand, the JSON to paste.
func (a Agent) Steps(e Entry) string {
	if a.ManualMCP() {
		return a.Note + "\n" + a.Snippet(e)
	}
	return a.Note
}

// format is the shape of an agent's MCP config file.
type format int

const (
	jsonClaude format = iota // {"mcpServers": {name: {"type":"stdio", …}}}
	jsonGemini               // {"mcpServers": {name: {…}}}; Cursor's too
	jsonVSCode               // {"servers": {name: {"type":"stdio", …}}}
	tomlCodex                // [mcp_servers.name]
)

// Agents are the supported harnesses, by name: every path setup writes
// is in this table, and each hook's format is in hook.go. The hook
// formats follow each harness's documentation as of 7 Oct 2026 (design
// §5, As built). Callers must not modify it.
var Agents = map[string]Agent{
	"claude-code": {Name: "claude-code", Title: "Claude Code", Project: ".mcp.json", Global: ".claude.json",
		Pointer: "CLAUDE.md", GlobalPointer: ".claude/CLAUDE.md",
		Hook: ".claude/settings.json", GlobalHook: ".claude/settings.json", Guard: ".claude/settings.json",
		SessionEnv: "CLAUDE_CODE_SESSION_ID", ShellSession: "CLAUDE_CODE_SESSION_ID", format: jsonClaude, hooks: claudeHooks,
		Note: "Claude Code asks each person to approve a project's .mcp.json servers the first time it opens the project.",
		Start: "Claude Code loads .mcp.json, and the aries tools with it, only in a session started in this checkout. " +
			"A cloud session on several repositories starts in their parent directory and has none: start it on this repository alone, " +
			"or set the environment up with `aries setup claude-code --global --dir DIR --write`."},
	"codex": {Name: "codex", Title: "Codex", Project: ".codex/config.toml", Global: ".codex/config.toml",
		Pointer: "AGENTS.md", GlobalPointer: ".codex/AGENTS.md",
		Hook: ".codex/hooks.json", GlobalHook: ".codex/hooks.json",
		ShellSession: "CODEX_THREAD_ID", AgentEnv: ".codex/config.toml", GlobalAgentEnv: ".codex/config.toml",
		format: tomlCodex, hooks: []hookStyle{codexHook},
		Note: "Codex reads a project's .codex/config.toml only once the project is trusted, and runs its .codex/hooks.json only once you trust the hooks with /hooks."},
	"gemini": {Name: "gemini", Title: "Gemini CLI", Project: ".gemini/settings.json", Global: ".gemini/settings.json",
		Pointer: "GEMINI.md", GlobalPointer: ".gemini/GEMINI.md",
		Hook: ".gemini/settings.json", GlobalHook: ".gemini/settings.json",
		ShellSession: "GEMINI_SESSION_ID", ShellMarker: "GEMINI_CLI", format: jsonGemini, hooks: []hookStyle{geminiHook},
		Note: "Gemini CLI loads a project's .gemini/settings.json, its MCP server and hooks included, only in a trusted folder: trust the folder when Gemini CLI asks."},
	"cursor": {Name: "cursor", Title: "Cursor", Project: ".cursor/mcp.json", Global: ".cursor/mcp.json",
		Pointer: ".cursor/rules/aries.mdc", // user rules live in Cursor's settings, not a file
		Hook:    ".cursor/hooks.json", GlobalHook: ".cursor/hooks.json",
		ShellSession: "CURSOR_CONVERSATION_ID", ShellMarker: "CURSOR_AGENT", format: jsonGemini, pointer: cursorRule,
		hooks: []hookStyle{cursorHook}, // the guard hooks are cursorHooks, not here: initialization is at its bound
		Note:  "Cursor starts a project's .cursor/mcp.json servers only once enabled: turn aries on in Cursor Settings › MCP."},
	"vscode": {Name: "vscode", Title: "VS Code", Project: ".vscode/mcp.json",
		NoGlobal:    "drop --global and commit .vscode/mcp.json, or run `MCP: Add Server` in VS Code and choose Global",
		Pointer:     ".github/copilot-instructions.md",
		Hook:        ".github/hooks/aries.json",
		ShellMarker: "COPILOT_AGENT",
		format:      jsonVSCode, hooks: []hookStyle{vscodeHook},
		Note: "VS Code asks you to trust the aries server in .vscode/mcp.json before it starts it. Agent hooks are a Preview feature: .github/hooks/aries.json runs only where VS Code has them enabled."},
	"junie": {Name: "junie", Title: "Junie", Project: ".junie/mcp/mcp.json", Global: ".junie/mcp/mcp.json",
		Pointer: "AGENTS.md", GlobalPointer: ".junie/AGENTS.md",
		GlobalHook: ".junie/config.json", // Junie ignores hooks in a project's config
		format:     jsonGemini, hooks: []hookStyle{claudeHook},
		Note: "Junie runs hooks only from ~/.junie/config.json, never a project's: run `aries setup junie --global --write` for the SessionStart hook."},
	"jetbrains": {Name: "jetbrains", Title: "JetBrains AI Assistant",
		NoGlobal: "drop --global: AI Assistant keeps its MCP servers in the IDE's settings, so add aries there with scope Global",
		Pointer:  ".aiassistant/rules/aries.md",
		format:   jsonGemini, pointer: jetbrainsRule,
		Note: "AI Assistant has no MCP file setup can edit. In the IDE open Settings › Tools › AI Assistant › Model Context Protocol (MCP), click Add, paste this JSON, and set the scope to Project:"},
	// Claude Desktop reads no project files and starts its servers with
	// no working directory and without the shell's PATH: see desktop.go.
	"claude-desktop": {Name: "claude-desktop", Title: "Claude Desktop", Desktop: true,
		AppConfig: "Claude/claude_desktop_config.json", format: jsonGemini,
		Note: "Quit Claude Desktop completely and reopen it to start the server. Each launch is a new aries session."},
}

// Names lists the supported agents, sorted.
func Names() []string {
	out := make([]string, 0, len(Agents))
	for n := range Agents {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Entry is how the harness starts the server: it runs Command with Args.
type Entry struct {
	// Command is a program name the harness looks up on PATH, or an
	// absolute path.
	Command string
	Args    []string
	// Server is the name the entry is registered under; "" means
	// ServerName. Only a desktop app's entry has its own (DesktopEntry),
	// and only the JSON formats honor it.
	Server string
	// KeyFile, when set, is written into the entry's environment as
	// KeyFileEnv: the key file the agent's aries signs in with, and then
	// the only key it offers (design §14, decision 35). It is a path on
	// one person's machine, so the caller sets it only for a file that is
	// that person's own, never for one a repository commits.
	KeyFile string
	// Deny is the coarse copy of the guard's denies (guard.Coarse) that a
	// Claude Code project's settings get as permissions.deny; nil writes
	// none.
	Deny []string
	// Dir, when set, is the checkout the entry serves whatever directory
	// the harness starts aries in: the MCP entry runs `aries -C Dir mcp`,
	// and each hook `aries -C Dir VERB --hook`. It is an absolute path on
	// one person's machine, so only the person's own files get it (`aries
	// setup claude-code --global --dir`, docs/design/setup.md §6).
	Dir string
}

// KeyFileEnv is the environment variable that names the key file aries
// signs in with (client.EnvKeyFile). Beside HarnessEnv it is the one
// variable an Aries entry may hold.
const KeyFileEnv = "ARIES_KEY_FILE"

// KeyFile returns the key file that the entry in content under e's name
// sets, or "" when it sets none or there is no such entry.
func (a Agent) KeyFile(content []byte, e Entry) string {
	if a.format == tomlCodex {
		return tomlKeyFile(content)
	}
	entry, ok := jsonEntry(content, a.format, e.server())
	if !ok {
		return ""
	}
	raw, _ := entry.get("env")
	env, err := parseObject(raw)
	if err != nil {
		return ""
	}
	raw, _ = env.get(KeyFileEnv)
	var path string
	if json.Unmarshal(raw, &path) != nil {
		return ""
	}
	return path
}

// server is the name e is registered under.
func (e Entry) server() string {
	if e.Server == "" {
		return ServerName
	}
	return e.Server
}

// DefaultEntry runs `aries mcp` from PATH. The harness starts it in the
// project directory, where it finds .aries.yaml.
var DefaultEntry = Entry{Command: "aries", Args: []string{"mcp"}}

// Result says what Apply or Remove did.
type Result int

// Results of Apply and Remove.
const (
	Unchanged Result = iota
	Added
	Updated
	Removed
)

func (r Result) String() string {
	return [...]string{"unchanged", "added", "updated", "removed"}[r]
}

// Snippet is the registration on its own, to paste by hand.
func (a Agent) Snippet(e Entry) string {
	if a.format == tomlCodex {
		return strings.Join(tomlTable(e, a.Name), "\n") + "\n"
	}
	b, err := applyJSON(nil, a.format, e, a.Name)
	if err != nil {
		panic(fmt.Sprintf("agentsetup: snippet: %v", err)) // only on a programming error
	}
	return string(b)
}

// Apply registers e in the config file content (nil or empty for a new
// file) and returns the new content and what changed: Unchanged, with
// content itself, when e is registered already; Updated when it replaced
// an entry of the same name; Added otherwise. It fails on content it
// cannot parse or edit.
func (a Agent) Apply(content []byte, e Entry) ([]byte, Result, error) {
	if a.Registered(content, e) {
		return content, Unchanged, nil
	}
	var out []byte
	var err error
	if a.format == tomlCodex {
		out, err = applyTOML(content, e, a.Name)
	} else {
		out, err = applyJSON(content, a.format, e, a.Name)
	}
	if err != nil {
		return nil, Unchanged, err
	}
	if a.has(content, e) {
		return out, Updated, nil
	}
	return out, Added, nil
}

// Remove takes the entry registered under ServerName out of content.
func (a Agent) Remove(content []byte) ([]byte, Result, error) {
	return a.remove(content, DefaultEntry)
}

// remove takes out the entry registered under e's name. Content that
// cannot be parsed is an error, not Unchanged.
func (a Agent) remove(content []byte, e Entry) ([]byte, Result, error) {
	var out []byte
	var found bool
	var err error
	if a.format == tomlCodex {
		out, found, err = removeTOML(content)
	} else {
		out, found, err = removeJSON(content, a.format, e.server())
	}
	if err != nil || !found {
		return content, Unchanged, err
	}
	return out, Removed, nil
}

// Registered reports whether content already starts the server as e does.
func (a Agent) Registered(content []byte, e Entry) bool {
	if a.format == tomlCodex {
		return tomlRegistered(content, e, a.Name)
	}
	return jsonRegistered(content, a.format, e, a.Name)
}

// has reports whether content has an entry under e's name, whatever
// it holds.
func (a Agent) has(content []byte, e Entry) bool {
	if a.format == tomlCodex {
		return tomlHas(content)
	}
	_, ok := jsonEntry(content, a.format, e.server())
	return ok
}

// Kind is what a Target holds.
type Kind int

// Kinds, in the order setup handles them.
const (
	KindMCP     Kind = iota // the MCP server registration
	KindPointer             // the block in the agent's instruction file
	KindHook                // the hooks: SessionStart, and Claude Code's usage hooks
	KindGuard               // Claude Code's guard: its PreToolUse hook and permissions.deny
	KindEnv                 // AgentEnvVar in the static environment of the agent's shell commands
)

func (k Kind) String() string {
	return [...]string{"mcp", "pointer", "hook", "guard", "env"}[k]
}

// Target is one file setup maintains for an agent.
type Target struct {
	Kind Kind
	// Path is slash-separated, relative to the repository root or, for
	// a global target, the home directory.
	Path  string
	agent Agent
	// user is set for a target in the home directory, the person's own
	// files, where setup never takes out a guard deny rule (applyGuard).
	user bool
	// hookList, when set, is the hook target's list in place of
	// setupHooks: tests render a writer whose hooks setup does not
	// install yet (codexHooks) through it.
	hookList []hookStyle
}

// CursorGuardHooksEnabled is whether `aries setup cursor` installs the
// guard hooks. It was held false while the cloud image pinned v0.10.0
// (`version=` in scripts/cloud-agent-install.sh), which reads `--hook`
// as a boolean and rejects the value `cursor` (exit 2); the hook
// command's fallback then denies every call in a repository that has
// `.aries.yaml`. The pin is now v0.11.0, which accepts the value: set
// this true, and put the hooks back in `.cursor/hooks.json`, in a change
// of its own (ar-n3c6rrf4). TestCursorFilesMatchSetup holds the committed
// file to what setup writes. docs/cursor-grok-setup.md and
// docs/design/guard.md record the same turn-on.
const CursorGuardHooksEnabled = false

// CodexGuardHooksEnabled is whether `aries setup codex` installs the
// guard's PreToolUse hook (codexGuard). It was held false while the
// cloud image pinned v0.10.0 (`version=` in
// scripts/cloud-agent-install.sh), which reads `--hook` as a boolean and
// exits 2 on the value `codex`, and with onFailure "block" Codex reads
// that exit as a denial of every Bash and apply_patch call. The pin is
// now v0.11.0: set this true in a change of its own (ar-n3c6rrf4).
// docs/codex-cli-setup.md and docs/design/guard.md record the same
// turn-on.
const CodexGuardHooksEnabled = false

// GeminiGuardHooksEnabled is whether `aries setup gemini` installs the
// guard's BeforeTool hook. It waited on the same pin as
// CursorGuardHooksEnabled: v0.10.0 rejects `aries guard --hook=gemini`
// (exit 2), and the hook command's fallback then denies every shell
// command and file write in a repository that has `.aries.yaml`. The
// pin is now v0.11.0: set it true in a change of its own (ar-n3c6rrf4),
// with the golden SessionStart
// output of TestHookFormats and TestGeminiHookAddsMissingSource, which
// then gains the BeforeTool group. docs/gemini-cli-setup.md and
// docs/design/guard.md record the same turn-on.
const GeminiGuardHooksEnabled = false

// setupHooks are the hooks setup writes for the agent. Cursor's, Gemini
// CLI's and Codex's guard hooks are not stored on Agent.hooks: that slice
// is built while aries initializes, and more values there, or a wider hook
// value, would pass the bound cmd/aries TestInitAllocations holds. They
// are appended when setup runs, and only while CursorGuardHooksEnabled,
// GeminiGuardHooksEnabled or CodexGuardHooksEnabled is set. The
// SessionStart hook stays first, which is what HookOutput reads.
//
// Codex's guard is a project's, as Claude Code's is: Target.hooks leaves
// it out of the home directory's even when the gate is on. Remove takes
// it out either way (removeHooks).
func (a Agent) setupHooks() []hookStyle {
	switch {
	case a.Name == "cursor" && CursorGuardHooksEnabled:
		return a.cursorHooks()
	case a.Name == "gemini" && GeminiGuardHooksEnabled:
		return a.geminiHooks()
	case a.Name == "codex" && CodexGuardHooksEnabled:
		return a.codexHooks()
	}
	return a.hooks
}

// codexHooks is the Codex writer's list: SessionStart, then the guard on
// PreToolUse. setup installs it only while CodexGuardHooksEnabled is
// set. Tests of the writer render this list either way.
func (a Agent) codexHooks() []hookStyle {
	if a.Name != "codex" {
		return a.hooks
	}
	return append(slices.Clip(a.hooks), codexGuard)
}

// hooks are the hooks setup writes in the target's file: hookList when
// set, else the agent's (setupHooks), less Codex's guard in the home
// directory's.
func (t Target) hooks() []hookStyle {
	hs := t.hookList
	if hs == nil {
		hs = t.agent.setupHooks()
	}
	if t.user && t.agent.Name == "codex" {
		return slices.DeleteFunc(slices.Clone(hs), func(s hookStyle) bool { return s.verb == "guard" })
	}
	return hs
}

// removeHooks are the hooks Remove takes out of the target's file: for
// Codex, its guard too, whether setup installs it now or not, so a guard
// written by an earlier setup or by hand as setup writes it goes.
func (t Target) removeHooks() []hookStyle {
	if t.agent.Name == "codex" {
		return t.agent.codexHooks()
	}
	return t.agent.setupHooks()
}

// cursorHooks is the Cursor writer's list: sessionStart, then the guard
// on beforeShellExecution and on preToolUse for Write and Delete. setup
// installs it only while CursorGuardHooksEnabled is set. Tests of the
// writer render this list either way.
func (a Agent) cursorHooks() []hookStyle {
	if a.Name != "cursor" {
		return a.hooks
	}
	out := make([]hookStyle, len(a.hooks), len(a.hooks)+2)
	copy(out, a.hooks)
	return append(out, cursorGuardShell, cursorGuardWrite)
}

// geminiHooks is the Gemini CLI writer's list: SessionStart, then the
// guard on BeforeTool. setup installs it only while
// GeminiGuardHooksEnabled is set. Tests of the writer render this list
// either way.
func (a Agent) geminiHooks() []hookStyle {
	if a.Name != "gemini" {
		return a.hooks
	}
	out := make([]hookStyle, len(a.hooks), len(a.hooks)+1)
	copy(out, a.hooks)
	return append(out, geminiGuard)
}

// Targets lists the files setup maintains for the agent, in the project
// or, with global, in the home directory. A part with no file there, such
// as an MCP config the harness keeps in its own settings or a hook it
// lacks, has no target, and a desktop app has none at all (see
// [Agent.DesktopTarget]).
func (a Agent) Targets(global bool) []Target {
	mcp, pointer, hook, env := a.Project, a.Pointer, a.Hook, a.AgentEnv
	if global {
		mcp, pointer, hook, env = a.Global, a.GlobalPointer, a.GlobalHook, a.GlobalAgentEnv
	}
	var out []Target
	guard := a.Guard
	if global {
		guard = "" // a project's policy, in the project's settings alone
	}
	for _, t := range []Target{{Kind: KindMCP, Path: mcp, agent: a, user: global}, {Kind: KindPointer, Path: pointer, agent: a, user: global},
		{Kind: KindHook, Path: hook, agent: a, user: global}, {Kind: KindGuard, Path: guard, agent: a, user: global}, {Kind: KindEnv, Path: env, agent: a, user: global}} {
		if t.Path != "" {
			out = append(out, t)
		}
	}
	return out
}

// DirTargets lists the files `aries setup --global --dir` maintains for
// the agent: the home directory's, and, for the harness with the guard,
// the guard in the user's settings, since the entries serve one checkout
// and carry its policy.
func (a Agent) DirTargets() []Target {
	out := a.Targets(true)
	if a.Guard != "" && a.GlobalHook != "" {
		out = append(out, Target{Kind: KindGuard, Path: a.GlobalHook, agent: a, user: true})
	}
	return out
}

// PrimesHere reports whether content, the settings file of the project
// at dir, holds Aries's SessionStart hook for dir: one with no -C, or
// with -C naming dir as written. A hook that primes another directory
// does not prime this one.
func (a Agent) PrimesHere(content []byte, dir string) bool {
	return slices.ContainsFunc(a.PrimeDirs(content, DefaultEntry), func(c string) bool { return c == "" || c == dir })
}

// PrimeDirs lists the directory each of Aries's SessionStart hooks in
// content gives -C, unquoted, or "" for a hook with none: a hook that
// runs aries, or e's program, as PrimesHere reads it.
func (a Agent) PrimeDirs(content []byte, e Entry) []string {
	if len(a.hooks) == 0 {
		return nil
	}
	return a.hooks[0].dirs(content, e, a.Name)
}

// args are the arguments the entry runs its command with: Args, after
// -C Dir when the entry serves one checkout.
func (e Entry) args() []string {
	if e.Dir == "" {
		return e.Args
	}
	return append([]string{"-C", e.Dir}, e.Args...)
}

// Apply puts the target's part in content and returns the new content
// and what changed, as [Agent.Apply] does.
func (t Target) Apply(content []byte, e Entry) ([]byte, Result, error) {
	switch t.Kind {
	case KindGuard:
		return applyGuard(content, e, t.user)
	case KindPointer:
		return applyPointer(content, t.agent.pointer)
	case KindHook:
		return applyHooks(t.hooks(), content, e, t.agent.Name)
	case KindEnv:
		return applyAgentEnv(content, t.agent.Name)
	}
	return t.agent.Apply(content, e)
}

// Remove takes the target's part out of content. For a pointer or a
// hook, empty output means the file held nothing else and may be
// deleted.
func (t Target) Remove(content []byte, e Entry) ([]byte, Result, error) {
	switch t.Kind {
	case KindGuard:
		return removeGuard(content, e, t.user)
	case KindPointer:
		return removePointer(content, t.agent.pointer)
	case KindHook:
		return removeHooks(t.removeHooks(), content, e, t.agent.Name)
	case KindEnv:
		return removeAgentEnv(content, t.agent.Name)
	}
	return t.agent.remove(content, e)
}

// Registered reports whether content already holds the target's part as
// Apply would write it.
func (t Target) Registered(content []byte, e Entry) bool {
	switch t.Kind {
	case KindGuard:
		return guardHook.registered(content, e, guardHarness) && len(missingDeny(content, e)) == 0
	case KindPointer:
		return pointerRegistered(content, t.agent.pointer)
	case KindHook:
		return len(missingHooks(t.hooks(), content, e, t.agent.Name)) == 0
	case KindEnv:
		out, err := applyAgentEnvTOML(content, t.agent.Name)
		return err == nil && string(out) == string(content)
	}
	return t.agent.Registered(content, e)
}

// Snippet is the target's part on its own, to paste by hand.
func (t Target) Snippet(e Entry) string {
	switch t.Kind {
	case KindGuard:
		b, _, err := applyGuard(nil, e, t.user)
		if err != nil {
			panic(fmt.Sprintf("agentsetup: guard snippet: %v", err)) // only on a programming error
		}
		return string(b)
	case KindPointer:
		return pointerSnippet(t.agent.pointer)
	case KindHook:
		return hooksSnippet(t.hooks(), e, t.agent.Name)
	case KindEnv:
		return agentEnvSnippet(t.agent.Name)
	}
	return t.agent.Snippet(e)
}

// MissingHooks lists the events whose Aries hook content lacks, as
// Apply would write it, for a hook target; nil for any other kind.
func (t Target) MissingHooks(content []byte, e Entry) []string {
	switch t.Kind {
	case KindHook:
		return missingHooks(t.hooks(), content, e, t.agent.Name)
	case KindGuard:
		return missingHooks([]hookStyle{guardHook}, content, e, guardHarness)
	}
	return nil
}

// MissingDeny lists e.Deny's rules content's permissions.deny lacks, for
// a guard target; nil for any other kind.
func (t Target) MissingDeny(content []byte, e Entry) []string {
	if t.Kind != KindGuard {
		return nil
	}
	return missingDeny(content, e)
}
