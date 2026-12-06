package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ClientsSeen is a principal's sessions of one client, by version and
// protocol, seen in a project's schema.
type ClientsSeen struct {
	Principal string
	Version   string
	Proto     int
	Sessions  int
	LastSeen  time.Time
}

// ClientReport is what ClientsOutside found in a schema.
type ClientReport struct {
	// Outside are the groups of sessions whose protocol falls outside
	// the range, by principal, protocol and version, up to the limit;
	// More counts the groups past it.
	Outside []ClientsSeen
	More    int
	// Unknown counts the sessions in the window whose protocol the
	// registry does not know: rows written before it kept protocols.
	Unknown int
	// Latest is when the schema's most recent session was seen, the end
	// of the window; zero when no session has been.
	Latest time.Time
	// NotRecorded is set when the schema has not run ClientsMigration,
	// so its registry holds no client: a schema no binary that records
	// them has opened. Nothing else is set then.
	NotRecorded bool
}

// ClientsMigration is the project migration that records each
// session's client, 0005_agent_clients.
const ClientsMigration = 5

// ClientsOutside reports the sessions in schema's registry seen within
// window whose client spoke a protocol outside lo to hi: those a server
// that accepts lo to hi would refuse at the handshake. The window ends
// at the latest last_seen in the schema, a time the store wrote, rather
// than at this machine's clock, which the store does not trust (design
// §14). Like Migrated it reads one schema beside the daemon that serves
// it, in one read-only transaction, and takes no writer's lock. A schema
// short of ClientsMigration, including one never opened, is reported
// NotRecorded without being queried. A window or limit that is not
// positive is refused with ErrInvalid.
func (db *DB) ClientsOutside(ctx context.Context, schema string, lo, hi int, window time.Duration, limit int) (ClientReport, error) {
	if window <= 0 || limit <= 0 {
		return ClientReport{}, fmt.Errorf("%w: the window and the limit must be positive", ErrInvalid)
	}
	switch v, err := db.Migrated(ctx, schema, false); {
	case err != nil:
		return ClientReport{}, err
	case v < ClientsMigration:
		return ClientReport{NotRecorded: true}, nil
	}
	sdb := db.sqlDB(schema, 1)
	defer func() { _ = sdb.Close() }()
	tx, err := sdb.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return ClientReport{}, fmt.Errorf("schema %s: clients: %w", schema, err)
	}
	defer func() { _ = tx.Rollback() }() // read-only: nothing to keep
	var out ClientReport
	var latest sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT MAX(last_seen) FROM agents`).Scan(&latest); err != nil {
		return ClientReport{}, fmt.Errorf("schema %s: clients: %w", schema, err)
	}
	if !latest.Valid {
		return out, nil
	}
	out.Latest = latest.Time.UTC()
	from := out.Latest.Add(-window)
	const outside = `FROM agents WHERE last_seen >= $1 AND proto <> 0 AND (proto < $2 OR proto > $3)
  GROUP BY principal, client_version, proto`
	rows, err := tx.QueryContext(ctx, `SELECT principal, client_version, proto, COUNT(*), MAX(last_seen) `+outside+`
  ORDER BY principal, proto, client_version LIMIT $4`, from, lo, hi, limit)
	if err != nil {
		return ClientReport{}, fmt.Errorf("schema %s: clients: %w", schema, err)
	}
	for rows.Next() {
		var c ClientsSeen
		if err := rows.Scan(&c.Principal, &c.Version, &c.Proto, &c.Sessions, &c.LastSeen); err != nil {
			_ = rows.Close()
			return ClientReport{}, fmt.Errorf("schema %s: clients: %w", schema, err)
		}
		c.LastSeen = c.LastSeen.UTC()
		out.Outside = append(out.Outside, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return ClientReport{}, fmt.Errorf("schema %s: clients: %w", schema, err)
	}
	var groups int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 `+outside+`) g`, from, lo, hi).Scan(&groups); err != nil {
		return ClientReport{}, fmt.Errorf("schema %s: clients: %w", schema, err)
	}
	out.More = groups - len(out.Outside)
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agents WHERE last_seen >= $1 AND proto = 0`, from).Scan(&out.Unknown); err != nil {
		return ClientReport{}, fmt.Errorf("schema %s: clients: %w", schema, err)
	}
	return out, nil
}
