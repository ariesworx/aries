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
// Codex's sandbox and approval policy decide. A denial is
// hookSpecificOutput alone, in the shape Codex documents: output Codex
// cannot parse is a failure of the hook, which only the onFailure
// "block" setup writes turns into a refusal. A command
// the guard cannot read, which Claude Code's guard asks about, is denied
// here: Codex ignores the ask, and under full-auto or never-approve would
// run it unchecked. The input's cwd is the tool's own working directory
// for a local command (its workdir), as Codex 0.175.0 sends it.

// codexRun is Run for Codex: the denial of the first call that is
// denied, or nil.
func (h Hook) codexRun() []byte {
	in, err := h.read()
	if err != nil {
		v, _ := h.decide(in, err)
		return codexOut(v)
	}
	// A call with no cwd, or a relative one, is judged from the project
	// directory: the hook's own, the session's, where Codex runs it.
	if !filepath.IsAbs(in.Cwd) {
		if d := h.projectDir(); d != "" {
			in.Cwd = d
		}
	}
	switch in.ToolName {
	case "Bash":
		v, _ := h.decide(in, nil)
		if v.Answer == Deny {
			return codexOut(v)
		}
		// Codex runs apply_patch given to the shell as a patch, and
		// applypatch too: its files are checked as the patch tool's.
		if strings.Contains(in.ToolInput.Command, "apply_patch") || strings.Contains(in.ToolInput.Command, "applypatch") {
			if pv := h.patchVerdict(in); pv.Answer == Deny {
				return codexOut(pv)
			}
		}
		return codexOut(unreadableDenied(v))
	case "apply_patch", "Edit", "Write":
		return codexOut(h.patchVerdict(in))
	}
	return nil
}

// patchVerdict is the denial of the first file the call's patch writes
// that is denied, or no decision.
func (h Hook) patchVerdict(in hookInput) Verdict {
	in.Cwd = h.workDir(in.Cwd)
	for _, p := range patchPaths(in.ToolInput.Command, in.Cwd) {
		c := in
		c.ToolName = "Write"
		c.ToolInput.Command = ""
		c.ToolInput.FilePath = p
		if v, _ := h.decide(c, nil); v.Answer == Deny {
			return v
		}
	}
	return Verdict{}
}

// unreadableDenied is v, with the ask for a command the guard cannot
// read made a denial, as a headless run's is: its reason, then the line
// every refusal ends with in place of the ask's.
func unreadableDenied(v Verdict) Verdict {
	if v.Answer != Ask || v.Rule != "unreadable" {
		return v
	}
	reason, _, _ := strings.Cut(v.Reason, "Allow it only once")
	return Verdict{Answer: Deny, Rule: v.Rule, Reason: reason + refusedOnly}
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
// against cwd: every header line's path, in order. A line is read with
// its white space at either end taken off, Unicode's included (a
// vertical tab, a form feed, a no-break space), as Codex's parser trims
// a line before it looks for a header (codex-rs/apply-patch,
// streaming_parser.rs). A line of the patch's body starts with +, - or a
// space before any text, so it is never read as a header, unless it is
// a space-led context line spelling one, which Codex keeps as context
// and which here only adds a path to check. Text around the patch, such
// as a heredoc that carries it, is ignored.
func patchPaths(patch, cwd string) []string {
	var out []string
	for line := range strings.SplitSeq(patch, "\n") {
		line = strings.TrimSpace(line)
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
