package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// schemaRan is a project's schema whose table records names, the first
// at version 1.
func schemaRan(label, schema string, names ...string) schemaAt {
	sc := schemaAt{label: label, schema: schema, version: len(names)}
	for i, n := range names {
		sc.applied = append(sc.applied, store.AppliedMigration{Version: i + 1, Name: n,
			AppliedAt: time.Date(2026, 12, 7, 0, i, 0, 0, time.UTC)})
	}
	return sc
}

// migratesAtStart makes r's release carry 0003_c, which the database has
// not run, and, with runs, the daemon that runs v0.3.0 run it, as its
// start would.
func (r *upgradeRig) migratesAtStart(runs bool) {
	r.pending()
	r.d.schemas = func(context.Context, adminEnv, server.Settings, string) ([]schemaAt, error) {
		out := []schemaAt{schemaRan("project "+upgradeProject, "public", "0001_init", "0002_b")}
		if r.running == "v0.3.0" && runs {
			out[0] = schemaRan("project "+upgradeProject, "public", "0001_init", "0002_b", "0003_c")
		}
		return out, nil
	}
}

func TestUpgradeReportsMigrationsApplied(t *testing.T) {
	t.Parallel()
	r := newRig(t, "v0.2.0", "v0.3.0", "systemd_unit: ariesd\n")
	r.migratesAtStart(true)
	out, err := r.run(t)
	if err != nil {
		t.Fatal(err)
	}
	want := "ariesd upgraded v0.2.0 -> v0.3.0 (ariesd restarted and healthy)\n" +
		"migrations applied: 1, as the schemas record them\n" +
		"  project " + upgradeProject + " (schema public): 0003_c\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("stdout\n%s\nwant it to end\n%s", out, want)
	}
}

func TestUpgradeReportsMigrationsNotRun(t *testing.T) {
	t.Parallel()
	// The daemon answers, yet its schema records nothing past 0002_b.
	r := newRig(t, "v0.2.0", "v0.3.0", "systemd_unit: ariesd\n")
	r.migratesAtStart(false)
	out, err := r.run(t)
	if err == nil || !strings.Contains(err.Error(), "ariesd v0.3.0 is running, but 1 of its migrations did not run") ||
		!strings.Contains(err.Error(), "fix: nothing was rolled back; check `journalctl -u ariesd` and `ariesd status --schema`") {
		t.Errorf("err = %v, want a failure saying a migration did not run", err)
	}
	if r.exeHolds(t) != "v0.3.0" || r.running != "v0.3.0" {
		t.Errorf("exe %q, running %q: the upgrade stands", r.exeHolds(t), r.running)
	}
	want := "migrations applied: none, as the schemas record them; 1 the release carries has not run\n" +
		"  project " + upgradeProject + " (schema public): not run: 0003_c\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("stdout\n%s\nwant it to end\n%s", out, want)
	}
}

// An archived project's schema the restarted daemon could not migrate
// does not fail the upgrade (the maintainer's decision, 12 Dec 2026):
// its migrations are a warning line, and they run when its store next
// opens.
func TestUpgradeArchivedNotRunIsAWarning(t *testing.T) {
	t.Parallel()
	r := newRig(t, "v0.2.0", "v0.3.0", "systemd_unit: ariesd\n")
	r.migratesAtStart(true)
	active := r.d.schemas
	r.d.schemas = func(ctx context.Context, env adminEnv, fl server.Settings, cfg string) ([]schemaAt, error) {
		out, err := active(ctx, env, fl, cfg)
		old := schemaRan("project old", "project_old", "0001_init", "0002_b")
		old.archived = true
		return append(out, old), err
	}
	out, err := r.run(t)
	if err != nil {
		t.Fatalf("err = %v, want the upgrade to stand with a warning", err)
	}
	want := "ariesd upgraded v0.2.0 -> v0.3.0 (ariesd restarted and healthy)\n" +
		"migrations applied: 1, as the schemas record them; 1 in an archived project has not run yet, which is a warning\n" +
		"  project " + upgradeProject + " (schema public): 0003_c\n" +
		"  project old (schema project_old), archived: not run yet: 0003_c; they run when its store next opens, at a reader's connection or its activation, and do not fail the upgrade\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("stdout\n%s\nwant it to end\n%s", out, want)
	}
	if r.exeHolds(t) != "v0.3.0" || r.running != "v0.3.0" {
		t.Errorf("exe %q, running %q: the upgrade stands", r.exeHolds(t), r.running)
	}
}

func TestUpgradeReportsNoMigrations(t *testing.T) {
	t.Parallel()
	r := newRig(t, "v0.2.0", "v0.3.0", "systemd_unit: ariesd\n")
	out, err := r.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "(ariesd restarted and healthy)\nmigrations applied: none, as the schemas record them\n") {
		t.Errorf("stdout %q", out)
	}
}

