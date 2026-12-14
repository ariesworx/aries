package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// childrenVerdict says what a close or finish of a parent returned:
// "closed", "children" with the open children a ChildrenError named, or
// the error.
func childrenVerdict(err error) (string, []IssueID) {
	if err == nil {
		return "closed", nil
	}
	if ce, ok := errors.AsType[*ChildrenError](err); ok {
		if !errors.Is(err, ErrInvalid) {
			return "a ChildrenError that does not wrap ErrInvalid", nil
		}
		return "children", ce.Open
	}
	return err.Error(), nil
}

// landedParent makes an issue under the landed workflow, started by
// alice, with its unbound item ticked: once landed passes and nothing
// else waits, the closing pass closes it. parent is its own parent, or
// empty.
func landedParent(t *testing.T, s *Store, title string, parent IssueID) Issue {
	t.Helper()
	is := mustCreate(t, s, NewIssue{Title: title, ParentID: parent})
	if _, _, err := s.StartIssue(t.Context(), alice, is.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(t.Context(), alice, is.ID, Acceptance{Tick: []int{1}}); err != nil {
		t.Fatal(err)
	}
	return is
}

// A parent waits on its open children at every close: close, an admin's
// close --force and finish are refused with a ChildrenError naming them,
// and the closing pass leaves it open with the bound item ticked and
// tells its people what it waits on. A closed child, or a template one,
// does not keep it.
func TestParentWaitsForChildrenToClose(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSNFrom(t, projectTemplate), Options{Admins: []string{"dana"}})
	ctx := t.Context()
	mustSetWorkflow(t, s, landedWorkflow(t))
	p := landedParent(t, s, "epic", "")
	open := mustCreate(t, s, NewIssue{Title: "open child", Type: TypeChore, ParentID: p.ID})
	shut := mustCreate(t, s, NewIssue{Title: "closed child", Type: TypeChore, ParentID: p.ID})
	if _, _, err := s.FinishIssue(ctx, alice, shut.ID, 0, Finish{Accept: Acceptance{Tick: []int{1}}}); err != nil {
		t.Fatal(err)
	}
	mustCreate(t, s, NewIssue{Title: "template child", Type: TypeChore, ParentID: p.ID, Template: true})

	if _, err := s.PassCheck(ctx, ciJob, landed(p.ID)); err != nil {
		t.Fatalf("PassCheck(landed on %s): %v", p.ID, err)
	}
	if got := mustShow(t, s, p.ID).Status; got == StatusClosed {
		t.Fatalf("the closing pass closed %s with child %s open", p.ID, open.ID)
	}
	if got := itemStates(t, s, p.ID); !slices.Equal(got, []ItemState{ItemTicked, ItemTicked}) {
		t.Errorf("items of %s after landed passed = %v; want both ticked", p.ID, got)
	}
	if got := inboxOf(t, s, alice, InboxGatePassed); !slices.ContainsFunc(got, func(it InboxItem) bool {
		return it.Issue == p.ID && strings.Contains(it.Body, string(open.ID))
	}) {
		t.Errorf("alice's gate.passed = %+v; want one naming the open child %s", got, open.ID)
	}

	want := []IssueID{open.ID}
	_, err := s.CloseIssue(ctx, alice, p.ID, 0, "done")
	if got, ids := childrenVerdict(err); got != "children" || !slices.Equal(ids, want) {
		t.Errorf("CloseIssue(%s) = %q %v, want children %v", p.ID, got, ids, want)
	}
	if err != nil && !strings.Contains(err.Error(), string(open.ID)) {
		t.Errorf("the refusal %q does not name the open child", err)
	}
	_, err = s.ForceClose(ctx, danaCLI, p.ID, 0, "done")
	if got, ids := childrenVerdict(err); got != "children" || !slices.Equal(ids, want) {
		t.Errorf("ForceClose(%s) by an admin = %q %v, want children %v: --force overrides items, never children", p.ID, got, ids, want)
	}
	_, _, err = s.FinishIssue(ctx, alice, p.ID, 0, Finish{})
	if got, ids := childrenVerdict(err); got != "children" || !slices.Equal(ids, want) {
		t.Errorf("FinishIssue(%s) = %q %v, want children %v", p.ID, got, ids, want)
	}
}

