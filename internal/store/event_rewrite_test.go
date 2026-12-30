package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// TestEventHandlesMigrationListed: 0008 is the project set's next, and
// 0011 the control set's, each with its Go step and no statement.
func TestEventHandlesMigrationListed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		control     bool
		name, after string
		sc          schema
	}{
		{false, "0008_event_handles", "0007_message_body", projectSchema},
		{false, "0009_state_handles", "0008_event_handles", projectSchema},
		{true, "0011_event_handles", "0010_principal_handles", controlSchema},
		{true, "0012_state_handles", "0011_event_handles", controlSchema},
		{false, "0010_state_lists", "0009_state_handles", projectSchema},
		{true, "0013_state_lists", "0012_state_handles", controlSchema},
	} {
		names, err := Migrations(tc.control)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.Index(names, tc.name); i < 1 || names[i-1] != tc.after {
			t.Errorf("Migrations(%v) = %q, want %s after %s", tc.control, names, tc.name, tc.after)
		}
		if tc.sc.steps[tc.name] == nil {
			t.Errorf("%s has no step", tc.name)
		}
		ms, err := loadMigrations(tc.sc.fsys, tc.sc.dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.name == tc.name && len(m.stmts) != 0 {
				t.Errorf("%s has statements %q; its work is its step's", tc.name, m.stmts)
			}
		}
		// Every step names a migration that exists.
		for name := range tc.sc.steps {
			if !slices.Contains(names, name) {
				t.Errorf("step %s has no migration", name)
			}
		}
	}
}

// hashMachine stands in for record_machine: hash with a key.
func hashMachine(name string) (string, error) {
	return "m_" + strings.Repeat("0", 16-len(name)%16) + strings.Repeat("a", len(name)%16), nil
}

// rawColumn reads one column of a table, sorted.
func rawColumn(t *testing.T, s *Store, query string) []string {
	t.Helper()
	got, err := queryStrings(t.Context(), s.r, query)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	return got
}

