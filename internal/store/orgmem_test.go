package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/secretscan"
)

// The organization-memory mechanics run as server admins at a terminal:
// a write is a person's, from the session cli.
var (
	orgAlice = Actor{Principal: "alice", Session: proto.CLISession, Machine: "laptop-a"}
	orgBob   = Actor{Principal: "bob", Session: proto.CLISession, Machine: "laptop-b"}
	orgCarol = Actor{Principal: "carol", Session: proto.CLISession, Machine: "laptop-c"}
)

func openOrgStore(t *testing.T, opts ControlOptions) *Control {
	t.Helper()
	if opts.Admins == nil {
		opts.Admins = []string{"alice", "bob", "carol", "dana", "sam"}
	}
	return openControl(t, newDSN(t), opts)
}

// TestScopeKey is the pure check of the one server-wide key (design,
// organization-memory.md §2, §7). It takes no database.
func TestScopeKey(t *testing.T) {
	t.Parallel()
	if got := ServerScope(); !got.Valid() || got.Kind != "server" || got.ID != "" {
		t.Fatalf("ServerScope() = %+v, want kind server and an empty id", got)
	}
	for _, tc := range []struct {
		name string
		key  ScopeKey
		ok   bool
	}{
		{"server", ServerScope(), true},
		{"empty means unset, not a key", ScopeKey{}, false},
		{"server with an id", ScopeKey{Kind: "server", ID: "aries"}, false},
		{"project", ScopeKey{Kind: "project"}, false},
		{"team", ScopeKey{Kind: "team"}, false},
		{"user", ScopeKey{Kind: "user"}, false},
		{"other", ScopeKey{Kind: "org"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.key.Valid(); got != tc.ok {
				t.Errorf("ScopeKey%+v.Valid() = %v, want %v", tc.key, got, tc.ok)
			}
		})
	}
}

// TestOrgMigrationListed: 0008 follows 0007 on the control schema and is
// not a project migration.
func TestOrgMigrationListed(t *testing.T) {
	t.Parallel()
	control, err := Migrations(true)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(control, "0008_organization_memory"); i < 1 || control[i-1] != "0007_agent_principals" {
		t.Fatalf("Migrations(true) = %q, want 0008_organization_memory after 0007_agent_principals", control)
	}
	project, err := Migrations(false)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(project, "0008_organization_memory") {
		t.Fatalf("Migrations(false) = %q, want no organization memory migration", project)
	}
}

// TestOrgMemoryMigration opens a control schema stopped at an older
// release and checks that OpenControl applies 0008 (and 0007, from
// v0.9.0), leaves the five tables empty, and that the checks admit only
// kind note at the server scope key. From v0.9.1 a project schema beside
// it is still at 0004.
func TestOrgMemoryMigration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		through int
		first   string
		project bool
	}{
		{"from v0.9.1", 7, "0008_organization_memory", true},
		{"from v0.9.0", 6, "0007_agent_principals", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dsn := newDSN(t)
			migrateControlPrefix(t, dsn, tc.through)
			c := openControl(t, dsn, ControlOptions{})
			ctx := t.Context()
			db := testDB(t, dsn)
			d, err := ParseDSN(dsn)
			if err != nil {
				t.Fatal(err)
			}
			all, err := Migrations(true)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := db.Migrated(ctx, d.Schema, true); err != nil || got != len(all) {
				t.Fatalf("Migrated(control) = %d, %v; want %d", got, err, len(all))
			}
			var names []string
			rows, err := c.s.r.QueryContext(ctx, `SELECT name FROM control_migrations WHERE version > $1 ORDER BY version`, tc.through)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err != nil {
					t.Fatal(err)
				}
				names = append(names, name)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			// The migrations after through, each once and in order: those
			// of this release and every one added since.
			wantRan := all[tc.through:]
			if !slices.Equal(names, wantRan) || names[0] != tc.first {
				t.Fatalf("migrations after %d = %q, want %q", tc.through, names, wantRan)
			}
			for _, table := range []string{"settings", "org_memories", "org_memory_tags", "org_audience", "org_admins"} {
				if n := orgRows(t, c, table); n != 0 {
					t.Errorf("%s has %d rows after the migration, want 0", table, n)
				}
			}
			assertOrgChecks(t, c)
			if !tc.project {
				return
			}
			p := newProject(projA)
			if _, err := c.AddProject(ctx, dana, p); err != nil {
				t.Fatal(err)
			}
			if err := c.CreateSchema(ctx, dana, projA); err != nil {
				t.Fatal(err)
			}
			st, err := db.Open(ctx, p.Schema, Options{Prefix: p.Prefix, Admins: []string{"dana"}})
			if err != nil {
				t.Fatalf("open the project schema: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
			names, merr := Migrations(false)
			if merr != nil {
				t.Fatal(merr)
			}
			if got, err := db.Migrated(ctx, p.Schema, false); err != nil || got != len(names) {
				t.Errorf("project schema %s is at %d, %v; want %d, this binary's latest", p.Schema, got, err, len(names))
			}
		})
	}
}

