package main

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/handle"
	"github.com/ariesworx/aries/internal/store"
)

// control init rewrites the adopted project's log to handles (decided by
// the maintainer, 13 Dec 2026): a server of one project kept names, and
// once its principals have rows the log from before keeps their handles,
// and its machines as record_machine says. It holds whether this ariesd
// already migrated the schema with no Names, as a server of one project
// does at its start, or an older ariesd left it behind those migrations.
func TestControlInitRewritesTheAdoptedLog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// rewind makes the schema as an ariesd before the rewrite's
		// migrations left it.
		rewind bool
		// noKey leaves the stand-ins' key out, under record_machine: hash.
		noKey bool
	}{
		{"after this ariesd's first start", false, false},
		{"before this ariesd's first start", true, false},
		{"with no key", false, true},
		// The refusal is then the migration's, at the store's open.
		{"with no key, before this ariesd's first start", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			key := make([]byte, handle.KeyBytes)
			for i := range key {
				key[i] = byte(i + 7)
			}
			keyFile := filepath.Join(t.TempDir(), "principals.key")
			if !tc.noKey {
				if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s := newSite(t, "telemetry:\n  principals_key: "+keyFile+"\n")

			// The server of one project's own log, by name.
			one, err := store.Open(ctx, s.dsn, store.Options{Prefix: "acme"})
			if err != nil {
				t.Fatal(err)
			}
			laptop := store.Actor{Principal: "alice", Session: "s-a", Machine: "alices-macbook"}
			is, err := one.CreateIssue(ctx, laptop, store.NewIssue{Title: "from the one project's days"})
			if err != nil {
				t.Fatal(err)
			}
			if err := one.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("pgx", s.dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if tc.rewind {
				// Back to before 0008: the migrations after it go too, and
				// 0011's index and 0012's table with their rows, so that
				// they all run again; 0013's epoch stays, which its rerun
				// keeps.
				if _, err := db.ExecContext(ctx, `DELETE FROM schema_migrations
  WHERE name LIKE '%_handles' OR name IN ('0010_state_lists', '0011_idem_results', '0012_subscriptions', '0013_log_epoch')`); err != nil {
					t.Fatal(err)
				}
				for _, q := range []string{`DROP INDEX events_idem_kept`, `DROP TABLE subscriptions`} {
					if _, err := db.ExecContext(ctx, q); err != nil {
						t.Fatal(err)
					}
				}
			}

			got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", writeKeys(t, forced(t, "alice", "alice-1")))
			if tc.noKey {
				// Refused with the fix, before the first write: the log
				// is as it was, and the control store holds no project.
				var principal string
				if err := db.QueryRowContext(ctx, `SELECT principal FROM events WHERE target = $1`, string(is.ID)).Scan(&principal); err != nil {
					t.Fatal(err)
				}
				if got.err == nil || !strings.Contains(got.err.Error(), "fix: ") || !strings.Contains(got.err.Error(), "record_machine") || principal != "alice" {
					t.Errorf("control init with no key = %v, and the log keeps %s; want refused with the fix, and alice's name kept", got.err, principal)
				}
				if controlWritten(t, db, s) {
					t.Error("control init with no key wrote the control store before it refused")
				}
				return
			}
			if got.err != nil {
				t.Fatalf("control init: %v\n%s", got.err, got.stderr)
			}

			ctlDSN, err := store.SchemaDSN(s.dsn, s.controlSchema)
			if err != nil {
				t.Fatal(err)
			}
			ctl, err := store.OpenControl(ctx, ctlDSN, store.ControlOptions{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			alices, ok := ctl.Handle("alice")
			_ = ctl.Close()
			if !ok {
				t.Fatal("alice has no handle after control init")
			}
			var principal, machine string
			if err := db.QueryRowContext(ctx, `SELECT principal, machine FROM events WHERE target = $1`, string(is.ID)).Scan(&principal, &machine); err != nil {
				t.Fatal(err)
			}
			stand := handle.New(key, handle.Machine, "alices-macbook").String()
			if principal != alices || machine != stand {
				t.Errorf("the adopted log keeps %s on %s, want alice's handle %s on %s", principal, machine, alices, stand)
			}
			var applied []string
			rows, err := db.QueryContext(ctx, `SELECT name FROM schema_migrations WHERE name LIKE '%_handles' ORDER BY name`)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var n string
				if err := rows.Scan(&n); err != nil {
					t.Fatal(err)
				}
				applied = append(applied, n)
			}
			_ = rows.Close()
			if !slices.Contains(applied, "0008_event_handles") {
				t.Errorf("the adopted schema's migrations = %q, want 0008 recorded", applied)
			}
		})
	}
}

// controlWritten reports whether site s's control store holds a
// project or a principal.
func controlWritten(t *testing.T, db *sql.DB, s *site) bool {
	t.Helper()
	var n int
	q := `SELECT (SELECT COUNT(*) FROM ` + s.controlSchema + `.projects) + (SELECT COUNT(*) FROM ` + s.controlSchema + `.principals)`
	if err := db.QueryRowContext(t.Context(), q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// eventsOf is the whole of the log's rows that name people and machines.
func eventsOf(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT concat_ws(' ', seq, principal, machine, before_state::text, after_state::text) FROM events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		all = append(all, l)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	return all
}

// control init beside the running ariesd, which holds the adopted
// schema's lock (review of #490): on a first adopt it adopts, leaves the
// log to the daemon and says so, and the daemon's next open with a
// control store rewrites it; once the log is rewritten, a rerun, as an
// installer's or --restore-removed-access is, neither opens it nor
// changes it.
func TestControlInitBesideTheDaemon(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	key := make([]byte, handle.KeyBytes)
	for i := range key {
		key[i] = byte(i + 3)
	}
	keyFile := filepath.Join(t.TempDir(), "principals.key")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newSite(t, "telemetry:\n  principals_key: "+keyFile+"\n")
	keys := writeKeys(t, forced(t, "alice", "alice-1"))
	db, err := sql.Open("pgx", s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// The server of one project, running: it holds the schema.
	daemon, err := store.Open(ctx, s.dsn, store.Options{Prefix: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := daemon.CreateIssue(ctx, store.Actor{Principal: "alice", Session: "s-a", Machine: "alices-macbook"}, store.NewIssue{Title: "kept by name"}); err != nil {
		t.Fatal(err)
	}
	before := eventsOf(t, db)

	got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", keys)
	if got.err != nil {
		t.Fatalf("control init beside the daemon: %v\n%s", got.err, got.stderr)
	}
	if !strings.Contains(got.stdout, "the running ariesd holds its schema") {
		t.Errorf("control init beside the daemon said %q, want that the log is left to ariesd", got.stdout)
	}
	if after := eventsOf(t, db); !slices.Equal(after, before) {
		t.Errorf("control init beside the daemon changed the log:\n%q\nwant\n%q", after, before)
	}
	if err := daemon.Close(); err != nil {
		t.Fatal(err)
	}

	// The daemon restarts with the control store: its open rewrites
	// the log and records it.
	ctlDSN, err := store.SchemaDSN(s.dsn, s.controlSchema)
	if err != nil {
		t.Fatal(err)
	}
	ctl, err := store.OpenControl(ctx, ctlDSN, store.ControlOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctl.Close() })
	alices, _ := ctl.Handle("alice")
	daemon, err = store.Open(ctx, s.dsn, store.Options{Prefix: "acme", Names: ctl})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = daemon.Close() })
	if done, err := daemon.HandlesRewritten(ctx); err != nil || !done {
		t.Errorf("HandlesRewritten after the daemon's open = %v, %v; want true", done, err)
	}
	var principal string
	if err := db.QueryRowContext(ctx, `SELECT principal FROM events WHERE op = 'issue.create'`).Scan(&principal); err != nil {
		t.Fatal(err)
	}
	if principal != alices {
		t.Errorf("after the daemon's open the log keeps %s, want alice's handle %s", principal, alices)
	}

	// Reruns beside it: neither refused nor changing the log.
	rewritten := eventsOf(t, db)
	for _, args := range [][]string{{}, {"--restore-removed-access"}} {
		got := s.run(t, "", controlCmd, append([]string{"init", "--name", "acme", "--authorized-keys", keys}, args...)...)
		if got.err != nil {
			t.Fatalf("control init %q again beside the daemon: %v\n%s", args, got.err, got.stderr)
		}
		if strings.Contains(got.stdout, "still names") {
			t.Errorf("control init %q again said %q, want nothing of the log", args, got.stdout)
		}
		if after := eventsOf(t, db); !slices.Equal(after, rewritten) {
			t.Errorf("control init %q again changed the log:\n%q\nwant\n%q", args, after, rewritten)
		}
	}
}

// control init run twice with ariesd stopped rewrites the log once: the
// second run changes nothing in it.
func TestControlInitTwiceKeepsTheLog(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	key := make([]byte, handle.KeyBytes)
	keyFile := filepath.Join(t.TempDir(), "principals.key")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newSite(t, "telemetry:\n  principals_key: "+keyFile+"\n")
	one, err := store.Open(ctx, s.dsn, store.Options{Prefix: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := one.CreateIssue(ctx, store.Actor{Principal: "alice", Session: "s-a", Machine: "alices-macbook"}, store.NewIssue{Title: "kept by name"}); err != nil {
		t.Fatal(err)
	}
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	keys := writeKeys(t, forced(t, "alice", "alice-1"))
	var logs [][]string
	for range 2 {
		if got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", keys); got.err != nil {
			t.Fatalf("control init: %v\n%s", got.err, got.stderr)
		}
		logs = append(logs, eventsOf(t, db))
	}
	if !slices.Equal(logs[0], logs[1]) {
		t.Errorf("a second control init changed the log:\n%q\nwant\n%q", logs[1], logs[0])
	}
	if slices.ContainsFunc(logs[0], func(l string) bool { return strings.Contains(l, " alice ") || strings.Contains(l, "alices-macbook") }) {
		t.Errorf("the log after control init still names alice or her machine: %q", logs[0])
	}
}
