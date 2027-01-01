package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

func TestPrintPlan(t *testing.T) {
	t.Parallel()
	carries := migrationSet{project: []string{"0001_init", "0002_b", "0003_c"}, control: []string{"0001_init", "0002_x"}}
	ctl := func(names ...string) schemaAt {
		sc := schemaRan("control store", "aries_control", names...)
		sc.control = true
		return sc
	}
	tests := []struct {
		name    string
		schemas []schemaAt
		plan    string
		code    int
		stdout  string
		stderr  string
	}{
		{"none to run",
			[]schemaAt{ctl("0001_init", "0002_x"), schemaRan("project web", "project_web", "0001_init", "0002_b", "0003_c")},
			planNone, 0,
			"ariesd v0.3.0 runs no migration at its start: no dump is needed\n", ""},
		{"some to run",
			[]schemaAt{
				ctl("0001_init"),
				schemaRan("project web", "project_web", "0001_init", "0002_b", "0003_c"),
				schemaRan("project api", "project_api", "0001_init"),
				{label: "project empty", schema: "project_empty"},
			},
			planMigrate, exitPlanMigrate,
			"ariesd v0.3.0 runs 6 migrations at its start: take a dump first\n" +
				"  control store (schema aries_control): 0002_x\n" +
				"  project api (schema project_api): 0002_b 0003_c\n" +
				"  project empty (schema project_empty): 0001_init 0002_b 0003_c\n", ""},
		{"one to run",
			[]schemaAt{ctl("0001_init", "0002_x"), schemaRan("project api", "project_api", "0001_init", "0002_b")},
			planMigrate, exitPlanMigrate,
			"ariesd v0.3.0 runs 1 migration at its start: take a dump first\n" +
				"  project api (schema project_api): 0003_c\n", ""},
		{"newer, beside one to run",
			[]schemaAt{
				ctl("0001_init", "0002_x", "0003_y"),
				schemaRan("project api", "project_api", "0001_init"),
			},
			planNewer, exitPlanNewer,
			"",
			"ariesd: control store (schema aries_control) is at 0003_y, newer than this ariesd v0.3.0, which runs to 0002_x and refuses it\n" +
				"ariesd: fix: run the release that migrated it, or restore the dump taken before that release (docs/server.md, Restore)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			doc := planDoc("v0.3.0", carries, tt.schemas)
			if doc.Plan != tt.plan {
				t.Errorf("plan %q, want %q", doc.Plan, tt.plan)
			}
			var out, errOut bytes.Buffer
			err := printPlan(adminEnv{stdout: &out, stderr: &errOut}, doc, false)
			checkPlanExit(t, err, tt.code)
			if out.String() != tt.stdout || errOut.String() != tt.stderr {
				t.Errorf("stdout\n%s\nstderr\n%s\nwant stdout\n%s\nstderr\n%s", out.String(), errOut.String(), tt.stdout, tt.stderr)
			}

			out.Reset()
			errOut.Reset()
			err = printPlan(adminEnv{stdout: &out, stderr: &errOut}, doc, true)
			checkPlanExit(t, err, tt.code)
			var got planReport
			if jerr := json.Unmarshal(out.Bytes(), &got); jerr != nil || got.Plan != tt.plan || len(got.Schemas) != len(tt.schemas) || errOut.Len() != 0 {
				t.Errorf("--json: %q, stderr %q, %v", out.String(), errOut.String(), jerr)
			}
			// A Job that reads the document alone sees the fix too.
			if wantFix := tt.plan == planNewer; (got.Fix == newerFix) != wantFix || !wantFix && strings.Contains(out.String(), `"fix"`) {
				t.Errorf("--json fix %q in %q, want it only with plan newer", got.Fix, out.String())
			}
		})
	}
}

// checkPlanExit wants err to be the plan's exit status code, nil for 0.
func checkPlanExit(t *testing.T, err error, code int) {
	t.Helper()
	if code == 0 {
		if err != nil {
			t.Errorf("%v, want exit status 0", err)
		}
		return
	}
	var got exitError
	if !errors.As(err, &got) || int(got) != code {
		t.Errorf("%v, want exit status %d", err, code)
	}
}