// migrateControlPrefix applies the control migrations through version
// through, and no later, the way a v0.9.x binary left the schema.
func migrateControlPrefix(t *testing.T, dsn string, through int) {
	t.Helper()
	names, err := Migrations(true)
	if err != nil {
		t.Fatal(err)
	}
	if through < 1 || through > len(names) {
		t.Fatalf("through %d, want 1..%d", through, len(names))
	}
	before := fstest.MapFS{}
	for _, name := range names[:through] {
		b, err := fs.ReadFile(controlMigrationFiles, "controlmigrations/"+name+".sql")
		if err != nil {
			t.Fatal(err)
		}
		before["controlmigrations/"+name+".sql"] = &fstest.MapFile{Data: b}
	}
	old := controlSchema
	old.fsys = before
	db := testDB(t, dsn)
	d, err := ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	conn := db.sqlDB(d.Schema, 1)
	t.Cleanup(func() { _ = conn.Close() })
	if n, err := migrate(t.Context(), conn, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), old, true); err != nil || n != through {
		t.Fatalf("migrate through %d ran %d: %v", through, n, err)
	}
}

// orgRows counts the rows of a control table this test names.
func orgRows(t *testing.T, c *Control, table string) int {
	t.Helper()
	var n int
	if err := c.s.r.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM `+quoteIdent(table)).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// assertOrgChecks rolls back a transaction that tries the rows 0008
// must refuse, and one kind note that it must accept.
func assertOrgChecks(t *testing.T, c *Control) {
	t.Helper()
	tx, err := c.s.w.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	at := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	note := `INSERT INTO org_memories
  (id, scope_kind, scope_id, mem_key, body, kind, author, updated_by, created_at, updated_at, rev)
  VALUES ('m-note', 'server', '', 'k', 'body', 'note', 'alice', 'alice', $1, $1, 1)`
	if _, err := tx.ExecContext(t.Context(), note, at); err != nil {
		t.Errorf("kind note: %v, want it inserted", err)
	}
	refused := []string{
		`INSERT INTO org_memories (id, scope_kind, scope_id, mem_key, body, kind, author, updated_by, created_at, updated_at, rev)
  VALUES ('m-lesson', 'server', '', 'k2', 'body', 'lesson', 'alice', 'alice', NOW(), NOW(), 1)`,
		`INSERT INTO org_memories (id, scope_kind, scope_id, mem_key, body, kind, author, updated_by, created_at, updated_at, rev)
  VALUES ('m-scope', 'project', '', 'k3', 'body', 'note', 'alice', 'alice', NOW(), NOW(), 1)`,
		`INSERT INTO org_memories (id, scope_kind, scope_id, mem_key, body, kind, author, updated_by, created_at, updated_at, rev)
  VALUES ('m-id', 'server', 'aries', 'k4', 'body', 'note', 'alice', 'alice', NOW(), NOW(), 1)`,
		`INSERT INTO settings (scope_kind, scope_id, name, value, source, updated_at, rev)
  VALUES ('project', '', 'workflow', '{}', 'set', NOW(), 1)`,
		`INSERT INTO org_audience (scope_kind, scope_id, project, added_by, added_at, rev)
  VALUES ('team', '', 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', 'dana', NOW(), 1)`,
	}
	for _, stmt := range refused {
		if _, err := tx.ExecContext(t.Context(), stmt); err == nil {
			t.Errorf("accepted %s, want the check to refuse it", stmt)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func mustRememberOrg(t *testing.T, c *Control, a Actor, in NewOrgMemory) OrgMemory {
	t.Helper()
	m, err := c.RememberOrg(t.Context(), a, in)
	if err != nil {
		t.Fatalf("RememberOrg %s as %s: %v", in.Key, a.Principal, err)
	}
	return m
}

func orgEqual(a, b OrgMemory) bool {
	return a.ID == b.ID && a.Scope == b.Scope && a.Key == b.Key && a.Body == b.Body && slices.Equal(a.Tags, b.Tags) &&
		a.Kind == b.Kind && a.Pinned == b.Pinned && a.Author == b.Author && a.UpdatedBy == b.UpdatedBy &&
		a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt) && a.Rev == b.Rev
}

func clockOrg(t *testing.T) (*Control, *clock) {
	t.Helper()
	clk := &clock{t: time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)}
	return openOrgStore(t, ControlOptions{Now: clk.now}), clk
}

// A remember creates one note at rev 1, authored by the actor, and an
// empty kind is note. Keys compare byte for byte.
func TestRememberOrgCreates(t *testing.T) {
	t.Parallel()
	c, clk := clockOrg(t)
	m := mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: "deploy.window", Body: "Deploys go out on weekday mornings.",
		Tags: ptr([]string{"ops", "deploy", "ops"})})
	want := OrgMemory{ID: m.ID, Scope: ServerScope(), Key: "deploy.window", Body: "Deploys go out on weekday mornings.",
		Tags: []string{"deploy", "ops"}, Kind: OrgMemoryNote, Author: "alice", UpdatedBy: "alice",
		CreatedAt: clk.now(), UpdatedAt: clk.now(), Rev: 1}
	if m.ID == "" || len(m.ID) != 16 || !orgEqual(m, want) {
		t.Fatalf("RememberOrg = %+v\nwant        %+v", m, want)
	}
	got, more, err := c.RecallOrg(t.Context(), OrgMemoryQuery{Key: "deploy.window"})
	if err != nil || more != 0 || len(got) != 1 || !orgEqual(got[0], want) {
		t.Fatalf("RecallOrg by key = %+v, more %d, %v; want %+v", got, more, err, want)
	}
	other := mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: "Deploy.window", Body: "other case"})
	if other.ID == m.ID || other.Rev != 1 {
		t.Fatalf("a key that differs by case = %+v, want a second record", other)
	}
	evs, err := c.Events(t.Context(), 0, 0)
	if err != nil || len(evs) != 2 || evs[0].Op != OpMemoryCreate || evs[0].Target != MemoryTarget(m.ID) {
		t.Fatalf("events = %+v, %v; want memory.create of %s", evs, err, m.ID)
	}
	var st orgEventState
	if err := st.unmarshal(evs[0].After); err != nil || st.ScopeKind != "server" || st.ScopeID != "" || st.Key != m.Key ||
		st.Kind != "note" || st.Body != m.Body || !slices.Equal(st.Tags, m.Tags) || st.Rev != 1 {
		t.Fatalf("create after = %+v, %v; want the memory", st, err)
	}
	if len(evs[0].Before) != 0 {
		t.Errorf("create before = %s, want none", evs[0].Before)
	}
}

