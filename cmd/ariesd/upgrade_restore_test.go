package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/exectest"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// restoreRig is an upgradeRig after an upgrade from v0.2.0 to v0.3.0,
// with fake stop, table of contents and restore, each recorded in
// events in the order it ran.
type restoreRig struct {
	*upgradeRig
	dump   string
	events []string
	// toc is what the dump's table of contents holds.
	toc dumpTOC
	// restoreErr fails the restore.
	restoreErr error
	// restored is what the restore was asked to replace.
	restored []restoreSchema
	// newEpochErr fails the renewal of the log's epoch, and newEpochFlags
	// are the flags it was given.
	newEpochErr   error
	newEpochFlags []string
}

func newRestoreRig(t *testing.T) *restoreRig {
	t.Helper()
	r := &restoreRig{upgradeRig: newRig(t, "v0.2.0", "v0.3.0", "systemd_unit: ariesd.service\n")}
	if _, err := r.run(t); err != nil {
		t.Fatal(err)
	}
	r.d.current = "v0.3.0"
	r.restarts = nil
	r.dump = filepath.Join(t.TempDir(), "before.dump")
	if err := os.WriteFile(r.dump, []byte("PGDMP fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.toc = dumpTOC{tables: map[string]bool{"public": true}, created: map[string]bool{}}
	restart := r.d.restart
	r.d.restart = func(ctx context.Context, unit string) error {
		r.events = append(r.events, "restart "+unit)
		return restart(ctx, unit)
	}
	r.d.stop = func(_ context.Context, unit string) error {
		r.events = append(r.events, "stop "+unit)
		r.running = ""
		return nil
	}
	r.d.readTOC = func(_ context.Context, _ server.Settings, f *os.File) (dumpTOC, error) {
		if f.Name() != r.dump {
			return dumpTOC{}, errors.New("read the wrong file " + f.Name())
		}
		return r.toc, nil
	}
	r.d.restore = func(_ context.Context, _ server.Settings, f *os.File, schemas []restoreSchema) error {
		r.events = append(r.events, "restore "+f.Name())
		r.restored = schemas
		return r.restoreErr
	}
	r.d.newEpoch = func(_ context.Context, path string, flags []string, stdout io.Writer) error {
		b, err := os.ReadFile(path) //nolint:gosec // the rig's own binary
		if err != nil {
			return err
		}
		r.events = append(r.events, "new-epoch "+string(b))
		r.newEpochFlags = flags
		if r.newEpochErr != nil {
			return r.newEpochErr
		}
		_, _ = io.WriteString(stdout, "new epoch 0123456789abcdef0123456789abcdef (was fedcba9876543210fedcba9876543210)\n")
		return nil
	}
	return r
}

// withEpoch has the restored binary carry the log's epoch: its
// migrations include 0013.
func (r *restoreRig) withEpoch() {
	r.d.migrations = func(context.Context, string) (migrationSet, error) {
		return migrationSet{project: []string{"0001_init", "0013_log_epoch"}, control: []string{"0001_init"}}, nil
	}
}

// runNewEpoch runs the binary's `control new-epoch` with the config file,
// its lines to stdout, and puts what it said on stderr in the error when
// it fails.
func TestRunNewEpoch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ok, bad := filepath.Join(dir, "ok"), filepath.Join(dir, "bad")
	if err := exectest.WriteFile(ok, []byte("#!/bin/sh\necho \"ran $*\"\n"), 0o755); err != nil { //nolint:gosec // an executable fixture
		t.Fatal(err)
	}
	if err := exectest.WriteFile(bad, []byte("#!/bin/sh\necho 'schema project_web is being written' >&2\nexit 1\n"), 0o755); err != nil { //nolint:gosec // an executable fixture
		t.Fatal(err)
	}
	var out strings.Builder
	flags := newEpochFlags(server.Settings{}, "/etc/aries/ariesd.yaml")
	if err := runNewEpoch(t.Context(), ok, flags, &out); err != nil || out.String() != "ran control new-epoch --config /etc/aries/ariesd.yaml\n" {
		t.Errorf("runNewEpoch = %v, printed %q", err, out.String())
	}
	out.Reset()
	if err := runNewEpoch(t.Context(), ok, newEpochFlags(server.Settings{}, ""), &out); err != nil || out.String() != "ran control new-epoch\n" {
		t.Errorf("runNewEpoch with no config = %v, printed %q", err, out.String())
	}
	if err := runNewEpoch(t.Context(), bad, nil, io.Discard); err == nil || !strings.Contains(err.Error(), "schema project_web is being written") {
		t.Errorf("a failing new-epoch = %v, want its stderr in the error", err)
	}
}

// A restore renews the log's epoch with the restored binary, as
// `ariesd control new-epoch` does after a restore by hand
// (event-export.md §4.1), before ariesd starts again; a binary that keeps
// no epoch has nothing to renew; and a renewal that fails leaves ariesd
// stopped, with the fix.
func TestUpgradeRollbackRestoreNewEpoch(t *testing.T) {
	t.Parallel()
	r := newRestoreRig(t)
	r.withEpoch()
	out, err := r.run(t, "--rollback", "--restore-dump", r.dump)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"stop ariesd.service", "restore " + r.dump, "new-epoch v0.2.0", "restart ariesd.service"}
	if !slices.Equal(r.events, want) {
		t.Errorf("events %v, want %v", r.events, want)
	}
	if !strings.Contains(out, "new epoch 0123456789abcdef0123456789abcdef") {
		t.Errorf("stdout lacks the new epoch:\n%s", out)
	}
	if want := []string{"--config", r.cfg}; !slices.Equal(r.newEpochFlags, want) {
		t.Errorf("new-epoch's flags = %q, want %q", r.newEpochFlags, want)
	}

	// Upgrade's own --dsn, and --dev with --allow-unsafe-account, reach
	// the database new-epoch renews: without them it would read the
	// config file's, or none.
	r = newRestoreRig(t)
	r.withEpoch()
	const dsn = "postgres://aries@localhost/aries?host=/run/postgresql"
	if _, err := r.run(t, "--rollback", "--restore-dump", r.dump, "--dsn", dsn, "--dev", "--allow-unsafe-account"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"--config", r.cfg, "--dsn", dsn, "--dev", "--allow-unsafe-account"}; !slices.Equal(r.newEpochFlags, want) {
		t.Errorf("new-epoch's flags with --dsn and --dev = %q, want %q", r.newEpochFlags, want)
	}

	r = newRestoreRig(t)
	if out, err := r.run(t, "--rollback", "--restore-dump", r.dump); err != nil ||
		!strings.Contains(out, "epoch: the restored ariesd keeps no log epoch, so there is none to renew\n") || slices.Contains(r.events, "new-epoch v0.2.0") {
		t.Errorf("a binary with no epoch: %v, events %v\n%s", err, r.events, out)
	}

	r = newRestoreRig(t)
	r.withEpoch()
	r.newEpochErr = errors.New("schema project_web is being written by another process")
	_, err = r.run(t, "--rollback", "--restore-dump", r.dump)
	if err == nil || !strings.Contains(err.Error(), "renewing the log's epoch failed") || !strings.Contains(err.Error(), "ariesd control new-epoch") {
		t.Errorf("a failed renewal: %v", err)
	}
	if want := []string{"stop ariesd.service", "restore " + r.dump, "new-epoch v0.2.0"}; !slices.Equal(r.events, want) {
		t.Errorf("a failed renewal ran %v, want %v and no restart", r.events, want)
	}
}

