package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// madeNames stands in for a control store's index of handles in a
// project store's tests: every principal of rowNames has a row, and so
// a handle, and carol stands for a name the log kept with no row behind
// it (a bd import's author, a config file's admin). openStore gives it to
// every test that names no Names of its own, so the whole suite runs
// with the log keeping handles.
type madeNames struct{ byHandle sync.Map }

var testNames = &madeNames{}

func (f *madeNames) Handle(name string) (string, bool) {
	if !rowNames[name] {
		// carol, and any name that is not a principal's, such as an
		// issue's id under a state's to.
		return "", false
	}
	sum := sha256.Sum256([]byte(name))
	h := "u:" + hex.EncodeToString(sum[:8])
	f.byHandle.Store(h, name)
	return h, true
}

func (f *madeNames) HandleName(h string) (string, bool) {
	name, ok := f.byHandle.Load(h)
	if !ok {
		return "", false
	}
	return name.(string), true //nolint:forcetypeassert // only strings are stored
}

// rowNames are the principals of the store's tests that have a row in
// testNames, and so a handle: no state may keep one of them by name.
var rowNames = map[string]bool{
	"alice": true, "bob": true, "dana": true, "erin": true, "frank": true, "hal": true, "ivy": true, "mallory": true,
	"sam": true, "victor": true, "zed": true, "worker": true, "svc": true, "ci-example": true, "ci-other": true, "bot": true,
	"importer": true,
}

// textKeys are the keys of states whose values are text a person or a
// client wrote, which a principal's name may be the whole of by chance.
var textKeys = map[string]bool{
	"title": true, "body": true, "design": true, "acceptance": true, "notes": true, "note": true, "text": true,
	"reason": true, "close_reason": true, "key": true, "label": true, "account": true, "harness": true, "model": true,
	"session": true, "machine": true, "next": true, "branch": true,
}

// anyPair is one "key":"value" of a compact state.
var anyPair = regexp.MustCompile(`"([a-z_]+)":"([a-z][a-z0-9._-]*)"`)

// anyList is one "key":["value",...] of strings of a compact state, and
// listElem one of its strings.
var (
	anyList  = regexp.MustCompile(`"([a-z_]+)":\[("[^"\\]*"(?:,"[^"\\]*")*)\]`)
	listElem = regexp.MustCompile(`"([^"\\]*)"`)
)

// checkStatesKeepNoName is TestStatesKeepNoName, run at the end of every
// test whose store keeps handles: it fails when an event's state keeps a
// principal with a row by name under a key, which means the key is
// missing from stateKeys.
func checkStatesKeepNoName(t testing.TB, s *Store) {
	t.Helper()
	rows, err := s.r.QueryContext(context.WithoutCancel(t.Context()), `SELECT seq, op, COALESCE(CAST(before_state AS TEXT), ''), COALESCE(CAST(after_state AS TEXT), '') FROM events`)
	if err != nil {
		return // the test closed the store itself, or its database is gone
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var seq int64
		var op, before, after string
		if err := rows.Scan(&seq, &op, &before, &after); err != nil {
			t.Errorf("read states: %v", err)
			return
		}
		for _, m := range anyPair.FindAllStringSubmatch(before+after, -1) {
			if rowNames[m[2]] && !textKeys[m[1]] {
				t.Errorf("event %d (%s) keeps %s by name under %q: add the key to stateKeys, or to textKeys if it is text", seq, op, m[2], m[1])
			}
		}
		for _, m := range anyList.FindAllStringSubmatch(before+after, -1) {
			for _, e := range listElem.FindAllStringSubmatch(m[2], -1) {
				if rowNames[e[1]] {
					t.Errorf("event %d (%s) keeps %s by name in the list %q: add the key to listKeys", seq, op, e[1], m[1])
				}
			}
		}
	}
}

// TestStatesKeepNoName: a state keeps a principal's handle under every
// key that names one, and reads back as its name. checkStatesKeepNoName
// runs the same check at the end of every store test.
func TestStatesKeepNoName(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	is := mustCreate(t, s, NewIssue{Title: "states"})
	if _, err := s.UpdateIssue(ctx, alice, is.ID, is.Rev, IssuePatch{Assignee: new("bob")}); err != nil {
		t.Fatal(err)
	}
	raw := rawColumn(t, s, `SELECT CAST(after_state AS TEXT) FROM events WHERE target = '`+string(is.ID)+`' ORDER BY seq`)
	joined := strings.Join(raw, "\n")
	if !strings.Contains(joined, handleOf(t, "bob")) || strings.Contains(joined, `"bob"`) || strings.Contains(joined, `"alice"`) {
		t.Errorf("the states keep %s; want bob's and alice's handles, never their names", joined)
	}
	hist, err := s.History(ctx, is.ID)
	if err != nil || len(hist) != 2 || !strings.Contains(string(hist[1].After), `"assignee":"bob"`) || strings.Contains(string(hist[0].After), "u:") {
		t.Errorf("History = %+v, %v; want the names back", hist, err)
	}
}

