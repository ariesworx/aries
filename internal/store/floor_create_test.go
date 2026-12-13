package store

import (
	"context"
	"slices"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// floorDoc is a server workflow: one required check, a review, an
// approval, a close-out line, a ci principal, and one acceptance item.
func floorDoc(t *testing.T) proto.Workflow {
	t.Helper()
	w, err := proto.ParseWorkflow([]byte(`{"version":1,"ci":["ci-floor"],"types":{"default":{
		"acceptance":["Server item"],
		"checks":["landed"],
		"review":{"approvers":["bob"]},
		"approve":{"approvers":["carol"]},
		"closeout":["Server close-out"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// addingDoc is a project workflow that keeps the floor's required lines
// and adds its own.
func addingDoc(t *testing.T) proto.Workflow {
	t.Helper()
	w, err := proto.ParseWorkflow([]byte(`{"version":1,"ci":["ci-floor","ci-extra"],"types":{"default":{
		"acceptance":["Server item","Project item"],
		"checks":["landed","build"],
		"review":{"approvers":["bob","erin"]},
		"approve":{"approvers":["carol"]},
		"closeout":["Server close-out","Project close-out"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func checksOf(t *testing.T, s *Store, id IssueID) ([]requiredCheck, error) {
	t.Helper()
	tx, end, err := s.beginRead(t.Context())
	if err != nil {
		return nil, err
	}
	defer end()
	return requiredChecks(t.Context(), tx, s.names, id)
}

func openFloorStore(t *testing.T, current func() (proto.Workflow, int64)) *Store {
	t.Helper()
	return openStore(t, newDSN(t), Options{ServerFloor: func(context.Context) (proto.Workflow, int64, error) {
		w, rev := current()
		return w, rev, nil
	}})
}

// Create merges the server floor into a new issue. No server document
// leaves the project workflow as it is. An empty project document gets
// the floor. A project document adds to it, without a second copy of a
// line it already has. An issue created before the floor was set is
// unchanged.
func TestCreateMergesServerFloor(t *testing.T) {
	t.Parallel()
	var doc proto.Workflow
	var rev int64
	s := openFloorStore(t, func() (proto.Workflow, int64) { return doc, rev })
	ctx := t.Context()

	// No server document: the project's own workflow, and its stamp
	// names that rev alone.
	mustSetWorkflow(t, s, addingDoc(t))
	own := mustCreate(t, s, NewIssue{Title: "project only", Acceptance: "- mine"})
	if got := itemTexts(t, s, own.ID); !slices.Equal(got, []string{"mine", "Server item", "Project item"}) {
		t.Fatalf("no server document: items %q", got)
	}
	stamp, ok := stampOf(t, s, own.ID, OpIssueCreate)
	if !ok || stamp.Server != 0 || stamp.Applied != nil || stamp.Type != "default" {
		t.Fatalf("no server document: stamp %+v, %v", stamp, ok)
	}
	if lines, err := s.Closeout(ctx, own.ID); err != nil || !slices.Equal(lines, []string{"Server close-out", "Project close-out"}) {
		t.Fatalf("no server document: close-out %q, %v; want the project document's lines", lines, err)
	}

	// Existing issue, then a floor is set: the issue stays as it was.
	doc, rev = floorDoc(t), 3
	if got := itemTexts(t, s, own.ID); !slices.Equal(got, []string{"mine", "Server item", "Project item"}) {
		t.Fatalf("after the floor is set, the existing issue's items = %q", got)
	}
	if lines, err := s.Closeout(ctx, own.ID); err != nil || !slices.Equal(lines, []string{"Server close-out", "Project close-out"}) {
		t.Fatalf("after the floor is set, the existing issue's close-out = %q, %v", lines, err)
	}
	checks, err := checksOf(t, s, own.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 2 || checks[0].check != "landed" || checks[1].check != "build" || !slices.Equal(checks[0].ci, []string{"ci-floor", "ci-extra"}) {
		t.Fatalf("existing issue's checks = %+v, want the project document's two, unchanged", checks)
	}

	// Empty project document: drop the project workflow by using a fresh
	// store, with only the floor.
	bare := openFloorStore(t, func() (proto.Workflow, int64) { return floorDoc(t), 3 })
	fresh, err := bare.Create(ctx, alice, NewIssue{Title: "from the floor", Acceptance: "- Server item"})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemTexts(t, bare, fresh.ID); !slices.Equal(got, []string{"Server item"}) || fresh.Items != 0 {
		t.Fatalf("empty project document, text already has the item: %q, added %d", got, fresh.Items)
	}
	again, err := bare.Create(ctx, alice, NewIssue{Title: "from the floor, new"})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemTexts(t, bare, again.ID); !slices.Equal(got, []string{"Server item"}) || again.Items != 1 {
		t.Fatalf("empty project document: items %q, added %d", got, again.Items)
	}
	fst, ok := stampOf(t, bare, again.ID, OpIssueCreate)
	if !ok || fst.Server != 3 || fst.Rev != 0 || fst.Type != "default" || fst.Applied == nil ||
		!slices.Equal(fst.Applied.Types["default"].Checks, []string{"landed"}) || !slices.Equal(fst.Applied.CI, []string{"ci-floor"}) {
		t.Fatalf("floor stamp = %+v, %v", fst, ok)
	}
	if lines, err := bare.Closeout(ctx, again.ID); err != nil || !slices.Equal(lines, []string{"Server close-out"}) {
		t.Fatalf("floor close-out = %q, %v", lines, err)
	}
	fchecks, err := checksOf(t, bare, again.ID)
	if err != nil || len(fchecks) != 1 || fchecks[0].check != "landed" || !slices.Equal(fchecks[0].ci, []string{"ci-floor"}) {
		t.Fatalf("floor checks = %+v, %v", fchecks, err)
	}
	gates, err := bare.Gates(ctx, GateFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var review, approve *Gate
	for i := range gates {
		g := &gates[i]
		switch {
		case g.Subject == again.ID:
			review = g
		case slices.Contains(g.Holds, again.ID):
			approve = g
		}
	}
	if review == nil || !slices.Equal(review.Approvers, []string{"bob"}) {
		t.Fatalf("review gate = %+v, want bob", review)
	}
	if approve == nil || !slices.Equal(approve.Approvers, []string{"carol"}) {
		t.Fatalf("approval gate = %+v, want carol", approve)
	}

	// A project document adds to the floor. Repeated lines stay once.
	with := openFloorStore(t, func() (proto.Workflow, int64) { return floorDoc(t), 4 })
	mustSetWorkflow(t, with, addingDoc(t))
	added, err := with.Create(ctx, alice, NewIssue{Title: "adds", Acceptance: "- Server item"})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemTexts(t, with, added.ID); !slices.Equal(got, []string{"Server item", "Project item"}) || added.Items != 1 {
		t.Fatalf("added items %q, added %d", got, added.Items)
	}
	if lines, err := with.Closeout(ctx, added.ID); err != nil || !slices.Equal(lines, []string{"Server close-out", "Project close-out"}) {
		t.Fatalf("added close-out %q, %v", lines, err)
	}
	achecks, err := checksOf(t, with, added.ID)
	if err != nil || len(achecks) != 2 || achecks[0].check != "landed" || achecks[1].check != "build" {
		t.Fatalf("added checks = %+v, %v", achecks, err)
	}
	if !slices.Equal(achecks[0].ci, []string{"ci-floor", "ci-extra"}) {
		t.Fatalf("added ci = %v", achecks[0].ci)
	}
	gates, err = with.Gates(ctx, GateFilter{})
	if err != nil {
		t.Fatal(err)
	}
	review, approve = nil, nil
	for i := range gates {
		g := &gates[i]
		switch {
		case g.Subject == added.ID:
			review = g
		case slices.Contains(g.Holds, added.ID):
			approve = g
		}
	}
	if review == nil || !slices.Equal(review.Approvers, []string{"bob", "erin"}) {
		t.Fatalf("added review = %+v", review)
	}
	if approve == nil || !slices.Equal(approve.Approvers, []string{"carol"}) {
		t.Fatalf("added approval = %+v", approve)
	}
}
