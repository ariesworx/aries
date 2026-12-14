package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ariesworx/aries/internal/lazyregexp"
	"github.com/ariesworx/aries/internal/logs"
)

// machineUnrecorded is the machine of a client that names none, and what
// record_machine: off keeps: a stored machine of this value says nothing,
// and is left as it is.
const machineUnrecorded = "unknown"

// machineStandIn reports whether m has the form of a machine's
// stand-in, m_ and 16 lowercase hex digits (internal/handle, which this
// package does not import: its tests import this one).
func machineStandIn(m string) bool {
	rest, ok := strings.CutPrefix(m, "m_")
	if !ok || len(rest) != 16 {
		return false
	}
	return strings.Trim(rest, "0123456789abcdef") == ""
}

// rewriteEventLog is the step of the migrations that rewrite what a
// schema already holds (exit criterion I4, decided by the maintainer
// 12 Dec 2026): the project's 0008_event_handles and the control
// store's 0011_event_handles.
//
// It rewrites the principal of each event to that principal's handle:
// from env.names in a project's schema, and from the principals table
// in the control store's, which holds them. A reserved name, a value
// that is a handle already, and a name with no principal's row are left
// as they are; the last are counted in the log line. With no names, as
// on a server of one project, principals are left as they are.
//
// It rewrites the machine of every row of every table with a machine
// column, the event log's and those of claims, locks, the agents
// registry, keys and sign-in grants, through env.machine. A holder is
// its machine too (Actor.same), so a session that holds a claim or a
// lock's hold or place across the upgrade still holds it once the
// server keeps its machine as record_machine says.
// A machine that is already a stand-in, or [machineUnrecorded], is left
// as it is. An error from env.machine, such as record_machine: hash with
// no key, refuses the migration, whose transaction then changes nothing.
// With no env.machine, machines are left as they are.
func rewriteEventLog(control bool) step {
	return func(ctx context.Context, tx *sql.Tx, env migrateEnv) error {
		names := env.names
		if control {
			ps, err := handlesIn(ctx, tx)
			if err != nil {
				return err
			}
			names = ps
		}
		handles, kept, err := rewritePrincipals(ctx, tx, names)
		if err != nil {
			return err
		}
		machines, err := rewriteMachines(ctx, tx, env.machine)
		if err != nil {
			return err
		}
		if env.log != nil {
			env.log.InfoContext(ctx, "event log rewritten", "event", logs.StoreLogRewritten, "schema", env.schema,
				"handles", handles, "names_kept", kept, "machines", machines)
		}
		return nil
	}
}

// rewriteStates is the step of the migrations that rewrite the names
// inside the events' states (exit criterion I4, decided by the
// maintainer 12 Dec 2026): the project's 0009_state_handles and the
// control store's 0012_state_handles. Each principal's name under a key
// of stateKeys becomes its handle, as a new event's does
// (nameMap.storedState), with the same names and the same exceptions as
// rewriteEventLog; and each "machine" in a state, a holder's or an
// actor's, is rewritten through env.machine, as the machine columns
// were. It reads and writes the log a batch at a time, by seq.
func rewriteStates(control bool) step {
	return func(ctx context.Context, tx *sql.Tx, env migrateEnv) error {
		names := env.names
		if control {
			ps, err := handlesIn(ctx, tx)
			if err != nil {
				return err
			}
			names = ps
		}
		nm := nameMap{n: names}
		made := map[string]string{}
		// machinesIn rewrites each "machine" of a state through
		// env.machine; the principals are the migration's own keys',
		// frozen as it was written (migrationState).
		machinesIn := func(s string) (string, error) {
			if env.machine == nil || s == "" {
				return s, nil
			}
			var err error
			out := stateMachine.ReplaceAllStringFunc(s, func(pair string) string {
				m := stateMachine.FindStringSubmatch(pair)[1]
				if err != nil || m == machineUnrecorded || machineStandIn(m) {
					return pair
				}
				to, ok := made[m]
				if !ok {
					if to, err = env.machine(m); err != nil {
						return pair
					}
					made[m] = to
				}
				return `"machine":"` + to + `"`
			})
			return out, err
		}
		var handles, machines int64
		err := rewriteStateRows(ctx, tx, env, func(before, after string) (string, string, error) {
			namedB := nm.storedStateBy(migrationState, before)
			namedA := nm.storedStateBy(migrationState, after)
			b, err := machinesIn(namedB)
			if err != nil {
				return "", "", err
			}
			a, err := machinesIn(namedA)
			if err != nil {
				return "", "", err
			}
			switch {
			case b == before && a == after:
			case namedB != before || namedA != after:
				handles++
			default:
				machines++
			}
			return b, a, nil
		})
		if err != nil {
			return err
		}
		if env.log != nil {
			env.log.InfoContext(ctx, "event states rewritten", "event", logs.StoreLogRewritten, "schema", env.schema,
				"handles", handles, "machines", machines)
		}
		return nil
	}
}

