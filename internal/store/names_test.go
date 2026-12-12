package store

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// madeNames stands in for a control store's index of handles in a
// project store's tests: every principal has a row, and so a handle,
// but carol, who stands for a name the log kept with no row behind it
// (a bd import's author, a config file's admin). openStore gives it to
// every test that names no Names of its own, so the whole suite runs
// with the log keeping handles.
type madeNames struct{ byHandle sync.Map }

var testNames = &madeNames{}

func (f *madeNames) Handle(name string) (string, bool) {
	if name == "carol" || name == "" {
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
	if got := rawPrincipals(t, s, string(first.Issue.ID)); len(got) != 1 || got[0] != handleOf(t, "alice") {
		t.Errorf("the log keeps %q for alice's create, want her handle %q", got, handleOf(t, "alice"))
	}
	// The same key gives back the first result: the lookup finds the
	// handle it was stored under.
	again, err := s.Create(ctx, alice, NewIssue{Title: "handles", IdempotencyKey: "k-1"})
	if err != nil || again.Issue.ID != first.Issue.ID {
		t.Errorf("a retried create = %+v, %v; want %s again", again.Issue.ID, err, first.Issue.ID)
	}

	hist, err := s.History(ctx, first.Issue.ID)
	if err != nil || len(hist) != 1 || hist[0].Actor.Principal != "alice" {
		t.Errorf("History = %+v, %v; want one event by alice", hist, err)
	}
	page, err := s.HistoryPage(ctx, first.Issue.ID, "", 10)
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

// An event a name was kept for, before its principal had a row or
// before the log was rewritten, is still found by the name.
func TestEventsKeptByNameStillMatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dsn := newDSNFrom(t, projectTemplate)
	before := openStore(t, dsn, Options{Names: noNames{}})
	is, err := before.CreateIssue(ctx, alice, NewIssue{Title: "before handles"})
	if err != nil {
		t.Fatal(err)
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, dsn, Options{Names: testNames})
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