// orgEventState is an organization memory as its event records it.
type orgEventState struct {
	ScopeKind string   `json:"scope_kind"`
	ScopeID   string   `json:"scope_id"`
	Key       string   `json:"key"`
	Kind      string   `json:"kind"`
	Body      string   `json:"body"`
	Tags      []string `json:"tags"`
	Pinned    bool     `json:"pinned"`
	Rev       Rev      `json:"rev"`
}

func (s *orgEventState) unmarshal(b []byte) error {
	if len(b) == 0 {
		return errors.New("empty state")
	}
	return json.Unmarshal(b, s)
}

// A replace keeps what it omits, a stale rev conflicts naming the stored
// rev and who wrote it, and the same content writes nothing.
func TestRememberOrgReplace(t *testing.T) {
	t.Parallel()
	c, clk := clockOrg(t)
	ctx := t.Context()
	m := mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: "k", Body: "one", Tags: ptr([]string{"ops"}), Pinned: ptr(true)})
	clk.add(time.Hour)
	got := mustRememberOrg(t, c, orgBob, NewOrgMemory{Key: "k", Body: "two", Rev: m.Rev})
	if got.Body != "two" || !slices.Equal(got.Tags, []string{"ops"}) || !got.Pinned || got.Rev != 2 ||
		got.UpdatedBy != "bob" || got.Author != "alice" || !got.UpdatedAt.Equal(clk.now()) || got.Kind != OrgMemoryNote {
		t.Errorf("replace of the body = %+v, want body two, tags and pin kept, rev 2 by bob at %v", got, clk.now())
	}
	clk.add(time.Hour)
	pinned := mustRememberOrg(t, c, orgBob, NewOrgMemory{Key: "k", Body: "two", Pinned: ptr(false), Rev: got.Rev})
	if pinned.Pinned || pinned.Rev != 3 || !pinned.UpdatedAt.Equal(got.UpdatedAt) {
		t.Errorf("unpin through remember = %+v, want rev 3 with updated_at %v", pinned, got.UpdatedAt)
	}
	evs, err := c.Events(ctx, 0, 0)
	if err != nil || len(evs) != 3 || evs[2].Op != OpMemoryUnpin {
		t.Fatalf("events = %+v, %v; want the pin-only replace recorded as memory.unpin", evs, err)
	}
	seq := controlSeq(t, c)
	same, err := c.RememberOrg(ctx, orgBob, NewOrgMemory{Key: "k", Body: "two", Rev: pinned.Rev})
	if err != nil || same.Rev != pinned.Rev || controlSeq(t, c) != seq {
		t.Errorf("RememberOrg of what is stored = %+v, %v; want rev %d and no event", same, err, pinned.Rev)
	}
	_, err = c.RememberOrg(ctx, orgBob, NewOrgMemory{Key: "k", Body: "three", Rev: 1})
	var ce *OrgMemoryConflictError
	if !errors.As(err, &ce) || !errors.Is(err, ErrConflict) || ce.Current != pinned.Rev || ce.By != "bob" || ce.Rev != 1 {
		t.Errorf("stale rev = %v, want a conflict at rev %d by bob", err, pinned.Rev)
	}
	_, err = c.RememberOrg(ctx, orgBob, NewOrgMemory{Key: "k", Body: "again"})
	if !errors.As(err, &ce) || ce.Rev != 0 || ce.Current != pinned.Rev {
		t.Errorf("rev 0 on a live key = %v, want a conflict naming rev %d", err, pinned.Rev)
	}
}

