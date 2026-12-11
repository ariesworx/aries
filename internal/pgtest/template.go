package pgtest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"
)

// Template is a database that tests' databases are copied from, so that
// what every test of a package needs before it starts, a migrated
// schema above all, is made once on each server instead of once for
// each test (docs/design/ci-analysis.md §12). Postgres copies a
// database from another with CREATE DATABASE … TEMPLATE, which takes a
// few milliseconds where migrating takes about a hundred.
//
// A test whose subject is what Build does, migrating an empty database
// for one, needs an empty database ([Pool.Database]) instead. So does
// one that reads when the template was made: a migrated template
// records the build's real time (schema_migrations.applied_at), not a
// test's clock.
type Template struct {
	// Name names the template database on each server: lowercase
	// letters, digits and underscores, and no other template's name.
	// The names of the databases a server makes (t1, t2, …), postgres,
	// template0 and template1 are refused.
	Name string
	// Build makes what every copy holds, connected as [User] to dsn,
	// the template's own database. It must close every connection it
	// opened before it returns: Postgres copies no database another
	// session is connected to, and NewDatabaseFrom refuses a build that
	// left one open.
	Build func(ctx context.Context, dsn string) error
}

// reservedName matches the names a template may not take: those of the
// databases a server makes for tests, and Postgres's own.
var reservedName = regexp.MustCompile(`^(t[0-9]+|postgres|template[0-9]*)$`)

// check refuses a template whose name is not plain or is reserved, or
// that has no Build.
func (tpl *Template) check() error {
	if !plainName(tpl.Name) || reservedName.MatchString(tpl.Name) {
		return fmt.Errorf("pgtest: template name %q: want lowercase letters, digits and underscores, and not the name of a test's database or of Postgres's own", tpl.Name)
	}
	if tpl.Build == nil {
		return fmt.Errorf("pgtest: template %s has no Build", tpl.Name)
	}
	return nil
}

// NewDatabaseFrom is [Server.NewDatabase] for a database that starts as
// a copy of tpl. The first call for tpl on the server builds the
// template, and the calls for it meanwhile wait; a build that fails is
// dropped, reported to every call that waited, and tried again by the
// next. The template is marked as one, so a [Pool] keeps it from test
// to test, and takes no connection once built. Another Template of the
// same name is refused: it would be given the first one's copies.
func (s *Server) NewDatabaseFrom(ctx context.Context, tpl *Template) (string, error) {
	if err := tpl.check(); err != nil {
		return "", err
	}
	if err := s.template(ctx, tpl); err != nil {
		return "", err
	}
	name := fmt.Sprintf("t%d", s.n.Add(1))
	db, err := sql.Open("pgx", s.RootDSN(superuser))
	if err != nil {
		return "", fmt.Errorf("pgtest: %w", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, "CREATE DATABASE "+name+" TEMPLATE "+tpl.Name+" OWNER "+User); err != nil {
		return "", fmt.Errorf("pgtest: create database from %s: %w", tpl.Name, err)
	}
	return s.DSN(name), nil
}

// template builds tpl on s unless it is built.
func (s *Server) template(ctx context.Context, tpl *Template) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	if built, ok := s.built[tpl.Name]; ok {
		if built != tpl {
			return fmt.Errorf("pgtest: two templates are named %s: give each its own name", tpl.Name)
		}
		return nil
	}
	db, err := sql.Open("pgx", s.RootDSN(superuser))
	if err != nil {
		return fmt.Errorf("pgtest: %w", err)
	}
	defer func() { _ = db.Close() }()
	// What an earlier build that was lost left, one whose CREATE
	// committed but whose answer or drop did not arrive, is dropped
	// first.
	if err := dropTemplate(db, tpl.Name); err != nil {
		return fmt.Errorf("pgtest: drop what an earlier build of template %s left: %w", tpl.Name, err)
	}
	_, err = db.ExecContext(ctx, "CREATE DATABASE "+tpl.Name+" OWNER "+User)
	if err == nil {
		err = tpl.Build(ctx, s.DSN(tpl.Name))
	}
	if err == nil {
		err = leftOpen(ctx, db, tpl.Name)
	}
	if err == nil {
		_, err = db.ExecContext(ctx, "ALTER DATABASE "+tpl.Name+" WITH IS_TEMPLATE true ALLOW_CONNECTIONS false")
	}
	if err != nil {
		// Dropped whatever failed, CREATE included: it may have
		// committed and still returned an error, when ctx ended.
		return errors.Join(fmt.Errorf("pgtest: build template %s: %w", tpl.Name, err), dropTemplate(db, tpl.Name))
	}
	if s.built == nil {
		s.built = map[string]*Template{}
	}
	s.built[tpl.Name] = tpl
	return nil
}

// dropTemplate drops the template database name if it is there, with a
// context of its own: the caller's may be what failed.
func dropTemplate(db *sql.DB, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), dropTimeout)
	defer cancel()
	_, err := db.ExecContext(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	return err
}

// leftOpen refuses a template a session is still connected to: one
// Build left open, which would otherwise make every copy wait five
// seconds and fail. A backend whose client has just closed may linger a
// moment, so it waits a second for them to go.
func leftOpen(ctx context.Context, db *sql.DB, name string) error {
	for wait := 0; ; wait++ {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = $1", name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		if wait == 50 {
			return fmt.Errorf("its Build left %d connections to it open: close every connection it opens before it returns", n)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// DatabaseFrom is [Pool.Database] for a database copied from tpl
// ([Server.NewDatabaseFrom]).
func (p *Pool) DatabaseFrom(t testing.TB, tpl *Template) (string, error) {
	t.Helper()
	return p.database(t, func(s *Server, ctx context.Context) (string, error) { return s.NewDatabaseFrom(ctx, tpl) })
}
