package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/release"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// `ariesd upgrade --rollback --restore-dump FILE` leaves a release that
// migrated the database in one step: it stops the unit, restores the
// dump upgrade took or checked before the migrations, puts the previous
// binary back and restarts it, checking its health as upgrade does.
// Everything it can check is checked before the stop, so that a refusal
// changes nothing; the restore runs in one transaction, so that a
// failed one leaves the database as it was.

// dumpTOC is what a dump's table of contents says of its schemas.
type dumpTOC struct {
	// tables holds each schema the dump has a table of.
	tables map[string]bool
	// created holds each schema the dump makes (a SCHEMA entry): every
	// one but public, which Postgres makes with the database.
	created map[string]bool
}

// parseTOC reads what `pg_restore --list` printed. Each entry is
// "ID; CATALOG OID TYPE ...": a schema's is "SCHEMA - NAME OWNER", and a
// table's "TABLE NAMESPACE NAME OWNER". The types of two words that
// begin with TABLE (TABLE DATA, TABLE ATTACH) are told apart by their
// second word, which no schema ariesd makes is named: those are lower
// case.
func parseTOC(out []byte) (dumpTOC, error) {
	toc := dumpTOC{tables: map[string]bool{}, created: map[string]bool{}}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		_, entry, ok := strings.Cut(line, ";")
		f := strings.Fields(entry)
		if !ok || len(f) < 4 {
			continue
		}
		f = f[2:] // the catalog and the object's OIDs
		switch {
		case len(f) >= 3 && f[0] == "SCHEMA" && f[1] == "-":
			toc.created[f[2]] = true
		case len(f) >= 3 && f[0] == "TABLE" && f[1] != "DATA" && f[1] != "ATTACH":
			toc.tables[f[1]] = true
		}
	}
	if err := sc.Err(); err != nil {
		return dumpTOC{}, err
	}
	if len(toc.tables) == 0 && len(toc.created) == 0 {
		return dumpTOC{}, errors.New("it holds no schema and no table")
	}
	return toc, nil
}

// restoreSchema is a schema the restore replaces: dropped with all it
// holds, then made again, by the dump's script or, with create set, by
// the restore itself, owned by ariesd's role.
type restoreSchema struct {
	name   string
	create bool
}

// restorePlan returns the schemas a restore of a dump with toc replaces,
// by name, and those of served, the schemas the daemon serves now, the
// dump neither makes nor holds a table of: a dump that is not of this
// database, or one taken before a project was made. (A project's
// schema is empty until its store first opens.)
func restorePlan(toc dumpTOC, served []schemaAt) (plan []restoreSchema, missing []schemaAt) {
	for _, sc := range served {
		if !toc.tables[sc.schema] && !toc.created[sc.schema] {
			missing = append(missing, sc)
		}
	}
	names := make(map[string]bool, len(toc.tables)+len(toc.created))
	for n := range toc.tables {
		names[n] = true
	}
	for n := range toc.created {
		names[n] = true
	}
	for n := range names {
		plan = append(plan, restoreSchema{name: n, create: !toc.created[n]})
	}
	slices.SortFunc(plan, func(a, b restoreSchema) int { return strings.Compare(a.name, b.name) })
	return plan, missing
}

