package server

import (
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
)

// byOp returns the events of op in evs.
func byOp(evs []proto.LogEvent, op store.Op) []proto.LogEvent {
	var out []proto.LogEvent
	for _, e := range evs {
		if e.Op == string(op) {
			out = append(out, e)
		}
	}
	return out
}

// whole reports whether e is an event seen whole, not a stub.
func whole(e proto.LogEvent) bool { return e.At != nil && e.Epoch != "" && e.TargetKind != "" }

// The op events serves the log after a seq, oldest first, with its epoch
// and head: every member sees an issue's events whole, and a user
// memory's and a message's only their own principal does; for anyone
// else they are stubs, their seq and op alone.
func TestRouteEvents(t *testing.T) {
	t.Parallel()
	s := newServerEvents(t, quietTel(t, telemetry.PrincipalsName, false), nil)
	present(t, s, bob)
	is := mustCall[proto.CreateResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "an issue"})
	mustCall[proto.CommentResult](t, s, alice, proto.OpComment, proto.CommentArgs{ID: is.ID, Body: "a comment"})
	mustCall[proto.WriteResult](t, s, alice, proto.OpRemember, proto.RememberArgs{Scope: "user", Key: "mine", Body: "alice's note"})
	mustCall[proto.WriteResult](t, s, alice, proto.OpRemember, proto.RememberArgs{Scope: "project", Key: "ours", Body: "a fact"})
	mustCall[proto.SendResult](t, s, alice, proto.OpSend, proto.SendArgs{To: bob.Session, Text: "hello"})

	epoch, err := s.single.store.(*store.Store).LogEpoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	asBob := mustCall[proto.EventsResult](t, s, bob, proto.OpEvents, proto.EventsArgs{})
	asAlice := mustCall[proto.EventsResult](t, s, alice, proto.OpEvents, proto.EventsArgs{})
	if len(asBob.Events) == 0 || asBob.Epoch != epoch || asBob.Head != asBob.Events[len(asBob.Events)-1].Seq {
		t.Fatalf("events = %d, epoch %q, head %d; want the log, epoch %q and its last seq", len(asBob.Events), asBob.Epoch, asBob.Head, epoch)
	}
	for i, e := range asBob.Events {
		if i > 0 && e.Seq != asBob.Events[i-1].Seq+1 {
			t.Errorf("seq %d follows %d: the page has a gap", e.Seq, asBob.Events[i-1].Seq)
		}
	}
	for _, c := range []struct {
		op           store.Op
		bobs, alices bool
	}{
		{store.OpIssueCreate, true, true},
		{store.OpCommentAdd, true, true},
		{store.OpMessageSend, false, true},
	} {
		b, a := byOp(asBob.Events, c.op), byOp(asAlice.Events, c.op)
		if len(b) != 1 || len(a) != 1 || whole(b[0]) != c.bobs || whole(a[0]) != c.alices {
			t.Errorf("%s: bob's %+v, alice's %+v; want whole for bob %v, for alice %v", c.op, b, a, c.bobs, c.alices)
		}
	}
	created := byOp(asBob.Events, store.OpIssueCreate)[0]
	if created.Issue != is.ID || created.TargetKind != "issue" || created.Principal != alice.Principal || created.Session != alice.Session || created.Epoch != epoch {
		t.Errorf("the create = %+v, want issue %s by alice in epoch %s", created, is.ID, epoch)
	}
	// Of alice's two memories bob sees the project's whole, and her own
	// only as a stub, which names no memory.
	mem := byOp(asBob.Events, store.OpMemoryCreate)
	if len(mem) != 2 || whole(mem[0]) || !whole(mem[1]) || mem[1].TargetKind != "memory" || mem[1].Issue != "" {
		t.Errorf("bob's memory events = %+v, want the user memory's a stub and the project's whole, with no target", mem)
	}
	if m := byOp(asAlice.Events, store.OpMemoryCreate); len(m) != 2 || !whole(m[0]) || !whole(m[1]) {
		t.Errorf("alice's memory events = %+v, want both whole", m)
	}
	for _, e := range asBob.Events {
		if !whole(e) && (e.At != nil || e.Epoch != "" || e.TargetKind != "" || e.Issue != "" || e.Principal != "" || e.Session != "") {
			t.Errorf("stub %+v says more than its seq and op", e)
		}
	}

	// A page after a seq, and a limit.
	first := asBob.Events[0].Seq
	one := mustCall[proto.EventsResult](t, s, bob, proto.OpEvents, proto.EventsArgs{After: first, Limit: 1})
	if len(one.Events) != 1 || one.Events[0].Seq != first+1 || one.Head != asBob.Head {
		t.Errorf("events after %d, 1 = %+v, want seq %d and head %d", first, one, first+1, asBob.Head)
	}
	if end := mustCall[proto.EventsResult](t, s, bob, proto.OpEvents, proto.EventsArgs{After: asBob.Head}); len(end.Events) != 0 || end.Events == nil || end.Head != asBob.Head {
		t.Errorf("events at the head = %+v, want an empty list and the head", end)
	}

	// The operator's new epoch, after a restore, is every member's to
	// see, and the page after it is in the new epoch.
	ch, err := s.single.store.(*store.Store).NewLogEpoch(t.Context(), store.Actor{Principal: store.OperatorPrincipal, Session: "control-new-epoch-1", Machine: "server"})
	if err != nil {
		t.Fatal(err)
	}
	renewed := mustCall[proto.EventsResult](t, s, bob, proto.OpEvents, proto.EventsArgs{After: asBob.Head})
	if renewed.Epoch != ch.Epoch || len(renewed.Events) != 1 {
		t.Fatalf("events after the renewal = %+v, want the log.epoch event in epoch %s", renewed, ch.Epoch)
	}
	if e := renewed.Events[0]; e.Op != string(store.OpLogEpoch) || !whole(e) || e.Epoch != ch.Epoch || e.TargetKind != telemetry.Other || e.Issue != "" {
		t.Errorf("log.epoch as bob reads it = %+v, want it whole, of kind other, in the new epoch", e)
	}
}

// Who an event names follows telemetry: principals:, as every export's
// does: with pseudonym and no key, nobody.
func TestRouteEventsPeople(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, mode string
		key        bool
		want       func(string) bool
	}{
		{"name", telemetry.PrincipalsName, false, func(p string) bool { return p == alice.Principal }},
		{"pseudonym", telemetry.PrincipalsPseudonym, true, telemetry.ValidStandIn},
		{"pseudonym with no key", telemetry.PrincipalsPseudonym, false, func(p string) bool { return p == "" }},
		{"omit", telemetry.PrincipalsOmit, true, func(p string) bool { return p == "" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newServerEvents(t, quietTel(t, c.mode, c.key), nil)
			mustCall[proto.CreateResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "an issue"})
			got := byOp(mustCall[proto.EventsResult](t, s, bob, proto.OpEvents, proto.EventsArgs{}).Events, store.OpIssueCreate)
			if len(got) != 1 || !c.want(got[0].Principal) {
				t.Errorf("the create = %+v, its principal not as %s says", got, c.mode)
			}
		})
	}
}
