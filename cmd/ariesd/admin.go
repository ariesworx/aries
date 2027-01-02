package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ariesworx/aries/internal/bdimport"
	"github.com/ariesworx/aries/internal/handle"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
)

// exitError ends the program with a code after the command has already
// printed what went wrong.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit %d", int(e)) }

// adminEnv is what the admin commands read and write, so tests can run
// them in process.
type adminEnv struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	getenv         func(string) string
}

// osEnv is the adminEnv of this process.
func osEnv() adminEnv {
	return adminEnv{stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv}
}

// openAdminStore resolves the daemon's settings and opens its store
// directly, as the admin commands run on the server beside the daemon.
// On a server of many projects (control_schema) it opens the store of
// project, or of the config file's project when project is empty. A
// store opened to read only takes no writer's lock, and so opens while
// the daemon serves the project; one to write is refused then, with a
// fix that says to stop the daemon first.
func openAdminStore(ctx context.Context, env adminEnv, fl server.Settings, cfgPath, project string, readOnly bool) (*store.Store, error) {
	s, err := server.ResolveSettings(fl, cfgPath, env.getenv)
	if err != nil {
		return nil, err
	}
	if s.DSN == "" {
		return nil, errors.New("no database DSN; fix: set $ARIESD_DSN or dsn: in the config file")
	}
	dsn, prefix := s.DSN, s.Prefix
	switch {
	case s.ControlSchema != "":
		p, err := adminProject(ctx, s, project)
		if err != nil {
			return nil, err
		}
		if dsn, err = store.SchemaDSN(s.DSN, p.Schema); err != nil {
			return nil, err
		}
		prefix = p.Prefix
	case project != "":
		return nil, usageError("--project picks one project of a server of many; this server has no control_schema and holds the one in its DSN")
	}
	opts := store.Options{Prefix: prefix, AllowUnsafeAccount: s.AllowUnsafeAccount, Limits: s.Limits.Limits, ReadOnly: readOnly,
		RecordMachine: adminMachines(s)}
	if s.ControlSchema != "" {
		// The project's event log keeps the control store's handles,
		// as the daemon's store of it does (exit criterion I4).
		if opts.Names, err = adminNames(ctx, s); err != nil {
			return nil, err
		}
	}
	st, err := store.Open(ctx, dsn, opts)
	if readOnly && errors.Is(err, store.ErrSchemaOld) {
		// A schema behind this binary is one no daemon of this version
		// serves, since serving migrates it: opened to write, it is
		// migrated first, as the daemon would, and a daemon of an older
		// version still serving it refuses the open with its lock.
		opts.ReadOnly = false
		st, err = store.Open(ctx, dsn, opts)
	}
	if _, ok := errors.AsType[*store.UnsafeAccountError](err); ok {
		return nil, fmt.Errorf("open store: %w", err) // it names its own fix
	}
	if se, ok := errors.AsType[*store.ServedError](err); ok {
		return nil, fmt.Errorf("open store: schema %s is being written by another process, most likely the running ariesd; "+
			"fix: stop ariesd (sudo systemctl stop ariesd), run this again, then start it (export-bd and import-bd --dry-run only read, and run beside it)", se.Schema)
	}
	if err != nil {
		return nil, fmt.Errorf("open store: %w; fix: check the DSN and that Postgres is running", err)
	}
	return st, nil
}

// adminMachines is what a schema's machine names from before
// record_machine become if an admin command migrates it, as the daemon's
// open would: under hash, with the key the daemon made at
// telemetry: principals_key:, which this command reads and never makes.
// It reads the key when it first hashes a machine, not when a store is
// opened: a read-only open never migrates, so upgrade --check and
// export-bd never open the key, and the commands that write events or
// migrate read it once (deploy/apparmor's ariesd-admin allows the read).
func adminMachines(s server.Settings) func(string) (string, error) {
	type namer struct {
		hash  func(string) (handle.Handle, bool)
		noKey func() string
	}
	read := sync.OnceValue(func() namer {
		path, err := principalsKey(s)
		if err != nil {
			why := "no file is named for the key: " + err.Error()
			return namer{func(string) (handle.Handle, bool) { return handle.Handle{}, false }, func() string { return why }}
		}
		hash, noKey := telemetry.ReadMachineNamer(path)
		return namer{hash, noKey}
	})
	return server.MachineRecorder(s.RecordMachine,
		func(name string) (handle.Handle, bool) { return read().hash(name) },
		func() string { return read().noKey() })
}

