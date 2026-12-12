package main

import (
	"bytes"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// TestStatusSchemaControlBehind reads a server of many projects whose
// control store is one migration behind this binary, as after an
// upgrade installed with no restart: every active project is listed,
// and the control store's line says what this binary runs at its start.
func TestStatusSchemaControlBehind(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	if got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", writeKeys(t)); got.err != nil {
		t.Fatalf("control init: %v\n%s", got.err, got.stderr)
	}
	other := addSecond(t, s)
	db, err := sql.Open("pgx", s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `DELETE FROM aries_control.control_migrations
  WHERE version = (SELECT MAX(version) FROM aries_control.control_migrations)`); err != nil {
		t.Fatal(err)
	}
	control, err := store.Migrations(true)
	if err != nil {
		t.Fatal(err)
	}
	got := s.run(t, "", statusCmd, "--schema")
	if got.err != nil {
		t.Fatalf("status --schema: %v\n%s", got.err, got.stdout)
	}
	for _, want := range []string{
		"  control store (schema aries_control): " + control[len(control)-2] + ", applied ",
		"; this ariesd runs " + control[len(control)-1] + " at its start\n",
		"  project acme (schema " + s.db + "): ",
		"  project other (schema " + other.Schema + "): ",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
}

// TestRereadSkipsWhatLeft rereads, after an upgrade, the schemas read
// before it: a project archived since is read again, since serve
// migrates it (decision 103), and a schema that no longer exists is not.
func TestRereadSkipsWhatLeft(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	if got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", writeKeys(t)); got.err != nil {
		t.Fatalf("control init: %v\n%s", got.err, got.stderr)
	}
	addSecond(t, s)
	env := adminEnv{stdout: io.Discard, stderr: io.Discard, getenv: func(k string) string { return s.env[k] }}
	before, err := readSchemas(t.Context(), env, s.settings(t), s.cfg)
	if err != nil || len(before) != 3 {
		t.Fatalf("before: %+v, %v", before, err)
	}
	dana := store.Actor{Principal: "dana", Session: "s", Machine: "m"}
	if _, err := s.control(t).ArchiveProject(t.Context(), dana, second); err != nil {
		t.Fatal(err)
	}
	after, err := rereadSchemas(t.Context(), env, s.settings(t), s.cfg, before)
	if err != nil {
		t.Fatal(err)
	}
	skipped := map[string]string{}
	for _, sc := range after {
		skipped[sc.label] = sc.skipped
	}
	// Archived, it is still served, read-only, and its schema is the
	// restarted daemon's to migrate (decision 103): it is read again.
	if skipped["control store"] != "" || skipped["project acme"] != "" || skipped["project other"] != "" {
		t.Errorf("skipped %v, want none: a project archived since is still served", skipped)
	}

	// A server of one project whose schema is gone.
	gone := []schemaAt{{label: "project " + adopted, schema: "aries_gone", version: 3}}
	one := newDSN(t)
	envOne := adminEnv{stdout: io.Discard, stderr: io.Discard, getenv: func(k string) string {
		if k == server.EnvDSN {
			return one
		}
		return ""
	}}
	cfg := filepath.Join(t.TempDir(), "ariesd.yaml")
	if err := os.WriteFile(cfg, []byte("project: "+adopted+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	after, err = rereadSchemas(t.Context(), envOne, server.Settings{}, cfg, gone)
	if err != nil || len(after) != 1 || after[0].skipped != "no longer exists" {
		t.Errorf("gone: %+v, %v", after, err)
	}

	var b bytes.Buffer
	plan := migrationPlan{pending: []pendingSchema{{schemaAt: gone[0], names: []string{"0004_d"}}}}
	if n := printApplied(&b, plan, gone, after); n != 0 || !strings.Contains(b.String(), "  project "+adopted+" (schema aries_gone): not read: no longer exists\n") {
		t.Errorf("printApplied = %d:\n%s", n, b.String())
	}
}
