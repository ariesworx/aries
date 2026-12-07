package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/proto"
)

// An issue whose last handoff was done, released as a lapsed lease leaves
// it, is still in ready but marked, and after the rest: the CLI says it
// awaits landing, the ready tool carries handed_off, start with no id
// takes everything else and then nothing, and start by id takes it with
// a warning, in the CLI and over MCP.
func TestHandedOffInReady(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice := w.newUser("alice", "")
	agent := alice.mcp("v0.2.0")
	var done []string
	for _, title := range []string{"Merged but not landed", "Also merged"} {
		id := decode[proto.WriteResult](t, agent.ok("create", map[string]any{"title": title, "priority": 0})).ID
		agent.ok("start", map[string]any{"id": id})
		agent.ok("handoff", map[string]any{"id": id, "note": "https://example.com/example/pull/7", "state": "done", "release": true})
		done = append(done, id)
	}
	other := decode[proto.WriteResult](t, agent.ok("create", map[string]any{"title": "Still to do", "priority": 3})).ID

	if got := agent.readyIDs(); len(got) != 3 || got[0] != other {
		t.Fatalf("ready = %v; want %s first, then the two handed off", got, other)
	}
	r := decode[proto.ListResult](t, agent.ok("ready", nil))
	if r.Issues[0].HandedOff != nil || r.Issues[1].HandedOff == nil || r.Issues[2].HandedOff == nil {
		t.Errorf("ready tool = %+v; want handed_off on the last two alone", r.Issues)
	}
	if out := alice.ok("ready"); !strings.Contains(out, done[0]) || !strings.Contains(out, "awaiting landing, handed off ") {
		t.Errorf("aries ready =\n%s\nwant %s marked awaiting landing", out, done[0])
	}

	if got := decode[mcpserver.Started](t, agent.ok("start", nil)); got.ID != other || got.Warning != "" {
		t.Fatalf("start with no id = %s (warning %q); want %s, with no warning", got.ID, got.Warning, other)
	}
	if out, isErr := agent.call("start", nil); !isErr || !strings.Contains(out, "nothing is ready") {
		t.Errorf("start with no id, only handed-off issues left = %q (error %v); want nothing ready", out, isErr)
	}

	res := alice.run("v0.2.0", "start", done[0])
	if res.code != 0 || !strings.Contains(res.stderr, "aries: warning: its last handoff, ") ||
		!strings.Contains(res.stderr, "only waiting to land") {
		t.Errorf("aries start %s = exit %d\nstderr: %s\nwant it taken, with a warning", done[0], res.code, res.stderr)
	}
	if got := decode[mcpserver.Started](t, agent.ok("start", map[string]any{"id": done[1]})); !strings.Contains(got.Warning, "only waiting to land") {
		t.Errorf("start %s over MCP: warning %q; want the handed-off warning", done[1], got.Warning)
	}
}