// A list of principals in a state keeps each one's handle too: a gate's
// approvers, a plan's principals and the workflow's ci and approvers. A
// role, and a name with no row, stay as written. What reads the states
// gives the names back: history, and the workflow's ci list, which says
// who may report a required check.
func TestStateListsKeepHandles(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	w, err := proto.ParseWorkflow([]byte(`{"version": 1, "ci": ["ci-example", "carol"], "types": {
  "default": {"acceptance": [{"text": "Merged", "check": "landed"}], "checks": ["landed"]},
  "epic": {"approve": {"approvers": ["bob", "@admins"]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	mustSetWorkflow(t, s, w)
	held := mustCreate(t, s, NewIssue{Title: "held"})
	g, err := s.AddGate(ctx, alice, NewGate{Kind: GateHuman, Blocks: held.ID, Approvers: []string{"bob", proto.RoleAdmins}})
	if err != nil {
		t.Fatal(err)
	}
	mustSetPlan(t, s, NewPlan{Name: "team", From: month("2026-09"), Fee: 10_000_000, Seats: 2, Principals: []string{"alice", "carol"}})

	raw := strings.Join(rawColumn(t, s, `SELECT CAST(after_state AS TEXT) FROM events WHERE after_state IS NOT NULL`), "\n")
	for _, want := range []string{
		`"ci":["` + handleOf(t, "ci-example") + `","carol"]`,
		`"approvers":["` + handleOf(t, "bob") + `","@admins"]`,
		`"principals":["` + handleOf(t, "alice") + `","carol"]`,
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("the states keep\n%s\nwant %s", raw, want)
		}
	}
	hist, err := s.History(ctx, g.ID)
	if err != nil || len(hist) == 0 || !strings.Contains(string(hist[len(hist)-1].After), `"approvers":["bob","@admins"]`) {
		t.Errorf("History of the gate = %+v, %v; want its approvers by name", hist, err)
	}
	is := mustCreate(t, s, NewIssue{Title: "governed"})
	req, err := requiredChecks(ctx, s.r, s.names, is.ID)
	if err != nil || len(req) != 1 || !slices.Equal(req[0].ci, []string{"ci-example", "carol"}) {
		t.Errorf("requiredChecks = %+v, %v; want landed, reported by ci-example or carol by name", req, err)
	}
}

// Text that is a handle, or that holds what looks like a principal's
// key and name, is a person's text, not a principal: a state keeps it
// as written and reads it back so, in history and in a conflict.
func TestStatesLeaveTextAlone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	alices := handleOf(t, "alice")
	escaped := `see "to":"alice" and "assignee":"bob"`
	is := mustCreate(t, s, NewIssue{Title: alices, Body: escaped})
	raw := strings.Join(rawColumn(t, s, `SELECT CAST(after_state AS TEXT) FROM events WHERE target = '`+string(is.ID)+`'`), "\n")
	if !strings.Contains(raw, `"title":"`+alices+`"`) || !strings.Contains(raw, `\"to\":\"alice\"`) {
		t.Errorf("the create keeps %s; want the title and the body as written", raw)
	}
	hist, err := s.History(ctx, is.ID)
	if err != nil || len(hist) != 1 || !strings.Contains(string(hist[0].After), `"title":"`+alices+`"`) {
		t.Errorf("History = %+v, %v; want the title, a handle, read back as written", hist, err)
	}

	// bob makes another issue's title alice's handle; alice's update
	// from before parks a conflict whose theirs is that text.
	other := mustCreate(t, s, NewIssue{Title: "plain"})
	if _, err := s.UpdateIssue(ctx, bob, other.ID, other.Rev, IssuePatch{Title: new(alices)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MergeIssue(ctx, alice, other.ID, other.Rev, IssuePatch{Title: new("mine")}); err != nil {
		t.Fatal(err)
	}
	cs, _, err := s.Conflicts(ctx, ConflictFilter{Issue: other.ID})
	if err != nil || len(cs) != 1 || cs[0].Theirs != alices {
		t.Errorf("Conflicts = %+v, %v; want one on the title, theirs the handle as written", cs, err)
	}
}

// The migration's keys are its own, frozen when it was written: a key
// added to stateKeys later changes what a new event keeps, never what
// migration 0009 or 0012 does.
func TestStateMigrationKeysAreFrozen(t *testing.T) {
	t.Parallel()
	for _, k := range stateKeysAtMigration {
		if !slices.Contains(stateKeys, k) {
			t.Errorf("stateKeys lost %q, which the migration rewrote: a key may be added, never removed, or what it wrote would not read back", k)
		}
	}
	for _, k := range listKeysAtMigration {
		if !slices.Contains(listKeys, k) {
			t.Errorf("listKeys lost %q, which the migration rewrote: a key may be added, never removed", k)
		}
	}
}

// noNames is a Names that knows nobody: a store with it keeps names, as
// one on a server of one project does.
type noNames struct{}

func (noNames) Handle(string) (string, bool)     { return "", false }
func (noNames) HandleName(string) (string, bool) { return "", false }

// handleOf is a principal's handle in the tests' Names.
func handleOf(t *testing.T, name string) string {
	t.Helper()
	h, ok := testNames.Handle(name)
	if !ok {
		t.Fatalf("%s has no handle", name)
	}
	return h
}

// rawPrincipals reads what the event log keeps as each event's
// principal, oldest first.
func rawPrincipals(t *testing.T, s *Store, target string) []string {
	t.Helper()
	rows, err := s.r.QueryContext(t.Context(), `SELECT principal FROM events WHERE target = $1 ORDER BY seq`, target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// With Names, an event keeps its principal's handle (exit criterion
// I4), and what reads the log gives the name back: history, digest's
// --by, the workflow's setter, and the idempotent replay of a write. A
// principal with no row, and a reserved one, are kept as names.
func TestEventsKeepHandles(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, newDSNFrom(t, projectTemplate), Options{Names: testNames})
	carol := Actor{Principal: "carol", Session: "sess-c", Machine: "laptop-c"}

	first, err := s.Create(ctx, alice, NewIssue{Title: "handles", IdempotencyKey: "k-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateIssue(ctx, carol, NewIssue{Title: "carol has no row"}); err != nil {
		t.Fatal(err)
	}
	if got := rawPrincipals(t, s, string(first.ID)); len(got) != 1 || got[0] != handleOf(t, "alice") {
		t.Errorf("the log keeps %q for alice's create, want her handle %q", got, handleOf(t, "alice"))
	}
	// The same key gives back the first result: the lookup finds the
	// handle it was stored under.
	again, err := s.Create(ctx, alice, NewIssue{Title: "handles", IdempotencyKey: "k-1"})
	if err != nil || again.ID != first.ID {
		t.Errorf("a retried create = %+v, %v; want %s again", again.ID, err, first.ID)
	}

	hist, err := s.History(ctx, first.ID)
	if err != nil || len(hist) != 1 || hist[0].Actor.Principal != "alice" {
		t.Errorf("History = %+v, %v; want one event by alice", hist, err)
	}
	page, err := s.HistoryPage(ctx, first.ID, "", 10)
	if err != nil || len(page.Events) != 1 || page.Events[0].Actor.Principal != "alice" {
		t.Errorf("HistoryPage = %+v, %v; want one event by alice", page, err)
	}
	all, err := s.Events(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if ValidHandle(e.Actor.Principal) {
			t.Errorf("Events gives event %d's principal as %q, a handle", e.Seq, e.Actor.Principal)
		}
	}

	d, err := s.Digest(ctx, DigestFilter{Window: time.Hour, By: "alice"})
	if err != nil || d.Events != 1 || len(d.Created.Items) != 1 || d.Created.Items[0].By != "alice" {
		t.Errorf("Digest --by alice = %d events, created %+v, %v; want her one create", d.Events, d.Created.Items, err)
	}
	if d, err := s.Digest(ctx, DigestFilter{Window: time.Hour, By: "carol"}); err != nil || d.Events != 1 {
		t.Errorf("Digest --by carol = %d events, %v; want hers, kept under her name", d.Events, err)
	}

	if _, _, err := s.SetWorkflow(ctx, danaAdminCLI, proto.Workflow{Version: 1}, 0); err != nil {
		t.Fatal(err)
	}
	if w, err := s.Workflow(ctx); err != nil || w.SetBy != "dana" {
		t.Errorf("Workflow().SetBy = %q, %v; want dana", w.SetBy, err)
	}
	if got := rawPrincipals(t, s, WorkflowTarget); len(got) != 1 || got[0] != handleOf(t, "dana") {
		t.Errorf("the log keeps %q for dana's workflow, want her handle", got)
	}
}

// An event a name was kept for, before its principal had a row (the
// rewrite leaves such a name), is still found by the name once the
// principal has one.
func TestEventsKeptByNameStillMatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// A Names of its own: its log keeps a name, as it should, which
	// checkStatesKeepNoName would refuse.
	s := openStore(t, newDSNFrom(t, projectTemplate), Options{Names: &madeNames{}})
	is, err := s.CreateIssue(ctx, alice, NewIssue{Title: "before handles"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.ExecContext(ctx, `UPDATE events SET principal = 'alice' WHERE target = $1`, string(is.ID)); err != nil {
		t.Fatal(err)
	}
	if got := rawPrincipals(t, s, string(is.ID)); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("the log keeps %q, want the name a store without Names wrote", got)
	}
	if d, err := s.Digest(ctx, DigestFilter{Window: time.Hour, By: "alice"}); err != nil || d.Events != 1 {
		t.Errorf("Digest --by alice = %d events, %v; want the one kept by name", d.Events, err)
	}
	hist, err := s.History(ctx, is.ID)
	if err != nil || len(hist) != 1 || hist[0].Actor.Principal != "alice" {
		t.Errorf("History = %+v, %v; want alice", hist, err)
	}
}
