package e2e

// Slice F4 (design §18.7, §18.10): conflicts parked on the server and
// resolved by a person, with an agent able to propose; through the CLI,
// MCP, SSH and a real daemon.

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/cli"
	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/proto"
)

// TestConflictParkedAndResolved is F4's gate: "Two edits of one field
// park; two of different fields both apply." Alice's agent holds an
// issue and renames it; alice, at her terminal with the server away,
// edits its title and body from the rev she read. Her replay applies the
// body and parks the title; both sessions are told; the agent reads the
// conflict in show and proposes; and alice, a person, approves the
// proposal with `aries resolve --accept`.
func TestConflictParkedAndResolved(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice := w.newUser("alice", "")
	id := strings.TrimSpace(alice.ok("create", "Original title", "--body", "original body"))
	rev := decode[proto.ShowResult](t, alice.ok("show", id, "--json")).Issue.Rev

	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-agent"
	ag := alice.mcp("v0.2.0")
	ag.ok("start", map[string]any{"id": id})
	delete(alice.env, "CLAUDE_CODE_SESSION_ID") // the terminal's own session from here
	ag.ok("update", map[string]any{"id": id, "title": "The agent's title"})

	w.stop()
	if out := alice.ok("update", id, "--rev", strconv.FormatInt(rev, 10), "--title", "Alice's title", "--body", "alice's body"); !strings.HasPrefix(out, "queued (") {
		t.Fatalf("an update with the server away printed %q, want it queued", out)
	}
	w.start()
	r := alice.run("v0.2.0", "ready")
	if r.code != cli.ExitOK || r.stderr != "aries: outbox: delivered 1 (1 parked conflicts for a person to resolve: `aries conflicts`)\n" {
		t.Fatalf("the replay = exit %d, stderr %q; want it delivered and parked", r.code, r.stderr)
	}
	s := decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
	if s.Issue.Title != "The agent's title" || s.Issue.Body != "alice's body" || len(s.Conflicts) != 1 {
		t.Fatalf("after the replay the issue is %q, %q with conflicts %+v; want the agent's title, alice's body and one conflict",
			s.Issue.Title, s.Issue.Body, s.Conflicts)
	}
	c := s.Conflicts[0]
	if c.Field != "title" || c.Base != "Original title" || c.Mine != "Alice's title" || c.Theirs != "The agent's title" {
		t.Errorf("the conflict is %+v; want the title, with base, mine and theirs", c)
	}
	list := alice.ok("conflicts", id)
	for _, want := range []string{"#" + strconv.FormatInt(c.ID, 10) + " " + id + " title: alice's update from rev", "mine:   Alice's title", "theirs: The agent's title"} {
		if !strings.Contains(list, want) {
			t.Errorf("aries conflicts lacks %q:\n%s", want, list)
		}
	}

	// Both sessions are told: the terminal's inbox, and the agent's.
	in := decode[proto.InboxResult](t, alice.ok("inbox", "--json"))
	if in.Conflicts != 1 || !hasKind(in.Items, "conflict.parked") {
		t.Errorf("alice's inbox = %+v; want a conflict item and the count", in)
	}
	p := decode[mcpserver.Prime](t, ag.ok("prime", nil))
	if p.Conflicts != 1 {
		t.Errorf("the agent's prime counts %d conflicts, want 1", p.Conflicts)
	}
	if out := ag.ok("inbox", nil); !strings.Contains(out, `"kind":"conflict.parked"`) {
		t.Errorf("the agent's inbox = %s, want the conflict item", out)
	}

	// The agent reads the sides in show, and proposes; nothing changes.
	shown := decode[mcpserver.Issue](t, ag.ok("show", map[string]any{"id": id}))
	if len(shown.Conflicts) != 1 || shown.Conflicts[0].Mine != "Alice's title" {
		t.Fatalf("the agent's show = %+v, want the conflict", shown.Conflicts)
	}
	out := ag.ok("comment", map[string]any{"id": id, "conflict": shown.Conflicts[0].ID, "propose": "Alice's title, the agent's wording",
		"body": "keeps alice's subject with the agent's wording"})
	if !strings.Contains(out, "a person accepts it") {
		t.Errorf("the proposal answered %s", out)
	}
	if got := decode[proto.ShowResult](t, alice.ok("show", id, "--json")).Issue.Title; got != "The agent's title" {
		t.Errorf("a proposal changed the title to %q", got)
	}
	one := alice.ok("conflicts", strconv.FormatInt(c.ID, 10))
	if !strings.Contains(one, "proposed by alice: text: Alice's title, the agent's wording (keeps alice's subject with the agent's wording)") {
		t.Errorf("aries conflicts N lacks the proposal:\n%s", one)
	}

	// A person approves it.
	alice.ok("resolve", strconv.FormatInt(c.ID, 10), "--accept")
	s = decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
	if s.Issue.Title != "Alice's title, the agent's wording" || len(s.Conflicts) != 0 {
		t.Errorf("after the approval the issue is %q with conflicts %+v; want the proposal applied and none left", s.Issue.Title, s.Conflicts)
	}
	if out := alice.ok("conflicts"); out != "no open conflicts\n" {
		t.Errorf("aries conflicts after the approval = %q", out)
	}
	ops, _ := alice.history(id)
	for _, op := range []string{"conflict.park", "conflict.propose", "conflict.resolve"} {
		if tally(ops, op) != 1 {
			t.Errorf("history %v; want one %s", ops, op)
		}
	}
	if r := alice.run("v0.2.0", "resolve", strconv.FormatInt(c.ID, 10), "--mine"); r.code != cli.ExitFailure ||
		!strings.Contains(r.stderr, "already resolved") || !strings.Contains(r.stderr, "fix: ") {
		t.Errorf("resolving it again = exit %d, %q; want refused with a fix", r.code, r.stderr)
	}
}