// TestPlanOut: with --out, the document goes to the file, 0600 (rule 2:
// it names schemas and the server's layout), the text to stdout for a
// Job's log, and the exit status is 0 for none and for migrate, so a
// Job's step that has no shell to read an exit status can go on and
// read the file; newer still refuses, with the file written for it.
func TestPlanOut(t *testing.T) {
	t.Parallel()
	carries := migrationSet{project: []string{"0001_init", "0002_b"}, control: []string{"0001_init"}}
	ctl := schemaRan("control store", "aries_control", "0001_init")
	ctl.control = true
	tests := []struct {
		name    string
		schemas []schemaAt
		plan    string
		code    int
		stdout  string
		stderr  string
	}{
		{"none", []schemaAt{ctl, schemaRan("project web", "project_web", "0001_init", "0002_b")}, planNone, 0,
			"ariesd v0.3.0 runs no migration at its start: no dump is needed\n", ""},
		{"migrate", []schemaAt{ctl, schemaRan("project web", "project_web", "0001_init")}, planMigrate, 0,
			"ariesd v0.3.0 runs 1 migration at its start: take a dump first\n  project web (schema project_web): 0002_b\n", ""},
		{"newer", []schemaAt{ctl, schemaRan("project web", "project_web", "0001_init", "0002_b", "0003_c")}, planNewer, exitPlanNewer,
			"", "ariesd: fix: " + newerFix + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "plan.json")
			// A file there already is replaced, whatever its mode.
			if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil { //nolint:gosec // a file others may read, which --out must replace with one they may not
				t.Fatal(err)
			}
			var out, errOut bytes.Buffer
			err := printPlanOut(adminEnv{stdout: &out, stderr: &errOut}, planDoc("v0.3.0", carries, tt.schemas), path)
			checkPlanExit(t, err, tt.code)
			if out.String() != tt.stdout || !strings.HasSuffix(errOut.String(), tt.stderr) {
				t.Errorf("stdout %q, stderr %q; want %q, a stderr ending %q", out.String(), errOut.String(), tt.stdout, tt.stderr)
			}
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Errorf("mode %v, want 0600", fi.Mode().Perm())
			}
			b, err := os.ReadFile(path) //nolint:gosec // a file of the test's own temporary directory
			if err != nil {
				t.Fatal(err)
			}
			var doc struct{ Plan, Fix string }
			if err := json.Unmarshal(b, &doc); err != nil || doc.Plan != tt.plan || strings.Count(string(b), "\n") != 1 {
				t.Errorf("file %q, %v; want one line with plan %q", b, err, tt.plan)
			}
			if (doc.Fix != "") != (tt.plan == planNewer) {
				t.Errorf("fix %q with plan %q", doc.Fix, tt.plan)
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".plan.json*")); len(left) > 0 {
				t.Errorf("left %v", left)
			}
		})
	}
	t.Run("no directory", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "gone", "plan.json")
		err := printPlanOut(adminEnv{stdout: io.Discard, stderr: io.Discard}, planDoc("v0.3.0", carries, []schemaAt{ctl}), path)
		if err == nil || !strings.Contains(err.Error(), "fix: ") {
			t.Errorf("%v, want a refusal with a fix", err)
		}
		var code exitError
		if errors.As(err, &code) {
			t.Errorf("%v: a file not written is a failure, not a plan", err)
		}
	})
}

func TestMigrationsUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"extra"},
		{"--json"},
		{"--dsn", "postgres://aries@/aries"},
		{"--config", "/etc/aries/ariesd.yaml"},
		{"--plan", "extra"},
		{"--out", "plan.json"},
		{"--plan", "--json", "--out", "plan.json"},
	} {
		err := migrationsCmd(t.Context(), adminEnv{stdout: io.Discard, stderr: io.Discard, getenv: func(string) string { return "" }}, args)
		var ue usageError
		if !errors.As(err, &ue) {
			t.Errorf("%q: %v, want a usage error", args, err)
		}
	}
}

// TestMigrationsPlanRefusesPasswordInArgv holds --dsn to rule 2: a
// password there would show in the process list, so it is refused
// before any connection, and printed nowhere.
func TestMigrationsPlanRefusesPasswordInArgv(t *testing.T) {
	t.Parallel()
	const secret = "hunter2-not-a-real-one" //nolint:gosec // a stand-in the test looks for, not a credential
	for _, asJSON := range []bool{false, true} {
		var out, errOut bytes.Buffer
		args := []string{"--plan", "--config", probeConfig(t, ""), "--dsn", "postgres://aries:" + secret + "@db.example.com/aries"}
		if asJSON {
			args = append(args, "--json")
		}
		err := migrationsCmd(t.Context(), adminEnv{stdout: &out, stderr: &errOut, getenv: func(string) string { return "" }}, args)
		if err == nil {
			t.Fatalf("json %v: a password in --dsn was not refused", asJSON)
		}
		msg := err.Error() + out.String() + errOut.String()
		if !strings.Contains(msg, "--dsn holds a password") || !strings.Contains(msg, "fix:") || strings.Contains(msg, secret) {
			t.Errorf("json %v: %q", asJSON, msg)
		}
	}
}

