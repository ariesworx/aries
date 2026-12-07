package pgtest

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// madeTable is a Template that makes one table, counting its builds.
func madeTable(name string, builds *atomic.Int32) *Template {
	return &Template{Name: name, Build: func(ctx context.Context, dsn string) error {
		builds.Add(1)
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		_, err = db.ExecContext(ctx, "CREATE TABLE made (id INT PRIMARY KEY)")
		return err
	}}
}

// A database made from a template holds what the template's Build made,
// owned by User, and is a database of its own: what one copy writes the
// next does not see. Build runs once on a server however many copies
// are made, at once or in turn.
func TestNewDatabaseFrom(t *testing.T) {
	t.Parallel()
	s := startOrSkip(t)
	var builds atomic.Int32
	tpl := madeTable("tpl_made", &builds)
	var wg sync.WaitGroup
	dsns := make([]string, 4)
	errs := make([]error, len(dsns))
	for i := range dsns {
		wg.Go(func() { dsns[i], errs[i] = s.NewDatabaseFrom(t.Context(), tpl) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatalf("NewDatabaseFrom = %v", err)
	}
	if n := builds.Load(); n != 1 {
		t.Errorf("Build ran %d times for %d copies, want once", n, len(dsns))
	}
	first := open(t, dsns[0])
	if _, err := first.ExecContext(t.Context(), "INSERT INTO made VALUES (1)"); err != nil {
		t.Fatalf("write to the template's table in a copy, as User: %v", err)
	}
	var n int
	if err := open(t, dsns[1]).QueryRowContext(t.Context(), "SELECT COUNT(*) FROM made").Scan(&n); err != nil || n != 0 {
		t.Errorf("another copy has %d rows (%v), want its own empty table", n, err)
	}
	for _, dsn := range dsns {
		if err := s.DropDatabase(dsn); err != nil {
			t.Errorf("DropDatabase(%s) = %v", dsn, err)
		}
	}
	if _, err := s.NewDatabaseFrom(t.Context(), tpl); err != nil {
		t.Errorf("NewDatabaseFrom after the copies were dropped = %v", err)
	}
	if n := builds.Load(); n != 1 {
		t.Errorf("Build ran %d times, want once", n)
	}
}

// The template outlives the tests that hold the server: the pool drops
// what a test leaves, but not the template, which the next test copies
// without building it again.
func TestPoolDatabaseFrom(t *testing.T) {
	t.Parallel()
	p := newPool(t, 1)
	var builds atomic.Int32
	tpl := madeTable("tpl_pooled", &builds)
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			dsn, err := p.DatabaseFrom(t, tpl)
			if err != nil {
				t.Fatalf("DatabaseFrom = %v", err)
			}
			if _, err := open(t, dsn).ExecContext(t.Context(), "INSERT INTO made VALUES (1)"); err != nil {
				t.Errorf("the copy has no table made: %v", err)
			}
		})
	}
	if n := builds.Load(); n != 1 {
		t.Errorf("Build ran %d times for two tests on one server, want once", n)
	}
}

// A Build that fails is reported, leaves no database behind, and runs
// again for the next copy; a name that is not plain is refused before
// anything is made.
func TestNewDatabaseFromRefusals(t *testing.T) {
	t.Parallel()
	s := startOrSkip(t)
	fail := true
	tpl := &Template{Name: "tpl_flaky", Build: func(context.Context, string) error {
		if fail {
			return errors.New("the build failed")
		}
		return nil
	}}
	if _, err := s.NewDatabaseFrom(t.Context(), tpl); err == nil || !strings.Contains(err.Error(), "the build failed") {
		t.Errorf("NewDatabaseFrom with a failing Build = %v, want its error", err)
	}
	var n int
	root := open(t, s.RootDSN(superuser))
	if err := root.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM pg_database WHERE datname = 'tpl_flaky'").Scan(&n); err != nil || n != 0 {
		t.Errorf("a failed build left %d databases named tpl_flaky (%v)", n, err)
	}
	fail = false
	if _, err := s.NewDatabaseFrom(t.Context(), tpl); err != nil {
		t.Errorf("NewDatabaseFrom once Build succeeds = %v", err)
	}
	for _, name := range []string{"", "Tpl", "tpl-x", `tpl"x`} {
		if _, err := s.NewDatabaseFrom(t.Context(), &Template{Name: name, Build: tpl.Build}); err == nil {
			t.Errorf("NewDatabaseFrom of a template named %q = nil, want a refusal", name)
		}
	}
}