// TestAgentWriteHoldsConflict: an agent's update of a field with an open
// conflict does not decide it. The field keeps the server's value, the
// agent's value becomes the conflict's proposal, and the update says so;
// a person's update at their terminal then decides it.
func TestAgentWriteHoldsConflict(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice := w.newUser("alice", "")
	id := strings.TrimSpace(alice.ok("create", "Original title"))
	rev := decode[proto.ShowResult](t, alice.ok("show", id, "--json")).Issue.Rev
	alice.ok("update", id, "--title", "Theirs")

	w.stop()
	alice.ok("update", id, "--rev", strconv.FormatInt(rev, 10), "--title", "Mine")
	w.start()
	alice.run("v0.2.0", "ready")
	s := decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
	if len(s.Conflicts) != 1 {
		t.Fatalf("conflicts after the replay = %+v, want one", s.Conflicts)
	}
	cid := s.Conflicts[0].ID

	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-agent"
	ag := alice.mcp("v0.2.0")
	delete(alice.env, "CLAUDE_CODE_SESSION_ID")
	out := ag.ok("update", map[string]any{"id": id, "title": "The agent's pick"})
	if want := "title held: conflict " + strconv.FormatInt(cid, 10) + " is open"; !strings.Contains(out, want) {
		t.Errorf("the agent's update = %s; want it to say %q", out, want)
	}
	s = decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
	if s.Issue.Title != "Theirs" || len(s.Conflicts) != 1 {
		t.Fatalf("after the agent's update the issue is %q with conflicts %+v; want the title held and the conflict open",
			s.Issue.Title, s.Conflicts)
	}
	if one := alice.ok("conflicts", strconv.FormatInt(cid, 10)); !strings.Contains(one, "proposed by alice: text: The agent's pick") {
		t.Errorf("aries conflicts N lacks the agent's value as the proposal:\n%s", one)
	}

	// `aries` run from the agent's shell is the agent's session too: held,
	// and said so in its JSON and its text.
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-agent"
	r := alice.run("v0.2.0", "update", id, "--title", "The shell's pick", "--json")
	held := decode[proto.UpdateResult](t, r.stdout)
	if r.code != cli.ExitOK || len(held.Parked) != 1 || held.Parked[0] != (proto.ParkedField{Field: "title", Conflict: cid}) {
		t.Errorf("update --json from the agent's shell = exit %d, %+v; want the title in parked", r.code, held)
	}
	if out := alice.ok("update", id, "--title", "The shell's other pick"); !strings.Contains(out,
		"title held: conflict "+strconv.FormatInt(cid, 10)+" is open, your value kept as its proposal; a person resolves it (aries resolve "+strconv.FormatInt(cid, 10)+")") {
		t.Errorf("update from the agent's shell printed %q; want the held line", out)
	}
	delete(alice.env, "CLAUDE_CODE_SESSION_ID")

	alice.ok("update", id, "--title", "A person's pick")
	s = decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
	if s.Issue.Title != "A person's pick" || len(s.Conflicts) != 0 {
		t.Errorf("after alice's update the issue is %q with conflicts %+v; want her title and the conflict superseded",
			s.Issue.Title, s.Conflicts)
	}
}