// rewindEventHandles makes dsn's project schema as a binary before
// migrations 0008 to 0010 left it, with what a store that keeps names
// wrote: none has a statement, so their rows are all that tells the
// two apart. 0011 to 0013 follow them, and their index and table go
// with their rows; 0013's epoch stays, which its rerun keeps.
func rewindEventHandles(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.w.ExecContext(t.Context(), `DELETE FROM schema_migrations
  WHERE name IN ('0008_event_handles', '0009_state_handles', '0010_state_lists', '0011_idem_results', '0012_subscriptions', '0013_log_epoch')`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP INDEX events_idem_kept`, `DROP TABLE subscriptions`} {
		if _, err := s.w.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// A project's migration 0008 rewrites what the schema holds from before
// it (exit criterion I4): each event's principal to its handle, but a
// reserved name and one with no row, and every stored machine as
// record_machine says, the claims' and the registry's with the log's.
// What reads the log after it, and the claims and keys from before it,
// still work: history and digest name alice, her idempotency key gives
// back its result, and her session, now known by its machine's stand-in,
// still holds its claim.
func TestEventHandlesMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dsn := newDSNFrom(t, projectTemplate)
	before := openStore(t, dsn, Options{Names: noNames{}})
	laptop := Actor{Principal: "alice", Session: "sess-a", Machine: "alices-macbook"}
	carol := Actor{Principal: "carol", Session: "sess-c", Machine: "unknown"}
	first, err := before.Create(ctx, laptop, NewIssue{Title: "from before", IdempotencyKey: "k-before"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := before.StartIssue(ctx, laptop, first.ID, time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if _, err := before.CreateIssue(ctx, carol, NewIssue{Title: "carol has no row"}); err != nil {
		t.Fatal(err)
	}
	if got := rawColumn(t, before, `SELECT DISTINCT principal FROM events`); !slices.Equal(got, []string{"alice", "carol"}) {
		t.Fatalf("before the migration the log keeps %q, want the names", got)
	}
	// The registry's row, which the server writes as a session connects.
	if _, err := before.w.ExecContext(ctx, `INSERT INTO agents (principal, session, machine, harness, started, last_seen, rev)
  VALUES ('alice', 'sess-a', 'alices-macbook', '', $1, $1, 1), ('carol', 'sess-c', 'unknown', '', $1, $1, 1)`, before.now()); err != nil {
		t.Fatal(err)
	}
	// Text that looks like a principal's key and name, which the
	// migration leaves as written.
	escaped := `see "to":"alice" and "assignee":"bob"`
	texty, err := before.CreateIssue(ctx, laptop, NewIssue{Title: "text", Body: escaped})
	if err != nil {
		t.Fatal(err)
	}
	// A lock she holds, and her place in another's queue behind bob.
	hold, err := before.AcquireLock(ctx, laptop, LockAcquire{Name: "train", Capacity: 1, Lease: time.Hour})
	if err != nil || hold.Held == nil {
		t.Fatalf("acquire = %+v, %v", hold, err)
	}
	if _, err := before.AcquireLock(ctx, bob, LockAcquire{Name: "pool", Capacity: 1, Lease: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if place, err := before.AcquireLock(ctx, laptop, LockAcquire{Name: "pool", Capacity: 1, Lease: time.Hour, Wait: true}); err != nil || place.Position != 1 {
		t.Fatalf("wait = %+v, %v", place, err)
	}
	rewindEventHandles(t, before)

	s := openStore(t, dsn, Options{RecordMachine: hashMachine})
	if got := s.Migrated(); got != 6 {
		t.Errorf("the open ran %d migrations, want 0008 to 0013", got)
	}
	// The states from before name their principals by handle too: the
	// create's created_by and the start's assignee; carol, with no row,
	// keeps her name.
	states := strings.Join(rawColumn(t, s, `SELECT COALESCE(CAST(before_state AS TEXT), '') || CAST(after_state AS TEXT) FROM events WHERE after_state IS NOT NULL`), "\n")
	if h := handleOf(t, "alice"); strings.Contains(states, `"alice"`) || !strings.Contains(states, `"created_by":"`+h+`"`) ||
		!strings.Contains(states, `"assignee":"`+h+`"`) || !strings.Contains(states, `"created_by":"carol"`) || strings.Contains(states, "alices-macbook") {
		t.Errorf("the states from before keep %s; want alice's handle and her machine's stand-in", states)
	}
	alices := handleOf(t, "alice")
	wantPrincipals := []string{"carol", alices, handleOf(t, "bob")}
	slices.Sort(wantPrincipals)
	if got := rawColumn(t, s, `SELECT DISTINCT principal FROM events`); !slices.Equal(got, wantPrincipals) {
		t.Errorf("after the migration the log keeps %q, want alice's and bob's handles and carol's name", got)
	}
	stand, _ := hashMachine("alices-macbook")
	bobs, _ := hashMachine(bob.Machine)
	sorted := func(ms ...string) []string { slices.Sort(ms); return slices.Compact(ms) }
	for table, want := range map[string][]string{
		"events":       sorted(stand, bobs, "unknown"),
		"claims":       {stand},
		"agents":       sorted(stand, "unknown"),
		"lock_holders": sorted(stand, bobs),
		"lock_waiters": {stand},
	} {
		if got := rawColumn(t, s, `SELECT DISTINCT machine FROM `+table+` WHERE machine IS NOT NULL`); !slices.Equal(got, want) {
			t.Errorf("%s keeps the machines %q, want %q", table, got, want)
		}
	}

	if got, err := s.GetIssue(ctx, texty.ID); err != nil || got.Body != escaped {
		t.Errorf("the text issue's body = %q, %v", got.Body, err)
	}
	textState := strings.Join(rawColumn(t, s, `SELECT CAST(after_state AS TEXT) FROM events WHERE target = '`+string(texty.ID)+`'`), "")
	if !strings.Contains(textState, `\"to\":\"alice\" and \"assignee\":\"bob\"`) {
		t.Errorf("the migration changed text in a state: %s", textState)
	}
	hist, err := s.History(ctx, first.ID)
	if err != nil || len(hist) == 0 || hist[0].Actor.Principal != "alice" || hist[0].Actor.Machine != stand ||
		!strings.Contains(string(hist[0].After), `"created_by":"alice"`) {
		t.Errorf("History = %+v, %v; want alice on %s, and her name in the create's state", hist, err, stand)
	}
	hers := len(rawColumn(t, s, `SELECT CAST(seq AS TEXT) FROM events WHERE principal = '`+alices+`'`))
	if d, err := s.Digest(ctx, DigestFilter{Window: time.Hour, By: "alice"}); err != nil || d.Events != hers {
		t.Errorf("Digest --by alice = %d events, %v; want her %d", d.Events, err, hers)
	}
	again, err := s.Create(ctx, laptop, NewIssue{Title: "from before", IdempotencyKey: "k-before"})
	if err != nil || again.ID != first.ID {
		t.Errorf("the key from before the migration = %s, %v; want %s again", again.ID, err, first.ID)
	}
	// The server keeps the machine's stand-in from the upgrade on; her
	// session's claim, made before, is still hers.
	hashed := Actor{Principal: "alice", Session: "sess-a", Machine: stand}
	renewed, err := s.RenewClaims(ctx, hashed, time.Hour, false, nil)
	if err != nil || len(renewed) != 1 || renewed[0].Issue != first.ID {
		t.Errorf("RenewClaims by her session after the upgrade = %+v, %v; want her claim on %s", renewed, err, first.ID)
	}
	// A holder is its machine too: the session known by the stand-in is
	// still the one that took the claim, holds the lock and waits.
	if _, _, err := s.StartIssue(ctx, hashed, first.ID, time.Hour, false); err != nil {
		t.Errorf("start of her own claim after the upgrade = %v; want it hers", err)
	}
	if _, err := s.RenewLock(ctx, hashed, "train", hold.Held.Epoch, time.Hour); err != nil {
		t.Errorf("renewal of her lock's hold after the upgrade = %v", err)
	}
	if again, err := s.AcquireLock(ctx, hashed, LockAcquire{Name: "pool", Capacity: 1, Lease: time.Hour, Wait: true}); err != nil || again.Position != 1 {
		t.Errorf("waiting again after the upgrade = %+v, %v; want her one place, 1", again, err)
	}
	if got := rawPrincipals(t, s, string(first.ID)); got[len(got)-1] != alices {
		t.Errorf("an event after the migration keeps %q, want her handle", got[len(got)-1])
	}
}