func TestUpgradeRollbackRestore(t *testing.T) {
	t.Parallel()
	r := newRestoreRig(t)
	out, err := r.run(t, "--rollback", "--restore-dump", r.dump)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"stop ariesd.service", "restore " + r.dump, "restart ariesd.service"}
	if !slices.Equal(r.events, want) {
		t.Errorf("events %v, want %v", r.events, want)
	}
	if r.exeHolds(t) != "v0.2.0" || r.running != "v0.2.0" {
		t.Errorf("exe %q, running %q, want v0.2.0 in both", r.exeHolds(t), r.running)
	}
	if !slices.Equal(r.restored, []restoreSchema{{name: "public", create: true}}) {
		t.Errorf("restored %+v, want public, made again", r.restored)
	}
	for _, w := range []string{
		"restore: " + r.dump + " replaces schema public; what was written since it was taken is lost\n",
		"restored the database from " + r.dump + " and the previous ariesd; ariesd.service restarted and healthy\n",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("stdout lacks %q:\n%s", w, out)
		}
	}

	// Nothing is left to roll back to, and nothing is stopped for it.
	r.events = nil
	if _, err := r.run(t, "--rollback", "--restore-dump", r.dump); err == nil || !strings.Contains(err.Error(), "fix: nothing was changed") {
		t.Errorf("second rollback: %v", err)
	}
	if len(r.events) != 0 {
		t.Errorf("second rollback ran %v", r.events)
	}
}

