package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// handOffDone records a handoff of state done on id by alice, who holds
// it; with release the claim ends and the issue is open again, as when
// its lease lapses.
func handOffDone(t *testing.T, s *Store, id IssueID, release bool) {
	t.Helper()
	if _, err := s.HandoffIssue(t.Context(), alice, id, 0, HandoffNote{Note: "https://example.com/pr/1",
		HandoffFields: HandoffFields{State: HandoffDone}}, release, "", nil); err != nil {
		t.Fatalf("handoff %s: %v", id, err)
	}
}

// readyHanded lists Ready's ids for actor, and the ids it marks handed
// off.
func readyHanded(t *testing.T, s *Store, actor Actor) (ids, handed []IssueID) {
	t.Helper()
	rs, err := s.Ready(t.Context(), actor, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		ids = append(ids, r.ID)
		if !r.HandedOff.IsZero() {
			handed = append(handed, r.ID)
		}
	}
	return ids, handed
}

// An open issue whose last handoff was done is listed after every other
// ready issue, whatever its priority, and marked with the handoff's time;
// start with no id never takes it. A later handoff of another state, or a
// reopen after it, makes it work like any other again.
func TestReadyMarksHandedOff(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	s, clk := clockStoreAt(t, start)
	ctx := t.Context()
	done := mustCreate(t, s, NewIssue{Title: "handed off done", Priority: prio(P0)})
	partial := mustCreate(t, s, NewIssue{Title: "handed off partial", Priority: prio(P1)})
	plain := mustCreate(t, s, NewIssue{Title: "never started", Priority: prio(P2)})
	reopened := mustCreate(t, s, NewIssue{Title: "handed off, closed and reopened", Priority: prio(P3)})
	for _, id := range []IssueID{done.ID, partial.ID, reopened.ID} {
		if _, _, err := s.StartIssue(ctx, alice, id, 0, false); err != nil {
			t.Fatal(err)
		}
	}
	clk.add(time.Minute)
	handOffDone(t, s, done.ID, true)
	at := clk.now()
	if _, err := s.HandoffIssue(ctx, alice, partial.ID, 0, HandoffNote{Note: "half way",
		HandoffFields: HandoffFields{State: HandoffPartial}}, true, "", nil); err != nil {
		t.Fatal(err)
	}
	handOffDone(t, s, reopened.ID, true)
	clk.add(time.Minute)
	if _, err := s.CloseIssue(ctx, alice, reopened.ID, 0, "merged"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReopenIssue(ctx, alice, reopened.ID, 0); err != nil {
		t.Fatal(err)
	}

	ids, handed := readyHanded(t, s, bob)
	if want := []IssueID{partial.ID, plain.ID, reopened.ID, done.ID}; !slices.Equal(ids, want) {
		t.Errorf("Ready = %v; want %v, the handed-off issue last", ids, want)
	}
	if !slices.Equal(handed, []IssueID{done.ID}) {
		t.Errorf("Ready marks %v handed off; want %s alone", handed, done.ID)
	}
	rs, err := s.Ready(ctx, bob, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs[len(rs)-1].HandedOff; !got.Equal(at) {
		t.Errorf("Ready's HandedOff for %s = %v; want the handoff's time, %v", done.ID, got, at)
	}

	// Start with no id takes the rest in order, then finds nothing.
	for _, want := range []IssueID{partial.ID, plain.ID, reopened.ID} {
		is, _, err := s.StartIssue(ctx, bob, "", 0, false)
		if err != nil || is.ID != want {
			t.Fatalf("StartIssue(\"\") = %s, %v; want %s", is.ID, err, want)
		}
	}
	if is, _, err := s.StartIssue(ctx, bob, "", 0, false); !errors.Is(err, ErrNothingReady) {
		t.Fatalf("StartIssue(\"\") with only a handed-off issue ready = %s, %v; want ErrNothingReady", is.ID, err)
	}
	// By id it is taken, as any open issue is.
	if is, _, err := s.StartIssue(ctx, bob, done.ID, 0, false); err != nil || is.Status != StatusInProgress {
		t.Fatalf("StartIssue(%s) = %+v, %v; want it taken", done.ID, is, err)
	}
}

// With paths held by another session, the handed-off issues still come
// after the contested ones.
func TestReadyHandedOffAfterOverlaps(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	held := mustCreate(t, s, NewIssue{Title: "held", Paths: []string{"internal/a.go"}})
	contested := mustCreate(t, s, NewIssue{Title: "contested", Priority: prio(P1), Paths: []string{"internal/a.go"}})
	done := mustCreate(t, s, NewIssue{Title: "handed off", Priority: prio(P0)})
	free := mustCreate(t, s, NewIssue{Title: "free", Priority: prio(P3)})
	if _, _, err := s.StartIssue(ctx, alice, done.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	handOffDone(t, s, done.ID, true)
	if _, _, err := s.StartIssue(ctx, bob, held.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	ids, handed := readyHanded(t, s, alice)
	if want := []IssueID{free.ID, contested.ID, done.ID}; !slices.Equal(ids, want) {
		t.Errorf("Ready = %v; want %v: free, contested, then handed off", ids, want)
	}
	if !slices.Equal(handed, []IssueID{done.ID}) {
		t.Errorf("Ready marks %v handed off; want %s alone", handed, done.ID)
	}
}

// An issue released after a done handoff, as a lapsed lease leaves it,
// still awaits landing. Once it has waited more than StaleReportAfter
// (proto's)
// with no report of the check it waits for, Dates names the check as
// stale; a report of that check on any issue clears it.
func TestStaleLandingReport(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	s, clk := clockStoreAt(t, start)
	ctx := t.Context()
	mustSetWorkflow(t, s, landedWorkflow(t))
	waiting := mustCreate(t, s, NewIssue{Title: "released after done"})
	held := mustCreate(t, s, NewIssue{Title: "held after done"})
	for _, id := range []IssueID{waiting.ID, held.ID} {
		if _, _, err := s.StartIssue(ctx, alice, id, 0, false); err != nil {
			t.Fatal(err)
		}
	}
	handOffDone(t, s, waiting.ID, true)
	clk.add(time.Minute)
	handOffDone(t, s, held.ID, false)

	d, err := s.Dates(ctx, DatesFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemIDs(d.Landing.Items); !slices.Equal(got, []IssueID{waiting.ID, held.ID}) {
		t.Errorf("Dates().Landing = %v; want %s (open) and %s (in progress)", got, waiting.ID, held.ID)
	}
	if len(d.Stale) != 0 {
		t.Errorf("Dates().Stale just after the handoffs = %+v; want none", d.Stale)
	}

	clk.add(proto.StaleReportAfter + time.Minute)
	if d, err = s.Dates(ctx, DatesFilter{}); err != nil {
		t.Fatal(err)
	}
	want := []StaleCheck{{Check: "landed", Waiting: 2}}
	if !slices.Equal(d.Stale, want) {
		t.Errorf("Dates().Stale a day on, never reported = %+v; want %+v", d.Stale, want)
	}

	// A report on another issue is the reporter running: not stale.
	other := mustCreate(t, s, NewIssue{Title: "reported"})
	if _, err := s.FailCheck(ctx, ciJob, landed(other.ID)); err != nil {
		t.Fatal(err)
	}
	reported := clk.now()
	if d, err = s.Dates(ctx, DatesFilter{}); err != nil || len(d.Stale) != 0 {
		t.Errorf("Dates().Stale after a report = %+v, %v; want none", d.Stale, err)
	}
	clk.add(proto.StaleReportAfter + time.Minute)
	if d, err = s.Dates(ctx, DatesFilter{}); err != nil {
		t.Fatal(err)
	}
	want = []StaleCheck{{Check: "landed", Last: reported, Waiting: 2}}
	if len(d.Stale) != 1 || d.Stale[0].Check != "landed" || !d.Stale[0].Last.Equal(reported) || d.Stale[0].Waiting != 2 {
		t.Errorf("Dates().Stale a day after the report = %+v; want %+v", d.Stale, want)
	}
}

// Whether a reopen came after the done handoff is decided by the order
// of the writes, not their times: a handoff's note may be dated past the
// store's clock (a note goes a microsecond past the issue's latest), and
// a reopen and a handoff may share one clock reading.
func TestHandedOffOrderNotTime(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	s, _ := clockStoreAt(t, start) // the clock never moves: every write reads start
	ctx := t.Context()

	// A comment, a done handoff dated past it, then a close and a reopen
	// at the clock's reading, before the handoff's date: reopened after.
	reopened := mustCreate(t, s, NewIssue{Title: "reopened after the handoff"})
	if _, err := s.AddComment(ctx, alice, reopened.ID, "first", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartIssue(ctx, alice, reopened.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	handOffDone(t, s, reopened.ID, true)
	if _, err := s.CloseIssue(ctx, alice, reopened.ID, 0, "merged"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReopenIssue(ctx, alice, reopened.ID, 0); err != nil {
		t.Fatal(err)
	}

	// A close and a reopen, then a done handoff in the same reading:
	// handed off after.
	handed := mustCreate(t, s, NewIssue{Title: "handed off after the reopen"})
	if _, err := s.CloseIssue(ctx, alice, handed.ID, 0, "dup"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReopenIssue(ctx, alice, handed.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartIssue(ctx, alice, handed.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	handOffDone(t, s, handed.ID, true)

	_, marked := readyHanded(t, s, bob)
	if !slices.Equal(marked, []IssueID{handed.ID}) {
		t.Errorf("Ready marks %v handed off; want %s alone (%s was reopened after its handoff)", marked, handed.ID, reopened.ID)
	}
}

// The last handoff is the last handoff note, whether or not it has
// fields, as LastHandoff reads it: a plain note after a done handoff
// means it is no longer handed off.
func TestHandedOffLastNote(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	is := mustCreate(t, s, NewIssue{Title: "done, then a plain note"})
	if _, _, err := s.StartIssue(ctx, alice, is.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	handOffDone(t, s, is.ID, false)
	if _, err := s.HandoffIssue(ctx, alice, is.ID, 0, HandoffNote{Note: "more to do after all"}, true, "", nil); err != nil {
		t.Fatal(err)
	}
	if h, err := s.LastHandoff(ctx, is.ID); err != nil || h == nil || h.State != "" {
		t.Fatalf("LastHandoff = %+v, %v; want the plain note, with no state", h, err)
	}
	if _, marked := readyHanded(t, s, bob); len(marked) != 0 {
		t.Errorf("Ready marks %v handed off; want none after a plain note", marked)
	}
}

// An issue handed off done between start's ranking read and its write is
// not taken: the write checks each candidate again.
func TestStartSkipsHandedOffSinceItsRead(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	w := &waits{}
	s := openStore(t, dsn, Options{Tracer: w})
	other := openStore(t, dsn, Options{})
	ctx := t.Context()
	top := mustCreate(t, s, NewIssue{Title: "handed off meanwhile", Priority: prio(P0)})
	next := mustCreate(t, s, NewIssue{Title: "next", Priority: prio(P2)})
	w.on(func(int) {
		if _, _, err := other.StartIssue(ctx, carol, top.ID, 0, false); err != nil {
			t.Errorf("carol's start: %v", err)
		}
		if _, err := other.HandoffIssue(ctx, carol, top.ID, 0, HandoffNote{Note: "PR 9",
			HandoffFields: HandoffFields{State: HandoffDone}}, true, "", nil); err != nil {
			t.Errorf("carol's handoff: %v", err)
		}
	})
	is, _, err := s.StartIssue(ctx, bob, "", 0, false)
	if err != nil || is.ID != next.ID {
		t.Fatalf("bob's start = %s, %v; want %s, not %s, handed off since his read", is.ID, err, next.ID, top.ID)
	}
}

// Digest's awaiting landing, filtered by a principal, finds an issue
// released after its done handoff by the handoff's author: it has no
// assignee then.
func TestLandingByAuthorWhenReleased(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	mustSetWorkflow(t, s, landedWorkflow(t))
	is := mustCreate(t, s, NewIssue{Title: "released"})
	if _, _, err := s.StartIssue(ctx, alice, is.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	handOffDone(t, s, is.ID, true)
	for _, tc := range []struct {
		by   string
		want int
	}{{"alice", 1}, {"bob", 0}} {
		d, err := s.Digest(ctx, DigestFilter{Window: 24 * time.Hour, By: tc.by})
		if err != nil {
			t.Fatal(err)
		}
		if d.Landing.Total != tc.want {
			t.Errorf("Digest(by %s).Landing = %+v; want %d", tc.by, d.Landing, tc.want)
		}
		if tc.want == 1 && len(d.Landing.Items) == 1 && d.Landing.Items[0].By != "alice" {
			t.Errorf("Digest(by %s).Landing's By = %q; want alice, the handoff's author", tc.by, d.Landing.Items[0].By)
		}
	}
}
