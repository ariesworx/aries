package agentsetup

import (
	"encoding/json"
	"fmt"
	"slices"
)

// The guard (docs/design/guard.md §3, §8, §9) is a project's. Claude Code
// gets `aries guard --hook` as a PreToolUse hook for the shell and file
// tools, which fails closed where the guard cannot run, and the coarse
// copy of the policy's denies (Entry.Deny) in the settings'
// permissions.deny, a second layer. Cursor's writer renders the same
// check as `aries guard --hook=cursor` on beforeShellExecution and on
// preToolUse for Write and Delete, in .cursor/hooks.json beside the
// SessionStart hook, failing closed the same way. setup installs that
// pair only while CursorGuardHooksEnabled is set, which waits on a
// pinned client that accepts the flag. Codex's writer renders `aries
// guard --hook=codex` on PreToolUse in a project's .codex/hooks.json,
// deny only (codexGuard). setup installs it only while
// CodexGuardHooksEnabled is set, which waits on the same pin: v0.10.0
// exits 2 on the unknown flag, and Codex treats that as a denial. Gemini
// CLI's writer renders `aries guard --hook=gemini` as a BeforeTool hook
// for run_shell_command, write_file and replace, deny only, which Gemini
// cannot be made to fail closed on: a guardrail (§9). setup installs
// Gemini's only while GeminiGuardHooksEnabled is set. Setup writes no
// permissions.allow:
// the guard's allow is the one allow list. It adds the deny rules it is
// given and keeps the person's; a rule the policy no longer holds stays
// until removed by hand, since a rule of the person's reads the same.

// guardHook is the guard's PreToolUse hook: its matcher and timeout, in
// seconds, are the design's (§3, §11). It fails closed (§14,
// ar-fpg7aoum). aries's output is kept (capture) and printed only when
// aries exits 0 and it is empty or starts with `{` and ends with `}`;
// otherwise, an aries that is missing, exits other than 0 whatever it
// printed first (one that predates `guard` exits 2), or prints what is
// not one JSON object, runs guardFallback instead, which refuses the
// call where the repository uses the guard. Claude Code lets a call go
// on after a hook that exits 0 printing invalid JSON, and documents
// onFailure for a hook that cannot start, exits other than 0 or 2, or
// times out, not for that, so the command catches it itself.
// onFailure "block" refuses the documented cases where the hook fails
// all the same: a timeout, or, on Windows without Git Bash, a command
// PowerShell cannot parse. Claude Code's own deny
// rules are no check of a shell command alone: a wrapper hides a
// command from them (internal/guard/coarse.go). A headless run fails
// closed through the dispatcher's own hook as well.
var guardHook = hookStyle{event: "PreToolUse", verb: "guard", matchers: []string{"Bash|Edit|Write|NotebookEdit"}, timeout: 5,
	capture: true, fallback: guardFallback, onFailure: "block", ownOnFailure: true}

// cursorGuardShell is Cursor's beforeShellExecution hook: every shell
// command, the same check as Claude Code's Bash. cursorGuardWrite is
// preToolUse for Write and Delete, which is how Cursor changes a file
// without a shell. Both fail closed: the entry's failClosed, which a
// flat guard hook writes, and the fallback when aries does not print
// one JSON object. The shell hook's matcher is empty, so it sees every
// command; a matcher there would skip some. The timeout is the design's
// five seconds (§11). They are not on Agent.hooks (setupHooks).
var (
	cursorGuardShell = hookStyle{event: "beforeShellExecution", verb: "guard", flat: true, matchers: []string{""},
		untyped: true, timeout: 5, version: 1, capture: true, fallback: cursorGuardFallback}
	cursorGuardWrite = hookStyle{event: "preToolUse", verb: "guard", flat: true, matchers: []string{"Write|Delete"},
		untyped: true, timeout: 5, version: 1, capture: true, fallback: cursorGuardFallback}
)

