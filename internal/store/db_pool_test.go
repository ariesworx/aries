package store

import (
	"sync"
	"testing"
)

// A query sent to the control store's schema and to a project's on one
// connection gets the same result type in both: the control store's
// events.target is wider than a project's, so a plan Postgres cached in
// one would be refused in the other ("cached plan must not change result
// type") unless the events' queries select it as text.
func TestEventsAcrossSchemasOnOneConnection(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	db := openDB(t, dsn, DBOptions{Conns: 1})
	makeSchema(t, dsn, "web")
	c, err := db.OpenControl(t.Context(), DefaultSchema, ControlOptions{Admins: []string{"dana"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	s := openIn(t, db, "web", Options{})
	mustCreate(t, s, NewIssue{Title: "an event"})
	for range 2 {
		if _, err := c.Events(t.Context(), 0, 10); err != nil {
			t.Fatalf("Control.Events: %v", err)
		}
		if evs, err := s.Events(t.Context(), 0, 10); err != nil || len(evs) == 0 {
			t.Fatalf("Store.Events after Control.Events on one connection = %d events, %v", len(evs), err)
		}
		if _, err := s.LogPage(t.Context(), 0, 10); err != nil {
			t.Fatalf("LogPage after Control.Events on one connection: %v", err)
		}
	}
}

// A pool counts a wait only when it holds its most and every connection
// is in use, not when it makes a new one. (pgxpool counts an acquire
// that waited once it succeeds, so a wait is seen after the fact.)
func TestPoolWaits(t *testing.T) {
	t.Parallel()
	db := openDB(t, newDSN(t), DBOptions{Conns: 1})
	s := openIn(t, db, DefaultSchema, Options{})
	mustCreate(t, s, NewIssue{})
	if p := db.Pool(); p.Waits != 0 || p.Max != 1 || p.Conns != 1 || p.InUse != 0 {
		t.Fatalf("Pool() after a write on an idle pool = %+v, want no wait, one connection held and none in use", p)
	}
	// Twenty readers on a pool of one: some must wait for it.
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 10 {
				if _, err := s.List(t.Context(), Filter{}); err != nil {
					t.Errorf("list: %v", err)
					return
				}
			}
		})
	}
	wg.Wait()
	if p := db.Pool(); p.Waits < 1 || p.Conns != 1 || p.InUse != 0 {
		t.Errorf("Pool() after 20 readers shared a pool of one = %+v, want waits counted, and its one connection idle", p)
	}
}
