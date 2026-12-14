package client

import (
	"strings"
	"sync"
	"time"
)

// maxAncestors bounds the walk of HarnessAncestor: a harness further up
// than this is not looked for.
const maxAncestors = 32

// ancestryBudget bounds the walk's time. A walk past it decides
// nothing. It is checked between reads, so one read that blocks runs
// past it: on Linux, reading the cmdline of a process in
// uninterruptible sleep (state D, its memory locked) can wait for as
// long as that process holds the lock.
const ancestryBudget = 500 * time.Millisecond

// ancestorProc is one process the walk read: its command name, its
// parent, and its arguments, read only when the name names no harness.
// args may be nil, or return nil, where they cannot be read.
type ancestorProc struct {
	name string
	ppid int
	args func() []string
}

// HarnessAncestor names the CLI agent harness among this process's
// ancestors (harnessProcess), the nearest, or "" when there is none or
// the walk cannot tell. It walks once per process and keeps the answer.
//
// It closes two ways past [SessionRefusal]'s reading of the
// environment: `env -i`, which leaves no variable, and a pseudo-terminal
// an agent makes itself, which looks like a person (ar-p4dnz5v4): a
// command a harness's shell runs directly, through env or script, stays
// its descendant whatever its environment. A person's terminal is not
// one, an IDE's integrated terminal included, whose shell is the child
// of the IDE's pty host and not of an agent the IDE's extension host
// started.
//
// Two kinds of agent it cannot see. One that runs its commands in its
// IDE's own terminal (Cursor's IDE agent, Copilot's agent mode, Cline,
// Roo, Windsurf's Cascade, Kiro) has the same ancestors as a person
// there, and only its variables say it (ar-wm62sivq). And a command
// the agent has reparented away from it: a tmux or screen server it
// starts, which daemonizes to init or a subreaper and gives the command
// a terminal of its own, setsid -f, nohup with disown, or
// systemd-run --user. Neither is closed here; a key of the agent's own
// is the fix for both.
//
// It fails open: where the system gives no answer for a process (one in
// another PID namespace or user's, hidden by hidepid, a sysctl or a
// snapshot refused, a system with no process table), the walk stops and
// decides nothing, as it does past maxAncestors or ancestryBudget.
// Failing closed would refuse a person in such a container.
func HarnessAncestor() string {
	ancestorOnce.Do(func() { _, ancestorCached = processAncestorHarness() })
	return ancestorCached
}

var (
	ancestorOnce   sync.Once
	ancestorCached string
)

// processAncestorHarness walks from this process's parent, with the
// system's process table, and returns the harness's pid with its name.
func processAncestorHarness() (int, string) {
	// The deadline is taken first, so that Windows' snapshot, which
	// ancestorReader takes, counts against it.
	deadline := time.Now().Add(ancestryBudget)
	return walkAncestors(osGetppid(), ancestorReader(), deadline)
}

// walkAncestors reads pid and its ancestors, nearest first, and returns
// the first that harnessProcess names, with its pid. It returns 0 and ""
// at pid 1 or below, at a process it cannot read, at a process that is
// its own parent, past maxAncestors processes and past deadline.
func walkAncestors(pid int, read func(int) (ancestorProc, error), deadline time.Time) (int, string) {
	for range maxAncestors {
		if pid <= 1 || time.Now().After(deadline) {
			return 0, ""
		}
		p, err := read(pid)
		if err != nil {
			return 0, ""
		}
		if h := harnessProcess(p.name, p.args); h != "" {
			return pid, h
		}
		if p.ppid == pid {
			return 0, ""
		}
		pid = p.ppid
	}
	return 0, ""
}

// harnessProcess names the CLI agent harness a process is: by its
// command name; else by its first argument, the program as started,
// whose name or install path may name one where the command name is a
// version (Claude Code's native build) or a process title; else, where
// either is an interpreter (node, bun, deno, python), by the script it
// runs, within its first three arguments. "" when it is none. args may
// be nil.
func harnessProcess(name string, args func() []string) string {
	if h := harnessBinary(name); h != "" {
		return h
	}
	if args == nil {
		return ""
	}
	argv := args()
	if len(argv) == 0 {
		return ""
	}
	if h := harnessPath(argv[0]); h != "" {
		return h
	}
	if !interpreter(name) && !interpreter(argv[0]) {
		return ""
	}
	for _, a := range argv[1:min(len(argv), 4)] {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if h := harnessPath(a); h != "" {
			return h
		}
	}
	return ""
}

// baseName is a program's name: the last element of a path of either
// separator, lowercase, without .exe.
func baseName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSuffix(s, ".exe")
}

// harnessBinary names the harness a program's name is: the CLI
// harnesses that run an agent's shell commands as their own children.
// A switch, not a map, so that it costs nothing at init (cmd/aries
// TestInitAllocations).
func harnessBinary(name string) string {
	switch baseName(name) {
	case "claude":
		return "claude-code"
	case "codex":
		return "codex"
	case "gemini":
		return "gemini"
	case "cursor-agent":
		return "cursor"
	case "copilot":
		return "copilot"
	case "opencode":
		return "opencode"
	case "goose":
		return "goose"
	case "amp":
		return "amp"
	case "aider":
		return "aider"
	default:
		return ""
	}
}

// harnessPath names the harness a program's or a script's path is: by
// its name, without a script's extension, or by a harness's package or
// install directory within it.
func harnessPath(p string) string {
	name := strings.TrimRight(baseName(p), " ")
	for _, ext := range [...]string{".js", ".mjs", ".cjs", ".py"} {
		name = strings.TrimSuffix(name, ext)
	}
	if h := harnessBinary(name); h != "" {
		return h
	}
	p = strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	switch {
	case strings.Contains(p, "/@anthropic-ai/claude-code/"), strings.Contains(p, "/claude/versions/"):
		return "claude-code"
	case strings.Contains(p, "/@openai/codex/"):
		return "codex"
	case strings.Contains(p, "/@google/gemini-cli/"):
		return "gemini"
	case strings.Contains(p, "/cursor-agent/"):
		return "cursor"
	case strings.Contains(p, "/@github/copilot/"):
		return "copilot"
	case strings.Contains(p, "/opencode-ai/"):
		return "opencode"
	case strings.Contains(p, "/@sourcegraph/amp/"):
		return "amp"
	}
	return ""
}

// interpreter reports whether a program runs a script given as an
// argument: node, bun, deno or a python.
func interpreter(name string) bool {
	switch n := baseName(name); n {
	case "node", "nodejs", "bun", "deno":
		return true
	default:
		return strings.HasPrefix(n, "python")
	}
}