// Forgetting leaves a tombstone the recall skips. Remembering the key
// again revives that row at the next rev. A forget's event ends with an
// empty body.
func TestOrgMemoryTombstoneAndRevive(t *testing.T) {
	t.Parallel()
	c, clk := clockOrg(t)
	ctx := t.Context()
	m := mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: "k", Body: "one", Tags: ptr([]string{"ops"}), Pinned: ptr(true)})
	clk.add(time.Minute)
	gone, err := c.ForgetOrg(ctx, orgBob, "k", m.Rev, "")
	if err != nil || gone.ID != m.ID || gone.Rev != 2 || gone.Body != "one" || gone.UpdatedBy != "bob" {
		t.Fatalf("ForgetOrg = %+v, %v; want the memory as it was, at rev 2 by bob", gone, err)
	}
	if got, _, err := c.RecallOrg(ctx, OrgMemoryQuery{Key: "k"}); err != nil || len(got) != 0 {
		t.Errorf("RecallOrg of a forgotten key = %+v, %v; want nothing", got, err)
	}
	if n := orgRows(t, c, "org_memories"); n != 1 {
		t.Errorf("org_memories has %d rows, want the tombstone kept", n)
	}
	if n := orgRows(t, c, "org_memory_tags"); n != 0 {
		t.Errorf("org_memory_tags has %d rows, want the tombstone's tags cleared", n)
	}
	evs, err := c.Events(ctx, 0, 0)
	if err != nil || len(evs) != 2 || evs[1].Op != OpMemoryForget || evs[1].Target != MemoryTarget(m.ID) {
		t.Fatalf("events = %+v, %v; want memory.forget", evs, err)
	}
	var after orgEventState
	if err := after.unmarshal(evs[1].After); err != nil || after.Body != "" || after.Pinned || len(after.Tags) != 0 || after.Rev != 2 || after.Key != "k" {
		t.Errorf("forget after = %+v, %v; want an empty body at rev 2", after, err)
	}
	_, err = c.ForgetOrg(ctx, orgBob, "k", 0, "")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("ForgetOrg of a tombstone = %v, want ErrNotFound", err)
	}
	_, err = c.PinOrg(ctx, orgBob, "k", true)
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("PinOrg of a tombstone = %v, want ErrNotFound", err)
	}
	clk.add(time.Minute)
	back := mustRememberOrg(t, c, orgCarol, NewOrgMemory{Key: "k", Body: "revived"})
	if back.ID != m.ID || back.Rev != 3 || back.Author != "carol" || back.UpdatedBy != "carol" ||
		!back.CreatedAt.Equal(clk.now()) || back.Kind != OrgMemoryNote || back.Pinned || len(back.Tags) != 0 {
		t.Errorf("revive = %+v, want id %s at rev 3 by carol, unpinned, with no tags", back, m.ID)
	}
	evs, err = c.Events(ctx, 0, 0)
	if err != nil || len(evs) != 3 || evs[2].Op != OpMemoryCreate {
		t.Fatalf("events after revive = %+v, %v; want memory.create", evs, err)
	}
}