func TestUpgradeUnhealthyReportsMigrationsApplied(t *testing.T) {
	t.Parallel()
	// The new release migrated, then failed its health check: the
	// restored binary refuses what it migrated, and the report says so.
	r := newRig(t, "v0.2.0", "v0.3.0", "systemd_unit: ariesd\n")
	r.migratesAtStart(true)
	r.healthy = func(v string) bool { return v != "v0.3.0" }
	out, err := r.run(t)
	if err == nil || !strings.Contains(err.Error(), "restored v0.2.0") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, "migrations applied: 1, as the schemas record them\n  project "+upgradeProject+" (schema public): 0003_c\n") {
		t.Errorf("stdout %q", out)
	}
}

func TestUpgradeMigrationsUnread(t *testing.T) {
	t.Parallel()
	r := newRig(t, "v0.2.0", "v0.3.0", "systemd_unit: ariesd\n")
	r.migratesAtStart(true)
	before := r.d.schemas
	r.d.schemas = func(ctx context.Context, env adminEnv, fl server.Settings, cfg string) ([]schemaAt, error) {
		if r.running == "v0.3.0" {
			return nil, errors.New("connection refused")
		}
		return before(ctx, env, fl, cfg)
	}
	out, err := r.run(t)
	if err != nil {
		t.Fatal(err)
	}
	want := "migrations applied: not read: connection refused; fix: read them with ariesd status --schema\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("stdout %q, want it to end %q", out, want)
	}
}

func TestUpgradeWithoutUnitNamesTheCheck(t *testing.T) {
	t.Parallel()
	r := newRig(t, "v0.2.0", "v0.3.0", "")
	r.migratesAtStart(true)
	out, err := r.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "migrations: they run when ariesd starts again; then read them with ariesd status --schema\n") {
		t.Errorf("stdout %q", out)
	}

	r = newRig(t, "v0.2.0", "v0.3.0", "")
	if out, err = r.run(t); err != nil || strings.Contains(out, "status --schema") {
		t.Errorf("no migrations: %q, %v", out, err)
	}
}

func TestAppliedSince(t *testing.T) {
	t.Parallel()
	web := func(names ...string) schemaAt { return schemaRan("project web", "project_web", names...) }
	old := func(names ...string) schemaAt {
		sc := schemaRan("project old", "project_old", names...)
		sc.archived = true
		return sc
	}
	ctl := func(names ...string) schemaAt {
		sc := schemaRan("control store", "aries_control", names...)
		sc.control = true
		return sc
	}
	tests := []struct {
		name          string
		plan          migrationPlan
		before, after []schemaAt
		want          string
		notRun        int
	}{
		{"none", migrationPlan{}, []schemaAt{web("0001_init")}, []schemaAt{web("0001_init")},
			"migrations applied: none, as the schemas record them\n", 0},
		{"two schemas", migrationPlan{},
			[]schemaAt{ctl("0001_init"), web("0001_init")},
			[]schemaAt{ctl("0001_init", "0002_x"), web("0001_init", "0002_b", "0003_c")},
			"migrations applied: 3, as the schemas record them\n" +
				"  control store (schema aries_control): 0002_x\n" +
				"  project web (schema project_web): 0002_b 0003_c\n", 0},
		{"part run",
			migrationPlan{pending: []pendingSchema{{schemaAt: web("0001_init"), names: []string{"0002_b", "0003_c"}}}},
			[]schemaAt{web("0001_init")}, []schemaAt{web("0001_init", "0002_b")},
			"migrations applied: 1, as the schemas record them; 1 the release carries has not run\n" +
				"  project web (schema project_web): 0002_b\n" +
				"  project web (schema project_web): not run: 0003_c\n", 1},
		{"a project no longer served is not the upgrade's",
			migrationPlan{pending: []pendingSchema{{schemaAt: web("0001_init"), names: []string{"0002_b"}}}},
			[]schemaAt{web("0001_init")},
			[]schemaAt{{label: "project web", schema: "project_web", skipped: "no longer served"}},
			"migrations applied: none, as the schemas record them\n" +
				"  project web (schema project_web): not read: no longer served\n", 0},
		{"an archived project's not run is a warning",
			migrationPlan{pending: []pendingSchema{
				{schemaAt: web("0001_init"), names: []string{"0002_b"}},
				{schemaAt: old("0001_init"), names: []string{"0002_b"}},
			}},
			[]schemaAt{web("0001_init"), old("0001_init")},
			[]schemaAt{web("0001_init", "0002_b"), old("0001_init")},
			"migrations applied: 1, as the schemas record them; 1 in an archived project has not run yet, which is a warning\n" +
				"  project web (schema project_web): 0002_b\n" +
				"  project old (schema project_old), archived: not run yet: 0002_b; they run when its store next opens, at a reader's connection or its activation, and do not fail the upgrade\n", 0},
		{"a project added since is not the upgrade's", migrationPlan{},
			[]schemaAt{web("0001_init")},
			[]schemaAt{web("0001_init"), schemaRan("project api", "project_api", "0001_init")},
			"migrations applied: none, as the schemas record them\n", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var b strings.Builder
			n := printApplied(&b, tt.plan, tt.before, tt.after)
			if b.String() != tt.want || n != tt.notRun {
				t.Errorf("got %d not run and\n%s\nwant %d and\n%s", n, b.String(), tt.notRun, tt.want)
			}
		})
	}
}
