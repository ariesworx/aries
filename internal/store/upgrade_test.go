package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestMigrationNames(t *testing.T) {
	t.Parallel()
	for _, control := range []bool{false, true} {
		names, err := Migrations(control)
		if err != nil {
			t.Fatal(err)
		}
		if len(names) == 0 || names[0] != "0001_init" {
			t.Fatalf("control %v: %v", control, names)
		}
		for i, n := range names {
			if !strings.HasPrefix(n, fmt.Sprintf("%04d_", i+1)) {
				t.Errorf("control %v: migration %d is %q", control, i+1, n)
			}
		}
	}
}

func TestMigrated(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	openStore(t, dsn, Options{})
	db := testDB(t, dsn)
	d, err := ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	names, err := Migrations(false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.Migrated(t.Context(), d.Schema, false)
	if err != nil || got != len(names) {
		t.Errorf("Migrated = %d, %v; want %d", got, err, len(names))
	}
	// The project's schema has never run the control store's migrations.
	if got, err := db.Migrated(t.Context(), d.Schema, true); err != nil || got != 0 {
		t.Errorf("Migrated(control) = %d, %v; want 0", got, err)
	}
	applied, err := db.Applied(t.Context(), d.Schema, false)
	if err != nil || len(applied) != len(names) {
		t.Fatalf("Applied = %v, %v; want %d", applied, err, len(names))
	}
	for i, a := range applied {
		if a.Version != i+1 || a.Name != names[i] || a.AppliedAt.IsZero() || a.AppliedAt.Location() != time.UTC {
			t.Errorf("Applied[%d] = %+v, want version %d %s at a time in UTC", i, a, i+1, names[i])
		}
	}
	if got, err := db.Applied(t.Context(), d.Schema, true); err != nil || len(got) != 0 {
		t.Errorf("Applied(control) = %v, %v; want none", got, err)
	}
	for schema, want := range map[string]bool{d.Schema: true, "project_gone": false} {
		if got, err := db.SchemaExists(t.Context(), schema); err != nil || got != want {
			t.Errorf("SchemaExists(%s) = %v, %v; want %v", schema, got, err, want)
		}
	}
	major, err := db.ServerMajor(t.Context())
	if err != nil || major < 16 {
		t.Errorf("ServerMajor = %d, %v", major, err)
	}
}

// TestServedProjects reads the projects of a control schema one
// migration behind this binary, which OpenControl refuses read-only:
// the active and the archived, not one still being created.
func TestServedProjects(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	names, err := Migrations(true)
	if err != nil {
		t.Fatal(err)
	}
	migrateControlPrefix(t, dsn, len(names)-1)
	db := testDB(t, dsn)
	d, err := ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.OpenControl(t.Context(), d.Schema, ControlOptions{ReadOnly: true}); !errors.Is(err, ErrSchemaOld) {
		t.Fatalf("OpenControl read-only = %v, want ErrSchemaOld", err)
	}
	conn := db.sqlDB(d.Schema, 1)
	t.Cleanup(func() { _ = conn.Close() })
	for i, p := range []struct{ name, state string }{{"web", "active"}, {"old", "archived"}, {"api", "active"}, {"new", "creating"}} {
		if _, err := conn.ExecContext(t.Context(), `INSERT INTO projects (id, name, prefix, account, schema_name, state, created_by, created_at, updated_at, rev)
VALUES ($1, $2, $2, 'internal', $3, $4, 'dana', now(), now(), 1)`,
			fmt.Sprintf("00000000-0000-4000-8000-%012d", i), p.name, "project_"+p.name, p.state); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.ServedProjects(t.Context(), d.Schema)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Name != "api" || got[0].Schema != "project_api" || got[0].State != ProjectActive ||
		got[1].Name != "old" || got[1].State != ProjectArchived || got[2].Name != "web" || got[2].State != ProjectActive {
		t.Errorf("ServedProjects = %+v, want api, old (archived) and web", got)
	}

	// A schema that is not a control store's.
	other := newDSN(t)
	openStore(t, other, Options{})
	od, err := ParseDSN(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testDB(t, other).ServedProjects(t.Context(), od.Schema); err == nil || !strings.Contains(err.Error(), "control schema "+od.Schema) {
		t.Errorf("a project's schema: %v", err)
	}
}

func TestDumpTarget(t *testing.T) {
	t.Parallel()
	tests := []struct {
		dsn, uri, password string
	}{
		{"postgres://aries@/aries?host=/var/run/postgresql&search_path=project_web",
			"postgres://aries@/aries?host=%2Fvar%2Frun%2Fpostgresql", ""},
		{"postgres://aries:s3cret@db.example.com:5432/aries?sslmode=verify-full&sslrootcert=/etc/aries/postgres/ca.pem",
			"postgres://aries@db.example.com:5432/aries?sslmode=verify-full&sslrootcert=%2Fetc%2Faries%2Fpostgres%2Fca.pem", "s3cret"},
		{"postgresql://db.example.com/aries?user=aries&password=hunter2&passfile=/etc/aries/postgres/pgpass&pool_max_conns=4",
			"postgresql://db.example.com/aries?passfile=%2Fetc%2Faries%2Fpostgres%2Fpgpass&user=aries", "hunter2"},
	}
	for _, tt := range tests {
		uri, pw, err := DumpTarget(tt.dsn)
		if err != nil || uri != tt.uri || pw != tt.password {
			t.Errorf("DumpTarget(%q) = %q, %q, %v; want %q, %q", tt.dsn, uri, pw, err, tt.uri, tt.password)
		}
		if tt.password != "" && strings.Contains(uri, tt.password) {
			t.Errorf("the URI holds the password: %q", uri)
		}
	}
	if _, _, err := DumpTarget("host=/tmp dbname=aries"); err == nil || strings.Contains(err.Error(), "host=") {
		t.Errorf("a non-URL: %v", err)
	}
}