// A server with no systemd_unit is stopped and restarted as the
// default unit, ariesd: --restore-dump implies --restart.
func TestUpgradeRollbackRestoreDefaultUnit(t *testing.T) {
	t.Parallel()
	r := newRestoreRig(t)
	if err := os.WriteFile(r.cfg, []byte("project: "+upgradeProject+"\nsocket: "+filepath.Join(filepath.Dir(r.exe), "d.sock")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(t, "--rollback", "--restore-dump", r.dump); err != nil {
		t.Fatal(err)
	}
	want := []string{"stop ariesd", "restore " + r.dump, "restart ariesd"}
	if !slices.Equal(r.events, want) {
		t.Errorf("events %v, want %v", r.events, want)
	}
}

// Each refusal before the stop changes nothing: the daemon runs the
// new binary, which stays installed.
func TestUpgradeRollbackRestoreRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		args  func(r *restoreRig) []string
		edit  func(t *testing.T, r *restoreRig)
		usage bool
		want  string
	}{
		{name: "without --rollback", args: func(r *restoreRig) []string { return []string{"--restore-dump", r.dump} },
			usage: true, want: "--restore-dump is for --rollback"},
		{name: "with --dump", args: func(r *restoreRig) []string {
			return []string{"--rollback", "--restore-dump", r.dump, "--dump", r.dump}
		}, usage: true, want: "--dump is for an upgrade"},
		{name: "no file", edit: func(_ *testing.T, r *restoreRig) { r.dump = filepath.Join(filepath.Dir(r.dump), "none.dump") },
			want: "no such file"},
		{name: "not a dump", edit: func(t *testing.T, r *restoreRig) {
			if err := os.WriteFile(r.dump, []byte("SELECT 1;"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, want: "not a dump in pg_dump's custom format"},
		{name: "unreadable contents", edit: func(_ *testing.T, r *restoreRig) {
			r.d.readTOC = func(context.Context, server.Settings, *os.File) (dumpTOC, error) {
				return dumpTOC{}, errors.New("pg_restore: error: could not read")
			}
		}, want: "could not read"},
		{name: "schema missing", edit: func(_ *testing.T, r *restoreRig) {
			r.toc = dumpTOC{tables: map[string]bool{"project_web": true}, created: map[string]bool{"project_web": true}}
		}, want: "does not hold project " + upgradeProject + " (schema public)"},
		{name: "no previous binary", edit: func(t *testing.T, r *restoreRig) {
			if err := os.Remove(r.exe + ".prev"); err != nil {
				t.Fatal(err)
			}
		}, want: "nothing to roll back"},
		{name: "schemas unread", edit: func(_ *testing.T, r *restoreRig) {
			r.d.schemas = func(context.Context, adminEnv, server.Settings, string) ([]schemaAt, error) {
				return nil, errors.New("connection refused")
			}
		}, want: "connection refused"},
		{name: "stop refused", edit: func(_ *testing.T, r *restoreRig) {
			r.d.stop = func(context.Context, string) error {
				r.events = append(r.events, "stop")
				return errors.New("sudo: a password is required")
			}
		}, want: "/usr/bin/systemctl stop ariesd.service), or restore by hand"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newRestoreRig(t)
			if tt.edit != nil {
				tt.edit(t, r)
			}
			args := []string{"--rollback", "--restore-dump", r.dump}
			if tt.args != nil {
				args = tt.args(r)
			}
			_, err := r.run(t, args...)
			_, isUsage := errors.AsType[usageError](err)
			if err == nil || !strings.Contains(err.Error(), tt.want) || isUsage != tt.usage {
				t.Fatalf("err = %v, want %q (usage %v)", err, tt.want, tt.usage)
			}
			if !tt.usage && !strings.Contains(err.Error(), "fix: nothing was changed") {
				t.Errorf("no fix saying nothing was changed: %v", err)
			}
			if r.exeHolds(t) != "v0.3.0" || r.running != "v0.3.0" || r.restored != nil {
				t.Errorf("refused: exe %q, running %q, restored %v", r.exeHolds(t), r.running, r.restored)
			}
			if slices.ContainsFunc(r.events, func(e string) bool { return strings.HasPrefix(e, "restore") || strings.HasPrefix(e, "restart") }) {
				t.Errorf("refused, yet ran %v", r.events)
			}
		})
	}
}

// After the stop, a failure says what state it left.
func TestUpgradeRollbackRestoreFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		edit    func(r *restoreRig)
		exe     string
		running string
		want    []string
	}{
		{name: "restore fails", edit: func(r *restoreRig) { r.restoreErr = errors.New("psql: ERROR: boom") },
			exe: "v0.3.0", running: "v0.3.0",
			want: []string{"psql: ERROR: boom", "the database is as it was", "restarted ariesd v0.3.0, which is running"}},
		{name: "rolled-back binary unhealthy", edit: func(r *restoreRig) { r.healthy = func(v string) bool { return v != "v0.2.0" } },
			exe: "v0.2.0", running: "v0.2.0",
			want: []string{"restored the database from", "not healthy", "fix: check `journalctl -u ariesd.service`"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newRestoreRig(t)
			tt.edit(r)
			_, err := r.run(t, "--rollback", "--restore-dump", r.dump)
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err lacks %q: %v", w, err)
				}
			}
			if r.exeHolds(t) != tt.exe || r.running != tt.running {
				t.Errorf("exe %q, running %q; want %q, %q", r.exeHolds(t), r.running, tt.exe, tt.running)
			}
		})
	}
}

