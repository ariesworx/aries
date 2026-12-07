package store

import (
	"reflect"
	"testing"
	"time"
)

// TestLastLapse holds LastLapse, and show's Lapse with it, to how an
// issue's last claim ended: a lease that ran out with no handoff since is
// told, with the holder, the time it ran out and the commit paths; a
// handoff, a release, a finish or a takeover of a live claim tells
// nothing.
func TestLastLapse(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	lapsedAt := start.Add(DefaultLease)
	past := DefaultLease + time.Second
	alice2 := Actor{Principal: "alice", Session: "sess-a2", Machine: "desktop"}

	type step func(t *testing.T, s *Store, clk *clock, id IssueID)
	startBy := func(a Actor, take bool) step {
		return func(t *testing.T, s *Store, _ *clock, id IssueID) {
			t.Helper()
			if _, _, err := s.StartIssue(t.Context(), a, id, 0, take); err != nil {
				t.Fatal(err)
			}
		}
	}
	wait := func(d time.Duration) step {
		return func(_ *testing.T, _ *Store, clk *clock, _ IssueID) { clk.add(d) }
	}
	reap := func(t *testing.T, s *Store, _ *clock, _ IssueID) {
		t.Helper()
		if _, err := s.ReapClaims(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	paths := func(a Actor, ps ...string) step {
		return func(t *testing.T, s *Store, _ *clock, id IssueID) {
			t.Helper()
			if _, err := s.RenewClaims(t.Context(), a, DefaultLease, false, map[IssueID][]string{id: ps}); err != nil {
				t.Fatal(err)
			}
		}
	}
	handoff := func(a Actor, release bool) step {
		return func(t *testing.T, s *Store, _ *clock, id IssueID) {
			t.Helper()
			if _, err := s.HandoffIssue(t.Context(), a, id, 0, HandoffNote{Note: "where it stands"}, release, "", nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	finish := func(t *testing.T, s *Store, _ *clock, id IssueID) {
		t.Helper()
		if _, _, err := s.FinishIssue(t.Context(), alice, id, 0, Finish{}); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name  string
		steps []step
		want  *Lapse
	}{
		{name: "never claimed"},
		{name: "held", steps: []step{startBy(alice, false)}},
		{
			name:  "reaped",
			steps: []step{startBy(alice, false), wait(past), reap},
			want:  &Lapse{Holder: alice, Epoch: 1, At: lapsedAt},
		},
		{
			// The paths, most recently recorded first, at most
			// MaxLapsePaths of them, and a count of the rest.
			name: "reaped with paths",
			steps: []step{startBy(alice, false), paths(alice, "z.go"), wait(time.Minute),
				paths(alice, "a.go", "b.go", "c.go", "d.go"), wait(past), reap},
			want: &Lapse{Holder: alice, Epoch: 1, At: lapsedAt, Paths: []string{"a.go", "b.go", "c.go"}, PathsMore: 2},
		},
		{
			// The next starter is told, and so is a show while it works.
			name:  "reaped, then started",
			steps: []step{startBy(alice, false), wait(past), reap, startBy(bob, false)},
			want:  &Lapse{Holder: alice, Epoch: 1, At: lapsedAt},
		},
		{
			// The reaper had not run: the take records the claim it
			// replaced, which had lapsed.
			name:  "taken after the lease ran out",
			steps: []step{startBy(alice, false), wait(past), startBy(bob, false)},
			want:  &Lapse{Holder: alice, Epoch: 1, At: lapsedAt},
		},
		{
			name:  "lapsed twice",
			steps: []step{startBy(alice, false), wait(past), reap, startBy(bob, false), wait(past), reap},
			want:  &Lapse{Holder: bob, Epoch: 2, At: lapsedAt.Add(past)},
		},
		{
			name:  "a later claim handed off",
			steps: []step{startBy(alice, false), wait(past), reap, startBy(bob, false), handoff(bob, false)},
		},
		{
			name:  "a later claim released",
			steps: []step{startBy(alice, false), wait(past), reap, startBy(bob, false), handoff(bob, true)},
		},
		{
			name:  "handed off, then lapsed",
			steps: []step{startBy(alice, false), handoff(alice, false), wait(past), reap},
		},
		{
			// A handoff delivered after the lease ran out still says
			// where the work stands.
			name:  "handed off late",
			steps: []step{startBy(alice, false), wait(past), reap, handoff(alice, false)},
		},
		{
			name:  "released",
			steps: []step{startBy(alice, false), handoff(alice, true)},
		},
		{
			name:  "finished",
			steps: []step{startBy(alice, false), finish},
		},
		{
			// A takeover of a live claim is a person's choice, not a lapse.
			name:  "taken over",
			steps: []step{startBy(alice, false), startBy(alice2, true)},
		},
		{
			// The clock does not move between these steps: bob's handoff
			// and alice's take are dated alike, and the handoff came
			// first, so it says nothing of alice's work.
			name:  "an earlier claim's handoff at the same time",
			steps: []step{startBy(bob, false), handoff(bob, true), startBy(alice, false), wait(past), reap},
			want:  &Lapse{Holder: alice, Epoch: 2, At: lapsedAt},
		},
		{
			// A session taking its own lapsed claim again knows its work.
			name:  "taken again by its own session",
			steps: []step{startBy(alice, false), wait(past), startBy(alice, false)},
		},
		{
			name:  "started again by its own session after the reaper",
			steps: []step{startBy(alice, false), wait(past), reap, startBy(alice, false)},
		},
		{
			// Another session of the same principal is told.
			name:  "taken by another session of its principal",
			steps: []step{startBy(alice, false), wait(past), reap, startBy(alice2, false)},
			want:  &Lapse{Holder: alice, Epoch: 1, At: lapsedAt},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, clk := clockStoreAt(t, start)
			id := mustCreate(t, s, NewIssue{Title: "work"}).ID
			for _, st := range tc.steps {
				st(t, s, clk, id)
			}
			got, err := s.LastLapse(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("LastLapse = %+v, want %+v", got, tc.want)
			}
			v, err := s.ShowIssue(t.Context(), bob, id, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(v.Lapse, tc.want) {
				t.Errorf("show's Lapse = %+v, want %+v", v.Lapse, tc.want)
			}
		})
	}
}

// TestLastLapseClosed: show tells no lapse on a closed issue, whose claim
// the reaper ended before it was closed.
func TestLastLapseClosed(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	ctx := t.Context()
	id := mustCreate(t, s, NewIssue{Title: "work"}).ID
	if _, _, err := s.StartIssue(ctx, alice, id, 0, false); err != nil {
		t.Fatal(err)
	}
	clk.add(DefaultLease + time.Second)
	if _, err := s.ReapClaims(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseIssue(ctx, bob, id, 0, "done elsewhere"); err != nil {
		t.Fatal(err)
	}
	v, err := s.ShowIssue(ctx, bob, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if v.Lapse != nil {
		t.Errorf("closed issue's Lapse = %+v, want none", v.Lapse)
	}
}

// TestLastLapseUnknown: an issue that does not exist has no lapse, and a
// malformed id is refused.
func TestLastLapseUnknown(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	if l, err := s.LastLapse(t.Context(), "tst-zzzzzzzz"); err != nil || l != nil {
		t.Errorf("unknown issue: %+v, %v", l, err)
	}
	if _, err := s.LastLapse(t.Context(), "NOT AN ID"); err == nil {
		t.Error("malformed id accepted")
	}
}
