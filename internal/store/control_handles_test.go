package store

import (
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"
)

// rawConn is one connection to dsn's schema, around the store, for rows
// a test plants as an older binary wrote them.
func rawConn(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	d, err := ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	conn := testDB(t, dsn).sqlDB(d.Schema, 1)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// TestHandleMigrationListed: 0010 follows 0009 on the control schema
// and is not a project migration.
func TestHandleMigrationListed(t *testing.T) {
	t.Parallel()
	control, err := Migrations(true)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(control, "0010_principal_handles"); i < 1 || control[i-1] != "0009_coordinators" {
		t.Fatalf("Migrations(true) = %q, want 0010_principal_handles after 0009_coordinators", control)
	}
}

// Every principal has a handle, made once and kept (design §17.7,
// exit criterion I4): one made before the migration is given one by it,
// one made after by its insert, and no two are alike. A handle is never
// a principal's name, and whois's lookup finds the principal by it.
func TestPrincipalHandles(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	migrateControlPrefix(t, dsn, 9)
	conn := rawConn(t, dsn)
	at := time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO principals (name, state, created_by, created_at, updated_at, rev)
  VALUES ('alice', 'active', 'import', $1, $1, 1), ('bob', 'disabled', 'import', $1, $1, 1)`, at); err != nil {
		t.Fatal(err)
	}
	c := openControl(t, dsn, ControlOptions{})
	carol, err := c.AddPrincipal(t.Context(), dana, "carol", "")
	if err != nil || !ValidHandle(carol.Handle) {
		t.Fatalf("AddPrincipal(carol) = %+v, %v; want her row with its handle", carol, err)
	}

	seen := map[string]string{}
	for _, name := range []string{"alice", "bob", "carol"} {
		p, err := c.Principal(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		if !ValidHandle(p.Handle) || PrincipalPattern.MatchString(p.Handle) {
			t.Errorf("%s's handle is %q, want u: and 16 hex digits, never a name", name, p.Handle)
		}
		if other, ok := seen[p.Handle]; ok {
			t.Errorf("%s and %s share the handle %q", name, other, p.Handle)
		}
		seen[p.Handle] = name
		again, err := c.PrincipalByHandle(t.Context(), p.Handle)
		if err != nil || again.Name != name || again.Handle != p.Handle {
			t.Errorf("PrincipalByHandle(%s's) = %+v, %v", name, again, err)
		}
	}
	// A handle is kept: reopening, and changing the principal, leave it.
	before, _ := c.Principal(t.Context(), "bob")
	if _, err := c.EnablePrincipal(t.Context(), dana, "bob"); err != nil {
		t.Fatal(err)
	}
	after, err := openControl(t, dsn, ControlOptions{}).Principal(t.Context(), "bob")
	if err != nil || after.Handle != before.Handle {
		t.Errorf("bob's handle after enable and a reopen = %q, %v; want %q", after.Handle, err, before.Handle)
	}
	all, err := c.Principals(t.Context())
	if err != nil || len(all) != 3 || all[0].Handle == "" {
		t.Errorf("Principals = %+v, %v; want three, each with its handle", all, err)
	}

	for _, h := range []string{"u:0123456789abcdef", "alice", "p_0123456789abcdef", "u:0123", ""} {
		_, err := c.PrincipalByHandle(t.Context(), h)
		want := ErrNotFound
		if !ValidHandle(h) {
			want = ErrInvalid
		}
		if !errors.Is(err, want) {
			t.Errorf("PrincipalByHandle(%q) = %v, want %v", h, err, want)
		}
	}
}
