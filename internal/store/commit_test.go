package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// A write whose context ends while its COMMIT is in flight does not know
// whether Postgres applied it: pgx gives up on the connection without
// telling Postgres, which finishes the commit. The store must say so,
// with ErrCommitUnknown, rather than return an error a caller would take
// for a refusal (aries-eyomn7gz: the soak saw an update its client was
// told failed, in the event log).
func TestCommitCutOffIsUnknown(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	// A deferred constraint trigger runs at COMMIT, so it holds the
	// commit open long enough for the context to end inside it. When pgx
	// lets go it also sends a cancel request, which a commit that is
	// quick (as in the soak) has already outrun; the trigger ignores the
	// cancel to stand for that commit, so that this one applies too.
	for _, q := range []string{
		`CREATE FUNCTION slow_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		 BEGIN
		   BEGIN PERFORM pg_sleep(1); EXCEPTION WHEN query_canceled THEN NULL; END;
		   RETURN NULL;
		 END $$`,
		`CREATE CONSTRAINT TRIGGER slow_commit AFTER INSERT ON issues
		 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
		 WHEN (NEW.title = 'cut off') EXECUTE FUNCTION slow_commit()`,
	} {
		if _, err := s.w.ExecContext(ctx, q); err != nil {
			t.Fatalf("plant the slow commit: %v", err)
		}
	}

	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.beforeCommit = func(context.Context) error {
		// Ends the context once COMMIT has been sent, not before it:
		// database/sql refuses to commit a transaction whose context
		// has already ended, which would be a plain refusal.
		time.AfterFunc(200*time.Millisecond, cancel)
		return nil
	}
	_, err := s.CreateIssue(wctx, alice, NewIssue{Title: "cut off"})
	s.beforeCommit = nil
	if !errors.Is(err, ErrCommitUnknown) {
		t.Fatalf("CreateIssue with its context ended during COMMIT = %v, want ErrCommitUnknown", err)
	}
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrBusy) {
		t.Errorf("CreateIssue's error %v also reads as a refusal", err)
	}

	// Why it is unknown: Postgres finished the commit after pgx let go.
	var n int
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := s.w.QueryRowContext(ctx, `SELECT count(*) FROM issues WHERE title = 'cut off'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n != 1 {
		t.Errorf("issues titled %q after the cut-off commit = %d, want 1: the commit applied though its caller was told it failed", "cut off", n)
	}

	// The store still writes: the connection pgx gave up on is not reused.
	if _, err := s.CreateIssue(ctx, alice, NewIssue{Title: "after"}); err != nil {
		t.Errorf("CreateIssue after a cut-off commit = %v", err)
	}
}

// A write whose COMMIT is cut off but applies all the same is told to
// the Observer as any committed write is: the daemon's instruments are
// fed from it and the soak holds them to the event log, which has the
// write (ar-eeef75qt: the soak saw aries.claims one take short of the
// log). Each case cuts off a write that makes the event op names.
func TestCommitCutOffIsObserved(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		op       Op
		write    func(ctx context.Context, s *Store, id IssueID) error
		claims   []string
		outcomes []string
	}{
		{name: "a take", op: OpClaimTake, claims: []string{"take"},
			write: func(ctx context.Context, s *Store, id IssueID) error {
				_, _, err := s.StartIssue(ctx, alice, id, 0, false)
				return err
			}},
		{name: "a close", op: OpIssueClose, outcomes: []string{"closed task other"},
			write: func(ctx context.Context, s *Store, id IssueID) error {
				_, err := s.CloseIssue(ctx, alice, id, 0, "done")
				return err
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			obs := &seen{}
			s := openStore(t, newDSNFrom(t, projectTemplate), Options{Observer: obs})
			ctx := t.Context()
			is := mustCreate(t, s, NewIssue{Title: "cut off", Type: TypeTask})
			plantSlowCommit(t, s, string(tc.op))
			obs.take()
			obs.takeOutcomes()

			wctx, cancel := context.WithCancel(ctx)
			defer cancel()
			s.beforeCommit = func(context.Context) error {
				time.AfterFunc(200*time.Millisecond, cancel)
				return nil
			}
			err := tc.write(wctx, s, is.ID)
			s.beforeCommit = nil
			if !errors.Is(err, ErrCommitUnknown) {
				t.Fatalf("write with its context ended during COMMIT = %v, want ErrCommitUnknown", err)
			}
			if n := waitEvents(t, s, tc.op, 1); n != 1 {
				t.Fatalf("%s events after the cut-off commit = %d, want 1: the case needs the commit to apply", tc.op, n)
			}
			wrote, _, claims := obs.take()
			if wrote != 1 || !slices.Equal(claims, tc.claims) {
				t.Errorf("observed %d writes, claims %v; want 1 and %v, as the event log has them", wrote, claims, tc.claims)
			}
			if got := obs.takeOutcomes(); !slices.Equal(got, tc.outcomes) {
				t.Errorf("observed outcomes %v, want %v, as the event log has them", got, tc.outcomes)
			}
		})
	}
}

// A cut-off write is resolved by asking Postgres for its transaction's
// status, and each outcome is told so: one that committed as any
// committed write, one that aborted not at all, and one still in
// progress when the bound ends as unresolved, and nothing else.
func TestCommitCutOffResolved(t *testing.T) {
	t.Parallel()
	// Each pg_sleep is in a block of its own, so that the cancel pgx
	// sends as it lets go ends one sleep and not the commit.
	const nap = `BEGIN PERFORM pg_sleep(1); EXCEPTION WHEN query_canceled THEN NULL; END;`
	cases := []struct {
		name       string
		trigger    string        // the trigger's body, run at COMMIT
		bound      time.Duration // resolveBound; 0 for commitResolveBound
		events     int           // claim.take events in the log in the end
		claims     []string
		unresolved int
		logged     int // calls of Logged
	}{
		{name: "committed", trigger: nap, events: 1, claims: []string{"take"}, logged: 1},
		// It fails only well after pgx has let go, so that its error
		// reaches no client and the commit is unknown, not refused.
		{name: "aborted", trigger: nap + nap + `RAISE EXCEPTION 'abort at commit';`, events: 0},
		// Some 2 seconds of commit, against a bound of half a second.
		{name: "in progress at the bound", trigger: nap + nap + nap, bound: 500 * time.Millisecond, events: 1, unresolved: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			obs := &seen{}
			s := openStore(t, newDSNFrom(t, projectTemplate), Options{Observer: obs})
			s.resolveBound = tc.bound
			ctx := t.Context()
			is := mustCreate(t, s, NewIssue{Title: "cut off", Type: TypeTask})
			plantCommitTrigger(t, s, string(OpClaimTake), tc.trigger)
			obs.take()
			obs.takeLoggedCalls()

			wctx, cancel := context.WithCancel(ctx)
			defer cancel()
			s.beforeCommit = func(context.Context) error {
				time.AfterFunc(200*time.Millisecond, cancel)
				return nil
			}
			_, _, err := s.StartIssue(wctx, alice, is.ID, 0, false)
			s.beforeCommit = nil
			if !errors.Is(err, ErrCommitUnknown) {
				t.Fatalf("StartIssue with its context ended during COMMIT = %v, want ErrCommitUnknown", err)
			}
			// What the observer was told when the write returned.
			wrote, _, claims := obs.take()
			unresolved := obs.takeUnresolved()
			wantWrote := len(tc.claims)
			if wrote != wantWrote || !slices.Equal(claims, tc.claims) || unresolved != tc.unresolved {
				t.Errorf("observed %d writes, claims %v, %d unresolved; want %d, %v, %d",
					wrote, claims, unresolved, wantWrote, tc.claims, tc.unresolved)
			}
			// Its events are told once when the commit applied, and never
			// when it aborted or is unresolved.
			if calls, logged := obs.takeLoggedCalls(); calls != tc.logged ||
				(tc.logged > 0 && !slices.ContainsFunc(logged, func(l string) bool { return strings.Contains(l, " "+string(OpClaimTake)+" ") })) {
				t.Errorf("Logged called %d times with %q, want %d, with the claim.take", calls, logged, tc.logged)
			}
			// The log, once the commit is done.
			if n := waitEvents(t, s, OpClaimTake, max(tc.events, 1)); n != tc.events {
				t.Errorf("claim.take events = %d, want %d", n, tc.events)
			}
		})
	}
}

// plantSlowCommit holds open the COMMIT of a transaction that records
// an event of op, for a second, ignoring a cancel, as
// TestCommitCutOffIsUnknown's trigger does.
func plantSlowCommit(t *testing.T, s *Store, op string) {
	t.Helper()
	plantCommitTrigger(t, s, op, `BEGIN PERFORM pg_sleep(1); EXCEPTION WHEN query_canceled THEN NULL; END;`)
}

// plantCommitTrigger runs body, PL/pgSQL statements, at the COMMIT of a
// transaction that records an event of op.
func plantCommitTrigger(t *testing.T, s *Store, op, body string) {
	t.Helper()
	for _, q := range []string{
		`CREATE FUNCTION slow_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		 BEGIN ` + body + `
		   RETURN NULL;
		 END $$`,
		`CREATE CONSTRAINT TRIGGER slow_commit AFTER INSERT ON events
		 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
		 WHEN (NEW.op = '` + op + `') EXECUTE FUNCTION slow_commit()`,
	} {
		if _, err := s.w.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("plant the slow commit: %v", err)
		}
	}
}

// waitEvents waits up to 5 seconds for the log to hold want events of
// op, and returns how many it holds.
func waitEvents(t *testing.T, s *Store, op Op, want int) int {
	t.Helper()
	var n int
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := s.w.QueryRowContext(t.Context(), `SELECT count(*) FROM events WHERE op = $1`, string(op)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= want || time.Now().After(deadline) {
			return n
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A commit Postgres refused with an error of its own is known to have
// failed, and is not ErrCommitUnknown.
func TestCommitRefusedByPostgresIsKnown(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	for _, q := range []string{
		`CREATE FUNCTION refuse_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		 BEGIN RAISE EXCEPTION 'refused at commit' USING ERRCODE = 'check_violation'; END $$`,
		`CREATE CONSTRAINT TRIGGER refuse_commit AFTER INSERT ON issues
		 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
		 WHEN (NEW.title = 'refused') EXECUTE FUNCTION refuse_commit()`,
	} {
		if _, err := s.w.ExecContext(ctx, q); err != nil {
			t.Fatalf("plant the refusing commit: %v", err)
		}
	}
	_, err := s.CreateIssue(ctx, alice, NewIssue{Title: "refused"})
	if err == nil {
		t.Fatal("CreateIssue whose commit Postgres refused = nil")
	}
	if errors.Is(err, ErrCommitUnknown) {
		t.Errorf("CreateIssue whose commit Postgres refused = %v, want an error that is not ErrCommitUnknown", err)
	}
}