// rollbackRestore runs `upgrade --rollback --restore-dump file`.
func rollbackRestore(ctx context.Context, env adminEnv, d upgradeDeps, fl server.Settings, cfgPath string, s server.Settings, unit, exe, file string) error {
	nothing := "fix: nothing was changed; "
	swap := release.Swap{Exe: exe, GOOS: d.goos}
	if fi, err := os.Lstat(swap.Prev()); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%w at %s; %snothing to roll back (already rolled back, or never upgraded); restore the dump by hand (docs/server.md, Restore)",
			release.ErrNoPrevious, swap.Prev(), nothing)
	}
	f, err := os.Open(file) //nolint:gosec // the operator names it
	if err != nil {
		return fmt.Errorf("--restore-dump %s: %w; %sgive the dump upgrade took or checked, whose path it printed on its dump: line", file, err, nothing)
	}
	defer func() { _ = f.Close() }()
	if err := dumpFormat(f); err != nil {
		return fmt.Errorf("--restore-dump %s: %w; %sgive the dump upgrade took or checked, whose path it printed on its dump: line", file, err, nothing)
	}
	toc, err := d.readTOC(ctx, s, f)
	if err != nil {
		return fmt.Errorf("--restore-dump %s: read its contents: %w; %sgive a dump pg_restore --list can read", file, err, nothing)
	}
	served, err := d.schemas(ctx, env, fl, cfgPath)
	if err != nil {
		return fmt.Errorf("read the schemas ariesd serves: %w; %smake sure Postgres is running and retry", err, nothing)
	}
	plan, missing := restorePlan(toc, served)
	if len(missing) > 0 {
		names := make([]string, len(missing))
		for i, m := range missing {
			names[i] = fmt.Sprintf("%s (schema %s)", m.label, m.schema)
		}
		return fmt.Errorf("--restore-dump %s does not hold %s, which ariesd serves; %sgive a dump of this database taken before the upgrade, "+
			"or restore by hand what you mean to (docs/server.md, Restore)", file, strings.Join(names, ", "), nothing)
	}
	names := make([]string, len(plan))
	for i, p := range plan {
		names[i] = p.name
	}
	word := "schema"
	if len(names) > 1 {
		word = "schemas"
	}
	_, _ = fmt.Fprintf(env.stdout, "restore: %s replaces %s %s; what was written since it was taken is lost\n", file, word, strings.Join(names, " "))

	if err := d.stop(ctx, unit); err != nil {
		return fmt.Errorf("stop %s: %w; %sallow it in sudoers (USER ALL=(root) NOPASSWD: /usr/bin/systemctl stop %s), or restore by hand (docs/server.md, Restore)", unit, err, nothing, unit)
	}
	if err := d.restore(ctx, s, f, plan); err != nil {
		// One transaction: the database is as it was, and so is the
		// binary. Start the daemon again as it was.
		if herr := restartHealthy(ctx, d, s, unit, d.current); herr != nil {
			return fmt.Errorf("restore %s: %w; the database is as it was, and the binary too, but restarting ariesd %s failed: %w; fix: check `journalctl -u %s`",
				file, err, d.current, herr, unit)
		}
		return fmt.Errorf("restore %s: %w; the database is as it was, and restarted ariesd %s, which is running; fix: read the error above, then retry", file, err, d.current)
	}
	if err := swap.Rollback(); err != nil {
		return fmt.Errorf("restored the database from %s, but restoring the previous binary failed: %w; %s is stopped; fix: copy %s over %s by hand, then restart %s",
			file, err, unit, swap.Prev(), exe, unit)
	}
	if err := renewEpochs(ctx, env, d, fl, exe, cfgPath); err != nil {
		return fmt.Errorf("restored the database from %s and the previous ariesd, but renewing the log's epoch failed: %w; %s is stopped; "+
			"fix: run `ariesd control new-epoch` as ariesd's user (docs/server.md, Restore), then start %s", file, err, unit, unit)
	}
	if err := restartHealthy(ctx, d, s, unit, ""); err != nil {
		return fmt.Errorf("restored the database from %s and the previous ariesd, but it is not healthy: %w; fix: check `journalctl -u %s`", file, err, unit)
	}
	_, _ = fmt.Fprintf(env.stdout, "restored the database from %s and the previous ariesd; %s restarted and healthy\n", file, unit)
	return nil
}

// epochMigration is the project migration that gives a log its epoch: a
// binary that carries it keeps one, and has `ariesd control new-epoch`.
const epochMigration = "0013_log_epoch"

// renewEpochs gives each restored project's log a new epoch
// (event-export.md §4.1), as an operator's `ariesd control new-epoch`
// does after a restore by hand: the restored log numbers its next events
// with seqs a reader of the op events may already hold. It runs the
// restored binary at exe, ariesd stopped, so that the schemas it writes
// are at its own migrations; one that carries no epoch has none to
// renew, and the next upgrade's migration writes one.
func renewEpochs(ctx context.Context, env adminEnv, d upgradeDeps, fl server.Settings, exe, cfgPath string) error {
	ms, err := d.migrations(ctx, exe)
	if err != nil {
		return fmt.Errorf("read the restored binary's migrations: %w", err)
	}
	if !slices.Contains(ms.project, epochMigration) {
		_, _ = fmt.Fprintln(env.stdout, "epoch: the restored ariesd keeps no log epoch, so there is none to renew")
		return nil
	}
	return d.newEpoch(ctx, exe, newEpochFlags(fl, cfgPath), env.stdout)
}

