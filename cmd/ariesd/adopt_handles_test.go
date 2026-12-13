package main

import (
	"database/sql"
	"encoding/hex"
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
				if _, err := db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE name LIKE '%_handles'`); err != nil {
					t.Fatal(err)
				}
			}

			got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", writeKeys(t, forced(t, "alice", "alice-1")))
			if tc.noKey {
				// Refused with the fix, and the log is as it was.
				var principal string
				if err := db.QueryRowContext(ctx, `SELECT principal FROM events WHERE target = $1`, string(is.ID)).Scan(&principal); err != nil {
					t.Fatal(err)
				}
				if got.err == nil || !strings.Contains(got.err.Error(), "fix: ") || !strings.Contains(got.err.Error(), "record_machine") || principal != "alice" {
					t.Errorf("control init with no key = %v, and the log keeps %s; want refused with the fix, and alice's name kept", got.err, principal)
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
