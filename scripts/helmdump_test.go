package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/exectest"
)

// dumpScript is what the chart's pre-upgrade Job runs in the Postgres
// image (docs/design/kubernetes.md §8, D5).
const dumpScript = "../deploy/helm/aries/files/dump.sh"

// fakePgDump logs its argv and PGPASSWORD, one line each, and writes a
// dump's magic, or fails when FAKE_PG_DUMP_FAIL is set.
const fakePgDump = `#!/bin/sh
printf 'pg_dump %s\n' "$*" >>"$FAKE_LOG"
printf 'PGPASSWORD=%s\n' "${PGPASSWORD-<unset>}" >>"$FAKE_LOG"
if [ -n "${FAKE_PG_DUMP_FAIL:-}" ]; then
	echo 'pg_dump: error: connection to server failed' >&2
	printf 'PGDMP-partial'
	exit 1
fi
printf 'PGDMP-fake-dump'
`

// fakePgRestore reads a dump on stdin and fails on one that is not, or
// when FAKE_PG_RESTORE_FAIL is set.
const fakePgRestore = `#!/bin/sh
printf 'pg_restore %s\n' "$*" >>"$FAKE_LOG"
[ -z "${FAKE_PG_RESTORE_FAIL:-}" ] || { echo 'pg_restore: error: not a valid archive' >&2; exit 1; }
head -c 5 | grep -q PGDMP || { echo 'pg_restore: error: input is not a dump' >&2; exit 1; }
`

// dumpRun is one run of dump.sh against the stand-ins.
type dumpRun struct {
	dir, bin, log, plan string
}