// rewriteStateLists is the step of project migration 0010 and control
// migration 0013 (decided by the maintainer, 13 Dec 2026): each
// principal's name in a list of principals in a state, under a key of
// listKeysAtMigration, becomes its handle, as rewriteStates did for a
// principal under a single key. A role, a handle already and a name
// with no row are left as they are. With no names, as on a server of
// one project, it changes nothing.
func rewriteStateLists(control bool) step {
	return func(ctx context.Context, tx *sql.Tx, env migrateEnv) error {
		names := env.names
		if control {
			ps, err := handlesIn(ctx, tx)
			if err != nil {
				return err
			}
			names = ps
		}
		if names == nil {
			return nil
		}
		nm := nameMap{n: names}
		var handles int64
		err := rewriteStateRows(ctx, tx, env, func(before, after string) (string, string, error) {
			b, a := nm.storedStateBy(migrationLists, before), nm.storedStateBy(migrationLists, after)
			if b != before || a != after {
				handles++
			}
			return b, a, nil
		})
		if err != nil {
			return err
		}
		if env.log != nil {
			env.log.InfoContext(ctx, "event states rewritten", "event", logs.StoreLogRewritten, "schema", env.schema,
				"handles", handles, "machines", 0)
		}
		return nil
	}
}

// rewriteStateRows reads the states of every event, a batch of 1,000 at a
// time by seq, passes each event's before and after states ("" for
// NULL) to f, and writes back those it changed, in one statement for each
// batch, so a large log is rewritten in a few thousand statements, not
// one a row. It tells env.progress after each batch, which the daemon
// passes on to systemd.
func rewriteStateRows(ctx context.Context, tx *sql.Tx, env migrateEnv, f func(before, after string) (string, string, error)) error {
	type row struct {
		seq           int64
		before, after sql.NullString
	}
	var after int64
	for {
		var batch []row
		rows, err := tx.QueryContext(ctx, `SELECT seq, CAST(before_state AS TEXT), CAST(after_state AS TEXT) FROM events
  WHERE seq > $1 ORDER BY seq LIMIT 1000`, after)
		if err != nil {
			return fmt.Errorf("read states: %w", err)
		}
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.seq, &r.before, &r.after); err != nil {
				_ = rows.Close()
				return fmt.Errorf("read states: %w", err)
			}
			batch = append(batch, r)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return fmt.Errorf("read states: %w", err)
		}
		if len(batch) == 0 {
			return nil
		}
		var seqs []int64
		var befores, afters []string
		for _, r := range batch {
			b, a, err := f(r.before.String, r.after.String)
			if err != nil {
				return err
			}
			if b == r.before.String && a == r.after.String {
				continue
			}
			seqs, befores, afters = append(seqs, r.seq), append(befores, b), append(afters, a)
		}
		if len(seqs) > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE events e
  SET before_state = CAST(NULLIF(u.b, '') AS JSON), after_state = CAST(NULLIF(u.a, '') AS JSON)
  FROM unnest(CAST($1 AS BIGINT[]), CAST($2 AS TEXT[]), CAST($3 AS TEXT[])) AS u(seq, b, a)
  WHERE e.seq = u.seq`, seqs, befores, afters); err != nil {
				return fmt.Errorf("rewrite states: %w", err)
			}
		}
		if env.progress != nil {
			env.progress()
		}
		after = batch[len(batch)-1].seq
	}
}

// stateMachine is one "machine":"value" of a compact state.
var stateMachine = lazyregexp.New(`"machine":"([^"\\]{1,255})"`)

// logHandlesSetting is the settings row that records that a project's
// log was rewritten to handles with a server's Names (exit criterion
// I4): written in the rewrite's own transaction, so that its presence
// says the whole log keeps handles. A server of one project, which
// opens its store with no Names, never writes it.
const logHandlesSetting = "log_handles"

