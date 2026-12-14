package client

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// harnessProcess names a CLI harness from a process's command name, and
// from its arguments where the name is an interpreter's or names none.
// A person's shells, terminals and IDEs, an IDE's pty host and its
// extension host among them, are no harness (ar-p4dnz5v4).
func TestHarnessProcess(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"claude", nil, "claude-code"},
		{"Claude", nil, "claude-code"},
		{"claude.exe", nil, "claude-code"},
		{"2.1.3", []string{"/home/alice/.local/share/claude/versions/2.1.3"}, "claude-code"},
		{"2.1.3", []string{"/home/alice/src/2.1.3"}, ""},
		{"2.1.3", []string{"claude", "--resume"}, "claude-code"},
		{"node", []string{"node", "/usr/lib/node_modules/@anthropic-ai/claude-code/cli.js"}, "claude-code"},
		{"node.exe", []string{`C:\Program Files\nodejs\node.exe`, `C:\Users\alice\AppData\Roaming\npm\node_modules\@anthropic-ai\claude-code\cli.js`}, "claude-code"},
		{"codex", nil, "codex"},
		{"node", []string{"node", "/usr/local/lib/node_modules/@openai/codex/bin/codex.js"}, "codex"},
		{"node", []string{"node", "--no-warnings=DeprecationWarning", "/usr/local/bin/gemini"}, "gemini"},
		{"node", []string{"node", "/opt/node/lib/node_modules/@google/gemini-cli/dist/index.js"}, "gemini"},
		{"gemini", nil, "gemini"},
		{"cursor-agent", nil, "cursor"},
		{"node", []string{"/home/alice/.local/share/cursor-agent/versions/2025.1/node", "/home/alice/.local/share/cursor-agent/versions/2025.1/index.js"}, "cursor"},
		{"copilot", nil, "copilot"},
		{"node", []string{"node", "/usr/lib/node_modules/@github/copilot/index.js"}, "copilot"},
		{"opencode", nil, "opencode"},
		{"goose", nil, "goose"},
		{"amp", nil, "amp"},
		{"node", []string{"node", "/usr/lib/node_modules/@sourcegraph/amp/dist/main.js"}, "amp"},
		{"python3.12", []string{"/usr/bin/python3.12", "/home/alice/.local/bin/aider"}, "aider"},
		{"bun", []string{"bun", "/home/alice/.bun/bin/claude"}, "claude-code"},
		// A person's processes.
		{"bash", []string{"-bash"}, ""},
		{"zsh", nil, ""},
		{"sshd", []string{"sshd: alice@pts/0"}, ""},
		{"tmux: server", []string{"tmux"}, ""},
		{"gnome-terminal-", []string{"/usr/libexec/gnome-terminal-server"}, ""},
		{"code", []string{"/usr/share/code/code", "--type=utility", "--utility-sub-type=node.mojom.NodeService"}, ""},
		{"node", []string{"/usr/share/code/code", "/usr/share/code/resources/app/out/bootstrap-fork", "--type=ptyHost"}, ""},
		{"node", []string{"/usr/share/code/code", "/usr/share/code/resources/app/out/bootstrap-fork", "--type=extensionHost"}, ""},
		{"Cursor Helper (Plugin)", []string{"/Applications/Cursor.app/Contents/Frameworks/Cursor Helper (Plugin).app/Contents/MacOS/Cursor Helper (Plugin)", "--type=utility"}, ""},
		{"Cursor.exe", nil, ""},
		{"idea", []string{"/opt/idea/bin/idea"}, ""},
		{"node", []string{"node", "/home/alice/projects/claude/server.js"}, ""},
		{"node", []string{"node", "server.js"}, ""},
		{"python3", []string{"python3", "-m", "http.server"}, ""},
		{"", nil, ""},
	}
	for _, tc := range tests {
		args := func() []string { return tc.args }
		if got := harnessProcess(tc.name, args); got != tc.want {
			t.Errorf("harnessProcess(%q, %q) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
	if got := harnessProcess("bash", nil); got != "" {
		t.Errorf("harnessProcess with no arguments = %q", got)
	}
}

// fakeProcs is a process table for the walk.
type fakeProcs map[int]ancestorProc

func (f fakeProcs) read(pid int) (ancestorProc, error) {
	p, ok := f[pid]
	if !ok {
		return ancestorProc{}, errors.New("no such process")
	}
	return p, nil
}

func proc(name string, ppid int, args ...string) ancestorProc {
	return ancestorProc{name: name, ppid: ppid, args: func() []string { return args }}
}

// The walk names the nearest CLI harness among the ancestors, past
// shells, env, script and whatever else is between, whatever the
// environment says: env -i and a pseudo-terminal the agent made leave
// the harness its ancestor. A person's terminal, an IDE's included,
// has none. Where a process cannot be read, the walk stops and decides
// nothing (fail open), and it gives up past maxAncestors.
func TestWalkAncestors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		procs   fakeProcs
		pid     int
		wantPID int
		want    string
	}{
		{name: "Claude Code's Bash tool, env -i", pid: 30, wantPID: 10, want: "claude-code", procs: fakeProcs{
			30: proc("bash", 20), 20: proc("bash", 10), 10: proc("claude", 5), 5: proc("zsh", 1)}},
		{name: "a pty the agent made with script", pid: 50, wantPID: 10, want: "claude-code", procs: fakeProcs{
			50: proc("bash", 40), 40: proc("script", 30, "script", "-q", "/dev/null"), 30: proc("bash", 10), 10: proc("claude", 5), 5: proc("zsh", 1)}},
		{name: "Claude Code in VS Code", pid: 30, wantPID: 20, want: "claude-code", procs: fakeProcs{
			30: proc("bash", 20), 20: proc("claude", 15, "/home/alice/.vscode/extensions/anthropic.claude-code/resources/native-binary/claude"),
			15: proc("code", 2, "/usr/share/code/code", "--type=extensionHost"), 2: proc("code", 1, "/usr/share/code/code")}},
		{name: "a person in VS Code's terminal", pid: 30, procs: fakeProcs{
			30: proc("bash", 20), 20: proc("code", 2, "/usr/share/code/code", "--type=ptyHost"), 2: proc("code", 1, "/usr/share/code/code")}},
		{name: "a person over ssh in tmux", pid: 30, procs: fakeProcs{
			30: proc("zsh", 20), 20: proc("tmux: server", 1, "tmux")}},
		{name: "Gemini CLI under node", pid: 30, wantPID: 20, want: "gemini", procs: fakeProcs{
			30: proc("bash", 20), 20: proc("node", 1, "node", "/usr/local/bin/gemini")}},
		{name: "the nearest harness", pid: 30, wantPID: 20, want: "codex", procs: fakeProcs{
			30: proc("bash", 20), 20: proc("codex", 10), 10: proc("claude", 1)}},
		{name: "an ancestor that cannot be read", pid: 30, procs: fakeProcs{
			30: proc("bash", 20), 10: proc("claude", 1)}},
		{name: "a process that is its own parent", pid: 30, procs: fakeProcs{30: proc("bash", 30)}},
		{name: "pid 1", pid: 1, procs: fakeProcs{1: proc("claude", 0)}},
		{name: "pid 0", pid: 0, procs: fakeProcs{0: proc("claude", 0)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pid, got := walkAncestors(tc.pid, tc.procs.read, time.Now().Add(time.Minute))
			if got != tc.want || pid != tc.wantPID {
				t.Errorf("walkAncestors = %d %q, want %d %q", pid, got, tc.wantPID, tc.want)
			}
		})
	}

	// A chain longer than the bound decides nothing, even when a harness
	// is beyond it.
	long := fakeProcs{}
	for pid := 100; pid < 100+maxAncestors; pid++ {
		long[pid] = proc("bash", pid+1)
	}
	long[100+maxAncestors] = proc("claude", 1)
	if pid, got := walkAncestors(100, long.read, time.Now().Add(time.Minute)); got != "" {
		t.Errorf("past the bound: %d %q, want none", pid, got)
	}
	long[99+maxAncestors] = proc("claude", 1)
	if _, got := walkAncestors(100, long.read, time.Now().Add(time.Minute)); got != "claude-code" {
		t.Errorf("at the bound: %q, want claude-code", got)
	}
	// A walk past its time decides nothing.
	chain := fakeProcs{30: proc("bash", 20), 20: proc("claude", 1)}
	if _, got := walkAncestors(30, chain.read, time.Now().Add(-time.Second)); got != "" {
		t.Errorf("past the deadline: %q, want none", got)
	}
}

