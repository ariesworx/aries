package guard

import (
	"encoding/json"
	"errors"
	"path/filepath"
)

// EnvGeminiProjectDir is the variable Gemini CLI sets for a hook to the
// project's directory (hooks reference, "Environment variables"). It
// also sets CLAUDE_PROJECT_DIR as an alias.
const EnvGeminiProjectDir = "GEMINI_PROJECT_DIR"

// geminiInput is the part of a Gemini CLI BeforeTool payload the guard
// reads (hooks reference, read 9 December 2026).
type geminiInput struct {
	HookEventName string `json:"hook_event_name"`
	SessionID     string `json:"session_id"`
	Cwd           string `json:"cwd"`
	ToolName      string `json:"tool_name"`
	ToolInput     struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
	} `json:"tool_input"`
}

// geminiCall reads a Gemini CLI payload as Claude Code's hook input, so
// the same policy decides it. run_shell_command is Bash, write_file is
// Write and replace is Edit; a relative file_path is the cwd's. Any
// other tool, an MCP tool (mcp_aries_*) included, and any event but
// BeforeTool, is a call with no tool, which is no decision. A payload
// that is not JSON is an error, which fails as Claude Code's does.
func geminiCall(b []byte) (hookInput, error) {
	var in geminiInput
	if err := json.Unmarshal(b, &in); err != nil {
		return hookInput{}, errors.New("the hook's input is not Gemini CLI's BeforeTool JSON")
	}
	h := hookInput{SessionID: in.SessionID, Cwd: in.Cwd}
	if in.HookEventName != "" && in.HookEventName != "BeforeTool" {
		return h, nil
	}
	path := in.ToolInput.FilePath
	if path != "" && !filepath.IsAbs(path) && filepath.IsAbs(in.Cwd) {
		path = filepath.Join(in.Cwd, path)
	}
	switch in.ToolName {
	case "run_shell_command":
		h.ToolName = "Bash"
		h.ToolInput.Command = in.ToolInput.Command
	case "write_file":
		h.ToolName = "Write"
		h.ToolInput.FilePath = path
	case "replace":
		h.ToolName = "Edit"
		h.ToolInput.FilePath = path
	}
	return h, nil
}

// geminiOut is Gemini CLI's BeforeTool response, deny only
// (docs/design/guard.md §9): a denial is {"decision":"deny","reason":…},
// which Gemini sends the agent as the tool's error. An allow or an ask
// is no decision, so Gemini's own approval decides the call. The line
// for the person, when the policy was not applied, is systemMessage. With
// neither, it prints nothing.
func geminiOut(v Verdict, msg string) []byte {
	o := struct {
		Decision      string `json:"decision,omitempty"`
		Reason        string `json:"reason,omitempty"`
		SystemMessage string `json:"systemMessage,omitempty"`
	}{SystemMessage: msg}
	if v.Answer == Deny {
		o.Decision, o.Reason = "deny", v.Reason
	}
	if o.Decision == "" && msg == "" {
		return nil
	}
	b, _ := json.Marshal(o) // plain strings: cannot fail
	return b
}