// newEpochFlags are the flags of upgrade's own that new-epoch must be
// given to reach the database upgrade restored: the config file, the
// DSN, and --dev with --allow-unsafe-account, which upgrade refused
// without --dev, each only when it was given. A DSN on the command line
// holds no password: ResolveSettings refused one.
func newEpochFlags(fl server.Settings, cfgPath string) []string {
	var flags []string
	if cfgPath != "" {
		flags = append(flags, "--config", cfgPath)
	}
	if fl.DSN != "" {
		flags = append(flags, "--dsn", fl.DSN)
	}
	if fl.AllowUnsafeAccount {
		flags = append(flags, "--dev", "--allow-unsafe-account")
	}
	return flags
}

// runNewEpoch runs `PATH control new-epoch FLAGS...`, its stdout to
// stdout; its stderr is part of an error.
func runNewEpoch(ctx context.Context, path string, flags []string, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	args := append([]string{"control", "new-epoch"}, flags...)
	var errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // path is the binary the rollback just restored
	cmd.Stdout, cmd.Stderr = stdout, &errOut
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s control new-epoch: %w: %s", path, err, strings.TrimSpace(errOut.String()))
	}
	return nil
}

// dumpFormat refuses an open file that is not a dump in pg_dump's custom
// format, and leaves it read from the start.
func dumpFormat(f *os.File) error {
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
	_, err = f.Seek(0, io.SeekStart)
	return err
}

// pgRun runs a Postgres client program for the database s.DSN names, as
// pgDumpTo does: the one of the server's major version, with a password
// the DSN holds in PGPASSWORD and redacted from what it says. It returns
// the URI to connect by, which holds no password, and the runner.
func pgRun(ctx context.Context, s server.Settings) (string, func(stdin io.Reader, stdout io.Writer, name string, args ...string) error, error) {
	uri, password, err := store.DumpTarget(s.DSN)
	if err != nil {
		return "", nil, err
	}
	db, err := store.OpenDB(ctx, s.DSN, store.DBOptions{Conns: 1})
	if err != nil {
		return "", nil, err
	}
	major, err := db.ServerMajor(ctx)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", nil, err
	}
	env := os.Environ()
	if password != "" {
		env = append(env, "PGPASSWORD="+password)
	}
	return uri, func(stdin io.Reader, stdout io.Writer, name string, args ...string) error {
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
	}, nil
}

// pgTOC reads the table of contents of the dump f with pg_restore
// --list, from its standard input, and leaves f read from the start.
func pgTOC(ctx context.Context, s server.Settings, f *os.File) (dumpTOC, error) {
	_, run, err := pgRun(ctx, s)
	if err != nil {
		return dumpTOC{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return dumpTOC{}, err
	}
	var out bytes.Buffer
	if err := run(f, &out, "pg_restore", "--list"); err != nil {
		return dumpTOC{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return dumpTOC{}, err
	}
	return parseTOC(out.Bytes())
}

// pgRestore replaces the schemas of plan with what the dump f holds, as
// ariesd's role, in one transaction: psql --single-transaction runs a
// DROP SCHEMA … CASCADE for each, a CREATE SCHEMA for each the dump does
// not make, and then the script pg_restore writes of the whole dump,
// with no owner (ariesd's role owns all it makes) and no grant (ariesd
// grants nothing). psql stops at the first error, and the transaction
// is rolled back. The dump goes through f alone, as pgDumpTo's does.
func pgRestore(ctx context.Context, s server.Settings, f *os.File, plan []restoreSchema) error {
	uri, run, err := pgRun(ctx, s)
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var pre strings.Builder
	for _, p := range plan {
		fmt.Fprintf(&pre, "DROP SCHEMA IF EXISTS %s CASCADE;\n", quoteIdent(p.name))
	}
	for _, p := range plan {
		if p.create {
			fmt.Fprintf(&pre, "CREATE SCHEMA %s;\n", quoteIdent(p.name))
		}
	}
	pr, pw := io.Pipe()
	script := make(chan error, 1)
	go func() {
		err := run(f, pw, "pg_restore", "--file=-", "--no-owner", "--no-acl")
		_ = pw.CloseWithError(err)
		script <- err
	}()
	err = run(io.MultiReader(strings.NewReader(pre.String()), pr), io.Discard,
		"psql", "--no-psqlrc", "--quiet", "--single-transaction", "--set=ON_ERROR_STOP=1", "--file=-", "--dbname="+uri)
	// psql may stop before it has read the whole script: let pg_restore
	// end on the closed pipe rather than wait for a reader.
	_ = pr.Close()
	serr := <-script
	if err != nil {
		return err
	}
	return serr
}

// quoteIdent quotes a name as an SQL identifier.
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// systemctlStop stops unit, through sudo -n as systemctlRestart does.
func systemctlStop(ctx context.Context, unit string) error {
	return systemctl(ctx, "stop", unit)
}
