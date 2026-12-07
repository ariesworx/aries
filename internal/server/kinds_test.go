package server

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// On a server of one project with kinds, the kind comes from the
// setting, not the client: a person at their own terminal may start
// with force and pass a gate; an agent, and a principal the setting
// does not name, may do neither from any session; a service reports a
// ci gate from the session ci, and a principal of no kind does not.
// Without kinds every principal is still a person, as at an upgrade.
func TestKindsOnOneProject(t *testing.T) {
	t.Parallel()
	s, _ := newServerConfig(t, Config{Kinds: map[string]store.PrincipalKind{
		"alice": store.KindPerson, "bot": store.KindAgent, "ci-example": store.KindService}}, nil)
	at := func(name, session string) store.Actor {
		return store.Actor{Principal: name, Session: session, Machine: "m"}
	}
	connect := func(a store.Actor) *conn {
		t.Helper()
		w, c := handshakeAs(t, s, a)
		if w.Err != nil {
			t.Fatalf("%s's handshake: %v", a.Principal, w.Err)
		}
		return c
	}
	aliceCLI := connect(at("alice", proto.CLISession))
	blocker := mustAsk[proto.WriteResult](aliceCLI, proto.OpCreate, proto.CreateArgs{Title: "blocker"})
	gated := mustAsk[proto.WriteResult](aliceCLI, proto.OpCreate, proto.CreateArgs{Title: "gated"})
	g := mustAsk[proto.Gate](aliceCLI, proto.OpGateAdd, proto.GateAddArgs{Blocks: gated.ID, Approvers: []string{"alice", "bot", "carol"}})
	impl := mustAsk[proto.WriteResult](aliceCLI, proto.OpCreate, proto.CreateArgs{Title: "implement"})
	ci := mustAsk[proto.Gate](aliceCLI, proto.OpGateAdd, proto.GateAddArgs{Kind: "ci", Check: "build", Subject: impl.ID,
		Approvers: []string{"ci-example", "carol"}})

	held := func() string {
		w := mustAsk[proto.WriteResult](aliceCLI, proto.OpCreate, proto.CreateArgs{Title: "held"})
		mustAsk[proto.Empty](aliceCLI, proto.OpDepAdd, proto.DepArgs{From: w.ID, To: blocker.ID})
		return w.ID
	}
	for _, tc := range []struct {
		name, principal, msg, fix string
	}{
		{"an agent", "bot", "bot is an agent", ""},
		{"a principal kinds: does not name", "carol", "carol is of no kind on this server", "under kinds: in ariesd's config"},
	} {
		c := connect(at(tc.principal, proto.CLISession))
		id := held()
		_, perr := ask[proto.StartResult](c, proto.OpStart, proto.StartArgs{ID: id, Force: true})
		if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, tc.msg) || !strings.Contains(perr.Fix, tc.fix) {
			t.Errorf("%s: start --force from the session cli = %+v, want forbidden: %q, fix %q", tc.name, perr, tc.msg, tc.fix)
		}
		_, perr = ask[proto.Gate](c, proto.OpGatePass, proto.GateArgs{ID: g.ID})
		if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, tc.msg[len(tc.principal)+1:]) || !strings.Contains(perr.Fix, tc.fix) {
			t.Errorf("%s: gate pass from the session cli = %+v, want forbidden: %q, fix %q", tc.name, perr, tc.msg, tc.fix)
		}
	}

	// A principal of no kind does not report a ci gate from a CI job's
	// session; a service does.
	_, perr := ask[proto.Gate](connect(at("carol", proto.CISession)), proto.OpGatePass, proto.GateArgs{Check: "build", Subject: impl.ID})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, "carol is of no kind on this server") ||
		!strings.Contains(perr.Fix, "service for a CI job's principal") {
		t.Errorf("a ci report by a principal of no kind = %+v, want forbidden naming kinds:", perr)
	}
	if got := mustAsk[proto.Gate](connect(at("ci-example", proto.CISession)), proto.OpGatePass, proto.GateArgs{Check: "build", Subject: impl.ID}); got.ID != ci.ID {
		t.Errorf("the service's report passed %s, want %s", got.ID, ci.ID)
	}

	// The person, from another session, is refused; from the session
	// cli, may do both.
	id := held()
	if _, perr := ask[proto.StartResult](connect(at("alice", "agent-gemini")), proto.OpStart, proto.StartArgs{ID: id, Force: true}); perr == nil ||
		!strings.Contains(perr.Message, `the session "agent-gemini"`) {
		t.Errorf("alice's start --force from an agent's session = %+v, want refused", perr)
	}
	if got := mustAsk[proto.StartResult](aliceCLI, proto.OpStart, proto.StartArgs{ID: id, Force: true}); got.Issue.Assignee != "alice" {
		t.Errorf("alice's start --force = %+v", got.Issue)
	}
	mustAsk[proto.Gate](aliceCLI, proto.OpGatePass, proto.GateArgs{ID: g.ID})

	// Without kinds: a principal is a person, as before.
	plain := newServer(t)
	w, c := handshakeAs(t, plain, at("carol", proto.CLISession))
	if w.Err != nil {
		t.Fatal(w.Err)
	}
	b := mustAsk[proto.WriteResult](c, proto.OpCreate, proto.CreateArgs{Title: "blocker"})
	h := mustAsk[proto.WriteResult](c, proto.OpCreate, proto.CreateArgs{Title: "held"})
	mustAsk[proto.Empty](c, proto.OpDepAdd, proto.DepArgs{From: h.ID, To: b.ID})
	mustAsk[proto.StartResult](c, proto.OpStart, proto.StartArgs{ID: h.ID, Force: true})
}
