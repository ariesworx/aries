package guard

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// Codex's PreToolUse (docs/codex-cli-setup.md, Guard; docs/design/guard.md
// §9 and §14, As built): its input is Claude Code's shape. tool_name is
// Bash for a shell command and for unified exec, and apply_patch for a
// patch, which tool_input.command carries whole; a hook matched to Edit
// or Write sees apply_patch's calls too. The guard there only denies.
// Codex reads an allow as its own approval, and ignores ask, so either
// would be a decision the policy did not make: each prints nothing, and
// Codex's sandbox and approval policy decide. A hook that fails, times
// out or prints what Codex cannot parse lets the call run, so a denial
// is hookSpecificOutput alone, in the shape Codex documents.

// codexRun is Run for Codex: the denial of the first call that is
// denied, or nil.
func (h Hook) codexRun() []byte {
	in, err := h.read()
	if err != nil {
		v, _ := h.decide(in, err)
		return codexOut(v)
	}
	switch in.ToolName {
	case "Bash":
		v, _ := h.decide(in, nil)
		return codexOut(v)
	case "apply_patch", "Edit", "Write":
		for _, p := range patchPaths(in.ToolInput.Command, in.Cwd) {
			c := in
			c.ToolName = "Write"
			c.ToolInput.Command = ""
			c.ToolInput.FilePath = p
			if v, _ := h.decide(c, nil); v.Answer == Deny {
				return codexOut(v)
			}
		}
	}
	return nil
}

// codexOut is a denial in Codex's PreToolUse shape, or nil for any other
// answer (codexRun).
func codexOut(v Verdict) []byte {
	if v.Answer != Deny {
		return nil
	}
	b, _ := json.Marshal(hookOutput{Specific: &specific{HookEventName: "PreToolUse",
		PermissionDecision: string(Deny), PermissionDecisionReason: v.Reason}}) // plain strings: cannot fail
	return b
}

// The headers of a Codex patch that name a file it writes: one it adds,
// changes or deletes, or the new name it moves one to.
var patchHeaders = []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "}

// patchPaths are the files a Codex patch writes, each made absolute
// against cwd: every header line's path, in order, the line's leading
// spaces and a trailing carriage return aside. A line of the patch's body
// starts with +, - or a space before any text, so it is never read as a
// header, unless it is a space-led context line spelling one, which only
// adds a path to check. Text around the patch, such as a heredoc that
// carries it, is ignored.
func patchPaths(patch, cwd string) []string {
	var out []string
	for line := range strings.SplitSeq(patch, "\n") {
		line = strings.TrimLeft(strings.TrimSuffix(line, "\r"), " \t")
		for _, hd := range patchHeaders {
			name, ok := strings.CutPrefix(line, hd)
			if !ok {
				continue
			}
			if name = strings.TrimSpace(name); name == "" {
				break
			}
			if !filepath.IsAbs(name) {
				name = filepath.Join(cwd, name)
			}
			out = append(out, name)
			break
		}
	}
	return out
}
