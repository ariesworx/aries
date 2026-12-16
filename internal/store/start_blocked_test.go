package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// blockedErr returns err as a *BlockedError, or nil.
func blockedErr(err error) *BlockedError {
	be, _ := errors.AsType[*BlockedError](err)
	return be
}

// StartIssue with an id refuses an issue ready leaves out for an open
// blocker or a deferral, its own or an ancestor's, as ready decides it
// (graph.go): with a BlockedError naming them. What ready does not hold
// back, start takes.
func TestStartRefusesBlocked(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	now := time.Now().UTC()
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	mk := func(title string, in NewIssue) IssueID {
		t.Helper()
		in.Title = title
		return mustCreate(t, s, in).ID
	}
	dep := func(from, to IssueID, typ DepType) {
		t.Helper()
		if err := s.AddDep(ctx, alice, from, to, typ, ""); err != nil {
			t.Fatalf("dep %s -> %s: %v", from, to, err)
		}
	}
	closeIt := func(id IssueID) {
		t.Helper()
		if _, err := s.CloseIssue(ctx, alice, id, 0, ""); err != nil {
			t.Fatal(err)
		}
	}

	blocker := mk("blocker", NewIssue{})
	blocker2 := mk("second blocker", NewIssue{})
	own := mk("own blocker", NewIssue{})
	dep(own, blocker, DepBlocks)
	dep(own, blocker2, DepBlocks)
	cond := mk("conditional blocker", NewIssue{})
	dep(cond, blocker, DepConditionalBlocks)

	epic := mk("epic", NewIssue{Type: TypeEpic})
	dep(epic, blocker, DepBlocks)
	child := mk("child", NewIssue{ParentID: epic})
	grandchild := mk("grandchild", NewIssue{ParentID: child})

	done := mk("done blocker", NewIssue{})
	closeIt(done)
	closedBlocker := mk("closed blocker", NewIssue{})
	dep(closedBlocker, done, DepBlocks)

	waits := mk("waits for", NewIssue{})
	dep(waits, blocker, DepWaitsFor)
	related := mk("related", NewIssue{})
	dep(related, blocker, DepRelated)

	deferFuture := mk("defer future", NewIssue{DeferUntil: &future})
	deferPast := mk("defer past", NewIssue{DeferUntil: &past})
	statusDeferred := mk("status deferred", NewIssue{Status: StatusDeferred})
	deferParent := mk("defer parent", NewIssue{DeferUntil: &future})
	deferChild := mk("defer child", NewIssue{ParentID: deferParent})
	both := mk("blocked and deferred", NewIssue{DeferUntil: &future})
	dep(both, blocker, DepBlocks)

	for _, tc := range []struct {
		name      string
		id        IssueID
		want      []IssueID // the blockers named; nil with deferred false starts
		via       IssueID
		deferred  bool
		deferVia  IssueID
		deferDate bool
	}{
		{"own blockers", own, slices.Sorted(slices.Values([]IssueID{blocker, blocker2})), "", false, "", false},
		{"conditional-blocks", cond, []IssueID{blocker}, "", false, "", false},
		{"an issue's own blocker, on an epic", epic, []IssueID{blocker}, "", false, "", false},
		{"a parent's blocker", child, []IssueID{blocker}, epic, false, "", false},
		{"a grandparent's blocker", grandchild, []IssueID{blocker}, epic, false, "", false},
		{"a closed blocker", closedBlocker, nil, "", false, "", false},
		{"waits-for", waits, nil, "", false, "", false},
		{"related", related, nil, "", false, "", false},
		{"deferred until later", deferFuture, nil, "", true, "", true},
		{"deferred until a time past", deferPast, nil, "", false, "", false},
		{"status deferred", statusDeferred, nil, "", true, "", false},
		{"a parent's deferral", deferChild, nil, "", true, deferParent, true},
		{"blocked and deferred", both, []IssueID{blocker}, "", true, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := s.StartIssue(ctx, bob, tc.id, 0, false)
			if tc.want == nil && !tc.deferred {
				if err != nil {
					t.Fatalf("StartIssue(%s) = %v, want it started", tc.id, err)
				}
				return
			}
			be := blockedErr(err)
			if be == nil || !errors.Is(err, ErrInvalid) {
				t.Fatalf("StartIssue(%s) = %v, want a BlockedError wrapping ErrInvalid", tc.id, err)
			}
			if be.ID != tc.id || !slices.Equal(be.Blockers, tc.want) || be.Via != tc.via ||
				be.Deferred != tc.deferred || be.DeferredVia != tc.deferVia || be.Until.IsZero() == tc.deferDate {
				t.Errorf("StartIssue(%s) = %+v\nwant blockers %v via %q, deferred %t via %q, dated %t",
					tc.id, be, tc.want, tc.via, tc.deferred, tc.deferVia, tc.deferDate)
			}
			if is, err := s.GetIssue(ctx, tc.id); err != nil || is.Status == StatusInProgress || is.Assignee == "bob" {
				t.Errorf("after a refused start, %s = %+v, %v; want it untouched", tc.id, is, err)
			}
		})
	}
	assertGapless(t, s)
}