func TestParseTOC(t *testing.T) {
	t.Parallel()
	list := `;
; Archive created at 2026-12-17 10:00:00 UTC
;     dbname: aries
;
; Selected TOC Entries:
;
5; 2615 16390 SCHEMA - control aries
6; 2615 16391 SCHEMA - project_web aries
220; 1259 16392 TABLE control projects aries
221; 1259 16393 TABLE project_web issues aries
222; 1259 16394 TABLE public issues aries
3400; 0 16392 TABLE DATA control projects aries
3401; 0 16393 TABLE DATA project_web issues aries
3402; 2606 16400 CONSTRAINT project_web issues issues_pkey aries
3403; 0 0 TABLE ATTACH project_web part aries
`
	toc, err := parseTOC([]byte(list))
	if err != nil {
		t.Fatal(err)
	}
	if !maps(toc.tables, "control", "project_web", "public") || !maps(toc.created, "control", "project_web") {
		t.Errorf("toc %+v", toc)
	}
	if _, err := parseTOC([]byte(";\n; nothing\n")); err == nil {
		t.Error("an empty table of contents was taken for a dump")
	}
}

func maps(m map[string]bool, want ...string) bool {
	got := make([]string, 0, len(m))
	for k := range m {
		got = append(got, k)
	}
	slices.Sort(got)
	return slices.Equal(got, want)
}

func TestRestorePlan(t *testing.T) {
	t.Parallel()
	toc := dumpTOC{
		tables:  map[string]bool{"control": true, "project_web": true, "public": true, "project_gone": true},
		created: map[string]bool{"control": true, "project_web": true, "project_gone": true},
	}
	served := []schemaAt{
		{label: "control store", schema: "control", control: true},
		{label: "project web", schema: "project_web"},
	}
	plan, missing := restorePlan(toc, served)
	want := []restoreSchema{{name: "control"}, {name: "project_gone"}, {name: "project_web"}, {name: "public", create: true}}
	if !slices.Equal(plan, want) || len(missing) != 0 {
		t.Errorf("plan %+v, missing %+v; want %+v", plan, missing, want)
	}
	// A schema the dump makes and holds no table of, as a project's
	// before its store first opens, is in it.
	toc.created["project_empty"] = true
	served = append(served, schemaAt{label: "project empty", schema: "project_empty"}, schemaAt{label: "project new", schema: "project_new"})
	if _, missing := restorePlan(toc, served); len(missing) != 1 || missing[0].schema != "project_new" {
		t.Errorf("missing %+v, want project_new", missing)
	}
}