// cursorGuardFallback is guardFallback in Cursor's shape. CURSOR_PROJECT_DIR
// is the workspace root; CLAUDE_PROJECT_DIR is the alias Cursor also sets.
// A repository that uses the guard is denied; one that does not gets a
// line and no permission, so Cursor's own rules still decide. The text
// holds no single quote, so each echo stays one word.
const cursorGuardFallback = `{ u=; for d in "${CURSOR_PROJECT_DIR:-.}" "${CLAUDE_PROJECT_DIR:-.}" "$(git rev-parse --show-toplevel 2>/dev/null)" ` +
	`"$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null)/.."; ` +
	`do if [ -f "$d/.aries/guard.yaml" ] || [ -f "$d/.aries.yaml" ]; then u=1; fi; done; ` +
	`if [ -n "$u" ]; then echo '{"permission":"deny","agent_message":"aries guard did not run: the aries on PATH is missing, failed, or predates guard, and this repository uses the guard, so nothing runs. ` +
	`fix: stop, and tell the person to install or upgrade aries (aries upgrade), or to run aries setup cursor --write","user_message":"aries guard did not run, so this repository refuses the shell and file tools. fix: install or upgrade aries (aries upgrade), or run aries setup cursor --write"}'; ` +
	`else echo '{"user_message":"aries guard did not run: the aries on PATH is missing, failed, or predates guard; the permission rules of Cursor still apply. fix: install or upgrade aries (aries upgrade)"}'; fi; }`

// codexGuard is Codex's PreToolUse hook (docs/codex-cli-setup.md,
// Guard): the shell, which unified exec shares as Bash, and apply_patch,
// whose aliases Edit and Write name the same calls. It only denies
// (internal/guard's codex.go). The command is the plain one: Codex runs
// a hook with the user's $SHELL -lc, or cmd /C on Windows, not sh, so a
// POSIX fallback such as guardFallback would not parse under fish or
// cmd. onFailure "block" makes the hook fail closed instead
// (codex-rs/hooks, read at rust-v0.175.0): an aries that is missing,
// crashes, exits other than 0 or 2, prints broken JSON or outlasts the
// timeout refuses the call; one that predates guard --hook=codex exits 2
// with its usage on stderr, which Codex reads as a denial with that
// reason. A Codex older than onFailure ignores the key, and runs the
// call when the hook fails. The timeout is the design's five seconds
// (§11). It is a project's, as Claude Code's is, and is not on
// Agent.hooks: setup installs it only while CodexGuardHooksEnabled is
// set (setupHooks).
var codexGuard = hookStyle{event: "PreToolUse", verb: "guard", matchers: []string{"Bash|apply_patch"}, timeout: 5,
	onFailure: "block", ownOnFailure: true}

// geminiGuard is Gemini CLI's BeforeTool hook: the shell tool and the
// two file tools, matched by a regular expression on the tool name, so
// MCP tools (mcp_aries_*) never reach it. Its timeout is the design's
// five seconds, in Gemini's milliseconds (§11). Gemini reads exit 2 as a
// denial and any other failure as a warning that runs the call, so the
// command keeps aries's output only when it exits 0 with nothing or one
// JSON object, and otherwise runs geminiGuardFallback, which exits 0.
// It is not on Agent.hooks (setupHooks).
var geminiGuard = hookStyle{event: "BeforeTool", verb: "guard", matchers: []string{"run_shell_command|write_file|replace"},
	timeout: 5000, capture: true, fallback: geminiGuardFallback}

// geminiGuardFallback is guardFallback in Gemini CLI's shape.
// GEMINI_PROJECT_DIR is the project's directory; CLAUDE_PROJECT_DIR is
// the alias Gemini also sets. A repository that uses the guard is
// denied; one that does not gets a line and no decision, so Gemini's own
// approval decides. The text holds no single quote, so each echo stays
// one word.
const geminiGuardFallback = `{ u=; for d in "${GEMINI_PROJECT_DIR:-.}" "${CLAUDE_PROJECT_DIR:-.}" "$(git rev-parse --show-toplevel 2>/dev/null)" ` +
	`"$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null)/.."; ` +
	`do if [ -f "$d/.aries/guard.yaml" ] || [ -f "$d/.aries.yaml" ]; then u=1; fi; done; ` +
	`if [ -n "$u" ]; then echo '{"decision":"deny","reason":"aries guard did not run: the aries on PATH is missing, failed, or predates guard --hook=gemini, and this repository uses the guard, so nothing runs. ` +
	`fix: stop, and tell the person to install or upgrade aries (aries upgrade), or to run aries setup gemini --write",` +
	`"systemMessage":"aries guard did not run, so this repository refuses the shell and file tools. fix: install or upgrade aries (aries upgrade), or run aries setup gemini --write"}'; ` +
	`else echo '{"systemMessage":"aries guard did not run: the aries on PATH is missing, failed, or predates guard --hook=gemini; the approval of Gemini CLI still applies. fix: install or upgrade aries (aries upgrade)"}'; fi; }`