// An issue that is already in progress when a blocker is added is left
// alone: its session renews it, another of its principal's sessions
// takes it over, and anyone starts it again once its claim lapsed, as
// a session whose lease lapsed does.
func TestStartLeavesInProgressAlone(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	work := mustCreate(t, s, NewIssue{Title: "work"})
	if _, _, err := s.StartIssue(ctx, alice, work.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	blocker := mustCreate(t, s, NewIssue{Title: "late blocker"})
	if err := s.AddDep(ctx, alice, work.ID, blocker.ID, DepBlocks, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartIssue(ctx, alice, work.ID, 0, false); err != nil {
		t.Errorf("renewing an issue in progress, blocked since = %v, want it renewed", err)
	}
	other := alice
	other.Session = "sess-a2"
	if _, _, err := s.StartIssue(ctx, other, work.ID, 0, true); err != nil {
		t.Errorf("taking over an issue in progress, blocked since = %v, want it taken", err)
	}
}

// A gate still holds an issue against start, and a forced start, with
// its GateError: force overrides blockers and deferrals, never a gate.
func TestStartGateUnchanged(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	work := mustCreate(t, s, NewIssue{Title: "work"})
	mustGate(t, s, aliceCLI, NewGate{Title: "review", Blocks: work.ID, Approvers: []string{"carol"}})
	if _, _, err := s.StartIssue(ctx, bob, work.ID, 0, false); !gateErr(err, GateHeld) {
		t.Errorf("StartIssue behind a gate = %v, want a GateError (held)", err)
	}
	if _, _, err := s.ForceStartIssue(ctx, bobCLI, work.ID, 0, false); !gateErr(err, GateHeld) {
		t.Errorf("ForceStartIssue behind a gate = %v, want a GateError (held)", err)
	}
}

// A person at their own terminal starts a blocked or deferred issue
// with force, and the event says what was overridden. Anyone else is
// refused with a ForceError, whatever the issue, and changes nothing.
func TestForceStart(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	blocker := mustCreate(t, s, NewIssue{Title: "blocker"})
	later := time.Now().UTC().Add(time.Hour)
	free := mustCreate(t, s, NewIssue{Title: "free"})
	as := func(a Actor, k PrincipalKind) Actor {
		a.Kind = k
		return a
	}
	for _, tc := range []struct {
		name    string
		actor   Actor
		in      NewIssue
		block   bool
		refused bool
	}{
		{"a person at their own terminal, blocked", bobCLI, NewIssue{}, true, false},
		{"a person at their own terminal, deferred", as(bobCLI, KindPerson), NewIssue{DeferUntil: &later}, false, false},
		{"a person at their own terminal, nothing holding it", bobCLI, NewIssue{}, false, false},
		{"an agent's session", bob, NewIssue{}, true, true},
		{"an agent principal sending the session cli", as(bobCLI, KindAgent), NewIssue{}, true, true},
		{"a service principal sending the session cli", as(bobCLI, KindService), NewIssue{}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Title = tc.name
			id := mustCreate(t, s, tc.in).ID
			if tc.block {
				if err := s.AddDep(ctx, alice, id, blocker.ID, DepBlocks, ""); err != nil {
					t.Fatal(err)
				}
			}
			got, _, err := s.ForceStartIssue(ctx, tc.actor, id, 0, false)
			if tc.refused {
				fe, ok := errors.AsType[*ForceError](err)
				if !ok || !errors.Is(err, ErrForbidden) || fe.ID != id || fe.Actor != tc.actor.Principal || fe.Kind != tc.actor.Kind {
					t.Fatalf("ForceStartIssue by %+v = %v, want a ForceError wrapping ErrForbidden", tc.actor, err)
				}
				if is, err := s.GetIssue(ctx, id); err != nil || is.Status != StatusOpen {
					t.Errorf("after a refused force, %s = %+v, %v; want it open", id, is, err)
				}
				return
			}
			if err != nil || got.Status != StatusInProgress || got.Assignee != "bob" {
				t.Fatalf("ForceStartIssue = %+v, %v; want it in progress with bob", got, err)
			}
			evs, err := s.History(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			var after map[string]any
			if err := json.Unmarshal(evs[len(evs)-1].After, &after); err != nil {
				t.Fatal(err)
			}
			// The event's overrides: the issue's own blocker, its own
			// deferral, or neither.
			var want, rec [2]any
			if tc.block {
				want[0] = map[string]any{string(id): []any{string(blocker.ID)}}
			}
			if tc.in.DeferUntil != nil {
				want[1] = []any{string(id)}
			}
			rec[0], rec[1] = after["blockers_overridden"], after["deferrals_overridden"]
			if !reflect.DeepEqual(rec, want) {
				t.Errorf("the start's event has blockers_overridden, deferrals_overridden = %v, want %v", rec, want)
			}
		})
	}
	// Force names no issue to rank: it takes one by id.
	if _, _, err := s.ForceStartIssue(ctx, bobCLI, "", 0, false); !errors.Is(err, ErrInvalid) {
		t.Errorf("ForceStartIssue with no id = %v, want ErrInvalid", err)
	}
	if _, _, err := s.StartIssue(ctx, bob, free.ID, 0, false); err != nil {
		t.Errorf("StartIssue(free) = %v", err)
	}
	assertGapless(t, s)
}

// The refusal names at most MaxNamedBlockers blockers, in id order, and
// counts the rest.
func TestStartBlockedNamesSome(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	work := mustCreate(t, s, NewIssue{Title: "work"})
	var all []IssueID
	for i := range MaxNamedBlockers + 2 {
		b := mustCreate(t, s, NewIssue{Title: fmt.Sprintf("blocker %d", i)})
		if err := s.AddDep(ctx, alice, work.ID, b.ID, DepBlocks, ""); err != nil {
			t.Fatal(err)
		}
		all = append(all, b.ID)
	}
	slices.Sort(all)
	be := blockedErr(func() error { _, _, err := s.StartIssue(ctx, bob, work.ID, 0, false); return err }())
	if be == nil || !slices.Equal(be.Blockers, all[:MaxNamedBlockers]) || be.More != 2 {
		t.Errorf("StartIssue with %d blockers = %+v, want the first %d named and 2 more", len(all), be, MaxNamedBlockers)
	}
}

// A forced start records the holds of at most levels_per_forced_start
// levels, the nearest first, and counts the held levels past it in
// levels_not_recorded (rule 18); a level that holds nothing back is not
// one of them, and the start is never refused for the depth.
func TestForceStartRecordsLevelsUpToTheLimit(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSNFrom(t, projectTemplate), Options{Limits: Limits{ForcedStartLevels: 2}})
	ctx := t.Context()
	later := time.Now().UTC().Add(time.Hour)
	// level is what holds one level of a chain back: index 0 is the
	// issue started, and each next its parent.
	type level struct{ blocked, deferred bool }
	for _, tc := range []struct {
		name   string
		levels []level
		// recorded are the indexes of the levels recorded; notRecorded
		// the count past the limit, 0 for none.
		recorded    []int
		notRecorded int
	}{
		{name: "nothing holds it", levels: []level{{}, {}}},
		{name: "one level", levels: []level{{blocked: true}}, recorded: []int{0}},
		{name: "at the limit", levels: []level{{blocked: true}, {deferred: true}}, recorded: []int{0, 1}},
		{name: "levels that hold nothing are not counted", levels: []level{{blocked: true}, {}, {}, {deferred: true, blocked: true}}, recorded: []int{0, 3}},
		{name: "past the limit, the nearest kept",
			levels:   []level{{}, {blocked: true}, {}, {deferred: true, blocked: true}, {blocked: true}, {deferred: true}},
			recorded: []int{1, 3}, notRecorded: 2},
	} {
		ids := make([]IssueID, len(tc.levels))
		blockers := make([]string, len(tc.levels))
		var parent IssueID
		for i := len(tc.levels) - 1; i >= 0; i-- {
			in := NewIssue{Title: fmt.Sprintf("%s: level %d", tc.name, i), ParentID: parent}
			if i > 0 {
				in.Type = TypeEpic
			}
			if tc.levels[i].deferred {
				in.DeferUntil = &later
			}
			ids[i] = mustCreate(t, s, in).ID
			parent = ids[i]
			if tc.levels[i].blocked {
				b := mustCreate(t, s, NewIssue{Title: fmt.Sprintf("%s: blocker of level %d", tc.name, i)})
				if err := s.AddDep(ctx, alice, ids[i], b.ID, DepBlocks, ""); err != nil {
					t.Fatal(err)
				}
				blockers[i] = string(b.ID)
			}
		}
		if _, _, err := s.ForceStartIssue(ctx, bobCLI, ids[0], 0, false); err != nil {
			t.Errorf("%s: ForceStartIssue = %v", tc.name, err)
			continue
		}
		evs, err := s.History(ctx, ids[0])
		if err != nil {
			t.Fatal(err)
		}
		var after map[string]any
		if err := json.Unmarshal(evs[len(evs)-1].After, &after); err != nil {
			t.Fatal(err)
		}
		wantBlockers, wantDeferrals := map[string]any{}, []any{}
		for _, i := range tc.recorded {
			if tc.levels[i].blocked {
				wantBlockers[string(ids[i])] = []any{blockers[i]}
			}
			if tc.levels[i].deferred {
				wantDeferrals = append(wantDeferrals, string(ids[i]))
			}
		}
		got := func(key string, empty any) any {
			if v, ok := after[key]; ok {
				return v
			}
			return empty
		}
		if b, d := got("blockers_overridden", map[string]any{}), got("deferrals_overridden", []any{}); !reflect.DeepEqual(b, wantBlockers) || !reflect.DeepEqual(d, wantDeferrals) {
			t.Errorf("%s: the forced start recorded blockers %v and deferrals %v\nwant blockers %v and deferrals %v", tc.name, b, d, wantBlockers, wantDeferrals)
		}
		n, ok := after["levels_not_recorded"]
		switch {
		case tc.notRecorded == 0 && ok:
			t.Errorf("%s: the forced start recorded levels_not_recorded %v, want none", tc.name, n)
		case tc.notRecorded > 0 && n != float64(tc.notRecorded):
			t.Errorf("%s: the forced start recorded levels_not_recorded %v, want %d", tc.name, n, tc.notRecorded)
		}
	}
}

// A forced start records every hold it overrode, at every level and
// not only the nearest a refusal names: the blockers of the issue and of
// its parent, all of them past the five a refusal names, and both
// deferrals.
func TestForceStartRecordsEveryHold(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	later := time.Now().UTC().Add(time.Hour)
	blocker := func(title string) string {
		t.Helper()
		return string(mustCreate(t, s, NewIssue{Title: title}).ID)
	}
	epic := mustCreate(t, s, NewIssue{Title: "epic", Type: TypeEpic, DeferUntil: &later})
	var ofEpic []any
	for i := range MaxNamedBlockers + 2 {
		b := blocker(fmt.Sprintf("epic's blocker %d", i))
		if err := s.AddDep(ctx, alice, epic.ID, IssueID(b), DepBlocks, ""); err != nil {
			t.Fatal(err)
		}
		ofEpic = append(ofEpic, b)
	}
	slices.SortFunc(ofEpic, func(a, b any) int { return strings.Compare(a.(string), b.(string)) })
	child := mustCreate(t, s, NewIssue{Title: "child", ParentID: epic.ID, Status: StatusDeferred})
	own := blocker("child's blocker")
	if err := s.AddDep(ctx, alice, child.ID, IssueID(own), DepBlocks, ""); err != nil {
		t.Fatal(err)
	}

	// The refusal names the nearest level alone.
	be := blockedErr(func() error { _, _, err := s.StartIssue(ctx, bob, child.ID, 0, false); return err }())
	if be == nil || !slices.Equal(be.Blockers, []IssueID{IssueID(own)}) || be.Via != "" || !be.Deferred || be.DeferredVia != "" {
		t.Fatalf("StartIssue(child) = %+v, want the child's own blocker and deferral named", be)
	}
	if _, _, err := s.ForceStartIssue(ctx, bobCLI, child.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	evs, err := s.History(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	var after map[string]any
	if err := json.Unmarshal(evs[len(evs)-1].After, &after); err != nil {
		t.Fatal(err)
	}
	wantBlockers := map[string]any{string(child.ID): []any{own}, string(epic.ID): ofEpic}
	wantDeferrals := []any{string(child.ID), string(epic.ID)}
	if !reflect.DeepEqual(after["blockers_overridden"], wantBlockers) || !reflect.DeepEqual(after["deferrals_overridden"], wantDeferrals) {
		t.Errorf("the forced start recorded blockers %v and deferrals %v\nwant blockers %v and deferrals %v",
			after["blockers_overridden"], after["deferrals_overridden"], wantBlockers, wantDeferrals)
	}
}
