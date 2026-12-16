package server

import (
	"fmt"
	"slices"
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
	aliceCLI := connectT(t, s, at("alice", proto.CLISession))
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
	// Each case runs in turn, on connections of its own: the issues and
	// gates are the server's, made above and here, on the test's goroutine.
	for _, tc := range []struct {
		name, principal, msg, fix string
		id                        string
	}{
		{"an agent", "bot", "bot is an agent", "", held()},
		{"a principal kinds: does not name", "carol", "carol is of no kind on this server", "under kinds: in ariesd's config", held()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := connectT(t, s, at(tc.principal, proto.CLISession))
			_, perr := ask[proto.StartResult](c, proto.OpStart, proto.StartArgs{ID: tc.id, Force: true})
			if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, tc.msg) || !strings.Contains(perr.Fix, tc.fix) {
				t.Errorf("start --force from the session cli = %+v, want forbidden: %q, fix %q", perr, tc.msg, tc.fix)
			}
			_, perr = ask[proto.Gate](c, proto.OpGatePass, proto.GateArgs{ID: g.ID})
			if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, tc.msg[len(tc.principal)+1:]) || !strings.Contains(perr.Fix, tc.fix) {
				t.Errorf("gate pass from the session cli = %+v, want forbidden: %q, fix %q", perr, tc.msg, tc.fix)
			}
		})
	}

	t.Run("a ci report by a principal of no kind, and by a service", func(t *testing.T) {
		_, perr := ask[proto.Gate](connectT(t, s, at("carol", proto.CISession)), proto.OpGatePass, proto.GateArgs{Check: "build", Subject: impl.ID})
		if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, "carol is of no kind on this server") ||
			!strings.Contains(perr.Fix, "service for a CI job's principal") {
			t.Errorf("a ci report by a principal of no kind = %+v, want forbidden naming kinds:", perr)
		}
		got, perr := ask[proto.Gate](connectT(t, s, at("ci-example", proto.CISession)), proto.OpGatePass, proto.GateArgs{Check: "build", Subject: impl.ID})
		if perr != nil || got.ID != ci.ID {
			t.Errorf("the service's report = %+v, %v; want %s passed", got, perr, ci.ID)
		}
	})

	id := held()
	t.Run("a person, from an agent's session and from cli", func(t *testing.T) {
		if _, perr := ask[proto.StartResult](connectT(t, s, at("alice", "agent-gemini")), proto.OpStart, proto.StartArgs{ID: id, Force: true}); perr == nil ||
			!strings.Contains(perr.Message, `the session "agent-gemini"`) {
			t.Errorf("alice's start --force from an agent's session = %+v, want refused", perr)
		}
		c := connectT(t, s, at("alice", proto.CLISession))
		if got, perr := ask[proto.StartResult](c, proto.OpStart, proto.StartArgs{ID: id, Force: true}); perr != nil || got.Issue.Assignee != "alice" {
			t.Errorf("alice's start --force = %+v, %v", got.Issue, perr)
		}
		if _, perr := ask[proto.Gate](c, proto.OpGatePass, proto.GateArgs{ID: g.ID}); perr != nil {
			t.Errorf("alice's gate pass = %v", perr)
		}
	})

	t.Run("without kinds a principal is a person, as before", func(t *testing.T) {
		plain := newServer(t)
		c := connectT(t, plain, at("carol", proto.CLISession))
		b := mustAsk[proto.WriteResult](c, proto.OpCreate, proto.CreateArgs{Title: "blocker"})
		h := mustAsk[proto.WriteResult](c, proto.OpCreate, proto.CreateArgs{Title: "held"})
		mustAsk[proto.Empty](c, proto.OpDepAdd, proto.DepArgs{From: h.ID, To: b.ID})
		mustAsk[proto.StartResult](c, proto.OpStart, proto.StartArgs{ID: h.ID, Force: true})
	})
}