// A CLI harness among the process's ancestors refuses the session cli
// whatever the environment and the terminal say: env -i leaves no
// variable, and a pseudo-terminal the agent made looks like a person.
// It names the harness, not a variable. It does not touch ci, nor any
// other session (ar-p4dnz5v4).
func TestSessionRefusalByAncestor(t *testing.T) {
	t.Parallel()
	none := func(string) string { return "" }
	for _, person := range []bool{false, true} {
		err := SessionRefusal(CLISession, none, person, "claude-code")
		if err == nil {
			t.Fatalf("person=%v: cli under a claude-code ancestor was not refused", person)
		}
		if err.Session != CLISession || err.Ancestor != "claude-code" || err.Signal != "" {
			t.Errorf("refusal %+v, want cli by the ancestor claude-code", err)
		}
		pe := err.Refusal
		if pe.Code != proto.CodeForbidden || !strings.Contains(pe.Message, "(an ancestor process is claude-code)") {
			t.Errorf("refusal %q %q", pe.Code, pe.Message)
		}
		if !strings.Contains(pe.Fix, "own terminal") || !strings.Contains(pe.Fix, "MCP tools") {
			t.Errorf("fix %q", pe.Fix)
		}
	}
	// A variable is still named first, as before.
	err := SessionRefusal(CLISession, idEnv("CODEX_SANDBOX", "seatbelt"), true, "codex")
	if err == nil || err.Signal != "CODEX_SANDBOX" {
		t.Errorf("with a variable and an ancestor: %+v, want the variable named", err)
	}
	// A weak variable a terminal excuses does not excuse the ancestor.
	err = SessionRefusal(CLISession, idEnv("CLAUDECODE", "1"), true, "claude-code")
	if err == nil || err.Ancestor != "claude-code" {
		t.Errorf("CLAUDECODE at a pty under claude: %+v, want refused by the ancestor", err)
	}
	if err := SessionRefusal(CLISession, none, true, ""); err != nil {
		t.Errorf("a person's terminal with no harness ancestor: %v", err)
	}
	if err := SessionRefusal(proto.CISession, idEnv("CI", "true"), false, "claude-code"); err != nil {
		t.Errorf("ci with CI=true under an ancestor: %v", err)
	}
	if err := SessionRefusal("cc-1", none, false, "claude-code"); err != nil {
		t.Errorf("a harness's own session under it: %v", err)
	}
}