// guardFallback is what the hook runs when aries does not: in a
// repository that uses the guard, a denial with the fix and a line for
// the person; in one that does not, the line alone, which decides
// nothing, so a project with no policy is not shut out by an aries it
// does not use. A repository uses the guard when .aries/guard.yaml or
// .aries.yaml is in Claude Code's project directory (or the hook's
// directory, without one), at the top of the repository the hook runs
// in, or at its main worktree's, as git finds them; git that is missing
// or too old for --path-format finds none. The guard draws the same
// line when it runs and cannot read its policy (guard.Hook.UsesGuard).
// It holds no single quote, so that each echo's text stays one word in
// single quotes for the shell.
const guardFallback = `{ u=; for d in "${CLAUDE_PROJECT_DIR:-.}" "$(git rev-parse --show-toplevel 2>/dev/null)" ` +
	`"$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null)/.."; ` +
	`do if [ -f "$d/.aries/guard.yaml" ] || [ -f "$d/.aries.yaml" ]; then u=1; fi; done; ` +
	`if [ -n "$u" ]; then echo '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny",` +
	`"permissionDecisionReason":"aries guard did not run: the aries on PATH is missing, failed, or predates guard, and this repository uses the guard, so nothing runs. ` +
	`fix: stop, and tell the person to install or upgrade aries (aries upgrade), or to run aries setup claude-code --write"},` +
	`"systemMessage":"aries guard did not run, so this repository refuses the shell and file tools. fix: install or upgrade aries (aries upgrade), or run aries setup claude-code --write"}'; ` +
	`else echo '{"systemMessage":"aries guard did not run: the aries on PATH is missing, failed, or predates guard; the permission rules of Claude Code still apply. fix: install or upgrade aries (aries upgrade)"}'; fi; }`

// retiredDeny are rules an earlier aries wrote that the coarse copy no
// longer holds, and that would deny what the guard now allows: Claude
// Code applies a deny rule whatever a hook decides. Apply takes each
// out unless the policy renders it again. Bash(gh api *) gave way to the
// narrower gh api rules when the guard began to let a pull request's
// own REST calls through (docs/design/guard.md §14, gh api).
var retiredDeny = []string{"Bash(gh api *)"}

// RetiredDeny are the deny rules an earlier aries wrote that setup now
// takes out unless the policy renders them (retiredDeny).
func RetiredDeny() []string { return slices.Clone(retiredDeny) }

// guardHarness is the harness whose settings get the coarse deny copy.
// Cursor's guard lives in its hook file, not a separate target.
const guardHarness = "claude-code"

// GuardProbe is the argv setup runs to see that command can be this
// agent's guard hook. ok is false when the agent has none. Claude Code's
// is `guard --hook`. Cursor's is `guard --hook=cursor`, Gemini CLI's
// `guard --hook=gemini` and Codex's `guard --hook=codex`, each only
// while its guard hooks are installed (CursorGuardHooksEnabled,
// GeminiGuardHooksEnabled, CodexGuardHooksEnabled).
func (a Agent) GuardProbe() (args []string, ok bool) {
	if a.Guard != "" {
		return []string{"guard", "--hook"}, true
	}
	for _, s := range a.setupHooks() {
		if s.verb == "guard" {
			return []string{"guard", "--hook=" + a.Name}, true
		}
	}
	return nil, false
}