// `aries away` (renew with all) and workflow set are a person's acts:
// from the session cli an admin who is an agent, or of no kind on a
// server of one project with kinds, is refused forbidden, the latter
// with a fix naming kinds:; a person is not.
func TestKindsAwayAndWorkflowSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// kinds is the setting; dana, the test servers' admin, is the actor.
		kinds    map[string]store.PrincipalKind
		msg, fix string // "" msg wants both acts allowed
	}{
		{"an agent", map[string]store.PrincipalKind{"dana": store.KindAgent}, "dana is an agent", "with their own key"},
		{"a service", map[string]store.PrincipalKind{"dana": store.KindService}, "dana is a service", "with their own key"},
		{"a principal kinds: does not name", map[string]store.PrincipalKind{"alice": store.KindPerson},
			"dana is of no kind on this server", "under kinds: in ariesd's config"},
		{"a person", map[string]store.PrincipalKind{"dana": store.KindPerson}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newServerConfig(t, Config{Kinds: tc.kinds}, nil)
			c := connectT(t, s, store.Actor{Principal: "dana", Session: proto.CLISession, Machine: "m"})
			is := mustAsk[proto.WriteResult](c, proto.OpCreate, proto.CreateArgs{Title: "work"})
			mustAsk[proto.StartResult](c, proto.OpStart, proto.StartArgs{ID: is.ID})
			agentC := connectT(t, s, store.Actor{Principal: "dana", Session: "agent-d", Machine: "m"})
			own := mustAsk[proto.WriteResult](agentC, proto.OpCreate, proto.CreateArgs{Title: "an agent session's work"})
			mustAsk[proto.StartResult](agentC, proto.OpStart, proto.StartArgs{ID: own.ID})
			_, awayErr := ask[proto.ClaimsResult](c, proto.OpRenew, proto.RenewArgs{Lease: "2d", All: true})
			_, setErr := ask[proto.WorkflowSetResult](c, proto.OpWorkflowSet, workflowArgs(testWorkflowDoc, 0))
			for act, perr := range map[string]*proto.Error{"away": awayErr, "workflow set": setErr} {
				if tc.msg == "" {
					if perr != nil {
						t.Errorf("%s by a person from the session cli = %v", act, perr)
					}
					continue
				}
				if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, tc.msg) || !strings.Contains(perr.Fix, tc.fix) {
					t.Errorf("%s from the session cli = %+v, want forbidden: %q, fix %q", act, perr, tc.msg, tc.fix)
				}
			}
			// A renew of the caller's own session, without all, is any
			// kind's, from cli and from an agent's session alike.
			for _, r := range []struct {
				session string
				c       *conn
				id      string
			}{{proto.CLISession, c, is.ID}, {"agent-d", agentC, own.ID}} {
				got, perr := ask[proto.ClaimsResult](r.c, proto.OpRenew, proto.RenewArgs{})
				if perr != nil || len(got.Claims) != 1 || got.Claims[0].Issue != r.id {
					t.Errorf("renew without all from session %s = %+v, %v; want the claim of %s", r.session, got, perr, r.id)
				}
			}
		})
	}
}

// Resolving a conflict is a person's act (design §18.7): from the session
// cli, an agent, a service and a principal of no kind on a server of one
// project with kinds are refused forbidden, the last with a fix naming
// kinds:, each told that an agent proposes; a person resolves it. An
// agent's session is refused whatever the kind.
func TestKindsResolve(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// kinds is the setting; dana, the test servers' admin, resolves.
		kinds    map[string]store.PrincipalKind
		msg, fix string // "" msg wants the resolve from cli allowed
	}{
		{"an agent", map[string]store.PrincipalKind{"dana": store.KindAgent}, "dana is an agent", "with their own key"},
		{"a service", map[string]store.PrincipalKind{"dana": store.KindService}, "dana is a service", "with their own key"},
		{"a principal kinds: does not name", map[string]store.PrincipalKind{"alice": store.KindPerson},
			"dana is of no kind on this server", "under kinds: in ariesd's config"},
		{"a person", map[string]store.PrincipalKind{"dana": store.KindPerson}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newServerConfig(t, Config{Kinds: tc.kinds}, nil)
			c := connectT(t, s, store.Actor{Principal: "dana", Session: proto.CLISession, Machine: "m"})
			agentC := connectT(t, s, store.Actor{Principal: "dana", Session: "agent-d", Machine: "m"})
			other := connectT(t, s, store.Actor{Principal: "alice", Session: "s-a", Machine: "m"})
			is := mustAsk[proto.WriteResult](c, proto.OpCreate, proto.CreateArgs{Title: "base"})
			theirs, mine := "alice's title", "dana's title"
			mustAsk[proto.WriteResult](other, proto.OpUpdate, proto.UpdateArgs{ID: is.ID, Rev: is.Rev, Title: &theirs})
			parked := mustAsk[proto.UpdateResult](c, proto.OpUpdate,
				proto.UpdateArgs{ID: is.ID, Rev: is.Rev, Title: &mine, Park: true, Idem: "cli-park-1"})
			if len(parked.Parked) != 1 {
				t.Fatalf("replayed update = %+v, want the title parked", parked)
			}
			cid := parked.Parked[0].Conflict

			// Each fix names a command that runs: resolve takes a choice.
			command := fmt.Sprintf("`aries resolve %d --mine|--theirs|--text TEXT|--accept`", cid)

			// An agent's session is refused whatever the principal's kind:
			// a person, whose session may only have leaked, is told to run
			// it themselves; any other kind, to ask a person.
			sessionFix := proto.FixResolve
			if tc.msg == "" {
				sessionFix = proto.FixResolveYourself
			}
			if _, perr := ask[proto.WriteResult](agentC, proto.OpResolve, proto.ResolveArgs{ID: cid, Choice: proto.ChoiceMine}); perr == nil ||
				perr.Code != proto.CodeForbidden || !strings.HasPrefix(perr.Fix, sessionFix) || !strings.Contains(perr.Fix, command) ||
				!strings.Contains(perr.Fix, "propose") {
				t.Errorf("resolve from an agent's session = %+v, want forbidden: %q, naming %s and propose", perr, sessionFix, command)
			}
			_, perr := ask[proto.WriteResult](c, proto.OpResolve, proto.ResolveArgs{ID: cid, Choice: proto.ChoiceMine})
			if tc.msg == "" {
				if perr != nil {
					t.Errorf("resolve by a person from the session cli = %v", perr)
				}
				return
			}
			if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Message, tc.msg) ||
				!strings.HasPrefix(perr.Fix, proto.FixResolve) || !strings.Contains(perr.Fix, tc.fix) ||
				!strings.Contains(perr.Fix, command) || !strings.Contains(perr.Fix, "propose") {
				t.Errorf("resolve from the session cli = %+v, want forbidden: %q, fix %q naming %s and propose", perr, tc.msg, tc.fix, command)
			}
			if open := mustAsk[proto.ConflictsResult](c, proto.OpConflicts, proto.ConflictsArgs{Issue: is.ID}); len(open.Conflicts) != 1 {
				t.Errorf("after the refusals the open conflicts are %+v, want the one", open)
			}
		})
	}
}