// TestMigrationsPlanArchivedProject: an archived project's schema is
// migrated at the start as an active one's, so one behind is a plan to
// migrate.
func TestMigrationsPlanArchivedProject(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	initSite(t, s)
	c := s.control(t)
	dana := store.Actor{Principal: "dana", Session: "s", Machine: "m"}
	const shelved = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	if _, err := c.AddProject(t.Context(), dana, store.NewProject{ID: shelved, Name: "shelved", Prefix: "sh", Account: "internal", Schema: "aries_shelved"}); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSchema(t.Context(), dana, shelved); err != nil {
		t.Fatal(err)
	}
	shelvedDSN, err := store.SchemaDSN(s.dsn, "aries_shelved")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := store.Open(t.Context(), shelvedDSN, store.Options{Prefix: "sh"}); err != nil { // migrated as a daemon migrates it
		t.Fatal(err)
	} else if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ArchiveProject(t.Context(), dana, shelved); err != nil {
		t.Fatal(err)
	}
	if got := s.run(t, "", migrationsCmd, "--plan"); got.err != nil {
		t.Fatalf("migrated: %v\n%s%s", got.err, got.stdout, got.stderr)
	}
	if _, err := s.superuser(t).ExecContext(t.Context(), `DELETE FROM aries_shelved.schema_migrations
  WHERE version = (SELECT MAX(version) FROM aries_shelved.schema_migrations)`); err != nil {
		t.Fatal(err)
	}
	got := s.run(t, "", migrationsCmd, "--plan")
	checkPlanExit(t, got.err, exitPlanMigrate)
	if !strings.Contains(got.stdout, "  project shelved (schema aries_shelved): ") {
		t.Errorf("archived and behind: %q, %q", got.stdout, got.stderr)
	}
}

// TestMigrationsPlanOneProject: a server of one project, with no
// control store, plans for its one schema.
func TestMigrationsPlanOneProject(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	st, err := store.Open(t.Context(), dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := probeConfig(t, "")
	env := func(out, errOut io.Writer) adminEnv {
		return adminEnv{stdout: out, stderr: errOut, getenv: func(k string) string {
			if k == server.EnvDSN {
				return dsn
			}
			return ""
		}}
	}
	var out, errOut bytes.Buffer
	err = migrationsCmd(t.Context(), env(&out, &errOut), []string{"--plan", "--config", cfg})
	checkPlanExit(t, err, 0)
	if !strings.Contains(out.String(), "no dump is needed") {
		t.Errorf("migrated: %q, %q", out.String(), errOut.String())
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `DELETE FROM schema_migrations WHERE version = (SELECT MAX(version) FROM schema_migrations)`); err != nil {
		t.Fatal(err)
	}
	d, err := store.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = migrationsCmd(t.Context(), env(&out, &errOut), []string{"--plan", "--config", cfg})
	checkPlanExit(t, err, exitPlanMigrate)
	if !strings.Contains(out.String(), "  project "+upgradeProject+" (schema "+d.Schema+"): ") {
		t.Errorf("behind: %q", out.String())
	}

	// With --out, the same plan exits 0 and is in the file.
	path := filepath.Join(t.TempDir(), "plan.json")
	out.Reset()
	err = migrationsCmd(t.Context(), env(&out, &errOut), []string{"--plan", "--config", cfg, "--out", path})
	checkPlanExit(t, err, 0)
	b, rerr := os.ReadFile(path) //nolint:gosec // a file of the test's own temporary directory
	if rerr != nil || !strings.Contains(string(b), `"plan":"migrate"`) || !strings.Contains(out.String(), "take a dump first") {
		t.Errorf("--out: %q, %v; stdout %q", b, rerr, out.String())
	}
}

// TestMigrationsPlanUnreachableOut: with no database to read there is no
// plan, so --out writes no file and the failure says why.
func TestMigrationsPlanUnreachableOut(t *testing.T) {
	t.Parallel()
	dsn := "postgres://aries@/aries?host=" + filepath.Join(t.TempDir(), "no-postgres") + "&connect_timeout=2"
	env := adminEnv{stdout: io.Discard, stderr: io.Discard, getenv: func(k string) string {
		if k == server.EnvDSN {
			return dsn
		}
		return ""
	}}
	path := filepath.Join(t.TempDir(), "plan.json")
	err := migrationsCmd(t.Context(), env, []string{"--plan", "--out", path, "--config", probeConfig(t, "")})
	if err == nil || !strings.Contains(err.Error(), "fix: check that Postgres is running") {
		t.Errorf("%v, want the refusal with its fix", err)
	}
	if _, serr := os.Stat(path); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("a file was written with no plan: %v", serr)
	}
}

