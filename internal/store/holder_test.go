package store

import (
	"testing"
	"time"
)

// A holder is its principal and session: the machine the server knows
// it by is not part of that (exit criterion I4). A session that held a
// claim and a lock's hold and place while the server kept its machine's
// name still holds them when the server keeps a stand-in for it instead,
// as after an upgrade to record_machine: hash, a key that appears, or a
// change of record_machine.
func TestHolderIsPrincipalAndSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	byName := Actor{Principal: "alice", Session: "sess-a", Machine: "alices-macbook"}
	byStandIn := Actor{Principal: "alice", Session: "sess-a", Machine: "m_0123456789abcdef"}

	is := mustCreate(t, s, NewIssue{Title: "held across the upgrade"})
	if _, _, err := s.StartIssue(ctx, byName, is.ID, time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartIssue(ctx, byStandIn, is.ID, time.Hour, false); err != nil {
		t.Errorf("start of its own claim by the same session, known by a stand-in = %v; want it taken again", err)
	}
	renewed, err := s.RenewClaims(ctx, byStandIn, time.Hour, false, nil)
	if err != nil || len(renewed) != 1 || renewed[0].Issue != is.ID {
		t.Errorf("RenewClaims = %+v, %v; want its claim on %s", renewed, err, is.ID)
	}

	held, err := s.AcquireLock(ctx, byName, LockAcquire{Name: "train", Capacity: 1, Lease: time.Hour})
	if err != nil || held.Held == nil {
		t.Fatalf("acquire = %+v, %v; want the hold", held, err)
	}
	if _, err := s.RenewLock(ctx, byStandIn, "train", held.Held.Epoch, time.Hour); err != nil {
		t.Errorf("renew of its hold, known by a stand-in = %v", err)
	}
	// A place in a queue: bob holds pool, alice waits, and her renewal
	// finds her one place rather than making a second.
	if _, err := s.AcquireLock(ctx, bob, LockAcquire{Name: "pool", Capacity: 1, Lease: time.Hour}); err != nil {
		t.Fatal(err)
	}
	first, err := s.AcquireLock(ctx, byName, LockAcquire{Name: "pool", Capacity: 1, Lease: time.Hour, Wait: true})
	if err != nil || first.Position != 1 {
		t.Fatalf("wait = %+v, %v; want place 1", first, err)
	}
	again, err := s.AcquireLock(ctx, byStandIn, LockAcquire{Name: "pool", Capacity: 1, Lease: time.Hour, Wait: true})
	if err != nil || again.Position != 1 {
		t.Errorf("waiting again, known by a stand-in = %+v, %v; want the same place, 1", again, err)
	}
}
