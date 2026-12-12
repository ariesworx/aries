package mcpserver

import "github.com/ariesworx/aries/internal/agentsetup"

// primeUse is the line prime says first of how to work: with the MCP
// tools, not the command. An agent reads it where it acts, in prime's
// text (the SessionStart hook's context) and in the tool's own result,
// and again in the pointer block (`aries setup`). It ends with the
// fallback for a session whose tools did not load, which the hook's
// context reaches all the same. It is Aries's own words, no one's data.
const primeUse = "use the aries MCP tools for this work, not the `aries` command in a shell: " +
	"a tool call needs no permission prompt, returns typed results and carries this session's identity. " + agentsetup.Fallback

// commandTools maps an `aries` command to the MCP tool that does what it
// does, for the hint the command prints when an agent runs it in a shell.
// Only commands an agent may use through MCP are here (AGENTS.md rule 12):
// none of admin, setup, a person's gate act or login. A test holds every
// tool to those the server lists. It is an array of constants, not a map,
// so that it costs nothing as aries initializes (TestInitAllocations).
var commandTools = [...]struct{ command, tool string }{
	{"create", "create"},
	{"show", "show"},
	{"list", "list"},
	{"ready", "ready"},
	{"blocked", "blocked"},
	{"update", "update"},
	{"close", "close"},
	{"reopen", "reopen"},
	{"dep", "dep"},
	{"label", "label"},
	{"comment", "comment"},
	{"comments", "comments"},
	{"history", "history"},
	{"start", "start"},
	{"finish", "finish"},
	{"handoff", "handoff"},
	{"inbox", "inbox"},
	{"send", "send"},
	{"digest", "digest"},
	{"who", "who"},
	{"remember", "remember"},
	{"recall", "recall"},
	{"memories", "recall"},
	{"forget", "forget"},
	{"org", "org"},
	{"prime", "prime"},
}

// ToolCommands returns the aries commands an MCP tool does the work of,
// in a fixed order: those an agent may run where the tools are not
// loaded (`aries help agent`, docs/design/setup.md §4).
func ToolCommands() []string {
	out := make([]string, len(commandTools))
	for i, ct := range commandTools {
		out[i] = ct.command
	}
	return out
}

// ToolForCommand returns the MCP tool that does what the aries command
// does, or "" when the MCP has none: an admin command, a person's act or
// one that only a person's machine runs.
func ToolForCommand(command string) string {
	for _, ct := range commandTools {
		if ct.command == command {
			return ct.tool
		}
	}
	return ""
}
