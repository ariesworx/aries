package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// A start refused for blockers or a deferral names them in the message
// and the fix, and offers a person --force: a client too old to send it
// is told to upgrade first.
func TestBlockedErr(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		e        store.BlockedError
		proto    int
		msg, fix string
	}{
		{"own blockers", store.BlockedError{ID: "tst-w", Blockers: []store.IssueID{"tst-a", "tst-b"}}, proto.Proto,
			"tst-w is blocked by tst-a, tst-b, which are open",
			"start what is ready (`aries ready`); tst-w waits for tst-a, tst-b to close; a person who must start it anyway runs `aries start tst-w --force` at their own terminal"},
		{"an ancestor's blocker", store.BlockedError{ID: "tst-w", Blockers: []store.IssueID{"tst-a"}, Via: "tst-e"}, proto.Proto,
			"tst-w is blocked through its ancestor tst-e by tst-a, which is open",
			"start what is ready (`aries ready`); tst-w waits for its ancestor tst-e's blockers, tst-a, to close; a person who must start it anyway runs `aries start tst-w --force` at their own terminal"},
		{"more blockers than named", store.BlockedError{ID: "tst-w", Blockers: []store.IssueID{"tst-a"}, More: 3}, proto.Proto,
			"tst-w is blocked by tst-a and 3 more, which are open",
			"start what is ready (`aries ready`); tst-w waits for tst-a and 3 more to close; a person who must start it anyway runs `aries start tst-w --force` at their own terminal"},
		{"deferred until a date", store.BlockedError{ID: "tst-w", Deferred: true, Until: until}, proto.Proto,
			"tst-w is deferred until 2026-12-24T09:00:00Z",
			"start what is ready (`aries ready`); tst-w is deferred; a person who must start it anyway runs `aries start tst-w --force` at their own terminal"},
		{"an ancestor deferred", store.BlockedError{ID: "tst-w", Deferred: true, DeferredVia: "tst-e"}, proto.Proto,
			"tst-w is deferred through its ancestor tst-e",
			"start what is ready (`aries ready`); tst-e is deferred; a person who must start it anyway runs `aries start tst-w --force` at their own terminal"},
		{"blocked and deferred", store.BlockedError{ID: "tst-w", Blockers: []store.IssueID{"tst-a"}, Deferred: true}, proto.Proto,
			"tst-w is blocked by tst-a, which is open, and is deferred",
			"start what is ready (`aries ready`); tst-w waits for tst-a to close, and tst-w is deferred; a person who must start it anyway runs `aries start tst-w --force` at their own terminal"},
		{"a client that cannot send force", store.BlockedError{ID: "tst-w", Blockers: []store.IssueID{"tst-a"}}, forceProto - 1,
			"tst-w is blocked by tst-a, which is open",
			"start what is ready (`aries ready`); tst-w waits for tst-a to close; a person who must start it anyway upgrades aries (`aries upgrade`) and runs `aries start tst-w --force` at their own terminal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := blockedErr(&tc.e, tc.proto)
			if got.Code != proto.CodeInvalid || got.Message != tc.msg || got.Fix != tc.fix {
				t.Errorf("blockedErr(%+v, %d) = %+v\nwant invalid, %q\nfix %q", tc.e, tc.proto, got, tc.msg, tc.fix)
			}
		})
	}
}

// A request's context carries its client's protocol; one that does not
// is this build's, as Server.Dispatch's callers are.
func TestClientProto(t *testing.T) {
	t.Parallel()
	if got := clientProto(context.Background()); got != proto.Proto {
		t.Errorf("clientProto without one = %d, want %d", got, proto.Proto)
	}
	if got := clientProto(withClientProto(context.Background(), 12)); got != 12 {
		t.Errorf("clientProto(12) = %d", got)
	}
}

// start by id refuses an issue an open blocker holds back, naming it;
// with force a person at their own terminal starts it; an agent's
// session, or an agent principal, is refused force, and an issue in
// progress is left alone.
func TestStartBlocked(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	blocker := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "blocker"})
	work := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "work"})
	mustCall[proto.Empty](t, s, alice, proto.OpDepAdd, proto.DepArgs{From: work.ID, To: blocker.ID})

	_, perr := call[proto.StartResult](t, s, bob, proto.OpStart, proto.StartArgs{ID: work.ID})
	if perr == nil || perr.Code != proto.CodeInvalid || perr.Message != work.ID+" is blocked by "+blocker.ID+", which is open" ||
		!strings.Contains(perr.Fix, "`aries start "+work.ID+" --force`") {
		t.Fatalf("start of a blocked issue = %+v, want invalid naming %s", perr, blocker.ID)
	}
	agent := carolCLI
	agent.Kind = store.KindAgent
	for _, a := range []store.Actor{bob, agent} {
		_, perr := call[proto.StartResult](t, s, a, proto.OpStart, proto.StartArgs{ID: work.ID, Force: true})
		if perr == nil || perr.Code != proto.CodeForbidden || !strings.HasPrefix(perr.Fix, proto.FixForce) {
			t.Errorf("forced start by %+v = %+v, want forbidden", a, perr)
		}
	}
	got := mustCall[proto.StartResult](t, s, bobCLI, proto.OpStart, proto.StartArgs{ID: work.ID, Force: true})
	if got.Issue.Status != "in_progress" || got.Issue.Assignee != "bob" {
		t.Errorf("forced start by a person = %+v, want it in progress with bob", got.Issue)
	}
	// The forced issue is in progress: its session renews it without force.
	mustCall[proto.StartResult](t, s, bobCLI, proto.OpStart, proto.StartArgs{ID: work.ID})
}

// A refused force names force, not a blocked issue, since it is refused
// whatever holds the issue; and it names the session it came from, which
// may be a CI job's as well as an agent's.
func TestForceErr(t *testing.T) {
	t.Parallel()
	const fix = "ask a person to start it anyway with `aries start tst-w --force` at their own terminal, outside an agent session; `aries ready` lists the work nothing holds"
	for _, tc := range []struct {
		name string
		e    store.ForceError
		msg  string
	}{
		{"an agent's session", store.ForceError{ID: "tst-w", Actor: "bob", Session: "s-1"},
			`start --force is made from a person's own terminal (the session cli), and this request came from the session "s-1"`},
		{"a CI job's session", store.ForceError{ID: "tst-w", Actor: "bob", Kind: store.KindPerson, Session: proto.CISession},
			`start --force is made from a person's own terminal (the session cli), and this request came from the session "` + proto.CISession + `"`},
		{"an agent principal", store.ForceError{ID: "tst-w", Actor: "bot", Kind: store.KindAgent, Session: proto.CLISession},
			"start --force is a person's; bot is an agent"},
		{"a service principal", store.ForceError{ID: "tst-w", Actor: "ci-main", Kind: store.KindService, Session: proto.CLISession},
			"start --force is a person's; ci-main is a service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := forceErr(&tc.e)
			if got.Code != proto.CodeForbidden || got.Message != tc.msg || got.Fix != fix {
				t.Errorf("forceErr(%+v) = %+v\nwant forbidden, %q\nfix %q", tc.e, got, tc.msg, fix)
			}
		})
	}
}