// The states are rewritten a batch at a time, every batch, with one
// statement each and the store told of its progress after each, which
// the daemon passes on to systemd.
func TestStateHandlesMigrationBatches(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dsn := newDSNFrom(t, projectTemplate)
	before := openStore(t, dsn, Options{Names: noNames{}})
	if _, err := before.w.ExecContext(ctx, `INSERT INTO events (seq, at, principal, session, machine, op, target, after_state)
  SELECT g, $1, 'alice', 's', 'alices-macbook', 'issue.update', 'tst-batch', CAST('{"assignee":"alice"}' AS JSON)
  FROM generate_series(1, 2500) g`, before.now()); err != nil {
		t.Fatal(err)
	}
	rewindEventHandles(t, before)
	var batches int
	s := openStore(t, dsn, Options{RecordMachine: hashMachine, Progress: func() { batches++ }})
	if got := rawColumn(t, s, `SELECT DISTINCT CAST(after_state AS TEXT) FROM events`); !slices.Equal(got, []string{`{"assignee":"` + handleOf(t, "alice") + `"}`}) {
		t.Errorf("after the migration the states are %q, want every one alice's handle", got)
	}
	if batches != 6 {
		t.Errorf("progress was told %d times for 2500 events, want 6, once a batch of 1000 for each of 0009 and 0010", batches)
	}
}

