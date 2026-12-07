package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

func TestPrintSchemas(t *testing.T) {
	t.Parallel()
	carries := migrationSet{project: []string{"0001_init", "0002_b", "0003_c"}, control: []string{"0001_init", "0002_x"}}
	ctl := schemaRan("control store", "aries_control", "0001_init", "0002_x")
	ctl.control = true
	schemas := []schemaAt{
		ctl,
		schemaRan("project web", "project_web", "0001_init", "0002_b", "0003_c"),
		schemaRan("project api", "project_api", "0001_init"),
		schemaRan("project new", "project_new", "0001_init", "0002_b", "0003_c", "0004_d"),
		{label: "project empty", schema: "project_empty"},
	}
	var b strings.Builder
	printSchemas(&b, "v0.3.0", carries, schemas)
	want := "ariesd v0.3.0, and the schemas as their tables record them:\n" +
		"  control store (schema aries_control): 0002_x, applied 2026-12-07T00:01:00Z\n" +
		"  project web (schema project_web): 0003_c, applied 2026-12-07T00:02:00Z\n" +
		"  project api (schema project_api): 0001_init, applied 2026-12-07T00:00:00Z; this ariesd runs 0002_b 0003_c at its start\n" +
		"  project new (schema project_new): 0004_d, applied 2026-12-07T00:03:00Z; newer than this ariesd, which runs to 0003_c and refuses it\n" +
		"  project empty (schema project_empty): none run; this ariesd runs 0001_init 0002_b 0003_c at its start\n"
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}

	doc := schemasDoc("v0.3.0", carries, schemas)
	if len(doc.Schemas) != 5 || doc.Version != "v0.3.0" {
		t.Fatalf("%+v", doc)
	}
	if s := doc.Schemas[2]; s.Version != 1 || s.Last != "0001_init" || s.AppliedAt == "" || strings.Join(s.ToRun, " ") != "0002_b 0003_c" || s.Newer {
		t.Errorf("api: %+v", s)
	}
	if s := doc.Schemas[3]; !s.Newer || len(s.ToRun) != 0 {
		t.Errorf("new: %+v", s)
	}
	if s := doc.Schemas[0]; !s.Control || s.Label != "control store" || s.Schema != "aries_control" {
		t.Errorf("control: %+v", s)
	}
}

func TestStatusSchemaUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"--dsn", "postgres://aries@/aries"},
		{"--schema", "--socket", "/tmp/x.sock"},
		{"--allow-unsafe-account", "--schema"},
	} {
		var out bytes.Buffer
		err := statusCmd(t.Context(), adminEnv{stdout: &out, stderr: io.Discard, getenv: func(string) string { return "" }}, args)
		var ue usageError
		if !errors.As(err, &ue) {
			t.Errorf("%v: %v, want a usage error", args, err)
		}
	}
}

func TestStatusSchemaRefusalSaysWhatToDo(t *testing.T) {
	t.Parallel()
	cfg := filepath.Join(t.TempDir(), "ariesd.yaml")
	if err := os.WriteFile(cfg, []byte("project: "+upgradeProject+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	env := adminEnv{stdout: &out, stderr: io.Discard, getenv: func(string) string { return "" }}
	if err := statusCmd(t.Context(), env, []string{"--schema", "--config", cfg}); err == nil || !strings.Contains(err.Error(), "fix: set $ARIESD_DSN") {
		t.Errorf("no DSN: %v", err)
	}
	out.Reset()
	err := statusCmd(t.Context(), env, []string{"--schema", "--json", "--config", cfg})
	var doc map[string]map[string]string
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil || err == nil || !strings.Contains(doc["error"]["m"], "no database DSN") {
		t.Errorf("--json: %q, %v, %v", out.String(), err, jerr)
	}

	const aaFix = "; fix: run it as the user ariesd runs as, under the operator's AppArmor profile where the profiles are loaded: " +
		"sudo -u aries -H sh -c 'cd /var/lib/aries && aa-exec -p ariesd-admin -- ariesd status --schema'"
	const pgFix = "; fix: check that Postgres is running and that the DSN ariesd's config file names reaches it, then retry"
	refuses := func(t *testing.T, host, fix string) {
		t.Helper()
		dsn := "postgres://aries@/aries?host=" + host + "&connect_timeout=2"
		reach := adminEnv{stdout: &out, stderr: io.Discard, getenv: func(k string) string {
			if k == server.EnvDSN {
				return dsn
			}
			return ""
		}}
		out.Reset()
		err := statusCmd(t.Context(), reach, []string{"--schema", "--config", cfg})
		if err == nil || !strings.HasPrefix(err.Error(), "read the schemas: ") || !strings.HasSuffix(err.Error(), fix) || strings.Count(err.Error(), "fix:") != 1 {
			t.Errorf("%v\nwant it to end %q", err, fix)
		}
		if out.Len() != 0 {
			t.Errorf("printed %q with nothing read", out.String())
		}
		out.Reset()
		err = statusCmd(t.Context(), reach, []string{"--schema", "--json", "--config", cfg})
		var doc map[string]map[string]string
		if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil || err == nil || !strings.HasSuffix(doc["error"]["m"], fix) {
			t.Errorf("--json: %q, %v, %v", out.String(), err, jerr)
		}
	}
	// No Postgres where the DSN says (ENOENT): the fix is Postgres.
	refuses(t, filepath.Join(t.TempDir(), "no-postgres"), pgFix)
	// A socket it may not reach (EACCES), as under the bridge's AppArmor
	// profile: the fix names the operator's.
	if os.Geteuid() == 0 {
		t.Log("not checking a refused socket: root reaches any directory")
		return
	}
	shut := filepath.Join(t.TempDir(), "shut")
	if err := os.Mkdir(shut, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o700) }) //nolint:gosec // to remove it
	refuses(t, shut, aaFix)
}