// historyKinds is each event of issue id's history as its principal, the
// session it sent and the kind the server gave it.
func historyKinds(t *testing.T, c *conn, id string) []string {
	t.Helper()
	var out []string
	for _, e := range mustAsk[proto.HistoryResult](c, proto.OpHistory, proto.PageArgs{ID: id}).Events {
		out = append(out, e.Principal+" "+e.Session+" "+e.Kind)
	}
	return out
}

// Each event of an issue's history carries its principal's kind as the
// server keeps it now, whatever session the principal sent (ar-jlhwoavq):
// an agent that sent the session cli is an agent. On a server of many
// projects the kind is the control store's; on a server of one project,
// that of kinds:, and none for a principal it does not name or where
// kinds: is not set, which a reader takes from the session.
func TestHistoryCarriesKind(t *testing.T) {
	t.Parallel()
	t.Run("many projects", func(t *testing.T) {
		t.Parallel()
		m := newMulti(t, Limits{}, nil)
		p := m.project(t, projA, "alice=admin")
		if _, err := m.ctl.AddNewPrincipal(t.Context(), dana, store.NewPrincipal{Name: "worker", Project: p.ID, Kind: store.KindAgent, Owner: "alice"}); err != nil {
			t.Fatal(err)
		}
		person := mustDialTo(t, m.Server, store.Actor{Principal: "alice", Session: proto.CLISession, Machine: "laptop-a"}, p.ID)
		worker := mustDialTo(t, m.Server, store.Actor{Principal: "worker", Session: proto.CLISession, Machine: "laptop-a"}, p.ID)
		is := mustAsk[proto.WriteResult](person, proto.OpCreate, proto.CreateArgs{Title: "kinds"})
		mustAsk[proto.CommentResult](worker, proto.OpComment, proto.CommentArgs{ID: is.ID, Body: "on it"})
		got := historyKinds(t, person, is.ID)
		want := []string{"alice cli person", "worker cli agent"}
		if !slices.Equal(got, want) {
			t.Errorf("history = %q, want %q", got, want)
		}
	})
	for _, tc := range []struct {
		name  string
		kinds map[string]store.PrincipalKind
		want  []string
	}{
		{"one project with kinds", map[string]store.PrincipalKind{"alice": store.KindPerson, "bot": store.KindAgent},
			[]string{"alice cli person", "bot cli agent", "carol cli "}},
		{"one project without kinds", nil, []string{"alice cli ", "bot cli ", "carol cli "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newServerConfig(t, Config{Kinds: tc.kinds}, nil)
			at := func(name string) *conn {
				return connectT(t, s, store.Actor{Principal: name, Session: proto.CLISession, Machine: "m"})
			}
			alice := at("alice")
			is := mustAsk[proto.WriteResult](alice, proto.OpCreate, proto.CreateArgs{Title: "kinds"})
			mustAsk[proto.CommentResult](at("bot"), proto.OpComment, proto.CommentArgs{ID: is.ID, Body: "on it"})
			mustAsk[proto.CommentResult](at("carol"), proto.OpComment, proto.CommentArgs{ID: is.ID, Body: "me too"})
			if got := historyKinds(t, alice, is.ID); !slices.Equal(got, tc.want) {
				t.Errorf("history = %q, want %q", got, tc.want)
			}
		})
	}
}

// connectT connects a to s for test t, failing it on a refusal.
func connectT(t *testing.T, s *Server, a store.Actor) *conn {
	t.Helper()
	w, c := handshakeAs(t, s, a)
	if w.Err != nil {
		t.Fatalf("%s's handshake: %v", a.Principal, w.Err)
	}
	return c
}