// record_machine: hash with no key refuses the migration, with its fix,
// and leaves the schema as it was; with no names and no recorder, as on
// a server of one project, the migration runs and changes nothing.
func TestEventHandlesMigrationRefusesAndKeeps(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dsn := newDSNFrom(t, projectTemplate)
	before := openStore(t, dsn, Options{Names: noNames{}})
	laptop := Actor{Principal: "alice", Session: "sess-a", Machine: "alices-macbook"}
	if _, err := before.CreateIssue(ctx, laptop, NewIssue{Title: "from before"}); err != nil {
		t.Fatal(err)
	}
	rewindEventHandles(t, before)

	noKey := errors.New("record_machine is hash and there is no key; fix: set telemetry: principals_key")
	d, err := ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = testDB(t, dsn).Open(ctx, d.Schema, Options{Prefix: "tst", Names: testNames,
		RecordMachine: func(string) (string, error) { return "", noKey }})
	if !errors.Is(err, noKey) || !strings.Contains(err.Error(), "0008_event_handles") {
		t.Fatalf("open with no key = %v; want the migration refused with %v", err, noKey)
	}

	s := openStore(t, dsn, Options{Names: noNames{}})
	if got := s.Migrated(); got != 6 {
		t.Errorf("the open after the refusal ran %d migrations, want 0008 to 0013", got)
	}
	if got := rawColumn(t, s, `SELECT DISTINCT principal FROM events`); !slices.Equal(got, []string{"alice"}) {
		t.Errorf("with no names the log keeps %q, want alice's name", got)
	}
	if got := rawColumn(t, s, `SELECT DISTINCT machine FROM events`); !slices.Equal(got, []string{"alices-macbook"}) {
		t.Errorf("with no recorder the log keeps the machines %q, want the name", got)
	}
}

