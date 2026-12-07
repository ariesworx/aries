package cli

import (
	"fmt"
	"slices"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/mcpserver"
)

// mcpHint tells an agent that runs an aries command in a shell which MCP
// tool does the same, in one line on stderr: the tool needs no permission
// prompt and answers in typed results, and the command prompts the person
// each time. It is for a harness's session (the variables client.SessionFromEnv,
// client.AgentSession and client.HarnessFromEnv read) with no terminal at hand, for a command
// the MCP has a tool for (mcpserver.ToolForCommand), and never with
// --json, whose stdout is one document and whose stderr is quiet, nor in
// a hook, whose output the harness reads. Run calls it only for a command
// that succeeded, so a refusal's fix stays the last thing an agent reads,
// and it is silent when the command was given --force, an admin's or a
// person's act that the MCP tool cannot make (`close --force`).
func (r *runner) mcpHint(c *command, args []string) {
	if slices.Contains(args, "--force") || r.json || r.hook || r.helping || r.env.Terminal() {
		return
	}
	if client.SessionFromEnv(r.env.Getenv) == "" && client.AgentSession(r.env.Getenv) == "" && client.HarnessFromEnv(r.env.Getenv) == "" {
		return
	}
	tool := mcpserver.ToolForCommand(c.name)
	if tool == "" {
		return
	}
	// "If loaded": where the tools are not, the command is the agent's
	// fallback (docs/design/setup.md §4), which the hint must not deny.
	// "The MCP tool": a bare `show` reads as the command just run.
	_, _ = fmt.Fprintf(r.env.Stderr, "hint: if the aries MCP tools are loaded, the MCP tool `%s` does this with no permission prompt and typed results\n", tool)
}