// Tombstones count toward org_memories_per_scope. A new key at the cap
// deletes the author's oldest tombstones; live rows that fill it are
// refused, and replacing one is still allowed.
func TestOrgMemoryCap(t *testing.T) {
	t.Parallel()
	c := openOrgStore(t, ControlOptions{Limits: ControlLimits{OrgMemories: 3}})
	ctx := t.Context()
	rows := func(key string) int {
		t.Helper()
		var n int
		if err := c.s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_memories WHERE mem_key = $1`, key).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, k := range []string{"a", "b", "c"} {
		mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: k, Body: "x"})
	}
	if _, err := c.RememberOrg(ctx, orgAlice, NewOrgMemory{Key: "d", Body: "x"}); !errors.As(err, new(*OrgMemoryLimitError)) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("a live key past the cap = %v, want OrgMemoryLimitError", err)
	}
	var le *OrgMemoryLimitError
	_, err := c.RememberOrg(ctx, orgAlice, NewOrgMemory{Key: "d", Body: "x"})
	if !errors.As(err, &le) || le.Principal != "alice" || le.Max != 3 || strings.Contains(err.Error(), " d") {
		t.Errorf("cap error = %v, want alice at 3 and no key in the text", err)
	}
	for _, k := range []string{"a", "b"} {
		if _, err := c.ForgetOrg(ctx, orgAlice, k, 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: "d", Body: "x"})
	if rows("a") != 0 || rows("b") != 1 {
		t.Errorf("after a new key at the cap: %d rows for a, %d for b; want the oldest tombstone, a, deleted", rows("a"), rows("b"))
	}
	b := mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: "b", Body: "back"})
	if b.Rev != 3 || b.ID == "" {
		t.Errorf("revived b = %+v, want rev 3", b)
	}
	if _, err := c.RememberOrg(ctx, orgAlice, NewOrgMemory{Key: "c", Body: "replaced", Rev: 1}); err != nil {
		t.Errorf("replacing a live key at the cap: %v, want it allowed", err)
	}
	// Bob's memories are his own cap. The key is the scope's, so this one
	// is not alice's "a".
	if _, err := c.RememberOrg(ctx, orgBob, NewOrgMemory{Key: "bob", Body: "bob"}); err != nil {
		t.Errorf("bob's first memory at alice's cap: %v", err)
	}
}

// A secret in the key, body or a tag is refused, and the text is not in
// the error. Kind other than note is invalid. A body past the configured
// size is invalid. The project store refuses scope server and writes no row.
func TestOrgMemoryRefuses(t *testing.T) {
	t.Parallel()
	c := openOrgStore(t, ControlOptions{})
	ctx := t.Context()
	secret := "AKIA" + "FAKEFAKEFAKEFAKE"
	for _, tc := range []struct {
		name  string
		in    NewOrgMemory
		field string
		kind  secretscan.Kind
	}{
		{"body", NewOrgMemory{Key: "aws", Body: secret}, "body", secretscan.KindAWSAccessKey},
		{"key", NewOrgMemory{Key: secret, Body: "x"}, "key", secretscan.KindAWSAccessKey},
		{"tag", NewOrgMemory{Key: "aws", Body: "x", Tags: ptr([]string{secret})}, "tag", secretscan.KindAWSAccessKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.RememberOrg(ctx, orgAlice, tc.in)
			var se *SecretError
			if !errors.Is(err, ErrInvalid) || !errors.As(err, &se) || se.Field != tc.field || se.Kind != tc.kind {
				t.Fatalf("RememberOrg = %v, want a SecretError for %s %s", err, tc.field, tc.kind)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the error quotes the secret: %v", err)
			}
		})
	}
	if orgRows(t, c, "org_memories") != 0 {
		t.Error("a refused remember left a row")
	}
	for _, kind := range []OrgMemoryKind{"lesson", "Note", "policy"} {
		_, err := c.RememberOrg(ctx, orgAlice, NewOrgMemory{Key: "k", Body: "x", Kind: kind})
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "note") {
			t.Errorf("kind %q = %v, want ErrInvalid naming note", kind, err)
		}
	}
	small := openOrgStore(t, ControlOptions{MemoryLimits: Limits{MemoryBody: 8}})
	if _, err := small.RememberOrg(ctx, orgAlice, NewOrgMemory{Key: "k", Body: "0123456789"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a body past memory_body_bytes = %v, want ErrInvalid", err)
	}
	if _, err := c.RememberOrg(ctx, orgAlice, NewOrgMemory{Scope: ScopeKey{Kind: "project"}, Key: "k", Body: "x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("scope project = %v, want ErrInvalid", err)
	}
	if _, err := c.RememberOrg(ctx, orgAlice, NewOrgMemory{Key: "k", Body: "short"}); err != nil {
		t.Errorf("a short note = %v", err)
	}

	s := newStore(t)
	before := 0
	if err := s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remember(ctx, orgAlice, NewMemory{Scope: "server", Key: "k", Body: "x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Store.Remember scope server = %v, want ErrInvalid", err)
	}
	var after int
	if err := s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("memories has %d rows, want %d: scope server wrote a project row", after, before)
	}
}

// A repeated remember or forget with the same idempotency key returns
// the first id and rev and writes nothing.
func TestOrgMemoryIdempotency(t *testing.T) {
	t.Parallel()
	c := openOrgStore(t, ControlOptions{})
	ctx := t.Context()
	in := NewOrgMemory{Key: "k", Body: "b", IdempotencyKey: "mcp-1"}
	first := mustRememberOrg(t, c, orgAlice, in)
	seq := controlSeq(t, c)
	again, err := c.RememberOrg(ctx, orgAlice, in)
	want := OrgMemory{ID: first.ID, Scope: ServerScope(), Key: "k", Rev: first.Rev}
	if err != nil || !orgEqual(again, want) || controlSeq(t, c) != seq {
		t.Fatalf("a repeated remember = %+v, %v; want %+v and nothing written", again, err, want)
	}
	var ie *IdemError
	if _, err := c.RememberOrg(ctx, orgAlice, NewOrgMemory{Key: "k2", Body: "b", IdempotencyKey: "mcp-1"}); !errors.As(err, &ie) {
		t.Errorf("the key reused for another remember = %v, want an IdemError", err)
	}
	same := NewOrgMemory{Key: "k", Body: "b", Rev: first.Rev, IdempotencyKey: "mcp-3"}
	for range 2 {
		got, err := c.RememberOrg(ctx, orgAlice, same)
		if err != nil || got.Rev != first.Rev || controlSeq(t, c) != seq {
			t.Fatalf("RememberOrg of what is stored = rev %d, %v; want rev %d and nothing written", got.Rev, err, first.Rev)
		}
	}
	gone, err := c.ForgetOrg(ctx, orgAlice, "k", 0, "mcp-2")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := c.ForgetOrg(ctx, orgAlice, "k", 0, "mcp-2"); err != nil || again.ID != gone.ID || again.Rev != gone.Rev || again.Body != "" {
		t.Errorf("a repeated forget = %+v, %v; want id %s rev %d and no body", again, err, gone.ID, gone.Rev)
	}
	if controlSeq(t, c) == seq {
		t.Error("the forget recorded no event")
	}
}

// Timestamps come from the control clock. A pin raises rev and leaves
// updated_at. Recall and the pinned read order pinned first, then newest.
func TestOrgMemoryClockAndRecall(t *testing.T) {
	t.Parallel()
	c, clk := clockOrg(t)
	ctx := t.Context()
	old := mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: "old", Body: "first"})
	if !old.CreatedAt.Equal(clk.now()) || !old.UpdatedAt.Equal(clk.now()) {
		t.Fatalf("created at %v, want the clock %v", old.CreatedAt, clk.now())
	}
	clk.add(time.Hour)
	newer := mustRememberOrg(t, c, orgAlice, NewOrgMemory{Key: "new", Body: "second"})
	clk.add(time.Hour)
	pinned, err := c.PinOrg(ctx, orgBob, "old", true)
	if err != nil || !pinned.Pinned || pinned.Rev != 2 || pinned.UpdatedBy != "bob" || !pinned.UpdatedAt.Equal(old.UpdatedAt) {
		t.Fatalf("PinOrg = %+v, %v; want pinned at rev 2 by bob, updated at %v", pinned, err, old.UpdatedAt)
	}
	evs, err := c.Events(ctx, 0, 0)
	if err != nil || evs[len(evs)-1].Op != OpMemoryPin {
		t.Fatalf("last event = %+v, %v; want memory.pin", evs, err)
	}
	if again, err := c.PinOrg(ctx, orgBob, "old", true); err != nil || again.Rev != pinned.Rev {
		t.Errorf("pinning a pinned memory = %+v, %v; want no change", again, err)
	}
	got, _, err := c.RecallOrg(ctx, OrgMemoryQuery{})
	if err != nil || len(got) != 2 || got[0].Key != "old" || got[1].Key != "new" {
		t.Fatalf("RecallOrg = %s, %v; want old (pinned) then new", orgKeys(got), err)
	}
	if !newer.UpdatedAt.After(old.UpdatedAt) {
		t.Fatalf("newer updated_at %v, old %v", newer.UpdatedAt, old.UpdatedAt)
	}
	pinnedOnly, err := c.PinnedOrg(ctx, 1)
	if err != nil || len(pinnedOnly) != 1 || pinnedOnly[0].Key != "old" {
		t.Fatalf("PinnedOrg(1) = %+v, %v; want the one pinned note", pinnedOnly, err)
	}
	if none, err := c.PinnedOrg(ctx, 0); err != nil || len(none) != 0 {
		t.Errorf("PinnedOrg(0) = %+v, %v; want none", none, err)
	}
	found, _, err := c.RecallOrg(ctx, OrgMemoryQuery{Text: "SEC", Tag: "", Limit: 10})
	if err != nil || len(found) != 1 || found[0].Key != "new" {
		t.Errorf("RecallOrg text sec = %s, %v; want new", orgKeys(found), err)
	}
}

func orgKeys(ms []OrgMemory) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Key
	}
	return out
}

// Two creates of one new key: one commits, and the other conflicts.
func TestRememberOrgConcurrentCreates(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	cs := make([]*Control, raceStores)
	for i := range cs {
		cs[i] = openControl(t, dsn, ControlOptions{MaxAttempts: 50, Admins: []string{"alice", "bob", "carol", "dana", "sam"}})
	}
	errs := make([]error, raceWriters)
	var wg sync.WaitGroup
	for w := range raceWriters {
		wg.Go(func() {
			_, errs[w] = cs[w%raceStores].RememberOrg(t.Context(), orgAlice, NewOrgMemory{Key: "shared", Body: fmt.Sprintf("writer %d", w)})
		})
	}
	wg.Wait()
	assertOneWinner(t, errs)
	got, _, err := cs[0].RecallOrg(t.Context(), OrgMemoryQuery{Key: "shared"})
	if err != nil || len(got) != 1 || got[0].Rev != 1 {
		t.Fatalf("RecallOrg(shared) = %+v, %v; want the one row at rev 1", got, err)
	}
}

// A create whose insert waits on another transaction's uncommitted row
// of the same key, and finds the key taken once that commits, retries
// and then refuses as a create of a live key does.
// TestRememberOrgConcurrentCreates reaches insertOrg's duplicate branch
// only when its writers happen to race; here a transaction outside the
// store holds the row until the store's insert waits on it, every run.
// The subtest "one attempt" is the one that pins that branch: with one
// attempt the store gives up with the errRetry the branch wraps. The
// subtest "retries" would pass without the branch, since retryable
// retries any duplicate key; it checks what the retry then returns.
func TestRememberOrgCreateRetriesOnATakenKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		attempts int
	}{
		{"retries", 0},
		{"one attempt", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dsn := newDSNFrom(t, controlTemplate)
			c := openControl(t, dsn, ControlOptions{MaxAttempts: tc.attempts, Admins: []string{"alice", "bob"}})
			// The write below ends before the store closes, on every path:
			// this cleanup runs after the held transaction's rollback, which
			// frees the write if it still waits, and before the close.
			var wg sync.WaitGroup
			t.Cleanup(wg.Wait)
			var retries atomic.Int32
			// Set before the store's first write, so no attempt reads it unsynchronized.
			c.s.beforeRetry = func(context.Context) error {
				retries.Add(1)
				return nil
			}

			db, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tx.Rollback() })
			var holder int
			if err := tx.QueryRowContext(t.Context(), `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
				t.Fatal(err)
			}
			at := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO org_memories
  (id, scope_kind, scope_id, mem_key, body, kind, author, updated_by, created_at, updated_at, rev)
  VALUES ('m-held', 'server', '', 'shared', 'held', 'note', 'bob', 'bob', $1, $1, 1)`, at); err != nil {
				t.Fatalf("hold the key: %v", err)
			}

			done := make(chan error, 1)
			wg.Go(func() {
				_, err := c.RememberOrg(t.Context(), orgAlice, NewOrgMemory{Key: "shared", Body: "alice's"})
				done <- err
			})
			waitBlockedBy(t, db, holder, done)
			if err := tx.Commit(); err != nil {
				t.Fatalf("commit the held key: %v", err)
			}
			err = <-done

			if tc.attempts == 1 {
				if !errors.Is(err, ErrConflict) {
					t.Errorf("RememberOrg = %v, want ErrConflict: the store gave up", err)
				}
				if !errors.Is(err, errRetry) {
					t.Errorf("RememberOrg = %v, want errRetry: insertOrg's duplicate branch", err)
				}
				if !isDuplicate(err) {
					t.Errorf("RememberOrg = %v, want the duplicate key's SQLSTATE 23505", err)
				}
				if n := retries.Load(); n != 0 {
					t.Errorf("retried %d times with one attempt, want 0", n)
				}
			} else {
				var conflict *OrgMemoryConflictError
				if !errors.As(err, &conflict) || conflict.Current != 1 || conflict.By != "bob" {
					t.Fatalf("RememberOrg = %v, want an *OrgMemoryConflictError at rev 1 by bob", err)
				}
				if n := retries.Load(); n != 1 {
					t.Errorf("retried %d times, want 1", n)
				}
			}
			got, _, err := c.RecallOrg(t.Context(), OrgMemoryQuery{Key: "shared"})
			if err != nil || len(got) != 1 || got[0].ID != "m-held" || got[0].Body != "held" {
				t.Fatalf("RecallOrg(shared) = %+v, %v; want only the held row", got, err)
			}
		})
	}
}

// waitBlockedBy waits until a backend waits on a lock that holder's
// backend holds, as pg_stat_activity shows it. It fails the test if done
// receives first: the write it waits for ended without waiting.
func waitBlockedBy(t *testing.T, db *sql.DB, holder int, done <-chan error) {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(30 * time.Second)
	for {
		var waiting bool
		if err := db.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
  WHERE wait_event_type = 'Lock' AND $1 = ANY (pg_blocking_pids(pid)))`, holder).Scan(&waiting); err != nil {
			t.Fatalf("read pg_stat_activity: %v", err)
		}
		if waiting {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("the write ended without waiting on the held key: %v", err)
		case <-timeout:
			t.Fatal("no backend waited on the held key within 30s")
		case <-tick.C:
		}
	}
}
