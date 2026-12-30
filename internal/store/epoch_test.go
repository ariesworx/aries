package store

import (
	"context"
	"slices"
	"testing"
)

// validEpoch reports whether e has the form a log's epoch takes: 32
// lowercase hex digits.
func validEpoch(e string) bool {
	if len(e) != 32 {
		return false
	}
	for i := range len(e) {
		if c := e[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func TestEpochWrittenAtCreation(t *testing.T) {
	t.Parallel()
	a := openStore(t, newDSN(t), Options{})
	b := openStore(t, newDSN(t), Options{})
	ea, err := a.LogEpoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	eb, err := b.LogEpoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !validEpoch(ea) || !validEpoch(eb) {
		t.Fatalf("epochs %q and %q are not 32 lowercase hex digits", ea, eb)
	}
	if ea == eb {
		t.Errorf("two schemas made apart have the same epoch %q", ea)
	}
	// It is read, not made, by each call.
	again, err := a.LogEpoch(t.Context())
	if err != nil || again != ea {
		t.Errorf("second read = %q, %v; want %q", again, err, ea)
	}
}

func TestLogPage(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	for range 3 {
		mustCreate(t, s, NewIssue{Title: "an event"})
	}
	all, err := s.Events(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	head := all[len(all)-1].Seq
	epoch, err := s.LogEpoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.LogPage(ctx, all[0].Seq, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Events) != 1 || p.Events[0].Seq != all[1].Seq || p.Head != head || p.Epoch != epoch {
		t.Errorf("LogPage after %d, 1 = %d events from %v, head %d, epoch %q; want seq %d, head %d, epoch %q",
			all[0].Seq, len(p.Events), p.Events, p.Head, p.Epoch, all[1].Seq, head, epoch)
	}
	// At the head, the page is empty and still says where the head is.
	if p, err := s.LogPage(ctx, head, 0); err != nil || len(p.Events) != 0 || p.Head != head {
		t.Errorf("LogPage at the head = %+v, %v; want no events and head %d", p, err, head)
	}
	// The store's clamp: 1,000 at most.
	if p, err := s.LogPage(ctx, 0, 5000); err != nil || len(p.Events) != len(all) {
		t.Errorf("LogPage of 5,000 = %d events, %v; want all %d", len(p.Events), err, len(all))
	}
}

// Migration 0013 gives a schema made before it, which has a log and no
// epoch, one when it runs.
func TestEpochMigrationOnAnExistingSchema(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	s := openStore(t, dsn, Options{})
	mustCreate(t, s, NewIssue{Title: "from before 0013"})
	for _, q := range []string{
		`DELETE FROM settings WHERE name = 'log_epoch'`,
		`DELETE FROM schema_migrations WHERE name = '0013_log_epoch'`,
	} {
		if _, err := s.w.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.LogEpoch(t.Context()); err == nil {
		t.Fatal("the epoch is still there after its row was deleted")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again := openStore(t, dsn, Options{})
	if got := again.Migrated(); got != 1 {
		t.Errorf("the reopen ran %d migrations, want 0013", got)
	}
	if e, err := again.LogEpoch(t.Context()); err != nil || !validEpoch(e) {
		t.Errorf("epoch after 0013 ran on an existing schema = %q, %v", e, err)
	}
}

// The observer is told each write's events with the log's epoch, the
// new one from NewLogEpoch's own write on.
func TestEpochObserved(t *testing.T) {
	t.Parallel()
	obs := &seen{}
	s := openStore(t, newDSN(t), Options{Observer: obs})
	ctx := t.Context()
	mustCreate(t, s, NewIssue{Title: "one"})
	old, err := s.LogEpoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := s.NewLogEpoch(ctx, Actor{Principal: OperatorPrincipal, Session: "control-new-epoch-1", Machine: "server"})
	if err != nil {
		t.Fatal(err)
	}
	mustCreate(t, s, NewIssue{Title: "two"})
	obs.mu.Lock()
	got := slices.Clone(obs.epochs)
	obs.mu.Unlock()
	// The open's own writes, if any, come first.
	if n := len(got); n < 3 || got[n-3] != old || got[n-2] != ch.Epoch || got[n-1] != ch.Epoch {
		t.Errorf("epochs observed = %q, want ..., %s, then %s twice", got, old, ch.Epoch)
	}
}

// NewLogEpoch's write forgets the kept epoch before it commits, while it
// holds the writer, so that no write after it is told the old epoch: not
// one that takes the writer before the commit is told, nor one after a
// commit whose outcome was never found.
func TestNewLogEpochForgetsTheKeptEpoch(t *testing.T) {
	t.Parallel()
	obs := &seen{}
	s := openStore(t, newDSN(t), Options{Observer: obs})
	ctx := t.Context()
	mustCreate(t, s, NewIssue{Title: "one"}) // keeps the epoch
	old, err := s.LogEpoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := s.logEpoch.Load(); p == nil || *p != old {
		t.Fatalf("kept epoch = %v after a write, want %s", p, old)
	}
	var atCommit *string
	s.beforeCommit = func(context.Context) error {
		atCommit = s.logEpoch.Load()
		return nil
	}
	ch, err := s.NewLogEpoch(ctx, Actor{Principal: OperatorPrincipal, Session: "control-new-epoch-1", Machine: "server"})
	s.beforeCommit = nil
	if err != nil {
		t.Fatal(err)
	}
	if atCommit != nil {
		t.Errorf("kept epoch at NewLogEpoch's commit = %s, want none, so the next write reads it", *atCommit)
	}
	mustCreate(t, s, NewIssue{Title: "two"})
	if p := s.logEpoch.Load(); p == nil || *p != ch.Epoch {
		t.Errorf("kept epoch after the next write = %v, want %s", p, ch.Epoch)
	}
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if i := slices.Index(obs.epochs, ch.Epoch); i < 0 || slices.Contains(obs.epochs[i:], old) {
		t.Errorf("epochs observed = %q: want %s, and never %s after it", obs.epochs, ch.Epoch, old)
	}
}

func TestNewLogEpoch(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	mustCreate(t, s, NewIssue{Title: "before the restore"})
	old, err := s.LogEpoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	op := Actor{Principal: OperatorPrincipal, Session: "control-new-epoch-1", Machine: "server"}
	got, err := s.NewLogEpoch(ctx, op)
	if err != nil {
		t.Fatal(err)
	}
	if !validEpoch(got.Epoch) || got.Epoch == old || got.Previous != old {
		t.Fatalf("NewLogEpoch = %+v, want a new epoch after %q", got, old)
	}
	if now, err := s.LogEpoch(ctx); err != nil || now != got.Epoch {
		t.Errorf("Epoch after = %q, %v; want %q", now, err, got.Epoch)
	}
	// It is history: the log's last event says what changed, with no
	// issue as its target.
	evs, err := s.Events(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	last := evs[len(evs)-1]
	if last.Op != OpLogEpoch || last.Target != LogTarget {
		t.Fatalf("last event = %+v, want %s on %s", last, OpLogEpoch, LogTarget)
	}
	if string(last.Before) != `{"epoch":"`+old+`"}` || string(last.After) != `{"epoch":"`+got.Epoch+`"}` {
		t.Errorf("states = %s, %s; want the old epoch and the new", last.Before, last.After)
	}
	// A second renewal moves it again.
	again, err := s.NewLogEpoch(ctx, op)
	if err != nil || again.Epoch == got.Epoch || again.Previous != got.Epoch {
		t.Errorf("second NewLogEpoch = %+v, %v", again, err)
	}
}
