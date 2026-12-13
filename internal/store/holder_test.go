package store

import (
	"errors"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// A holder is its principal, session and machine. The sessions cli (a
// person's terminals) and ci (CI jobs with no harness) are shared by a
// principal's machines, so the machine is what tells two holders apart:
// two CI jobs of one service on different runners do not share a lock's
// hold, and a person's terminal on a second machine does not take the
// first's claim without being told (decided by the maintainer, 12 Dec
// 2026, answering the review of exit criterion I4).
func TestHolderIncludesTheMachine(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	runnerA := Actor{Principal: "svc", Session: proto.CISession, Machine: "m_00000000000000a1"}
	runnerB := Actor{Principal: "svc", Session: proto.CISession, Machine: "m_00000000000000b2"}

	held, err := s.AcquireLock(ctx, runnerA, LockAcquire{Name: "deploy", Capacity: 1, Lease: time.Hour})
	if err != nil || held.Held == nil {
		t.Fatalf("runner A's acquire = %+v, %v; want the hold", held, err)
	}
	other, err := s.AcquireLock(ctx, runnerB, LockAcquire{Name: "deploy", Capacity: 1, Lease: time.Hour, Wait: true})
	if err != nil || other.Held != nil || other.Position != 1 {
		t.Errorf("runner B's acquire = %+v, %v; want a place in the queue, not A's hold", other, err)
	}

	laptop := Actor{Principal: "alice", Session: proto.CLISession, Machine: "m_0000000000000c01"}
	desktop := Actor{Principal: "alice", Session: proto.CLISession, Machine: "m_0000000000000d02"}
	is := mustCreate(t, s, NewIssue{Title: "held on the laptop"})
	if _, _, err := s.StartIssue(ctx, laptop, is.ID, time.Hour, false); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.StartIssue(ctx, desktop, is.ID, time.Hour, false)
	if held, ok := errors.AsType[*HeldError](err); !ok {
		t.Errorf("start on the desktop of the laptop's claim = %v (%+v); want it refused as held", err, held)
	}
}

// Renewal is per holder, machine included: a person's terminal on a
// second machine, in the shared session cli, does not keep alive the
// claim their first machine holds, so that claim lapses once the first
// machine is gone. Renewals that bring paths, which take the writer,
// and those that do not, which answer from a read, both hold to it.
func TestRenewIsPerMachine(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	ctx := t.Context()
	laptop := Actor{Principal: "alice", Session: proto.CLISession, Machine: "m_0000000000000c01"}
	desktop := Actor{Principal: "alice", Session: proto.CLISession, Machine: "m_0000000000000d02"}
	is := mustCreate(t, s, NewIssue{Title: "held on the laptop"})
	if _, _, err := s.StartIssue(ctx, laptop, is.ID, DefaultLease, false); err != nil {
		t.Fatal(err)
	}
	start := clk.now()

	clk.add(DefaultLease * 3 / 4)
	if got, err := s.RenewClaims(ctx, desktop, DefaultLease, false, nil); err != nil || len(got) != 0 {
		t.Errorf("renew on the desktop = %+v, %v; want none of the laptop's claims", got, err)
	}
	paths := map[IssueID][]string{is.ID: {"README.md"}}
	if got, err := s.RenewClaims(ctx, desktop, DefaultLease, false, paths); err != nil || len(got) != 0 {
		t.Errorf("renew with paths on the desktop = %+v, %v; want none of the laptop's claims", got, err)
	}
	if c, err := s.ClaimOf(ctx, is.ID); err != nil || !c.ExpiresAt.Equal(start.Add(DefaultLease)) {
		t.Errorf("laptop's claim after the desktop's renewals = %+v, %v; want it to expire at %s", c, err, start.Add(DefaultLease))
	}

	clk.add(DefaultLease / 2)
	if _, _, err := s.StartIssue(ctx, desktop, is.ID, DefaultLease, false); err != nil {
		t.Errorf("start on the desktop after the laptop's lease lapsed = %v; want it taken", err)
	}
}