// TestRestoreRealDatabase dumps a real project's database as the
// locked-down role ariesd connects as, writes past the dump and adds a
// table as a later release's migration would, then restores the dump:
// the database is as it was dumped, in one transaction.
func TestRestoreRealDatabase(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	ctx := t.Context()
	actor := store.Actor{Principal: "alice", Session: "s", Machine: "m"}
	st, err := store.Open(ctx, dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := st.Create(ctx, actor, store.NewIssue{Title: "before the dump"})
	if err != nil {
		t.Fatal(err)
	}
	s := server.Settings{DSN: dsn}
	file := filepath.Join(t.TempDir(), "before.dump")
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := pgDump(ctx, s, f); err != nil {
		t.Fatal(err)
	}
	lost, err := st.Create(ctx, actor, store.NewIssue{Title: "after the dump"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	d, err := store.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	psql(t, dsn, "CREATE TABLE "+d.Schema+".newer (id int)")
	newer := func() string {
		return psql(t, dsn, "SELECT count(*) FROM pg_tables WHERE schemaname = '"+d.Schema+"' AND tablename = 'newer'")
	}

	toc, err := pgTOC(ctx, s, f)
	if err != nil {
		t.Fatal(err)
	}
	if !toc.tables[d.Schema] {
		t.Fatalf("the dump's contents %+v hold no table of %s", toc, d.Schema)
	}
	plan, missing := restorePlan(toc, []schemaAt{{label: "project", schema: d.Schema}})
	if len(missing) != 0 {
		t.Fatalf("missing %+v", missing)
	}

	// A restore that fails after it dropped the schema leaves the
	// database as it was: Postgres refuses to drop its catalog.
	bad := append(slices.Clone(plan), restoreSchema{name: "pg_catalog"})
	if err := pgRestore(ctx, s, f, bad); err == nil {
		t.Error("a restore that drops pg_catalog succeeded")
	}
	if got := newer(); got != "1" {
		t.Errorf("after a failed restore the later table counts %s, want it kept", got)
	}

	if err := pgRestore(ctx, s, f, plan); err != nil {
		t.Fatal(err)
	}
	if got := newer(); got != "0" {
		t.Errorf("after the restore the later table counts %s, want it gone", got)
	}
	st, err = store.Open(ctx, dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.ShowIssue(ctx, actor, kept.ID, 0); err != nil {
		t.Errorf("the issue written before the dump: %v", err)
	}
	if _, err := st.ShowIssue(ctx, actor, lost.ID, 0); err == nil {
		t.Error("the issue written after the dump is still there")
	}
}

// TestRestoreRealServerOfMany restores a dump of a server of many
// projects, whose control store's and projects' schemas the dump makes:
// the schemas ariesd serves, read as upgrade reads them, are all in it,
// and a table a later migration added to a project's is gone after it.
func TestRestoreRealServerOfMany(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	if got := s.run(t, "", controlCmd, "init", "--name", "acme", "--authorized-keys", writeKeys(t)); got.err != nil {
		t.Fatalf("control init: %v", got.err)
	}
	p := addSecond(t, s)
	ctx := t.Context()
	set := s.settings(t)
	file := filepath.Join(t.TempDir(), "before.dump")
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := pgDump(ctx, set, f); err != nil {
		t.Fatal(err)
	}
	psql(t, s.dsn, "CREATE TABLE "+p.Schema+".newer (id int)")

	env := adminEnv{getenv: func(k string) string { return s.env[k] }}
	served, err := readSchemas(ctx, env, server.Settings{}, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(served) != 3 {
		t.Fatalf("served %+v, want the control store and two projects", served)
	}
	toc, err := pgTOC(ctx, set, f)
	if err != nil {
		t.Fatal(err)
	}
	plan, missing := restorePlan(toc, served)
	if len(missing) != 0 {
		t.Fatalf("missing %+v from %+v", missing, toc)
	}
	if err := pgRestore(ctx, set, f, plan); err != nil {
		t.Fatal(err)
	}
	if got := psql(t, s.dsn, "SELECT count(*) FROM pg_tables WHERE schemaname = '"+p.Schema+"' AND tablename = 'newer'"); got != "0" {
		t.Errorf("after the restore the later table counts %s, want it gone", got)
	}
	if got := psql(t, s.dsn, "SELECT count(*) FROM pg_namespace n JOIN pg_roles r ON r.oid = n.nspowner WHERE nspname = '"+
		s.controlSchema+"' AND rolname = current_user"); got != "1" {
		t.Errorf("the control store's schema is not the role's after the restore (%s)", got)
	}
	again, err := readSchemas(ctx, env, server.Settings{}, s.cfg)
	if err != nil || len(again) != 3 {
		t.Errorf("after the restore the schemas read %+v (%v), want three", again, err)
	}
}

// psql runs one statement in the database dsn names, as the test's
// role, and returns what it printed, unaligned.
func psql(t *testing.T, dsn, sql string) string {
	t.Helper()
	uri, _, err := store.DumpTarget(dsn)
	if err != nil {
		t.Fatal(err)
	}
	bin, err := exec.LookPath("psql")
	if err != nil {
		t.Fatalf("psql, beside the postgres the test ran: %v", err)
	}
	out, err := exec.CommandContext(t.Context(), bin, "-X", "-A", "-t", "-v", "ON_ERROR_STOP=1", "--dbname="+uri, "-c", sql).CombinedOutput() //nolint:gosec // psql from PATH, the test's statement
	if err != nil {
		t.Fatalf("psql -c %q: %v: %s", sql, err, out)
	}
	return strings.TrimSpace(string(out))
}
