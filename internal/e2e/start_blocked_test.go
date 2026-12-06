package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// start by id refuses an issue an open blocker holds back, naming the
// blocker, from the CLI and the MCP start tool alike; a person starts
// it with --force from their own terminal, and --force from an agent's
// session is refused.
func TestStartBlocked(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	blocker := strings.TrimSpace(alice.ok("create", "Land", "the", "schema"))
	work := strings.TrimSpace(alice.ok("create", "Build", "on", "the", "schema"))
	alice.ok("dep", "add", work, blocker)

	e := bob.refused(proto.CodeInvalid, "start", work)
	if !strings.Contains(e.Message, blocker) || !strings.HasPrefix(e.Fix, proto.FixBlocked) || !strings.Contains(e.Fix, "--force") {
		t.Errorf("aries start of a blocked issue = %+v, want it refused naming %s", e, blocker)
	}
	agent := bob.mcp("v0.2.0")
	if out, isErr := agent.call("start", map[string]any{"id": work}); !isErr || !strings.Contains(out, blocker) || !strings.Contains(out, "do not start it") {
		t.Errorf("MCP start of a blocked issue = %q (error %v), want a refusal naming %s", out, isErr, blocker)
	}

	bob.env["ARIES_SESSION"] = "agent-session-1"
	e = bob.refused(proto.CodeForbidden, "start", work, "--force")
	if !strings.HasPrefix(e.Fix, proto.FixForce) {
		t.Errorf("aries start --force from an agent's session = %+v, want forbidden", e)
	}
	delete(bob.env, "ARIES_SESSION")

	out := bob.ok("start", work, "--force")
	if !strings.Contains(out, work) || !strings.Contains(out, "in_progress") {
		t.Errorf("aries start --force from bob's terminal printed %q, want %s in progress", out, work)
	}
}