// TestMigrationsPlanUnreachableJSON: with no database to read there is
// no plan, and --json says why in one document and exits 1.
func TestMigrationsPlanUnreachableJSON(t *testing.T) {
	t.Parallel()
	dsn := "postgres://aries@/aries?host=" + filepath.Join(t.TempDir(), "no-postgres") + "&connect_timeout=2"
	var out, errOut bytes.Buffer
	env := adminEnv{stdout: &out, stderr: &errOut, getenv: func(k string) string {
		if k == server.EnvDSN {
			return dsn
		}
		return ""
	}}
	err := migrationsCmd(t.Context(), env, []string{"--plan", "--json", "--config", probeConfig(t, "")})
	checkPlanExit(t, err, 1)
	var doc map[string]map[string]string
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil || !strings.Contains(doc["error"]["m"], "fix: check that Postgres is running") || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("%q, %v", out.String(), jerr)
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr %q", errOut.String())
	}
}

// TestMigrationsPlanBesideDaemon runs the plan on a server of many
// projects whose daemon is open: on a migrated database, one a
// migration behind and one a migration ahead, reading and changing
// nothing but what the test changed.
func TestMigrationsPlanBesideDaemon(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	if got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", writeKeys(t)); got.err != nil {
		t.Fatalf("control init: %v\n%s", got.err, got.stderr)
	}
	d, err := openDaemon(t.Context(), s.settings(t), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	db := s.superuser(t)
	count := func(table string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	projectTable := s.db + ".schema_migrations"
	controlTable := s.controlSchema + ".control_migrations"
	plan := func(t *testing.T, args ...string) result {
		t.Helper()
		before := [2]int{count(projectTable), count(controlTable)}
		got := s.run(t, "", migrationsCmd, append([]string{"--plan"}, args...)...)
		if after := [2]int{count(projectTable), count(controlTable)}; after != before {
			t.Errorf("the plan took the migrations recorded from %v to %v; want them untouched", before, after)
		}
		return got
	}

	// Migrated: nothing to run.
	got := plan(t)
	checkPlanExit(t, got.err, 0)
	if !strings.Contains(got.stdout, "runs no migration at its start: no dump is needed") {
		t.Errorf("migrated: %q, %q", got.stdout, got.stderr)
	}

	// One behind in the project's schema, as an older ariesd left it.
	names, err := store.Migrations(false)
	if err != nil {
		t.Fatal(err)
	}
	last := names[len(names)-1]
	if _, err := db.ExecContext(t.Context(), `DELETE FROM `+projectTable+` WHERE version = (SELECT MAX(version) FROM `+projectTable+`)`); err != nil { //nolint:gosec // the test's own schema
		t.Fatal(err)
	}
	got = plan(t)
	checkPlanExit(t, got.err, exitPlanMigrate)
	want := "  project acme (schema " + s.db + "): " + last + "\n"
	if !strings.Contains(got.stdout, "runs 1 migration at its start: take a dump first\n") || !strings.Contains(got.stdout, want) {
		t.Errorf("behind: stdout %q, want a line %q", got.stdout, want)
	}
	got = plan(t, "--json")
	checkPlanExit(t, got.err, exitPlanMigrate)
	var doc planReport
	if err := json.Unmarshal([]byte(got.stdout), &doc); err != nil || doc.Plan != planMigrate {
		t.Errorf("behind --json: %q, %v", got.stdout, err)
	}

	// One ahead in the control store's, as a newer ariesd left it.
	if _, err := db.ExecContext(t.Context(), `INSERT INTO `+controlTable+` (version, name, applied_at) `+ //nolint:gosec // the test's own schema
		`SELECT MAX(version) + 1, '9999_future', LOCALTIMESTAMP FROM `+controlTable); err != nil {
		t.Fatal(err)
	}
	got = plan(t)
	checkPlanExit(t, got.err, exitPlanNewer)
	if !strings.Contains(got.stderr, "control store (schema "+s.controlSchema+") is at 9999_future, newer than this ariesd") ||
		!strings.Contains(got.stderr, "ariesd: fix: ") || got.stdout != "" {
		t.Errorf("ahead: stdout %q, stderr %q", got.stdout, got.stderr)
	}
}
