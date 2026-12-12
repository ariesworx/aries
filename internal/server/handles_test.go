package server

import (
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// On a server of many projects a project's event log keeps each
// principal's handle from the control store (exit criterion I4), and
// what members read of it, history and digest --by, still names them.
func TestProjectLogKeepsHandles(t *testing.T) {
	t.Parallel()
	m := adminWorldTel(t, Limits{}, nil)
	a := mustDialTo(t, m.Server, alice, projA)
	w := mustAsk[proto.CreateResult](a, proto.OpCreate, proto.CreateArgs{Title: "kept by handle"})
	hist := mustAsk[proto.HistoryResult](a, proto.OpHistory, proto.PageArgs{ID: w.ID})
	if len(hist.Events) != 1 || hist.Events[0].Principal != "alice" {
		t.Errorf("history = %+v, want one event by alice", hist.Events)
	}
	d := mustAsk[proto.DigestResult](a, proto.OpDigest, proto.DigestArgs{Since: "1h", By: "alice"})
	if d.Totals.Events != 1 || len(d.Created) != 1 || d.Created[0].By != "alice" {
		t.Errorf("digest --by alice = %d events, created %+v; want her one create", d.Totals.Events, d.Created)
	}

	// What the log itself keeps, read by a store that maps nothing.
	p, err := m.ctl.Project(t.Context(), projA)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := m.db.Open(t.Context(), p.Schema, store.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	evs, err := raw.History(t.Context(), store.IssueID(w.ID))
	if err != nil {
		t.Fatal(err)
	}
	alices, ok := m.ctl.Handle("alice")
	if !ok || len(evs) != 1 || evs[0].Actor.Principal != alices {
		t.Errorf("the log keeps %+v, want alice's handle %q", evs, alices)
	}
}