// HandlesRewritten reports whether the project's log was rewritten to
// handles ([Store.RewriteHandles], or an open with Names). It reads
// and takes no lock, so it answers beside the daemon that serves the
// schema; `ariesd control init` asks it before it opens the store to
// write.
func (s *Store) HandlesRewritten(ctx context.Context) (bool, error) {
	return handlesRewritten(ctx, s.r)
}

func handlesRewritten(ctx context.Context, q querier) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM settings WHERE name = $1`, logHandlesSetting).Scan(&n); err != nil {
		return false, fmt.Errorf("read whether the log keeps handles: %w", err)
	}
	return n > 0, nil
}

// RewriteHandles runs again, in one transaction on the store's writer,
// the steps of the project's migrations that rewrite what the log holds
// (0008 and those after it), with names and the store's RecordMachine,
// and records that it did ([Store.HandlesRewritten]) in the same
// transaction: for `ariesd control init`, which adopts a schema a
// server of one project migrated with no Names, so that its log from
// before keeps handles too (decided by the maintainer, 13 Dec 2026).
// Each step skips what is a handle or a stand-in already, so running it
// after the migration that did it changes nothing. Like a migration it
// records no event: it changes how the log names people, not what
// happened. A store read only, or names nil, is refused with
// ErrInvalid; a store that lost its schema's lock, with
// [*ServedError].
func (s *Store) RewriteHandles(ctx context.Context, names Names) error {
	if names == nil || s.opts.ReadOnly {
		return fmt.Errorf("%w: rewriting the log's names needs a store opened to write, and names", ErrInvalid)
	}
	return s.rewriteHandles(ctx, names, true, true)
}

// RewriteMachines runs the same steps with no names: it rewrites the
// stored machines as the store's RecordMachine says, and leaves the
// principals and the record of [Store.RewriteHandles] alone. `ariesd
// control init` runs it before it writes anything, so that a refusal,
// such as record_machine: hash with no key, changes nothing.
func (s *Store) RewriteMachines(ctx context.Context) error {
	if s.opts.ReadOnly {
		return fmt.Errorf("%w: rewriting the log's machines needs a store opened to write", ErrInvalid)
	}
	return s.rewriteHandles(ctx, nil, true, false)
}

// rewriteHandles runs the rewrite's steps again when steps is set, and
// records that the log keeps handles when mark is.
func (s *Store) rewriteHandles(ctx context.Context, names Names, steps, mark bool) error {
	sc := projectSchema
	ms, err := loadMigrations(sc.fsys, sc.dir)
	if err != nil {
		return err
	}
	env := migrateEnv{names: names, machine: s.opts.RecordMachine, log: s.opts.Logger, schema: s.schema, progress: s.opts.Progress}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("rewrite handles: %w", err)
	}
	// As a write checks it (beginWrite, rule 5): another process may
	// have taken the schema since the store opened.
	if s.fenced {
		if err := s.pool.fence.verify(ctx, tx, s.schema); err != nil {
			return errors.Join(err, rollback(tx))
		}
	}
	for _, m := range ms {
		if st := sc.steps[m.name]; st != nil && steps {
			if err := st(ctx, tx, env); err != nil {
				return errors.Join(fmt.Errorf("rewrite handles (%s): %w", m.name, err), rollback(tx))
			}
		}
	}
	if !mark {
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("rewrite machines: %w", err)
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (name, value, source, updated_at, rev) VALUES ($1, 'true', 'rewrite_handles', $2, 1)
  ON CONFLICT (name) DO NOTHING`, logHandlesSetting, s.now()); err != nil {
		return errors.Join(fmt.Errorf("rewrite handles: record it: %w", err), rollback(tx))
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("rewrite handles: %w", err)
	}
	return nil
}

// handlesAtOpen makes the log of a project's store opened with Names
// keep handles, if no rewrite has been recorded: a server of many
// projects that opens a schema a server of one project migrated, or one
// whose adopting `control init` could not take the schema's lock,
// rewrites it then, so that no path leaves names behind. ran is how
// many of the rewrite's steps this open's migrations ran with Names:
// when it ran them all, it only records that.
//
// A store opened to write with no Names, as a server of one project
// opens it, writes names from then on, so it forgets the record (review
// of #490): a project that goes back to one project's server after
// control init, and later to many again, is rewritten again.
func (s *Store) handlesAtOpen(ctx context.Context, ran int) error {
	if s.opts.NoMigrate || !s.hasClaims {
		return nil
	}
	if s.opts.Names == nil {
		if !s.fenced {
			return nil
		}
		// Only a store that finds the record writes, so an open of one
		// project's store writes nothing as a rule.
		if done, err := handlesRewritten(ctx, s.w); err != nil || !done {
			return err
		}
		// Bookkeeping, not history: it records no event.
		return s.write(ctx, ReaperActor, func(w *wtx) error {
			w.quiet = true
			if _, err := w.exec(ctx, `DELETE FROM settings WHERE name = $1`, logHandlesSetting); err != nil {
				return fmt.Errorf("forget the log's rewrite: %w", err)
			}
			return nil
		})
	}
	done, err := handlesRewritten(ctx, s.w)
	if err != nil || done {
		return err
	}
	return s.rewriteHandles(ctx, s.opts.Names, ran < len(projectSchema.steps), true)
}

// handlesIn reads the control store's principals' handles in tx.
func handlesIn(ctx context.Context, tx *sql.Tx) (Names, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, handle FROM principals`)
	if err != nil {
		return nil, fmt.Errorf("read handles: %w", err)
	}
	m := staticNames{byName: map[string]string{}, byHandle: map[string]string{}}
	for rows.Next() {
		var name, h string
		if err := rows.Scan(&name, &h); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("read handles: %w", err)
		}
		m.byName[name], m.byHandle[h] = h, name
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("read handles: %w", err)
	}
	return m, nil
}

