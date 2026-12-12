package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// Migrations only go forward, and --rollback swaps only the binary, so
// an upgrade whose release migrates the database takes a dump first:
// with nothing else to go back to, a release that migrated and then
// misbehaves can only be left by restoring it. The running binary does
// not know what the target release carries, so it asks the release
// itself (`ariesd migrations`, run in the staged, verified binary) and
// compares that with how far each schema has run.

// freshDump is how old a dump given with --dump may be.
const freshDump = time.Hour

// dumpsDir is the directory upgrade writes its dumps to, under the home
// directory, when upgrade_dumps does not name one.
const dumpsDir = "upgrade-dumps"

// migrationSet is what a binary's `ariesd migrations` lists: the names
// (NNNN_name) of its migrations of a project's schema and of the
// control store's, in order.
type migrationSet struct {
	project, control []string
}

// migrationsCmd runs `ariesd migrations`: one line for each migration
// this binary carries, "project NNNN_name" or "control NNNN_name". An
// older ariesd runs it in a release it is about to install.
func migrationsCmd(env adminEnv, args []string) error {
	if len(args) > 0 {
		return usageError("migrations takes no arguments")
	}
	for _, set := range []struct {
		kind    string
		control bool
	}{{"project", false}, {"control", true}} {
		names, err := store.Migrations(set.control)
		if err != nil {
			return err
		}
		for _, n := range names {
			_, _ = fmt.Fprintf(env.stdout, "%s %s\n", set.kind, n)
		}
	}
	return nil
}

// parseMigrations reads what `ariesd migrations` printed.
func parseMigrations(out []byte) (migrationSet, error) {
	var m migrationSet
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		kind, name, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		num, _, numOK := strings.Cut(name, "_")
		if _, err := strconv.Atoi(num); !ok || !numOK || err != nil || len(num) != 4 {
			return migrationSet{}, fmt.Errorf("unexpected line %q", sc.Text())
		}
		switch kind {
		case "project":
			m.project = append(m.project, name)
		case "control":
			m.control = append(m.control, name)
		default:
			return migrationSet{}, fmt.Errorf("unexpected line %q", sc.Text())
		}
	}
	if len(m.project) == 0 {
		return migrationSet{}, errors.New("it listed no migration of a project")
	}
	return m, nil
}

// runMigrations runs `<path> migrations`, path being the release's
// staged, verified binary. A release older than the command fails it;
// the caller takes that as migrations it cannot name.
func runMigrations(ctx context.Context, path string) (migrationSet, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, path, "migrations") //nolint:gosec // path is the verified binary just staged
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return migrationSet{}, fmt.Errorf("%w: %s", err, strings.TrimSpace(errOut.String()))
	}
	return parseMigrations(out.Bytes())
}

// schemaAt is a schema the restarted daemon migrates at its start, and
// how far it has run.
type schemaAt struct {
	// label names it for people: "control store", or "project NAME".
	label   string
	schema  string
	control bool
	// archived is set for an archived project's schema: its migrations
	// run at the daemon's start as an active one's, but one that has not
	// run does not fail the upgrade (the maintainer's decision, 12 Dec
	// 2026); they run when its store next opens.
	archived bool
	version  int
	// applied is what the schema's table records, in order, where it
	// was read.
	applied []store.AppliedMigration
	// skipped says why a schema read before an upgrade was not read
	// after it: "no longer served" or "no longer exists".
	skipped string
}

// readApplied reads the migrations schema has run, as its table records
// them.
func readApplied(ctx context.Context, db *store.DB, sc schemaAt) (schemaAt, error) {
	applied, err := db.Applied(ctx, sc.schema, sc.control)
	if err != nil {
		return schemaAt{}, err
	}
	sc.applied = applied
	if len(applied) > 0 {
		sc.version = applied[len(applied)-1].Version
	}
	return sc, nil
}