// operatorMachine is what an operator's command on the server records
// as its machine: the server's host name, kept as record_machine says,
// as a client's is; with no key under hash, unknown, as a handshake
// keeps, since the command's own write must not fail for want of it.
func operatorMachine(s server.Settings) string {
	host, _ := os.Hostname()
	if host == "" {
		host = "server"
	}
	m, err := adminMachines(s)(host)
	if err != nil {
		return server.MachineUnrecorded
	}
	return m
}

// adminNames reads the principals' handles from the control store of a
// server of many projects, for a project's store an admin command opens.
func adminNames(ctx context.Context, s server.Settings) (store.Names, error) {
	ctl, err := openControl(ctx, s, nil, store.ControlOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	ps, err := ctl.Principals(ctx)
	if err = closeControl(err, ctl); err != nil {
		return nil, fmt.Errorf("read principals: %w; fix: check that Postgres is running", err)
	}
	return store.NamesOf(ps), nil
}

// adminProject looks up, in the control store of a server of many
// projects, the project an admin command acts on: id, or the config
// file's project when id is empty. It may be in any state, so that an
// archived project can still be exported.
func adminProject(ctx context.Context, s server.Settings, id string) (store.Project, error) {
	if id == "" {
		id = s.Project
	}
	if id == "" {
		return store.Project{}, errors.New("no project; fix: name one with --project UUID, or set project: in the config file")
	}
	ctl, err := openControl(ctx, s, nil, store.ControlOptions{ReadOnly: true})
	if err != nil {
		return store.Project{}, err
	}
	p, err := ctl.Project(ctx, id)
	if err = closeControl(err, ctl); err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrInvalid) {
			return store.Project{}, fmt.Errorf("project %q is not one of this server's; fix: give a project's UUID with --project, or run `ariesd control init` if none was adopted yet", id)
		}
		return store.Project{}, fmt.Errorf("read project %s: %w; fix: check that Postgres is running", id, err)
	}
	return p, nil
}

// adminFlags parses an admin command's flags: --config, --dsn, --dev,
// --allow-unsafe-account, and those extra registers. It returns the FlagSet,
// for the positional arguments, and refuses --allow-unsafe-account without
// --dev.
func adminFlags(name string, args []string, fl *server.Settings, cfgPath *string, extra func(*flag.FlagSet)) (*flag.FlagSet, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(cfgPath, "config", "", "config file")
	fs.StringVar(&fl.DSN, "dsn", "", "Postgres DSN, a postgres:// URL (no password)")
	var dev bool
	devFlags(fs, &dev, &fl.AllowUnsafeAccount)
	extra(fs)
	if err := fs.Parse(args); err != nil {
		return nil, usageError(err.Error())
	}
	return fs, checkDev(dev, fl.AllowUnsafeAccount)
}

// devFlags registers --dev and --allow-unsafe-account.
func devFlags(fs *flag.FlagSet, dev, unsafe *bool) {
	fs.BoolVar(dev, "dev", false, "development mode")
	fs.BoolVar(unsafe, "allow-unsafe-account", false, "open the store even as a superuser or a role with rights beyond its database (needs --dev)")
}

// checkDev refuses --allow-unsafe-account without --dev (decision D3): an
// unsafe database role is for a developer's own machine only.
func checkDev(dev, unsafe bool) error {
	if unsafe && !dev {
		return usageError("--allow-unsafe-account is for development only and needs --dev; on a server, give ariesd a role of its own that owns its database and nothing more (docs/server.md)")
	}
	return nil
}

// closeStore closes st, keeping err as it is when Close succeeds so that a
// bare exitError stays bare.
func closeStore(err error, st *store.Store) error {
	if cerr := st.Close(); cerr != nil {
		return errors.Join(err, fmt.Errorf("close store: %w", cerr))
	}
	return err
}

