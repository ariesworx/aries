package pgtest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

// Template is a database that tests' databases are copied from, so that
// what every test of a package needs before it starts, a migrated
// schema above all, is made once on each server instead of once for
// each test (docs/design/ci-analysis.md §12). Postgres copies a
// database from another with CREATE DATABASE … TEMPLATE, which takes a
// few milliseconds where migrating takes about a hundred.
//
// A test whose subject is what Build does, migrating an empty database
// for one, needs an empty database ([Pool.Database]) instead.
type Template struct {
	// Name names the template database on each server: lowercase
	// letters, digits and underscores, and no other template's name.
	Name string
	// Build makes what every copy holds, connected as [User] to dsn,
	// the template's own database. It must close every connection it
	// opened before it returns: Postgres copies no database another
	// session is connected to.
	Build func(ctx context.Context, dsn string) error
}

// NewDatabaseFrom is [Server.NewDatabase] for a database that starts as
// a copy of tpl. The first call for tpl on the server builds the
// template, and the calls for it meanwhile wait; a build that fails is
// dropped, reported to every call that waited, and tried again by the
// next. The template is marked as one, so a [Pool] keeps it from test
// to test, and takes no connection once built.
func (s *Server) NewDatabaseFrom(ctx context.Context, tpl *Template) (string, error) {
	if !plainName(tpl.Name) {
		return "", fmt.Errorf("pgtest: template name %q: want lowercase letters, digits and underscores", tpl.Name)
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
	if s.built[tpl.Name] {
		return nil
	}
	db, err := sql.Open("pgx", s.RootDSN(superuser))
	if err != nil {
		return fmt.Errorf("pgtest: %w", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, "CREATE DATABASE "+tpl.Name+" OWNER "+User); err != nil {
		return fmt.Errorf("pgtest: create template %s: %w", tpl.Name, err)
	}
	err = tpl.Build(ctx, s.DSN(tpl.Name))
	if err == nil {
		_, err = db.ExecContext(ctx, "ALTER DATABASE "+tpl.Name+" WITH IS_TEMPLATE true ALLOW_CONNECTIONS false")
	}
	if err != nil {
		// Dropped with a context of its own: ctx may be what failed.
		dctx, cancel := context.WithTimeout(context.Background(), dropTimeout)
		defer cancel()
		_, derr := db.ExecContext(dctx, "DROP DATABASE IF EXISTS "+tpl.Name+" WITH (FORCE)")
		return errors.Join(fmt.Errorf("pgtest: build template %s: %w", tpl.Name, err), derr)
	}
	if s.built == nil {
		s.built = map[string]bool{}
	}
	s.built[tpl.Name] = true
	return nil
}

// DatabaseFrom is [Pool.Database] for a database copied from tpl
// ([Server.NewDatabaseFrom]).
func (p *Pool) DatabaseFrom(t testing.TB, tpl *Template) (string, error) {
	t.Helper()
	return p.database(t, func(s *Server, ctx context.Context) (string, error) { return s.NewDatabaseFrom(ctx, tpl) })
}
