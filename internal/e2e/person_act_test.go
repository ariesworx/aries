package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/cli"
	"github.com/ariesworx/aries/internal/proto"
)

// A harness that gives its shell commands no session id but marks them
// (Gemini CLI's GEMINI_CLI, Cursor's CURSOR_AGENT, aries setup's
// ARIES_AGENT) leaves aries out of the session cli, so an agent there
// cannot pass for the person whose key it runs under: start --force and
// gate pass are refused, from a process with no terminal, while the same
// person at their own terminal, with no marker, may do both.
func TestAgentMarkerIsNotAPerson(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice := w.newUser("alice", "")
	blocker := strings.TrimSpace(alice.ok("create", "the blocker"))
	held := strings.TrimSpace(alice.ok("create", "held behind it"))
	alice.ok("dep", "add", held, blocker)
	gated := strings.TrimSpace(alice.ok("create", "held behind a gate"))
	gate := strings.TrimSpace(alice.ok("gate", "add", "--blocks", gated, "--approver", "alice"))

	for _, marker := range []struct{ env, value, session string }{
		{"GEMINI_CLI", "1", "agent-gemini"},
		{"CURSOR_AGENT", "1", "agent-cursor"},
		{"ARIES_AGENT", "aider", "agent-aider"},
	} {
		alice.env[marker.env] = marker.value
		r := alice.run("v0.2.0", "start", held, "--force")
		if r.code != cli.ExitFailure || !strings.Contains(r.stderr, `the session "`+marker.session) || !strings.Contains(r.stderr, "fix: ") {
			t.Errorf("%s: start --force: exit %d\n%s%s", marker.env, r.code, r.stdout, r.stderr)
		}
		r = alice.run("v0.2.0", "gate", "pass", gate, "--json")
		if e := cliError(t, r.stdout); r.code != cli.ExitFailure || e.Code != proto.CodeForbidden || !strings.Contains(e.Fix, "outside an agent session") {
			t.Errorf("%s: gate pass: exit %d %+v", marker.env, r.code, e)
		}
		delete(alice.env, marker.env)
	}

	// CLAUDECODE alone is no marker, since Claude Code's IDE extensions
	// set it in the terminals a person types in, but with no terminal it
	// is an agent's shell that cleared its session id, and aries refuses
	// it the session cli before it connects (ar-dsy6ictw). The same
	// person at their IDE's terminal keeps cli.
	alice.env["CLAUDECODE"] = "1"
	for _, args := range [][]string{{"start", held, "--force"}, {"gate", "pass", gate}} {
		r := alice.run("v0.2.0", args...)
		if r.code != cli.ExitFailure || !strings.Contains(r.stderr, "does not take a person's session cli") || !strings.Contains(r.stderr, "fix: ") {
			t.Errorf("CLAUDECODE, no terminal: %s: exit %d\n%s%s", args[0], r.code, r.stdout, r.stderr)
		}
	}
	alice.terminal = true
	alice.ok("start", held, "--force")
	alice.ok("gate", "pass", gate)
	h := decode[proto.HistoryResult](t, alice.ok("history", gate, "--json"))
	if last := h.Events[len(h.Events)-1]; last.Session != proto.CLISession {
		t.Fatalf("the pass's event: %+v, want the session cli", last)
	}
}