// When a parent's last open child closes, by whatever route, the closing
// pass runs on the parent in the same write: it closes as landed if its
// check passed and nothing else waits, and so on up to its own parent. A
// parent that still waits on something else, or has another open child,
// stays open; a child reopened later leaves a closed parent closed.
func TestLastChildClosesParent(t *testing.T) {
	t.Parallel()
	type closer func(t *testing.T, s *Store, child Issue)
	closeIt := func(t *testing.T, s *Store, c Issue) {
		t.Helper()
		if _, err := s.Accept(t.Context(), bob, c.ID, Acceptance{Tick: []int{1}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CloseIssue(t.Context(), bob, c.ID, 0, "done"); err != nil {
			t.Fatalf("CloseIssue(%s): %v", c.ID, err)
		}
	}
	finishIt := func(t *testing.T, s *Store, c Issue) {
		t.Helper()
		// Bob, so that alice, the parent's assignee, is told.
		if _, _, err := s.FinishIssue(t.Context(), bob, c.ID, 0, Finish{Accept: Acceptance{Tick: []int{1}}}); err != nil {
			t.Fatalf("FinishIssue(%s): %v", c.ID, err)
		}
	}
	importChild := func(t *testing.T, s *Store, p Issue) Issue {
		t.Helper()
		in := importedIssue("bd-kid1", func(is *Issue) { is.ParentID = p.ID; is.Labels = nil })
		if _, err := s.ImportIssue(t.Context(), importer, in); err != nil {
			t.Fatal(err)
		}
		return mustShow(t, s, in.ID)
	}
	importClosed := func(t *testing.T, s *Store, c Issue) {
		t.Helper()
		in := importedIssue(c.ID, func(is *Issue) {
			is.ParentID, is.Labels, is.Status = c.ParentID, nil, StatusClosed
			is.UpdatedAt = time.Now().Add(time.Hour)
			is.ClosedAt = &is.UpdatedAt
		})
		if res, err := s.ImportIssue(t.Context(), importer, in); err != nil || res.Outcome != ImportUpdated {
			t.Fatalf("ImportIssue(%s closed) = %+v, %v", c.ID, res, err)
		}
	}
	tests := []struct {
		name string
		// child makes the child under p; nil makes a chore.
		child func(t *testing.T, s *Store, p Issue) Issue
		close closer
		// prep runs on the parent after its landed check passed.
		prep        func(t *testing.T, s *Store, p Issue)
		second      bool // a second open child is left
		grandparent bool // the parent is itself a child of one that waits on it
		wantClosed  bool
	}{
		{name: "closed by close", close: closeIt, wantClosed: true},
		{name: "closed by finish", close: finishIt, wantClosed: true},
		{name: "closed by its own closing pass", child: func(t *testing.T, s *Store, p Issue) Issue {
			t.Helper()
			return landedParent(t, s, "landed child", p.ID)
		}, close: func(t *testing.T, s *Store, c Issue) {
			t.Helper()
			if _, err := s.PassCheck(t.Context(), ciJob, landed(c.ID)); err != nil {
				t.Fatal(err)
			}
			if got := mustShow(t, s, c.ID).Status; got != StatusClosed {
				t.Fatalf("child %s after landed passed = %s; want closed", c.ID, got)
			}
		}, wantClosed: true},
		{name: "closed by import", child: importChild, close: importClosed, wantClosed: true},
		{name: "another child still open", close: closeIt, second: true},
		{name: "an item still open", close: closeIt, prep: func(t *testing.T, s *Store, p Issue) {
			t.Helper()
			if _, err := s.Accept(t.Context(), alice, p.ID, Acceptance{Untick: []int{1}}); err != nil {
				t.Fatal(err)
			}
		}},
		// A gate on the parent holds its children too: only the
		// operator's import closes one past it.
		{name: "a gate holding it", child: importChild, close: importClosed, prep: func(t *testing.T, s *Store, p Issue) {
			t.Helper()
			mustGate(t, s, alice, NewGate{Blocks: p.ID, Title: "approve", Approvers: []string{"carol"}})
		}},
		{name: "up to the grandparent", close: finishIt, grandparent: true, wantClosed: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			ctx := t.Context()
			mustSetWorkflow(t, s, landedWorkflow(t))
			var g Issue
			if tc.grandparent {
				g = landedParent(t, s, "grandparent", "")
			}
			p := landedParent(t, s, "parent", g.ID)
			newChild := func() Issue {
				t.Helper()
				if tc.child != nil {
					return tc.child(t, s, p)
				}
				return mustCreate(t, s, NewIssue{Title: "child", Type: TypeChore, ParentID: p.ID})
			}
			c := newChild()
			if tc.second {
				mustCreate(t, s, NewIssue{Title: "second child", Type: TypeChore, ParentID: p.ID})
			}
			for _, is := range []Issue{g, p} {
				if is.ID == "" {
					continue
				}
				if _, err := s.PassCheck(ctx, ciJob, landed(is.ID)); err != nil {
					t.Fatalf("PassCheck(landed on %s): %v", is.ID, err)
				}
				if got := mustShow(t, s, is.ID).Status; got == StatusClosed {
					t.Fatalf("%s closed with a child open", is.ID)
				}
			}
			if tc.prep != nil {
				tc.prep(t, s, p)
			}

			tc.close(t, s, c)
			got := mustShow(t, s, p.ID)
			if closed := got.Status == StatusClosed; closed != tc.wantClosed {
				t.Fatalf("parent %s after its child closed: %s; want closed %t", p.ID, got.Status, tc.wantClosed)
			}
			if !tc.wantClosed {
				return
			}
			if got.CloseReason != ReasonLanded {
				t.Errorf("parent's close reason = %q, want %q", got.CloseReason, ReasonLanded)
			}
			if ops := historyOps(t, s, p.ID); ops[len(ops)-1] != OpIssueClose {
				t.Errorf("parent's events end %v; want an issue.close", ops)
			}
			if got := inboxOf(t, s, alice, InboxGatePassed); !slices.ContainsFunc(got, func(it InboxItem) bool {
				return it.Issue == p.ID && strings.Contains(it.Body, "closed") && strings.Contains(it.Body, string(c.ID))
			}) {
				t.Errorf("alice's gate.passed = %+v; want one saying %s closed with its last child %s", got, p.ID, c.ID)
			}
			if tc.grandparent {
				if got := mustShow(t, s, g.ID); got.Status != StatusClosed || got.CloseReason != ReasonLanded {
					t.Errorf("grandparent %s = %s %q; want closed as landed", g.ID, got.Status, got.CloseReason)
				}
			}

			// A child reopened never reopens its closed parent.
			if _, err := s.ReopenIssue(ctx, alice, c.ID, 0); err != nil {
				t.Fatal(err)
			}
			if got := mustShow(t, s, p.ID).Status; got != StatusClosed {
				t.Errorf("parent %s after its child reopened = %s; want it left closed", p.ID, got)
			}
		})
	}
}

// The last child's close lands only a parent whose required checks all
// passed: one that requires no check, or whose check was waived, is left
// open for a person to close, as after the last tick.
func TestLastChildLeavesParentAPersonCloses(t *testing.T) {
	t.Parallel()
	closeChild := func(t *testing.T, s *Store, p Issue) {
		t.Helper()
		c := mustCreate(t, s, NewIssue{Title: "child", Type: TypeChore, ParentID: p.ID})
		if _, _, err := s.FinishIssue(t.Context(), bob, c.ID, 0, Finish{Accept: Acceptance{Tick: []int{1}}}); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name   string
		parent func(t *testing.T, s *Store) Issue
	}{
		{name: "a parent that requires no check", parent: func(t *testing.T, s *Store) Issue {
			t.Helper()
			p := mustCreate(t, s, NewIssue{Title: "chore parent", Type: TypeChore})
			if _, err := s.Accept(t.Context(), alice, p.ID, Acceptance{Tick: []int{1}}); err != nil {
				t.Fatal(err)
			}
			return p
		}},
		{name: "a parent whose check was waived", parent: func(t *testing.T, s *Store) Issue {
			t.Helper()
			p := mustCreate(t, s, NewIssue{Title: "waived parent"})
			if _, err := s.Accept(t.Context(), alice, p.ID, Acceptance{Tick: []int{1, 2}}); err != nil {
				t.Fatal(err)
			}
			g, err := s.FailCheck(t.Context(), ciJob, landed(p.ID))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.WaiveGate(t.Context(), danaCLI, g.ID, "landed by hand"); err != nil {
				t.Fatal(err)
			}
			return p
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openStore(t, newDSNFrom(t, projectTemplate), Options{Admins: []string{"dana"}})
			mustSetWorkflow(t, s, landedWorkflow(t))
			p := tc.parent(t, s)
			closeChild(t, s, p)
			if got := mustShow(t, s, p.ID).Status; got == StatusClosed {
				t.Fatalf("parent %s closed with its last child; want it left for a person", p.ID)
			}
			if _, err := s.CloseIssue(t.Context(), danaCLI, p.ID, 0, "done"); err != nil {
				t.Errorf("CloseIssue(%s) by a person once no child is open = %v; want it closed", p.ID, err)
			}
		})
	}
}

// The closing pass of the last child's close closes the parent whoever
// holds it: the holder's claim ends and its session is told, as for the
// check's report. The store's observer counts the child's close by a
// person as other and the parent's as landed.
func TestLastChildClosesAHeldParent(t *testing.T) {
	t.Parallel()
	obs := &seen{}
	s := openStore(t, newDSNFrom(t, projectTemplate), Options{Observer: obs})
	ctx := t.Context()
	mustSetWorkflow(t, s, landedWorkflow(t))
	p := landedParent(t, s, "held parent", "") // alice holds it
	c := mustCreate(t, s, NewIssue{Title: "child", Type: TypeChore, ParentID: p.ID})
	if _, err := s.PassCheck(ctx, ciJob, landed(p.ID)); err != nil {
		t.Fatal(err)
	}
	obs.takeOutcomes()
	if _, _, err := s.FinishIssue(ctx, bob, c.ID, 0, Finish{Accept: Acceptance{Tick: []int{1}}}); err != nil {
		t.Fatal(err)
	}
	if got := mustShow(t, s, p.ID); got.Status != StatusClosed || got.CloseReason != ReasonLanded {
		t.Fatalf("parent %s held by alice = %s %q; want closed as landed by bob's close of its child", p.ID, got.Status, got.CloseReason)
	}
	if cl, err := s.ClaimOf(ctx, p.ID); err != nil || cl != nil {
		t.Errorf("claim on %s = %+v, %v; want it ended", p.ID, cl, err)
	}
	if got := inboxOf(t, s, alice, InboxClaimLost); !slices.ContainsFunc(got, func(it InboxItem) bool { return it.Issue == p.ID }) {
		t.Errorf("alice's claim.lost = %+v; want one for %s", got, p.ID)
	}
	want := []string{"closed chore other", "closed task landed"}
	if got := obs.takeOutcomes(); !slices.Equal(got, want) {
		t.Errorf("outcomes = %v, want %v", got, want)
	}
}

// A refusal names at most maxNamedChildren open children, in id order,
// and counts the rest.
func TestChildrenErrorCountsTheRest(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	p := mustCreate(t, s, NewIssue{Title: "parent"})
	var ids []IssueID
	for range maxNamedChildren + 2 {
		ids = append(ids, mustCreate(t, s, NewIssue{Title: "child", ParentID: p.ID}).ID)
	}
	slices.Sort(ids)
	_, err := s.CloseIssue(t.Context(), alice, p.ID, 0, "done")
	ce, ok := errors.AsType[*ChildrenError](err)
	if !ok || !slices.Equal(ce.Open, ids[:maxNamedChildren]) || ce.More != 2 {
		t.Fatalf("CloseIssue(%s) = %v; want the first %d children by id and 2 more", p.ID, err, maxNamedChildren)
	}
	if !strings.HasSuffix(err.Error(), " and 2 more") {
		t.Errorf("the refusal %q does not count the rest", err)
	}
}

// A failed report of a child's check after it passed (a revert) reopens
// the child, and the parents its close landed, each with reason check
// failed, counted as check_failed. A parent closed some other way, or
// closed again since, stays closed, and so does one whose child a person
// reopened and closed again: the log's order decides, not the events'
// times, which a frozen clock makes equal.
func TestRevertReopensTheParentItLanded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// own lands the parent by its own check after the child closed,
		// rather than by the child's close.
		own bool
		// sibling gives the parent a second child, whose close, after the
		// child's, lands the parent: the reverted child is then not the
		// one the parent's close names.
		sibling bool
		// stray reverts, instead of the child, an issue closed before the
		// parent landed and moved under it after: it was not the parent's
		// child at the landing.
		stray bool
		// after runs once the child's close landed the parent (or the
		// parent's own check did), before the revert.
		after      func(t *testing.T, s *Store, clk *clock, p, c Issue)
		wantReopen bool
	}{
		{name: "landed by the child", wantReopen: true},
		{name: "landed by its own check", own: true},
		{name: "landed by a sibling's close", sibling: true, wantReopen: true},
		{name: "the parent closed again since", after: func(t *testing.T, s *Store, _ *clock, p, _ Issue) {
			t.Helper()
			if _, err := s.ReopenIssue(t.Context(), alice, p.ID, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := s.CloseIssue(t.Context(), alice, p.ID, 0, "done"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "the child reopened and closed again by a person", after: func(t *testing.T, s *Store, _ *clock, _, c Issue) {
			t.Helper()
			if _, err := s.ReopenIssue(t.Context(), alice, c.ID, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := s.CloseIssue(t.Context(), alice, c.ID, 0, "done"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "the parent closed again by an import", after: func(t *testing.T, s *Store, clk *clock, p, _ Issue) {
			t.Helper()
			if _, err := s.ReopenIssue(t.Context(), alice, p.ID, 0); err != nil {
				t.Fatal(err)
			}
			cur := mustShow(t, s, p.ID)
			in := importedIssue(p.ID, func(is *Issue) {
				is.Title, is.Type, is.ParentID, is.Labels = cur.Title, cur.Type, cur.ParentID, nil
				is.Body, is.Design, is.Acceptance, is.Assignee, is.Owner = "", "", "", "", ""
				is.Status, is.CloseReason = StatusClosed, "imported"
				is.UpdatedAt = clk.now().Add(time.Hour)
				is.ClosedAt = &is.UpdatedAt
			})
			if res, err := s.ImportIssue(t.Context(), importer, in); err != nil || res.Outcome != ImportUpdated {
				t.Fatalf("ImportIssue(%s closed) = %+v, %v; want it updated", p.ID, res, err)
			}
		}},
		{name: "a closed issue moved under the parent after it landed", stray: true},
		{name: "the child re-imported, still closed", after: func(t *testing.T, s *Store, clk *clock, p, c Issue) {
			t.Helper()
			clk.add(time.Minute) // the re-import's time is not the close's
			cur := mustShow(t, s, c.ID)
			in := importedIssue(c.ID, func(is *Issue) {
				is.Title, is.Type, is.ParentID, is.Labels = cur.Title, cur.Type, p.ID, nil
				is.Body, is.Design, is.Acceptance, is.Assignee, is.Owner = "", "", "", "", ""
				is.Status, is.CloseReason, is.Notes = StatusClosed, cur.CloseReason, "re-imported"
				is.UpdatedAt = clk.now().Add(time.Hour)
				is.ClosedAt = cur.ClosedAt
			})
			if res, err := s.ImportIssue(t.Context(), importer, in); err != nil || res.Outcome != ImportUpdated {
				t.Fatalf("ImportIssue(%s) = %+v, %v; want it updated", c.ID, res, err)
			}
		}, wantReopen: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			obs := &seen{}
			clk := &clock{t: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)} // frozen
			s := openStore(t, newDSNFrom(t, projectTemplate), Options{Now: clk.now, Observer: obs})
			mustSetWorkflow(t, s, landedWorkflow(t))
			g := landedParent(t, s, "grandparent", "")
			p := landedParent(t, s, "parent", g.ID)
			c := landedParent(t, s, "child", p.ID)
			order := []IssueID{g.ID, p.ID, c.ID}
			if tc.own {
				order = []IssueID{g.ID, c.ID, p.ID}
			}
			lander := c.ID // the child whose close lands the parent
			if tc.sibling {
				lander = landedParent(t, s, "sibling", p.ID).ID
				order = append(order, lander)
			}
			reverted := c
			if tc.stray {
				reverted = landedParent(t, s, "stray", "")
				order = append([]IssueID{reverted.ID}, order...)
			}
			for _, id := range order {
				if _, err := s.PassCheck(ctx, ciJob, landed(id)); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []IssueID{c.ID, p.ID, g.ID} {
				if got := mustShow(t, s, id).Status; got != StatusClosed {
					t.Fatalf("%s after the checks passed = %s; want closed", id, got)
				}
			}
			if !tc.own {
				if got := lastAfter(t, s, p.ID, OpIssueClose)["child_closed"]; got != string(lander) {
					t.Errorf("the parent's close records child_closed %v, want %s", got, lander)
				}
			}
			if tc.after != nil {
				tc.after(t, s, clk, p, c)
			}
			if tc.stray {
				rev := mustShow(t, s, reverted.ID).Rev
				if _, err := s.UpdateIssue(ctx, alice, reverted.ID, rev, IssuePatch{ParentID: &p.ID}); err != nil {
					t.Fatal(err)
				}
			}
			obs.takeOutcomes()

			if _, err := s.FailCheck(ctx, ciJob, landed(reverted.ID)); err != nil {
				t.Fatal(err)
			}
			if got := mustShow(t, s, reverted.ID).Status; got == StatusClosed {
				t.Errorf("%s after its revert = %s; want reopened", reverted.ID, got)
			}
			for _, id := range []IssueID{p.ID, g.ID} {
				reopened := mustShow(t, s, id).Status != StatusClosed
				if reopened != tc.wantReopen {
					t.Errorf("%s reopened by the child's revert: %t, want %t", id, reopened, tc.wantReopen)
					continue
				}
				if reopened {
					if got := lastAfter(t, s, id, OpIssueReopen)["reason"]; got != ReasonCheckFailed {
						t.Errorf("%s reopened with reason %v, want %q", id, got, ReasonCheckFailed)
					}
				}
			}
			want := []string{"reopened task check_failed"}
			if tc.wantReopen {
				want = append(want, "reopened task check_failed", "reopened task check_failed")
			}
			if got := obs.takeOutcomes(); !slices.Equal(got, want) {
				t.Errorf("outcomes of the revert = %v, want %v", got, want)
			}
		})
	}
}

// A gate takes no parent: an update or an import that gives one, or an
// import that makes an issue under a parent a gate, is refused with a
// GateError (GateParent). Clearing one that a gate already has is
// allowed.
func TestGateTakesNoParent(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	p := mustCreate(t, s, NewIssue{Title: "parent"})
	held := mustCreate(t, s, NewIssue{Title: "held"})
	g := mustGate(t, s, alice, NewGate{Blocks: held.ID, Title: "approve", Approvers: []string{"carol"}})
	isParentErr := func(err error) bool {
		ge, ok := errors.AsType[*GateError](err)
		return ok && ge.Reason == GateParent && errors.Is(err, ErrInvalid)
	}
	rev := mustShow(t, s, g.ID).Rev
	if _, err := s.UpdateIssue(ctx, alice, g.ID, rev, IssuePatch{ParentID: &p.ID}); !isParentErr(err) {
		t.Errorf("UpdateIssue(gate %s, parent %s) = %v; want a GateError of reason parent", g.ID, p.ID, err)
	}

	// A gate given a parent before the refusal, as no op can now: its
	// parent can be cleared, and that frees the parent's close.
	if _, err := s.w.ExecContext(ctx, `UPDATE issues SET parent_id = $1 WHERE id = $2`, string(p.ID), string(g.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseIssue(ctx, alice, p.ID, 0, "done"); !errors.As(err, new(*ChildrenError)) {
		t.Fatalf("CloseIssue(%s) with gate %s under it = %v; want a ChildrenError", p.ID, g.ID, err)
	}
	none := IssueID("")
	if _, err := s.UpdateIssue(ctx, alice, g.ID, rev, IssuePatch{ParentID: &none}); err != nil {
		t.Errorf("UpdateIssue(gate %s, no parent) = %v; want it cleared", g.ID, err)
	}
	if got := mustShow(t, s, g.ID).ParentID; got != "" {
		t.Errorf("gate %s's parent after clearing = %q, want none", g.ID, got)
	}
	if _, err := s.CloseIssue(ctx, alice, p.ID, 0, "done"); err != nil {
		t.Errorf("CloseIssue(%s) once its gate's parent was cleared = %v; want it closed", p.ID, err)
	}

	q := mustCreate(t, s, NewIssue{Title: "another parent"})
	in := importedIssue("bd-gate1", func(is *Issue) { is.Type, is.ParentID, is.Labels = TypeGate, q.ID, nil })
	if _, err := s.ImportIssue(ctx, importer, in); !isParentErr(err) {
		t.Errorf("ImportIssue(gate with parent %s) = %v; want a GateError of reason parent", q.ID, err)
	}
	// An issue under a parent, imported, then re-imported as a gate.
	in = importedIssue("bd-kid2", func(is *Issue) { is.ParentID, is.Labels = q.ID, nil })
	if _, err := s.ImportIssue(ctx, importer, in); err != nil {
		t.Fatal(err)
	}
	in.Type, in.UpdatedAt = TypeGate, in.UpdatedAt.Add(time.Hour)
	if _, err := s.ImportIssue(ctx, importer, in); !isParentErr(err) {
		t.Errorf("re-import of %s under %s as a gate = %v; want a GateError of reason parent", in.ID, q.ID, err)
	}
}