// readSchemas reads how far each schema the restarted daemon would
// migrate has run: the one project's, or the control store's and each
// active or archived project's (an archived one is served read-only,
// and migrated at the start with the active ones, decision 103). It
// changes nothing, beside the running daemon.
func readSchemas(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string) ([]schemaAt, error) {
	var out []schemaAt
	err := eachSchema(ctx, env, fl, cfgPath, func(db *store.DB, at schemaAt) error {
		sc, err := readApplied(ctx, db, at)
		if err != nil {
			return err
		}
		out = append(out, sc)
		return nil
	})
	return out, err
}

// rereadSchemas reads again the schemas readSchemas read before an
// upgrade, by name. It opens no store: the binary that runs the upgrade
// refuses to open a control store the new release has migrated. A
// project no longer served (neither active nor archived), which the
// restarted daemon does not migrate, and a schema that no longer exists
// are not read, and say so in skipped.
func rereadSchemas(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string, before []schemaAt) ([]schemaAt, error) {
	db, _, err := openSchemaDB(ctx, env, fl, cfgPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	var served map[string]store.ProjectState
	for _, b := range before {
		if !b.control {
			continue
		}
		projects, err := db.ServedProjects(ctx, b.schema)
		if err != nil {
			return nil, err
		}
		served = make(map[string]store.ProjectState, len(projects))
		for _, p := range projects {
			served[p.Schema] = p.State
		}
	}
	out := make([]schemaAt, 0, len(before))
	for _, b := range before {
		if served != nil && !b.control {
			// Archived or activated since the plan: its state now.
			b.archived = served[b.schema] == store.ProjectArchived
		}
		skip := schemaAt{label: b.label, schema: b.schema, control: b.control, archived: b.archived}
		if served != nil && !b.control && served[b.schema] == "" {
			skip.skipped = "no longer served"
			out = append(out, skip)
			continue
		}
		switch ok, err := db.SchemaExists(ctx, b.schema); {
		case err != nil:
			return nil, err
		case !ok:
			skip.skipped = "no longer exists"
			out = append(out, skip)
			continue
		}
		sc, err := readApplied(ctx, db, schemaAt{label: b.label, schema: b.schema, control: b.control, archived: b.archived})
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, nil
}

// openSchemaDB opens the database the settings name, with the settings
// it resolved.
func openSchemaDB(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string) (*store.DB, server.Settings, error) {
	s, err := server.ResolveSettings(fl, cfgPath, env.getenv)
	if err != nil {
		return nil, s, err
	}
	if s.DSN == "" {
		return nil, s, errors.New("no database DSN; fix: set $ARIESD_DSN or dsn: in the config file")
	}
	db, err := store.OpenDB(ctx, s.DSN, store.DBOptions{Conns: 2})
	return db, s, err
}

// eachSchema calls fn for each schema the restarted daemon would serve:
// the one project's, or the control store's and each active or archived
// project's, labeled for people ("control store", "project NAME"), with
// archived set for an archived project's. It opens the
// database read-only, beside the running daemon, and stops at fn's
// first error.
func eachSchema(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string,
	fn func(db *store.DB, at schemaAt) error) error {
	db, s, err := openSchemaDB(ctx, env, fl, cfgPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	d, err := store.ParseDSN(s.DSN)
	if err != nil {
		return err
	}
	if s.ControlSchema == "" {
		return fn(db, schemaAt{label: "project " + s.Project, schema: d.Schema})
	}
	if err := fn(db, schemaAt{label: "control store", schema: s.ControlSchema, control: true}); err != nil {
		return err
	}
	// The projects table, read without opening the control store, which
	// this binary refuses read-only when it is behind its migrations, as
	// after an upgrade not yet restarted, or ahead of them, as after a
	// rollback.
	projects, err := db.ServedProjects(ctx, s.ControlSchema)
	if err != nil {
		return err
	}
	for _, p := range projects {
		if err := fn(db, schemaAt{label: "project " + p.Name, schema: p.Schema, archived: p.State == store.ProjectArchived}); err != nil {
			return err
		}
	}
	return nil
}

// pendingSchema is a schema and the migrations the release will run in
// it.
type pendingSchema struct {
	schemaAt
	names []string
}

// pendingMigrations returns, for each schema with any, the migrations of
// target past the version it has run to.
func pendingMigrations(target migrationSet, schemas []schemaAt) []pendingSchema {
	var out []pendingSchema
	for _, sc := range schemas {
		names := target.project
		if sc.control {
			names = target.control
		}
		if sc.version < len(names) {
			out = append(out, pendingSchema{schemaAt: sc, names: names[max(sc.version, 0):]})
		}
	}
	return out
}

// migrationPlan is what an upgrade to a release will migrate: the
// pending migrations by schema, or, with unknown set, that the release
// could not say, which is taken as migrations to come.
type migrationPlan struct {
	// schemas is how far each schema had run when the plan was made.
	schemas []schemaAt
	pending []pendingSchema
	unknown error
}

// needsDump reports whether the upgrade may migrate the database.
func (p migrationPlan) needsDump() bool { return p.unknown != nil || len(p.pending) > 0 }

// planMigrations asks the staged release at path what it carries and
// reads how far each schema has run. Failing to read the schemas is an
// error; a release that cannot list its migrations is a plan with
// unknown set.
func planMigrations(ctx context.Context, env adminEnv, d upgradeDeps, fl server.Settings, cfgPath, path string) (migrationPlan, error) {
	schemas, err := d.schemas(ctx, env, fl, cfgPath)
	if err != nil {
		return migrationPlan{}, err
	}
	target, err := d.migrations(ctx, path)
	if err != nil {
		return migrationPlan{schemas: schemas, unknown: err}, nil
	}
	return migrationPlan{schemas: schemas, pending: pendingMigrations(target, schemas)}, nil
}

// printApplied writes what the restarted daemon migrated, as each
// schema's own table records it, which is the check that the release's
// migrations ran: a line starting "migrations applied:", then a line
// for each schema that ran any, one for each schema where a migration
// the plan listed has not run, and one for each schema not read again
// (schemaAt.skipped), whose migrations are not the upgrade's. before is how far each schema
// had run when the plan was made, and after the same schemas read
// again; a schema after holds that before does not is not the
// upgrade's. It returns how many the plan listed that have not run in
// the control store and active projects' schemas: those in an archived
// project's are reported on lines of their own, saying when they run,
// and do not fail the upgrade (the maintainer's decision, 12 Dec 2026).
func printApplied(w io.Writer, plan migrationPlan, before, after []schemaAt) int {
	type key struct {
		schema  string
		control bool
	}
	was := make(map[key]int, len(before))
	for _, sc := range before {
		was[key{sc.schema, sc.control}] = sc.version
	}
	recorded := make(map[key]map[string]bool, len(after))
	skipped := make(map[key]bool)
	archived := make(map[key]bool)
	var lines []string
	ran := 0
	for _, sc := range after {
		k := key{sc.schema, sc.control}
		v, ok := was[k]
		if !ok {
			continue
		}
		archived[k] = sc.archived
		if sc.skipped != "" {
			// Not the upgrade's to migrate any more.
			skipped[k] = true
			lines = append(lines, fmt.Sprintf("  %s (schema %s): not read: %s\n", sc.label, sc.schema, sc.skipped))
			continue
		}
		recorded[k] = make(map[string]bool, len(sc.applied))
		var names []string
		for _, a := range sc.applied {
			recorded[k][a.Name] = true
			if a.Version > v {
				names = append(names, a.Name)
			}
		}
		if len(names) > 0 {
			ran += len(names)
			lines = append(lines, fmt.Sprintf("  %s (schema %s): %s\n", sc.label, sc.schema, strings.Join(names, " ")))
		}
	}
	notRun, archivedNotRun := 0, 0
	for _, ps := range plan.pending {
		if skipped[key{ps.schema, ps.control}] {
			continue
		}
		var names []string
		for _, n := range ps.names {
			if !recorded[key{ps.schema, ps.control}][n] {
				names = append(names, n)
			}
		}
		switch {
		case len(names) == 0:
		case archived[key{ps.schema, ps.control}]:
			archivedNotRun += len(names)
			lines = append(lines, fmt.Sprintf("  %s (schema %s), archived: not run yet: %s; they run when its store next opens, at a reader's connection or its activation, and do not fail the upgrade\n",
				ps.label, ps.schema, strings.Join(names, " ")))
		default:
			notRun += len(names)
			lines = append(lines, fmt.Sprintf("  %s (schema %s): not run: %s\n", ps.label, ps.schema, strings.Join(names, " ")))
		}
	}
	head := "none"
	if ran > 0 {
		head = strconv.Itoa(ran)
	}
	head = "migrations applied: " + head + ", as the schemas record them"
	switch {
	case notRun == 1:
		head += "; 1 the release carries has not run"
	case notRun > 1:
		head += fmt.Sprintf("; %d the release carries have not run", notRun)
	}
	switch {
	case archivedNotRun == 1:
		head += "; 1 in an archived project has not run yet, which is a warning"
	case archivedNotRun > 1:
		head += fmt.Sprintf("; %d in archived projects have not run yet, which is a warning", archivedNotRun)
	}
	_, _ = fmt.Fprintln(w, head)
	for _, l := range lines {
		_, _ = io.WriteString(w, l)
	}
	return notRun
}

// print writes the plan as `upgrade --check` reports it: a line starting
// "migrations:", then a line for each schema with any to run.
func (p migrationPlan) print(w io.Writer, tag string) {
	switch {
	case p.unknown != nil:
		_, _ = fmt.Fprintf(w, "migrations: %s cannot list its migrations (%v), so upgrade takes a dump first, as for any\n", tag, p.unknown)
	case len(p.pending) == 0:
		_, _ = fmt.Fprintln(w, "migrations: none to run, so upgrade takes no dump")
	default:
		n := 0
		for _, ps := range p.pending {
			n += len(ps.names)
		}
		_, _ = fmt.Fprintf(w, "migrations: %d to run, so upgrade takes a dump first\n", n)
		for _, ps := range p.pending {
			_, _ = fmt.Fprintf(w, "  %s (schema %s): %s\n", ps.label, ps.schema, strings.Join(ps.names, " "))
		}
	}
}

// dumpBeforeMigrations makes sure a fresh dump of the database exists
// before an upgrade that migrates it: the one --dump names, checked,
// or else one it takes into the dumps directory. It returns the dump's
// path. Nothing has been installed when it is called, so each refusal
// says nothing was changed.
func dumpBeforeMigrations(ctx context.Context, env adminEnv, d upgradeDeps, s server.Settings, given, cur, tag string) (string, error) {
	if given != "" {
		if err := checkDump(given, d.now()); err != nil {
			return "", fmt.Errorf("--dump %s: %w; fix: nothing was changed; give a dump taken in the last %s with pg_dump --format=custom, or leave --dump out and upgrade takes one", given, err, freshDump)
		}
		return given, nil
	}
	dir := s.UpgradeDumps
	if dir == "" {
		home := env.getenv("HOME")
		if home == "" || !filepath.IsAbs(home) {
			return "", errors.New("no directory for the dump: HOME is not set; fix: nothing was changed; set upgrade_dumps: in the config file, or run upgrade with sudo -H")
		}
		dir = filepath.Join(home, dumpsDir)
	}
	if err := dumpDir(dir); err != nil {
		return "", fmt.Errorf("%w; fix: nothing was changed; make %s a directory of the user who runs upgrade, mode 0700, or name another in upgrade_dumps", err, dir)
	}
	file := filepath.Join(dir, fmt.Sprintf("ariesd-%s-%s-to-%s.dump", d.now().UTC().Format("20060102T150405Z"), cur, tag))
	// Made here, and dumped into through this descriptor alone: O_EXCL
	// refuses a file or a link already at the path, and nothing opens
	// the path again.
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // dir is the operator's
	if err != nil {
		return "", fmt.Errorf("create the dump: %w; fix: nothing was changed; check %s", err, dir)
	}
	err = d.dump(ctx, s, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(file)
		return "", fmt.Errorf("dump the database before its migrations: %w; fix: nothing was changed; make pg_dump reach the database as ariesd does (docs/server.md, Upgrades), or take a dump yourself and give it with --dump FILE", err)
	}
	return file, nil
}

// dumpDir makes dir, mode 0700, or checks that the one there is a
// directory open to no one else.
func dumpDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is open to group or others (mode %04o), and a dump holds every project", dir, fi.Mode().Perm())
	}
	return nil
}

// pgdmpMagic begins every dump in pg_dump's custom format.
const pgdmpMagic = "PGDMP"

// checkDump refuses a file that is not a dump in pg_dump's custom
// format, or was written longer than freshDump before now.
func checkDump(path string, now time.Time) error {
	f, err := os.Open(path) //nolint:gosec // the operator names it
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	head := make([]byte, len(pgdmpMagic))
	if _, err := io.ReadFull(f, head); err != nil || string(head) != pgdmpMagic {
		return errors.New("not a dump in pg_dump's custom format")
	}
	if age := now.Sub(fi.ModTime()); age > freshDump {
		return fmt.Errorf("written %s ago, more than %s", age.Round(time.Minute), freshDump)
	}
	return nil
}

// pgDump dumps the whole database s.DSN names into f, as pgDumpTo does.
func pgDump(ctx context.Context, s server.Settings, f *os.File) error {
	return pgDumpTo(ctx, s, f, "")
}

// pgDumpTo dumps into f, an empty file opened to read and write, in
// pg_dump's custom format, as the role ariesd connects as, which owns
// every schema in the database: of the one schema it names, with what
// is in it (pg_dump --schema), or of the whole database when schema is
// "". The URI on pg_dump's command line holds no password: a password
// the DSN holds goes in PGPASSWORD. The dump goes through f alone:
// pg_dump writes its standard output, and pg_restore reads its standard
// input, so neither opens a path. It then reads the dump's table of
// contents back from the start of f with pg_restore --list, so that a
// dump that cannot be restored is not taken for one.
func pgDumpTo(ctx context.Context, s server.Settings, f *os.File, schema string) error {
	uri, password, err := store.DumpTarget(s.DSN)
	if err != nil {
		return err
	}
	db, err := store.OpenDB(ctx, s.DSN, store.DBOptions{Conns: 1})
	if err != nil {
		return err
	}
	major, err := db.ServerMajor(ctx)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	env := os.Environ()
	if password != "" {
		env = append(env, "PGPASSWORD="+password)
	}
	run := func(stdin io.Reader, stdout io.Writer, name string, args ...string) error {
		bin := pgBin(name, major)
		cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // a Postgres client program, with arguments of ours
		cmd.Env = env
		var errOut bytes.Buffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &errOut
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(errOut.String())
			if password != "" {
				msg = strings.ReplaceAll(msg, password, "REDACTED")
			}
			return fmt.Errorf("%s: %w: %s", bin, err, msg)
		}
		return nil
	}
	args := []string{"--format=custom", "--dbname=" + uri}
	if schema != "" {
		// A schema's name is checked (store.ValidSchemaName) before a
		// project is made, so it needs no quoting as a pattern.
		args = append(args, "--schema="+schema)
	}
	if err := run(nil, f, "pg_dump", args...); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return run(f, io.Discard, "pg_restore", "--list")
}

// pgBin finds a Postgres client program: the one of the server's major
// version where Debian and Ubuntu keep it, since a pg_dump older than
// the server refuses to dump it, or else the one on PATH.
func pgBin(name string, major int) string {
	p := filepath.Join("/usr/lib/postgresql", strconv.Itoa(major), "bin", name)
	if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
		return p
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return name
}

// dumpRefusal is an error of the dump step that upgrade returns as it is,
// rather than as a failure to replace the binary.
type dumpRefusal struct{ error }

func (e dumpRefusal) Unwrap() error { return e.error }

// statDump returns the size of the dump at path, for the line that names
// it.
func statDump(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "missing"
		}
		return "unreadable"
	}
	return strconv.FormatInt(fi.Size(), 10) + " bytes"
}
