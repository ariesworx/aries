package store

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// An issue whose required checks have all passed closes as landed in
// the write that leaves nothing else waiting, whichever comes second:
// the landed report (the closing pass) or the last tick or waiver, by
// accept or by a done handoff. Neither its claim nor its last handoff
// matters, as for the closing pass. A check waived rather than passed,
// a check not passed, an open review or an issue that requires no check
// leaves it open, for a person to finish or close. Seen on an issue
// whose claim lapsed after its done handoff, landed with an item left,
// and whose last item the maintainer then ticked.
func TestLastTickAfterLandedCloses(t *testing.T) {
	t.Parallel()
	type step func(t *testing.T, s *Store, clk *clock, is Issue)
	pass := func(t *testing.T, s *Store, _ *clock, is Issue) {
		t.Helper()
		if _, err := s.PassCheck(t.Context(), ciJob, landed(is.ID)); err != nil {
			t.Fatalf("PassCheck(landed on %s): %v", is.ID, err)
		}
	}
	fail := func(t *testing.T, s *Store, _ *clock, is Issue) {
		t.Helper()
		if _, err := s.FailCheck(t.Context(), ciJob, landed(is.ID)); err != nil {
			t.Fatalf("FailCheck(landed on %s): %v", is.ID, err)
		}
	}
	waiveGate := func(t *testing.T, s *Store, _ *clock, is Issue) {
		t.Helper()
		g, err := s.FailCheck(t.Context(), ciJob, landed(is.ID))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.WaiveGate(t.Context(), danaCLI, g.ID, "landed by hand"); err != nil {
			t.Fatal(err)
		}
	}
	// waiveBuild fails build and waives it, as a person does for a
	// check that cannot run.
	waiveBuild := func(t *testing.T, s *Store, _ *clock, is Issue) {
		t.Helper()
		r := landed(is.ID)
		r.Check = "build"
		g, err := s.FailCheck(t.Context(), ciJob, r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.WaiveGate(t.Context(), danaCLI, g.ID, "no runner for build"); err != nil {
			t.Fatal(err)
		}
	}
	passReview := func(t *testing.T, s *Store, _ *clock, is Issue) {
		t.Helper()
		waits, err := reviewWaits(t.Context(), s.r, is.ID)
		if err != nil || len(waits) != 1 {
			t.Fatalf("reviewWaits(%s) = %+v, %v; want one", is.ID, waits, err)
		}
		if _, err := s.PassGate(t.Context(), carolCLI, waits[0].Gate, "reviewed"); err != nil {
			t.Fatal(err)
		}
	}
	accept := func(a Actor, acc Acceptance) step {
		return func(t *testing.T, s *Store, _ *clock, is Issue) {
			t.Helper()
			if _, err := s.Accept(t.Context(), a, is.ID, acc); err != nil {
				t.Fatalf("Accept(%s) by %s: %v", is.ID, a.Principal, err)
			}
		}
	}
	tick := func(a Actor, n ...int) step { return accept(a, Acceptance{Tick: n}) }
	handoff := func(acc Acceptance) step {
		return func(t *testing.T, s *Store, _ *clock, is Issue) {
			t.Helper()
			h := HandoffNote{Note: "https://example.com/pr/7", HandoffFields: HandoffFields{State: HandoffDone}}
			h.Accept = acc
			if _, err := s.HandoffIssue(t.Context(), alice, is.ID, 0, h, false, "", nil); err != nil {
				t.Fatalf("HandoffIssue(%s): %v", is.ID, err)
			}
		}
	}
	lapse := func(t *testing.T, s *Store, clk *clock, is Issue) {
		t.Helper()
		clk.add(DefaultLease + time.Second)
		if _, err := s.ReapClaims(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := mustShow(t, s, is.ID); got.Status != StatusOpen || got.Assignee != "" {
			t.Fatalf("after the lapse = %s, assignee %q; want open, unassigned", got.Status, got.Assignee)
		}
	}
	tests := []struct {
		name   string
		wf     func(*testing.T) proto.Workflow // landedWorkflow when nil
		typ    IssueType
		steps  []step
		closer string // the principal whose write closes it; "" when it stays open
		// untold: alice is neither its assignee nor its last handoff's
		// author when it closes, so the close tells nobody.
		untold bool
		// byHand: it stays open, and alice's close then closes it.
		byHand bool
		// told: what one of alice's gate.passed items says, if not "".
		told string
	}{
		{name: "land then accept, claim lapsed after a done handoff",
			steps:  []step{handoff(Acceptance{}), lapse, pass, tick(bob, 1)},
			closer: "bob"},
		{name: "land then accept, claim held",
			steps:  []step{pass, tick(alice, 1)},
			closer: "alice"},
		{name: "land then a waiver",
			steps:  []step{pass, accept(alice, Acceptance{Waive: map[int]string{1: "no PR needed"}})},
			closer: "alice"},
		{name: "land then a done handoff that ticks",
			steps:  []step{pass, handoff(Acceptance{Tick: []int{1}})},
			closer: "alice"},
		{name: "land then accept, claim lapsed with no handoff",
			steps:  []step{lapse, pass, tick(bob, 1)},
			closer: "bob", untold: true},
		{name: "accept then land, claim lapsed",
			steps:  []step{lapse, tick(bob, 1), pass},
			closer: "ci-example", untold: true},
		{name: "accept with landed not reported",
			steps: []step{tick(alice, 1)}},
		{name: "accept after landed failed",
			steps: []step{fail, tick(alice, 1)}},
		{name: "accept after landed was waived",
			steps: []step{waiveGate, tick(alice, 1, 2)}, byHand: true},
		// With two checks required and one waived, the order does not
		// matter: neither the report nor the tick closes it, and the
		// person who waived the check closes it.
		{name: "two checks, one waived: tick then land", wf: closeWaitsWorkflow, typ: TypeChore,
			steps: []step{waiveBuild, tick(alice, 1), pass}, byHand: true, told: "build was waived"},
		{name: "two checks, one waived: land then tick", wf: closeWaitsWorkflow, typ: TypeChore,
			steps: []step{waiveBuild, pass, tick(alice, 1)}, byHand: true},
		// What changes no item closes nothing, even with nothing else
		// left waiting: here a review passed after landed, which does
		// not close it either.
		{name: "a re-tick by accept after the review passed", wf: closeWaitsWorkflow, typ: TypeFeature,
			steps: []step{pass, tick(alice, 1), passReview, tick(alice, 1)}, byHand: true},
		{name: "an admin's re-tick after the review passed", wf: closeWaitsWorkflow, typ: TypeFeature,
			steps: []step{pass, tick(alice, 1), passReview, tick(dana, 1)}, byHand: true},
		{name: "a re-tick by handoff after the review passed", wf: closeWaitsWorkflow, typ: TypeFeature,
			steps: []step{pass, tick(alice, 1), passReview, handoff(Acceptance{Tick: []int{1}})}, byHand: true},
		{name: "an untick after landed",
			steps: []step{pass, accept(alice, Acceptance{Untick: []int{2}})}},
		{name: "accept with another check still required", wf: closeWaitsWorkflow, typ: TypeChore,
			steps: []step{pass, tick(alice, 1)}},
		{name: "accept with a review still open", wf: closeWaitsWorkflow, typ: TypeFeature,
			steps: []step{pass, tick(alice, 1)}},
		{name: "a chore that requires no check",
			typ: TypeChore, steps: []step{tick(alice, 1)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, clk := clockStore(t)
			wf := landedWorkflow(t)
			if tc.wf != nil {
				wf = tc.wf(t)
			}
			mustSetWorkflow(t, s, wf)
			is := mustCreate(t, s, NewIssue{Title: tc.name, Type: tc.typ})
			if _, _, err := s.StartIssue(t.Context(), alice, is.ID, 0, false); err != nil {
				t.Fatal(err)
			}
			for _, st := range tc.steps {
				st(t, s, clk, is)
			}
			if tc.told != "" {
				passed := inboxOf(t, s, alice, InboxGatePassed)
				if !slices.ContainsFunc(passed, func(it InboxItem) bool { return strings.Contains(it.Body, tc.told) }) {
					t.Errorf("alice's gate.passed = %+v; want one saying %q", passed, tc.told)
				}
			}
			got := mustShow(t, s, is.ID)
			if tc.closer == "" {
				if got.Status == StatusClosed {
					t.Fatalf("%s is closed (%q); want it open", is.ID, got.CloseReason)
				}
				if tc.byHand {
					if _, err := s.CloseIssue(t.Context(), alice, is.ID, 0, "done"); err != nil {
						t.Errorf("CloseIssue(%s) by alice = %v; want it closed", is.ID, err)
					}
				}
				return
			}
			if got.Status != StatusClosed || got.CloseReason != ReasonLanded {
				t.Fatalf("%s = %s (%q); want closed, landed", is.ID, got.Status, got.CloseReason)
			}
			evs, err := s.History(t.Context(), is.ID)
			if err != nil {
				t.Fatal(err)
			}
			closes := 0
			for _, e := range evs {
				if e.Op == OpIssueClose {
					closes++
					if e.Actor.Principal != tc.closer {
						t.Errorf("issue.close by %s; want %s", e.Actor.Principal, tc.closer)
					}
				}
			}
			if closes != 1 {
				t.Errorf("%d issue.close events; want one", closes)
			}
			if c, err := s.ClaimOf(t.Context(), is.ID); err != nil || c != nil {
				t.Errorf("claim once closed = %+v, %v; want none", c, err)
			}
			if tc.untold || tc.closer == alice.Principal { // nobody is told of their own write
				return
			}
			passed := inboxOf(t, s, alice, InboxGatePassed)
			if !slices.ContainsFunc(passed, func(it InboxItem) bool {
				return it.Issue == is.ID && strings.HasPrefix(it.Body, string(is.ID)+" closed")
			}) {
				t.Errorf("alice's gate.passed = %+v; want one saying %s closed", passed, is.ID)
			}
		})
	}
}