// The control store's migration 0011 rewrites its own log the same way,
// from its principals' handles, and every machine it keeps: its log's,
// a key's and a sign-in's. A server admin of the config file with no
// row keeps the name.
func TestControlEventHandlesMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dsn := newDSN(t)
	migrateControlPrefix(t, dsn, 10)
	conn := rawConn(t, dsn)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := conn.ExecContext(ctx, `INSERT INTO principals (name, state, created_by, created_at, updated_at, rev)
  VALUES ('bob', 'active', 'dana', $1, $1, 1)`, at); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO events (seq, at, principal, session, machine, op, target, after_state)
  VALUES (1, $1, 'dana', 's-d', 'danas-laptop', 'principal.add', 'bob', '{"name":"bob","state":"active","created_by":"dana"}'),
         (2, $1, 'bob', 's-b', 'bobs-desktop', 'key.add', 'SHA256:x', '{"principal":"bob","added_by":"bob","machine":"bobs-desktop"}'),
         (3, $1, 'import', 'control-init', 'unknown', 'project.add', 'p', NULL)`, at); err != nil {
		t.Fatal(err)
	}
	c := openControl(t, dsn, ControlOptions{RecordMachine: hashMachine})
	bobs, ok := c.Handle("bob")
	if !ok {
		t.Fatal("bob has no handle")
	}
	if got := rawColumn(t, c.s, `SELECT principal FROM events`); !slices.Equal(got, []string{"dana", "import", bobs}) {
		t.Errorf("the control log keeps %q, want bob's handle and the names of dana, who has no row, and import", got)
	}
	d, _ := hashMachine("danas-laptop")
	b, _ := hashMachine("bobs-desktop")
	want := []string{d, b, "unknown"}
	slices.Sort(want)
	if got := rawColumn(t, c.s, `SELECT machine FROM events`); !slices.Equal(got, want) {
		t.Errorf("the control log keeps the machines %q, want %q", got, want)
	}
	states := rawColumn(t, c.s, `SELECT CAST(after_state AS TEXT) FROM events WHERE after_state IS NOT NULL`)
	wantStates := []string{
		`{"name":"` + bobs + `","state":"active","created_by":"dana"}`,
		`{"principal":"` + bobs + `","added_by":"` + bobs + `","machine":"` + b + `"}`,
	}
	slices.Sort(wantStates)
	if !slices.Equal(states, wantStates) {
		t.Errorf("the control log's states = %q, want %q: bob's handle, dana's name and the machine's stand-in", states, wantStates)
	}
	evs, err := c.Events(ctx, 0, 10)
	if err != nil || len(evs) != 3 || evs[1].Actor.Principal != "bob" || string(evs[0].After) != `{"name":"bob","state":"active","created_by":"dana"}` {
		t.Errorf("Events = %+v, %v; want bob by name, in the actor and the states", evs, err)
	}
}

// A project's migration 0010 rewrites the lists of principals in the
// states from before it (decided by the maintainer, 13 Dec 2026): a
// gate's approvers, a plan's principals and the workflow's ci list keep
// each principal's handle, a role and a name with no row stay, and what
// reads them gives the names back.
func TestStateListsMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dsn := newDSNFrom(t, projectTemplate)
	before := openStore(t, dsn, Options{Names: noNames{}})
	w, err := proto.ParseWorkflow([]byte(`{"version": 1, "ci": ["ci-example", "carol"], "types": {
  "default": {"acceptance": [{"text": "Merged", "check": "landed"}], "checks": ["landed"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := before.SetWorkflow(ctx, danaAdminCLI, w, 0); err != nil {
		t.Fatal(err)
	}
	held, err := before.CreateIssue(ctx, alice, NewIssue{Title: "held"})
	if err != nil {
		t.Fatal(err)
	}
	g, err := before.AddGate(ctx, alice, NewGate{Kind: GateHuman, Blocks: held.ID, Approvers: []string{"bob", proto.RoleAdmins}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := before.SetPlan(ctx, dana, NewPlan{Name: "team", From: month("2026-09"), Fee: 1, Seats: 2, Principals: []string{"alice", "carol"}}); err != nil {
		t.Fatal(err)
	}
	rewindEventHandles(t, before)

	s := openStore(t, dsn, Options{RecordMachine: hashMachine})
	raw := strings.Join(rawColumn(t, s, `SELECT CAST(after_state AS TEXT) FROM events WHERE after_state IS NOT NULL`), "\n")
	for _, want := range []string{
		`"ci":["` + handleOf(t, "ci-example") + `","carol"]`,
		`"approvers":["` + handleOf(t, "bob") + `","@admins"]`,
		`"principals":["` + handleOf(t, "alice") + `","carol"]`,
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("after the migration the states keep\n%s\nwant %s", raw, want)
		}
	}
	hist, err := s.History(ctx, g.ID)
	if err != nil || len(hist) == 0 || !strings.Contains(string(hist[len(hist)-1].After), `"approvers":["bob","@admins"]`) {
		t.Errorf("History of the gate = %+v, %v; want its approvers by name", hist, err)
	}
	is, err := s.CreateIssue(ctx, alice, NewIssue{Title: "governed"})
	if err != nil {
		t.Fatal(err)
	}
	if req, err := requiredChecks(ctx, s.r, s.names, is.ID); err != nil || len(req) != 1 || !slices.Equal(req[0].ci, []string{"ci-example", "carol"}) {
		t.Errorf("requiredChecks = %+v, %v; want landed, reported by ci-example or carol by name", req, err)
	}
}

// The control store's migration 0013 rewrites the lists in its states
// as the project's 0010 does: the organization's workflow's ci list.
func TestControlStateListsMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dsn := newDSN(t)
	migrateControlPrefix(t, dsn, 10)
	conn := rawConn(t, dsn)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := conn.ExecContext(ctx, `INSERT INTO principals (name, state, created_by, created_at, updated_at, rev)
  VALUES ('bob', 'active', 'dana', $1, $1, 1)`, at); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO events (seq, at, principal, session, machine, op, target, after_state)
  VALUES (1, $1, 'import', 'control-init', 'unknown', 'workflow.set', 'workflow', '{"rev":1,"workflow":{"version":1,"ci":["bob","dana"]}}')`, at); err != nil {
		t.Fatal(err)
	}
	c := openControl(t, dsn, ControlOptions{RecordMachine: hashMachine})
	bobs, ok := c.Handle("bob")
	if !ok {
		t.Fatal("bob has no handle")
	}
	want := `{"rev":1,"workflow":{"version":1,"ci":["` + bobs + `","dana"]}}`
	if got := rawColumn(t, c.s, `SELECT CAST(after_state AS TEXT) FROM events`); !slices.Equal(got, []string{want}) {
		t.Errorf("the control log's states = %q, want %q: bob's handle and dana's name, who has no row", got, want)
	}
	evs, err := c.Events(ctx, 0, 10)
	if err != nil || len(evs) != 1 || !strings.Contains(string(evs[0].After), `"ci":["bob","dana"]`) {
		t.Errorf("Events = %+v, %v; want the ci list by name", evs, err)
	}
}

// A project's log records that it keeps handles (review of #490): an
// open with Names records it, rewriting first a log a server of one
// project kept by name, so that no path leaves names behind; an open
// with none, and RewriteMachines, leave it unrecorded; RewriteHandles
// records it.
func TestHandlesRecorded(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	recorded := func(t *testing.T, s *Store) bool {
		t.Helper()
		done, err := s.HandlesRewritten(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	t.Run("a new schema", func(t *testing.T) {
		t.Parallel()
		if s := openStore(t, newDSN(t), Options{}); !recorded(t, s) {
			t.Error("a schema migrated with Names is not recorded as keeping handles")
		}
	})
	t.Run("a one project's schema, opened with Names", func(t *testing.T) {
		t.Parallel()
		dsn := newDSNFrom(t, projectTemplate)
		one := openStore(t, dsn, Options{Names: noNames{}})
		mustCreate(t, one, NewIssue{})
		if err := one.RewriteMachines(ctx); err != nil {
			t.Fatal(err)
		}
		if recorded(t, one) {
			t.Fatal("a store with no Names recorded its log as keeping handles")
		}
		if err := one.Close(); err != nil {
			t.Fatal(err)
		}
		s := openStore(t, dsn, Options{})
		if got, want := rawColumn(t, s, `SELECT DISTINCT principal FROM events`), []string{handleOf(t, "alice")}; !slices.Equal(got, want) {
			t.Errorf("after an open with Names the log keeps %q, want %q", got, want)
		}
		if !recorded(t, s) {
			t.Error("the open with Names did not record the rewrite")
		}
	})
	t.Run("back to one project, and to many again", func(t *testing.T) {
		t.Parallel()
		dsn := newDSN(t)
		many := openStore(t, dsn, Options{})
		if !recorded(t, many) {
			t.Fatal("a schema migrated with Names is not recorded as keeping handles")
		}
		if err := many.Close(); err != nil {
			t.Fatal(err)
		}
		one := openStore(t, dsn, Options{Names: noNames{}})
		if recorded(t, one) {
			t.Error("a store opened with no Names kept the record, though it writes names")
		}
		mustCreate(t, one, NewIssue{})
		if err := one.Close(); err != nil {
			t.Fatal(err)
		}
		again := openStore(t, dsn, Options{})
		if got, want := rawColumn(t, again, `SELECT DISTINCT principal FROM events`), []string{handleOf(t, "alice")}; !slices.Equal(got, want) {
			t.Errorf("back with Names the log keeps %q, want %q", got, want)
		}
		if !recorded(t, again) {
			t.Error("the open with Names did not record the rewrite again")
		}
	})
	t.Run("RewriteHandles", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, newDSNFrom(t, projectTemplate), Options{Names: noNames{}})
		mustCreate(t, s, NewIssue{})
		if err := s.RewriteHandles(ctx, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("RewriteHandles with no names = %v, want ErrInvalid", err)
		}
		if err := s.RewriteHandles(ctx, testNames); err != nil {
			t.Fatal(err)
		}
		if got, want := rawColumn(t, s, `SELECT DISTINCT principal FROM events`), []string{handleOf(t, "alice")}; !slices.Equal(got, want) {
			t.Errorf("after RewriteHandles the log keeps %q, want %q", got, want)
		}
		if !recorded(t, s) {
			t.Error("RewriteHandles did not record the rewrite")
		}
	})
}

func isServed(err error) bool {
	_, ok := errors.AsType[*ServedError](err)
	return ok
}

// RewriteHandles writes as a write does (rule 5): a store that lost its
// schema's lock to another is refused, and changes nothing.
func TestRewriteHandlesChecksTheLock(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	first, second := openDB(t, dsn, DBOptions{}), openDB(t, dsn, DBOptions{})
	makeSchema(t, dsn, "web")
	s := openIn(t, first, "web", Options{})
	killLockHolder(t, dsn, "web")
	openIn(t, second, "web", Options{})
	for name, rewrite := range map[string]func(context.Context) error{
		"RewriteHandles":  func(ctx context.Context) error { return s.RewriteHandles(ctx, testNames) },
		"RewriteMachines": s.RewriteMachines,
	} {
		if err := rewrite(t.Context()); !isServed(err) {
			t.Errorf("%s after the store lost web's lock = %v, want a *ServedError", name, err)
		}
	}
}