// importBD runs `ariesd import-bd [flags] FILE|-`.
func importBD(ctx context.Context, env adminEnv, args []string) (err error) {
	var fl server.Settings
	var cfgPath, principal, project string
	var dryRun, asJSON bool
	fs, err := adminFlags("import-bd", args, &fl, &cfgPath, func(fs *flag.FlagSet) {
		fs.StringVar(&project, "project", "", "project UUID, on a server of many (default: the config file's)")
		fs.StringVar(&principal, "principal", "import", "principal recorded on the import's events")
		fs.BoolVar(&dryRun, "dry-run", false, "report what would change; write nothing")
		fs.BoolVar(&asJSON, "json", false, "print one JSON document")
	})
	if err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usageError("import-bd takes one file (or - for stdin)")
	}
	name := fs.Arg(0)
	in := env.stdin
	if name != "-" {
		f, err := os.Open(name) //nolint:gosec // the admin names the file
		if err != nil {
			return fmt.Errorf("%w; fix: give the path of bd's export (bd export -o FILE)", err)
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	s, err := server.ResolveSettings(fl, cfgPath, env.getenv)
	if err != nil {
		return err
	}
	actor := store.Actor{Principal: principal, Session: "import-bd-" + time.Now().UTC().Format("20060102T150405Z"), Machine: operatorMachine(s)}

	st, err := openAdminStore(ctx, env, fl, cfgPath, project, dryRun)
	if err != nil {
		return err
	}
	defer func() { err = closeStore(err, st) }()

	rep, ierr := bdimport.Import(ctx, st, in, bdimport.Options{Actor: actor, DryRun: dryRun})
	if ierr != nil {
		return fmt.Errorf("import %s stopped: %w; fix: correct the cause and run it again (it is safe to rerun)", filepath.Base(name), ierr)
	}
	if asJSON {
		doc := struct {
			Summary string `json:"summary"`
			*bdimport.Report
		}{rep.Summary(), rep}
		enc := json.NewEncoder(env.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			return fmt.Errorf("encode report: %w", err)
		}
	} else {
		for _, p := range rep.Problems {
			_, _ = fmt.Fprintln(env.stderr, p.Text())
		}
		_, _ = fmt.Fprintln(env.stdout, rep.Summary())
	}
	if rep.Errors() > 0 {
		return exitError(1)
	}
	return nil
}

// exportBD runs `ariesd export-bd [flags] [-o FILE]`.
func exportBD(ctx context.Context, env adminEnv, args []string) (err error) {
	var fl server.Settings
	var cfgPath, out, project string
	fs, err := adminFlags("export-bd", args, &fl, &cfgPath, func(fs *flag.FlagSet) {
		fs.StringVar(&project, "project", "", "project UUID, on a server of many (default: the config file's)")
		fs.StringVar(&out, "o", "", "write to FILE instead of stdout")
	})
	if err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageError("export-bd takes no arguments; use -o FILE")
	}
	st, err := openAdminStore(ctx, env, fl, cfgPath, project, true)
	if err != nil {
		return err
	}
	defer func() { err = closeStore(err, st) }()

	w := env.stdout
	var f *os.File
	if out != "" {
		// Write beside the target and rename, so a failed export never
		// leaves a truncated file behind.
		f, err = os.CreateTemp(filepath.Dir(out), ".export-bd-*")
		if err != nil {
			return fmt.Errorf("%w; fix: choose a writable directory for -o", err)
		}
		defer func() {
			if err != nil {
				_ = f.Close()
				_ = os.Remove(f.Name())
			}
		}()
		w = f
	}
	n, err := bdimport.Export(ctx, st, w)
	if err != nil {
		return fmt.Errorf("export: %w; fix: check the store is reachable and run it again", err)
	}
	if f != nil {
		if err = f.Close(); err != nil {
			return fmt.Errorf("export: %w", err)
		}
		if err = os.Rename(f.Name(), out); err != nil {
			return fmt.Errorf("export: %w", err)
		}
		_, _ = fmt.Fprintf(env.stderr, "exported %d issues to %s\n", n, out)
	}
	return nil
}