// applyGuard puts the guard's hook and e.Deny in content. The result is
// the hook's when it changed, else Updated when a deny rule was added.
// In a project's settings it also takes out the rules retiredDeny lists;
// in the person's own (user), a rule that reads the same is the person's
// as likely as an earlier aries's, so it stays.
func applyGuard(content []byte, e Entry, user bool) ([]byte, Result, error) {
	out, res, err := guardHook.apply(content, e, guardHarness)
	if err != nil {
		return nil, Unchanged, err
	}
	out, added, err := editDeny(out, func(have []string) []string {
		have = slices.DeleteFunc(have, func(d string) bool {
			return !user && slices.Contains(retiredDeny, d) && !slices.Contains(e.Deny, d)
		})
		for _, d := range e.Deny {
			if !slices.Contains(have, d) {
				have = append(have, d)
			}
		}
		return have
	})
	switch {
	case err != nil:
		return nil, Unchanged, err
	case res == Unchanged && !added:
		return content, Unchanged, nil
	case res == Unchanged:
		res = Updated
	}
	return out, res, nil
}

// removeGuard takes the guard's hook and e.Deny's rules out of content.
// In the person's own settings (user) it takes the hook alone: setup
// cannot tell a deny rule it added from the person's that reads the
// same, so permissions.deny stays as it is, and the caller names what is
// left there (DenyRules).
func removeGuard(content []byte, e Entry, user bool) ([]byte, Result, error) {
	out, res, err := guardHook.remove(content, e, guardHarness)
	if err != nil {
		return nil, Unchanged, err
	}
	if user {
		return out, res, nil
	}
	out, removed, err := editDeny(out, func(have []string) []string {
		return slices.DeleteFunc(have, func(d string) bool { return slices.Contains(e.Deny, d) })
	})
	switch {
	case err != nil:
		return nil, Unchanged, err
	case res == Unchanged && !removed:
		return content, Unchanged, nil
	}
	return out, Removed, nil
}

// missingDeny lists e.Deny's rules content's permissions.deny lacks.
func missingDeny(content []byte, e Entry) []string {
	have, err := denyRules(content)
	if err != nil {
		return slices.Clone(e.Deny)
	}
	var out []string
	for _, d := range e.Deny {
		if !slices.Contains(have, d) {
			out = append(out, d)
		}
	}
	return out
}

// DenyRules reads the strings of a Claude Code settings file's
// permissions.deny.
func DenyRules(content []byte) ([]string, error) { return denyRules(content) }

// denyRules reads permissions.deny's strings.
func denyRules(content []byte) ([]string, error) {
	_, _, list, err := openDeny(content)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, raw := range list {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			out = append(out, s)
		}
	}
	return out, nil
}

// openDeny reads content down to permissions.deny; a missing level is
// empty, one of the wrong type an error naming its path.
func openDeny(content []byte) (root, perms object, list []json.RawMessage, err error) {
	if root, err = parseObject(content); err != nil {
		return nil, nil, nil, err
	}
	perms = object{}
	if raw, ok := root.get("permissions"); ok {
		if perms, err = parseObject(raw); err != nil {
			return nil, nil, nil, fmt.Errorf("permissions: %w", err)
		}
	}
	raw, _ := perms.get("deny")
	if list, err = parseArray(raw); err != nil {
		return nil, nil, nil, fmt.Errorf("permissions.deny: %w", err)
	}
	return root, perms, list, nil
}

// editDeny sets permissions.deny's strings to what f makes of them,
// keeping its other elements where they were, and reports whether that
// changed it. Levels left empty are dropped.
func editDeny(content []byte, f func([]string) []string) ([]byte, bool, error) {
	root, perms, list, err := openDeny(content)
	if err != nil {
		return nil, false, err
	}
	var have []string
	var others []json.RawMessage
	for _, raw := range list {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			have = append(have, s)
		} else {
			others = append(others, raw)
		}
	}
	want := f(slices.Clone(have))
	if slices.Equal(want, have) {
		return content, false, nil
	}
	kept := others
	for _, s := range want {
		kept = append(kept, mustJSON(s))
	}
	if len(kept) > 0 {
		perms = perms.set("deny", marshalArray(kept))
	} else {
		perms = perms.del("deny")
	}
	if len(perms) > 0 {
		root = root.set("permissions", perms.marshal())
	} else {
		root = root.del("permissions")
	}
	out, err := indent(root.marshal())
	return out, true, err
}