// TestAgentQueuedWriteWaitsForItsOwnKind: the server judges a replayed
// write by the session of the connection that sends it. So an agent's
// update queued while the server was away, of a field with an open
// conflict, is not sent by the person's next command at their terminal,
// where it would supersede the conflict as a person's write; it waits
// for the agent's own session, which sends it, and it is held.
func TestAgentQueuedWriteWaitsForItsOwnKind(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice := w.newUser("alice", "")
	id := strings.TrimSpace(alice.ok("create", "Original title"))
	rev := decode[proto.ShowResult](t, alice.ok("show", id, "--json")).Issue.Rev
	alice.ok("update", id, "--title", "Theirs")
	w.stop()
	alice.ok("update", id, "--rev", strconv.FormatInt(rev, 10), "--title", "Mine")
	w.start()
	alice.run("v0.2.0", "ready")
	s := decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
	if len(s.Conflicts) != 1 {
		t.Fatalf("conflicts after the replay = %+v, want one", s.Conflicts)
	}
	cid := s.Conflicts[0].ID

	// The agent's session starts with the server away, so its update
	// fails to connect, rather than on a connection lost mid-request,
	// which may have been applied and is never queued.
	w.stop()
	alice.queues = true
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-agent"
	ag := alice.mcp("v0.2.0")
	delete(alice.env, "CLAUDE_CODE_SESSION_ID")
	if out := ag.ok("update", map[string]any{"id": id, "rev": s.Issue.Rev, "title": "The agent's pick"}); !strings.Contains(out, "queued") {
		t.Fatalf("the agent's update with the server away = %s, want it queued", out)
	}
	w.start()

	// The person's next command sends nothing of the agent's.
	r := alice.run("v0.2.0", "show", id, "--json")
	if r.code != cli.ExitOK || strings.Contains(r.stderr, "delivered") {
		t.Fatalf("alice's command = exit %d, stderr %q; want the agent's entry left for its session", r.code, r.stderr)
	}
	s = decode[proto.ShowResult](t, r.stdout)
	if s.Issue.Title != "Theirs" || len(s.Conflicts) != 1 || s.Conflicts[0].Proposal != nil {
		t.Fatalf("after alice's command the issue is %q with conflicts %+v; want nothing of the agent's applied",
			s.Issue.Title, s.Conflicts)
	}
	var ob struct {
		Pending []struct {
			Op      string `json:"op"`
			Session string `json:"session"`
		} `json:"pending"`
	}
	if err := json.Unmarshal([]byte(alice.ok("outbox", "--json")), &ob); err != nil {
		t.Fatal(err)
	}
	if len(ob.Pending) != 1 || ob.Pending[0].Op != proto.OpUpdate || ob.Pending[0].Session != "cc-agent" {
		t.Fatalf("alice's outbox after her command = %+v; want the agent's update still pending", ob.Pending)
	}

	// The agent's session sends it, and the server holds the title.
	ag.ok("prime", nil)
	s = decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
	if s.Issue.Title != "Theirs" || len(s.Conflicts) != 1 {
		t.Fatalf("after the agent's replay the issue is %q with conflicts %+v; want the title held and the conflict open",
			s.Issue.Title, s.Conflicts)
	}
	if one := alice.ok("conflicts", strconv.FormatInt(cid, 10)); !strings.Contains(one, "proposed by alice: text: The agent's pick") {
		t.Errorf("aries conflicts N lacks the agent's queued value as the proposal:\n%s", one)
	}
}

func hasKind(items []proto.InboxItem, kind string) bool {
	for _, it := range items {
		if it.Kind == kind {
			return true
		}
	}
	return false
}