// rewritePrincipals sets each event's principal to its handle, and
// returns how many events it rewrote and how many kept a name that has
// no row.
func rewritePrincipals(ctx context.Context, tx *sql.Tx, names Names) (handles, kept int64, err error) {
	if names == nil {
		return 0, 0, nil
	}
	type count struct {
		principal string
		n         int64
	}
	var all []count
	rows, err := tx.QueryContext(ctx, `SELECT principal, COUNT(*) FROM events GROUP BY principal`)
	if err != nil {
		return 0, 0, fmt.Errorf("read principals: %w", err)
	}
	for rows.Next() {
		var c count
		if err := rows.Scan(&c.principal, &c.n); err != nil {
			_ = rows.Close()
			return 0, 0, fmt.Errorf("read principals: %w", err)
		}
		all = append(all, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, 0, fmt.Errorf("read principals: %w", err)
	}
	for _, c := range all {
		if Reserved(c.principal) || ValidHandle(c.principal) {
			continue
		}
		h, ok := names.Handle(c.principal)
		if !ok {
			kept += c.n
			continue
		}
		res, err := tx.ExecContext(ctx, `UPDATE events SET principal = $1 WHERE principal = $2`, h, c.principal)
		if err != nil {
			return 0, 0, fmt.Errorf("rewrite principal: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, 0, fmt.Errorf("rewrite principal: %w", err)
		}
		handles += n
	}
	return handles, kept, nil
}

// rewriteMachines sets every stored machine to what machine makes of it,
// in each table of the schema that has a machine column, and returns how
// many rows changed.
func rewriteMachines(ctx context.Context, tx *sql.Tx, machine func(string) (string, error)) (int64, error) {
	if machine == nil {
		return 0, nil
	}
	tables, err := queryStrings(ctx, tx, `SELECT table_name FROM information_schema.columns
  WHERE table_schema = current_schema() AND column_name = 'machine' ORDER BY table_name`)
	if err != nil {
		return 0, fmt.Errorf("find machine columns: %w", err)
	}
	made := map[string]string{}
	var total int64
	for _, t := range tables {
		table := quoteIdent(t)
		stored, err := queryStrings(ctx, tx, `SELECT DISTINCT machine FROM `+table+` WHERE machine IS NOT NULL`) //nolint:gosec // a table name from the catalog, quoted
		if err != nil {
			return 0, fmt.Errorf("read machines of %s: %w", t, err)
		}
		for _, m := range stored {
			if m == machineUnrecorded || machineStandIn(m) {
				continue
			}
			to, ok := made[m]
			if !ok {
				if to, err = machine(m); err != nil {
					return 0, err
				}
				made[m] = to
			}
			if to == m {
				continue
			}
			res, err := tx.ExecContext(ctx, `UPDATE `+table+` SET machine = $1 WHERE machine = $2`, to, m) //nolint:gosec // a table name from the catalog, quoted
			if err != nil {
				return 0, fmt.Errorf("rewrite machines of %s: %w", t, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return 0, fmt.Errorf("rewrite machines of %s: %w", t, err)
			}
			total += n
		}
	}
	return total, nil
}