func TestSchemaRefusal(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err  error
		want string
	}{
		{nil, ""},
		{fmt.Errorf("dial unix: %w", syscall.EACCES), "read the schemas: dial unix: permission denied; fix: run it as the user ariesd runs as, under the operator's AppArmor profile"},
		{fmt.Errorf("dial unix: %w", syscall.ENOENT), "read the schemas: dial unix: no such file or directory; fix: check that Postgres is running"},
		{fmt.Errorf("open x: %w; fix: do y", syscall.EACCES), "open x: permission denied; fix: do y"},
	}
	for _, tt := range tests {
		got := schemaRefusal(tt.err)
		if (got == nil) != (tt.want == "") || got != nil && !strings.HasPrefix(got.Error(), tt.want) {
			t.Errorf("schemaRefusal(%v) = %v, want it to begin %q", tt.err, got, tt.want)
		}
	}
}

// TestStatusSchemaRealDatabase reads a real project's schema as the
// locked-down role ariesd connects as, with no daemon running.
func TestStatusSchemaRealDatabase(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	st, err := store.Open(t.Context(), dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "ariesd.yaml")
	if err := os.WriteFile(cfg, []byte("project: "+upgradeProject+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(out io.Writer) adminEnv {
		return adminEnv{stdout: out, stderr: io.Discard, getenv: func(k string) string {
			if k == server.EnvDSN {
				return dsn
			}
			return ""
		}}
	}
	names, err := store.Migrations(false)
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	last := names[len(names)-1]

	var out bytes.Buffer
	if err := statusCmd(t.Context(), env(&out), []string{"--schema", "--config", cfg}); err != nil {
		t.Fatal(err)
	}
	want := "  project " + upgradeProject + " (schema " + d.Schema + "): " + last + ", applied "
	if !strings.Contains(out.String(), want) || strings.Contains(out.String(), "at its start") {
		t.Errorf("stdout %q, want a line starting %q", out.String(), want)
	}

	out.Reset()
	if err := statusCmd(t.Context(), env(&out), []string{"--schema", "--json", "--config", cfg}); err != nil {
		t.Fatal(err)
	}
	var doc schemasReport
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("%v: %q", err, out.String())
	}
	if len(doc.Schemas) != 1 || doc.Schemas[0].Version != len(names) || doc.Schemas[0].Last != last || doc.Schemas[0].Schema != d.Schema {
		t.Errorf("%+v", doc)
	}
	if strings.Count(out.String(), "\n") != 1 {
		t.Errorf("not one JSON document: %q", out.String())
	}

	// What upgrade reads after a restart: the same schemas, by name.
	before, err := readSchemas(t.Context(), env(io.Discard), server.Settings{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	after, err := rereadSchemas(t.Context(), env(io.Discard), server.Settings{}, cfg, before)
	if err != nil || len(after) != 1 || after[0].version != len(names) || len(after[0].applied) != len(names) || after[0].label != before[0].label {
		t.Errorf("reread %+v, %v", after, err)
	}
}
