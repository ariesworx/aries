package store

import (
	"errors"
	"slices"
	"strings"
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

// A lock's hold is renewed and released, by its epoch, only by its
// holder: the principal, session and machine that took it. Another
// session of the principal, or the same shared session on another
// machine, is refused, told that the hold is someone else's. A project
// admin at their own terminal (the session cli) may release any hold,
// and its holder is told; an admin's agent, or a person who is not an
// admin, may not (decided by the maintainer, 13 Dec 2026, ar-tk2ih66b).
func TestLockHoldIsTheHolders(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, newDSN(t), Options{Admins: []string{"dana"}})
	runner := Actor{Principal: "svc", Session: proto.CISession, Machine: "m_00000000000000a1"}
	otherRunner := Actor{Principal: "svc", Session: proto.CISession, Machine: "m_00000000000000b2"}
	otherSession := Actor{Principal: "svc", Session: "ci-2", Machine: "m_00000000000000a1"}
	danaCLI := Actor{Principal: "dana", Session: proto.CLISession, Machine: "laptop-d"}
	danaAgent := Actor{Principal: "dana", Session: "sess-d", Machine: "laptop-d"}
	carolCLI := Actor{Principal: "carol", Session: proto.CLISession, Machine: "laptop-c"}

	h := mustAcquire(t, s, runner, LockAcquire{Name: "deploy", Lease: 10 * time.Minute})
	epoch := h.Held.Epoch
	for _, a := range []Actor{otherRunner, otherSession} {
		_, err := s.RenewLock(ctx, a, "deploy", epoch, 0)
		e, ok := errors.AsType[*LockEpochError](err)
		if !ok || e.Elsewhere == nil || e.Elsewhere.Holder != runner || e.Release {
			t.Errorf("RenewLock by %s/%s on %s = %v (%+v); want refused, naming the runner's hold", a.Principal, a.Session, a.Machine, err, e)
		}
		err = s.ReleaseLock(ctx, a, "deploy", epoch)
		e, ok = errors.AsType[*LockEpochError](err)
		if !ok || e.Elsewhere == nil || !e.Release {
			t.Errorf("ReleaseLock by %s/%s on %s = %v (%+v); want refused, naming the runner's hold", a.Principal, a.Session, a.Machine, err, e)
		}
	}
	for _, a := range []Actor{danaAgent, carolCLI} {
		if err := s.ReleaseLock(ctx, a, "deploy", epoch); !errors.Is(err, ErrConflict) {
			t.Errorf("ReleaseLock by %s/%s, not an admin at their terminal = %v; want conflict", a.Principal, a.Session, err)
		}
	}
	if _, err := s.RenewLock(ctx, danaCLI, "deploy", epoch, 0); !errors.Is(err, ErrConflict) {
		t.Errorf("RenewLock by an admin of another's hold = %v; want conflict: an admin releases, never renews", err)
	}
	if got, err := s.RenewLock(ctx, runner, "deploy", epoch, 0); err != nil || got.Held == nil {
		t.Errorf("RenewLock by the holder = %+v, %v; want it renewed", got, err)
	}

	mustAcquire(t, s, carolCLI, LockAcquire{Name: "deploy", Wait: true})
	if err := s.ReleaseLock(ctx, danaCLI, "deploy", epoch); err != nil {
		t.Fatalf("ReleaseLock by an admin at their terminal = %v; want the runner's hold released", err)
	}
	if l := lockOf(t, s, "deploy"); !slices.Equal(holderPrincipals(l), []string{"carol"}) {
		t.Errorf("holders after the admin's release = %v; want the waiter, carol", holderPrincipals(l))
	}
	lost := inboxOf(t, s, runner, InboxLockLost)
	if len(lost) != 1 || !strings.Contains(lost[0].Body, "released by admin dana") {
		t.Errorf("the runner's lock.lost items = %+v; want one saying admin dana released it", lost)
	}
	evs, err := s.events(ctx, `WHERE target = $1 AND op = $2 ORDER BY seq`, LockTarget("deploy"), OpLockRelease)
	if err != nil || len(evs) != 1 || evs[0].Actor.Principal != "dana" || !strings.Contains(string(evs[0].Before), `"m_00000000000000a1"`) ||
		!strings.Contains(string(evs[0].After), `"admin"`) {
		t.Errorf("lock.release events = %+v, %v; want one by dana naming the runner's hold, with reason admin", evs, err)
	}

	mine := mustAcquire(t, s, runner, LockAcquire{Name: "build", Lease: 10 * time.Minute})
	if err := s.ReleaseLock(ctx, runner, "build", mine.Held.Epoch); err != nil {
		t.Errorf("ReleaseLock by the holder = %v; want released", err)
	}
	if got := inboxOf(t, s, runner, InboxLockLost); len(got) != 1 {
		t.Errorf("the runner's lock.lost items after its own release = %d; want still 1", len(got))
	}
}

// An admin's release is a person's act, at their own terminal: an admin
// principal that is an agent or a service is refused it even in the
// session cli. It ends only the hold it names, so a lock of several
// holders keeps the others. A hold that lapsed is no longer there to
// release: the write that finds it lapsed ends it as the reaper would,
// with lock.expire, and the admin is told nothing is left.
func TestAdminLockRelease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	clk := &clock{t: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)}
	s := openStore(t, newDSN(t), Options{Now: clk.now, Admins: []string{"dana"}})
	runner := Actor{Principal: "svc", Session: proto.CISession, Machine: "m_00000000000000a1"}
	danaCLI := Actor{Principal: "dana", Session: proto.CLISession, Machine: "laptop-d"}

	h := mustAcquire(t, s, runner, LockAcquire{Name: "api", Capacity: 2, Lease: 10 * time.Minute})
	other := mustAcquire(t, s, carol, LockAcquire{Name: "api", Capacity: 2, Lease: 10 * time.Minute})
	for _, k := range []PrincipalKind{KindAgent, KindService} {
		a := danaCLI
		a.Kind = k
		if err := s.ReleaseLock(ctx, a, "api", h.Held.Epoch); !errors.Is(err, ErrConflict) {
			t.Errorf("ReleaseLock by admin dana of kind %s in the session cli = %v; want conflict", k, err)
		}
	}
	person := danaCLI
	person.Kind = KindPerson
	if err := s.ReleaseLock(ctx, person, "api", h.Held.Epoch); err != nil {
		t.Fatalf("ReleaseLock by admin dana, a person = %v; want the runner's hold released", err)
	}
	l := lockOf(t, s, "api")
	if len(l.Holders) != 1 || l.Holders[0].Holder != carol || l.Holders[0].Epoch != other.Held.Epoch {
		t.Errorf("holders of api after the admin's release = %+v; want carol's alone, at epoch %d", l.Holders, other.Held.Epoch)
	}

	lapsed := mustAcquire(t, s, runner, LockAcquire{Name: "deploy", Lease: time.Minute})
	clk.add(2 * time.Minute)
	err := s.ReleaseLock(ctx, danaCLI, "deploy", lapsed.Held.Epoch)
	if e, ok := errors.AsType[*LockEpochError](err); !ok || !e.Admin || e.Elsewhere != nil {
		t.Errorf("ReleaseLock by an admin of a lapsed hold = %v (%+v); want refused, as an admin's, with no live hold", err, e)
	}
	if got, want := lockOps(t, s, "deploy"), []Op{OpLockAcquire, OpLockExpire}; !slices.Equal(got, want) {
		t.Errorf("deploy's events = %v; want %v, and no lock.release", got, want)
	}
}
