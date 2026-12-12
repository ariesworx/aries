package store

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// What `ariesd upgrade` needs of the store before it installs a release:
// the migrations a binary carries, how far each schema has run, and how
// to hand the database to pg_dump.

// Migrations returns the names (NNNN_name) of this binary's migrations
// of a project's schema, or with control those of the control store's,
// in order. The release that carries them prints them with `ariesd
// migrations`, which an older binary reads to say what an upgrade will
// run.
func Migrations(control bool) ([]string, error) {
	sc := projectSchema
	if control {
		sc = controlSchema
	}
	ms, err := loadMigrations(sc.fsys, sc.dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = m.name
	}
	return names, nil
}

// Migrated returns the version the schema has run to: of a project's
// migrations, or with control of the control store's. A schema none has
// run in is at 0. It reads and changes nothing else, takes no writer's
// lock, and so runs beside the daemon that serves the schema.
func (db *DB) Migrated(ctx context.Context, schema string, control bool) (int, error) {
	applied, err := db.Applied(ctx, schema, control)
	if err != nil || len(applied) == 0 {
		return 0, err
	}
	return applied[len(applied)-1].Version, nil
}

// SchemaExists reports whether the database has the schema.
func (db *DB) SchemaExists(ctx context.Context, schema string) (bool, error) {
	var ok bool
	if err := db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, schema).Scan(&ok); err != nil {
		return false, fmt.Errorf("schema %s: %w", schema, err)
	}
	return ok, nil
}

// ServedProjects returns the projects the control store in
// controlSchema lists as served, active or archived (an archived one is
// served read-only, decision 103), by name, with their IDs, names,
// schemas and states: those the daemon migrates at its start. It reads
// the projects table with one query and opens no store, so it reads a
// control store whatever migrations it has run past the one that named
// the column schema_name (0002), ahead of this binary or behind it,
// which [DB.OpenControl] refuses read-only; and, like [DB.Migrated], it
// changes nothing and runs beside the daemon.
func (db *DB) ServedProjects(ctx context.Context, controlSchema string) ([]Project, error) {
	sdb := db.sqlDB(controlSchema, 1)
	defer func() { _ = sdb.Close() }()
	rows, err := sdb.QueryContext(ctx, `SELECT id, name, schema_name, state FROM projects WHERE state IN ($1, $2) ORDER BY name`,
		ProjectActive, ProjectArchived)
	if err != nil {
		return nil, fmt.Errorf("control schema %s: list projects: %w", controlSchema, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Schema, &p.State); err != nil {
			return nil, fmt.Errorf("control schema %s: list projects: %w", controlSchema, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("control schema %s: list projects: %w", controlSchema, err)
	}
	return out, nil
}

// AppliedMigration is a migration a schema has run, as the schema's own
// table records it: the row each migration writes in the transaction
// that runs it.
type AppliedMigration struct {
	Version   int
	Name      string
	AppliedAt time.Time
}

// Applied returns the migrations the schema has run, in order, as its
// table records them: of a project's migrations, or with control of the
// control store's. A schema none has run in has none. Like [DB.Migrated]
// it changes nothing and runs beside the daemon that serves the schema.
func (db *DB) Applied(ctx context.Context, schema string, control bool) ([]AppliedMigration, error) {
	sc := projectSchema
	if control {
		sc = controlSchema
	}
	sdb := db.sqlDB(schema, 1)
	defer func() { _ = sdb.Close() }()
	n, err := countTables(ctx, sdb, sc.table)
	if err != nil {
		return nil, fmt.Errorf("schema %s: read tables: %w", schema, err)
	}
	if n == 0 {
		return nil, nil
	}
	rows, err := sdb.QueryContext(ctx, `SELECT version, name, applied_at FROM `+sc.table+` ORDER BY version`) //nolint:gosec // sc.table is a constant
	if err != nil {
		return nil, fmt.Errorf("schema %s: read migrations: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var out []AppliedMigration
	for rows.Next() {
		var a AppliedMigration
		if err := rows.Scan(&a.Version, &a.Name, &a.AppliedAt); err != nil {
			return nil, fmt.Errorf("schema %s: read migrations: %w", schema, err)
		}
		a.AppliedAt = a.AppliedAt.UTC()
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("schema %s: read migrations: %w", schema, err)
	}
	return out, nil
}

// ServerMajor returns the major version of the Postgres db is connected
// to, such as 18: a pg_dump must be at least as new.
func (db *DB) ServerMajor(ctx context.Context) (int, error) {
	var num int
	if err := db.pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&num); err != nil {
		return 0, fmt.Errorf("read the server's version: %w", err)
	}
	return num / 10000, nil
}

// libpqParam reports whether libpq, and so pg_dump, accepts the
// parameter k in a connection URI. pgx accepts others (search_path among
// them), which libpq refuses. A switch, not a map: a package-level map
// is built at every start of ariesd, which sshd runs for each connection.
func libpqParam(k string) bool {
	switch k {
	case "host", "hostaddr", "port", "dbname", "user",
		"passfile", "channel_binding", "connect_timeout",
		"client_encoding", "options", "application_name",
		"fallback_application_name", "keepalives", "keepalives_idle",
		"keepalives_interval", "keepalives_count", "tcp_user_timeout",
		"sslmode", "sslnegotiation", "sslcompression", "sslcert",
		"sslkey", "sslcertmode", "sslrootcert", "sslcrl",
		"sslcrldir", "sslsni", "requirepeer",
		"ssl_min_protocol_version", "ssl_max_protocol_version",
		"krbsrvname", "gsslib", "gssdelegation", "gssencmode",
		"service", "target_session_attrs", "load_balance_hosts",
		"require_auth", "min_protocol_version", "max_protocol_version":
		return true
	}
	return false
}

// DumpTarget splits dsn into what pg_dump is given: a connection URI to
// put on its command line, which holds no password, and the password
// the dsn held, if any, for PGPASSWORD in its environment. The URI
// keeps the role, the host, the database and libpq's own parameters,
// and drops the search_path and any other parameter libpq would refuse:
// a dump is of the whole database. sslpassword, which no variable can
// carry, is dropped too; a key that needs one is the operator's to dump
// with by hand.
func DumpTarget(dsn string) (uri, password string, err error) {
	u, err := parseURL(dsn)
	if err != nil {
		return "", "", err
	}
	if u.User != nil {
		password, _ = u.User.Password()
		u.User = url.User(u.User.Username())
		if u.User.Username() == "" {
			u.User = nil
		}
	}
	q := u.Query()
	if p := q.Get("password"); p != "" {
		password = p
	}
	out := url.Values{}
	for k, v := range q {
		if libpqParam(k) {
			out[k] = v
		}
	}
	u.RawQuery = out.Encode()
	return u.String(), password, nil
}