func newDumpRun(t *testing.T, plan string) dumpRun {
	t.Helper()
	root := t.TempDir()
	r := dumpRun{dir: filepath.Join(root, "dumps"), bin: filepath.Join(root, "bin"), log: filepath.Join(root, "log"), plan: filepath.Join(root, "plan.json")}
	for _, d := range []string{r.dir, r.bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"pg_dump": fakePgDump, "pg_restore": fakePgRestore} {
		if err := exectest.WriteFile(filepath.Join(r.bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if plan != "" {
		// As `ariesd migrations --plan --out` writes it: one line, with
		// schemas before the plan.
		doc := `{"version":"v0.13.0","schemas":[{"label":"project \"plan\":\"none\"","schema":"aries_web"}],"plan":"` + plan + `"}` + "\n"
		if err := os.WriteFile(r.plan, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// run runs dump.sh with env over the defaults and returns its output,
// whether it succeeded and the stand-ins' log.
func (r dumpRun) run(t *testing.T, env map[string]string) (out string, ok bool, log []string) {
	t.Helper()
	vars := map[string]string{ //nolint:gosec // a stand-in password the test looks for in the output, not a credential
		"PATH":                   r.bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"FAKE_LOG":               r.log,
		"ARIESD_DSN":             "postgres://aries:p%40ss%20w%3Ard@postgres.aries.svc:5432/aries?sslmode=verify-full&sslrootcert=/etc/aries/pg/ca.crt",
		"ARIES_PLAN_FILE":        r.plan,
		"ARIES_DUMP_MODE":        "pvc",
		"ARIES_DUMP_DIR":         r.dir,
		"ARIES_DUMP_ALWAYS":      "false",
		"ARIES_DUMP_KEEP":        "5",
		"ARIES_RELEASE_REVISION": "7",
	}
	for k, v := range env {
		vars[k] = v
	}
	cmd := exec.Command("sh", dumpScript) //nolint:gosec // the repository's script
	for k, v := range vars {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	b, err := cmd.CombinedOutput()
	if raw, rerr := os.ReadFile(r.log); rerr == nil {
		log = strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	if strings.Contains(string(b), "p@ss") || strings.Contains(string(b), "p%40ss") {
		t.Errorf("the output names the password:\n%s", b)
	}
	return string(b), err == nil, log
}

// dumps lists the dump directory's entries.
func (r dumpRun) dumps(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func hasFix(out string) bool {
	return strings.Contains(out, "\ndump: fix: ") || strings.HasPrefix(out, "dump: fix: ")
}

// TestDumpNoMigration: a plan of none takes no dump, unless always is
// set.
func TestDumpNoMigration(t *testing.T) {
	t.Parallel()
	r := newDumpRun(t, "none")
	out, ok, log := r.run(t, nil)
	if !ok || !strings.Contains(out, "no dump taken") || len(log) != 0 || len(r.dumps(t)) != 0 {
		t.Errorf("none: ok %v, log %q, dumps %v, output:\n%s", ok, log, r.dumps(t), out)
	}
	out, ok, _ = r.run(t, map[string]string{"ARIES_DUMP_ALWAYS": "true"})
	if d := r.dumps(t); !ok || len(d) != 1 {
		t.Errorf("none, always: ok %v, dumps %v, output:\n%s", ok, d, out)
	}
}

// TestDumpMigrate: a plan to migrate dumps the whole database in custom
// format to a file of its own, 0600, checked with pg_restore --list,
// with the password in PGPASSWORD, decoded, and none on pg_dump's argv
// (AGENTS.md, rule 2).
func TestDumpMigrate(t *testing.T) {
	t.Parallel()
	r := newDumpRun(t, "migrate")
	out, ok, log := r.run(t, nil)
	if !ok {
		t.Fatalf("migrate failed:\n%s", out)
	}
	d := r.dumps(t)
	if len(d) != 1 || !strings.HasPrefix(d[0], "aries-") || !strings.HasSuffix(d[0], "-r7.dump") {
		t.Fatalf("dumps %v, want one aries-TIME-r7.dump", d)
	}
	fi, err := os.Stat(filepath.Join(r.dir, d[0]))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	want := []string{
		"pg_dump --format=custom --dbname=postgres://aries@postgres.aries.svc:5432/aries?sslmode=verify-full&sslrootcert=/etc/aries/pg/ca.crt",
		"PGPASSWORD=p@ss w:rd",
		"pg_restore --list",
	}
	if !slices.Equal(log, want) {
		t.Errorf("log\n%q\nwant\n%q", log, want)
	}
	if !strings.Contains(out, d[0]) {
		t.Errorf("the output does not name the dump %s:\n%s", d[0], out)
	}
}

// TestDumpNoPassword: a DSN with no password sets no PGPASSWORD and is
// passed as it is.
func TestDumpNoPassword(t *testing.T) {
	t.Parallel()
	r := newDumpRun(t, "migrate")
	out, ok, log := r.run(t, map[string]string{"ARIESD_DSN": "postgres://aries@/aries?host=/run/postgresql"})
	if !ok || len(log) < 2 || log[0] != "pg_dump --format=custom --dbname=postgres://aries@/aries?host=/run/postgresql" || log[1] != "PGPASSWORD=<unset>" {
		t.Errorf("ok %v, log %q, output:\n%s", ok, log, out)
	}
}

// TestDumpKeep: after a dump that passed, only the newest keep dumps
// stay, and parts of dumps that failed go; other files are left.
func TestDumpKeep(t *testing.T) {
	t.Parallel()
	r := newDumpRun(t, "migrate")
	old := []string{
		"aries-20260101T000000Z-r1.dump", "aries-20260102T000000Z-r2.dump", "aries-20260103T000000Z-r3.dump",
		"aries-20260104T000000Z-r4.dump", "aries-20260105T000000Z-r5.dump", "aries-20260106T000000Z-r6.dump",
		".aries-20260106T000000Z-r6.dump.part", "notes.txt",
	}
	for _, n := range old {
		if err := os.WriteFile(filepath.Join(r.dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, ok, _ := r.run(t, nil)
	if !ok {
		t.Fatalf("failed:\n%s", out)
	}
	d := r.dumps(t)
	var kept []string
	for _, n := range d {
		if strings.HasSuffix(n, ".dump") {
			kept = append(kept, n)
		}
	}
	if len(kept) != 5 || slices.Contains(d, old[0]) || slices.Contains(d, old[1]) || !slices.Contains(d, old[5]) || !slices.Contains(d, "notes.txt") || slices.Contains(d, old[6]) {
		t.Errorf("left %v, want the newest 5 dumps and notes.txt", d)
	}
}

// TestDumpKeepOnlyItsOwn: a file on the claim that is named like a dump
// but not by the chart, which sorts after its names, is neither counted
// nor removed, so the dump just taken stays even with keep 1.
func TestDumpKeepOnlyItsOwn(t *testing.T) {
	t.Parallel()
	r := newDumpRun(t, "migrate")
	foreign := []string{"aries-before-v0.12.dump", "aries-manual.dump"}
	for _, n := range append(foreign, "aries-20260101T000000Z-r1.dump") {
		if err := os.WriteFile(filepath.Join(r.dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, ok, _ := r.run(t, map[string]string{"ARIES_DUMP_KEEP": "1"})
	if !ok {
		t.Fatalf("failed:\n%s", out)
	}
	d := r.dumps(t)
	var ours []string
	for _, n := range d {
		if strings.HasSuffix(n, "-r7.dump") {
			ours = append(ours, n)
		}
	}
	if len(ours) != 1 || !slices.Contains(d, foreign[0]) || !slices.Contains(d, foreign[1]) || slices.Contains(d, "aries-20260101T000000Z-r1.dump") || len(d) != 3 {
		t.Errorf("left %v, want the dump just taken and the two files not the chart's", d)
	}
}

// TestDumpRefusals: every way the dump can fail stops the Job, exit 1,
// with a fix, and leaves the dumps there as they were (AGENTS.md, rule
// 11).
func TestDumpRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, plan string
		env        map[string]string
		want       string
	}{
		{"pg_dump fails", "migrate", map[string]string{"FAKE_PG_DUMP_FAIL": "1"}, "pg_dump failed"},
		{"not restorable", "migrate", map[string]string{"FAKE_PG_RESTORE_FAIL": "1"}, "cannot be read back"},
		{"no plan", "", nil, "no plan"},
		{"newer", "newer", nil, "newer"},
		{"odd plan", "later", nil, "plan"},
		{"no DSN", "migrate", map[string]string{"ARIESD_DSN": ""}, "ARIESD_DSN"},
		{"not a URL", "migrate", map[string]string{"ARIESD_DSN": "host=db user=aries password=p@ss"}, "postgres://"},
		{"password in the query", "migrate", map[string]string{"ARIESD_DSN": "postgres://aries@db/aries?password=p%40ss"}, "password="},
		{"password, its name encoded", "migrate", map[string]string{"ARIESD_DSN": "postgres://aries@db/aries?sslmode=verify-full&pass%77ord=p%40ss"}, "password="},
		{"password, its name in capitals encoded", "migrate", map[string]string{"ARIESD_DSN": "postgres://aries@db/aries?%70assword=p%40ss"}, "password="},
		{"sslpassword", "migrate", map[string]string{"ARIESD_DSN": "postgres://aries@db/aries?sslpassword=p%40ss"}, "password="},
		{"no directory", "migrate", map[string]string{"ARIES_DUMP_DIR": "/nonexistent/dumps"}, "claim"},
		{"keep not a number", "migrate", map[string]string{"ARIES_DUMP_KEEP": "all"}, "keep"},
		{"keep zero", "migrate", map[string]string{"ARIES_DUMP_KEEP": "0"}, "keep"},
		{"unknown mode", "migrate", map[string]string{"ARIES_DUMP_MODE": "tape"}, "mode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newDumpRun(t, tt.plan)
			prior := "aries-20260101T000000Z-r1.dump"
			if err := os.WriteFile(filepath.Join(r.dir, prior), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			out, ok, _ := r.run(t, tt.env)
			if ok || !strings.Contains(out, tt.want) || !hasFix(out) {
				t.Errorf("ok %v, want a refusal naming %q with a fix:\n%s", ok, tt.want, out)
			}
			if d := r.dumps(t); tt.env["ARIES_DUMP_DIR"] == "" && !slices.Equal(d, []string{prior}) {
				t.Errorf("left %v, want only the prior dump", d)
			}
		})
	}
}

// TestDumpSnapshot: with a managed service's snapshot, a plan to migrate
// needs one taken within the hour, and takes no dump of its own.
func TestDumpSnapshot(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	tests := []struct {
		name, plan, takenAt string
		ok                  bool
	}{
		{"fresh", "migrate", now.Add(-10 * time.Minute).Format(time.RFC3339), true},
		{"stale", "migrate", now.Add(-2 * time.Hour).Format(time.RFC3339), false},
		{"future", "migrate", now.Add(2 * time.Hour).Format(time.RFC3339), false},
		{"unset", "migrate", "", false},
		{"not a time", "migrate", "yesterday-ish", false},
		{"now, which date takes", "migrate", "now", false},
		{"relative, which date takes", "migrate", "10 minutes ago", false},
		{"no zone", "migrate", now.Add(-10 * time.Minute).Format("2006-01-02T15:04:05"), false},
		{"fresh, with an offset", "migrate", now.Add(-10 * time.Minute).In(time.FixedZone("", -5*3600)).Format(time.RFC3339), true},
		{"no migration", "none", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newDumpRun(t, tt.plan)
			out, ok, log := r.run(t, map[string]string{"ARIES_DUMP_MODE": "snapshot", "ARIES_DUMP_DIR": "", "ARIES_DUMP_TAKEN_AT": tt.takenAt})
			if ok != tt.ok || len(log) != 0 || (!ok && !hasFix(out)) {
				t.Errorf("ok %v, want %v; log %q; output:\n%s", ok, tt.ok, log, out)
			}
		})
	}
}
