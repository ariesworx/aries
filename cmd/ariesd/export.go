package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"

	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// exportCmd runs `ariesd export [--config FILE] [--dsn DSN] [--project
// UUID] -o FILE`: a dump of one project's whole schema in pg_dump's
// custom format, taken as `ariesd upgrade` takes its dump of the
// database (decision 103). The project may be active or archived. It
// reads only, through pg_dump's own snapshot, so it runs beside the
// daemon. It is not export-bd, which writes a project's issues as bd's
// JSONL.
func exportCmd(ctx context.Context, env adminEnv, args []string) error {
	var fl server.Settings
	var cfgPath, out, project string
	set, err := adminFlags("export", args, &fl, &cfgPath, func(set *flag.FlagSet) {
		set.StringVar(&project, "project", "", "project UUID, on a server of many (default: the config file's)")
		set.StringVar(&out, "o", "", "the file to write the dump to, which must not exist")
	})
	if err != nil {
		return err
	}
	switch {
	case set.NArg() > 0:
		return usageError("export takes no arguments; name the dump with -o FILE")
	case out == "":
		return usageError("export needs -o FILE, a file that does not exist yet, for the dump")
	}
	s, err := server.ResolveSettings(fl, cfgPath, env.getenv)
	if err != nil {
		return err
	}
	if s.DSN == "" {
		return errors.New("no database DSN; fix: set $ARIESD_DSN or dsn: in the config file")
	}
	name, schema, err := exportTarget(ctx, s, project)
	if err != nil {
		return err
	}
	// Made here, and dumped into through this descriptor alone: O_EXCL
	// refuses a file or a link already at the path, and nothing opens
	// the path again.
	f, err := os.OpenFile(out, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the operator names it
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists; fix: name a file that does not exist yet with -o, so that no dump is overwritten", out)
	}
	if err != nil {
		return fmt.Errorf("create the export: %w; fix: choose a writable directory for -o", err)
	}
	err = pgDumpTo(ctx, s, f, schema)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(out)
		return fmt.Errorf("export project %s: %w; fix: make pg_dump reach the database as ariesd does (docs/server.md, Upgrades), then run it again", name, err)
	}
	_, _ = fmt.Fprintf(env.stderr, "exported project %s (schema %s) to %s (%s)\n", name, schema, out, statDump(out))
	return nil
}

// exportTarget names the project an export is of, and its schema: on a
// server of many projects the one project names, in any state (an
// archived project is exported as an active one is), or the config
// file's; on a server of one, the schema its DSN names.
func exportTarget(ctx context.Context, s server.Settings, project string) (name, schema string, err error) {
	if s.ControlSchema == "" {
		if project != "" {
			return "", "", usageError("--project picks one project of a server of many; this server has no control_schema and holds the one in its DSN")
		}
		d, err := store.ParseDSN(s.DSN)
		if err != nil {
			return "", "", err
		}
		if !store.ValidSchemaName(d.Schema) {
			return "", "", fmt.Errorf("the DSN's schema %q is not one aries names; fix: export it with pg_dump by hand", d.Schema)
		}
		// A server of one project has no name for it but its UUID, which
		// the config file may leave out.
		return cmp.Or(s.Project, "of this server"), d.Schema, nil
	}
	p, err := adminProject(ctx, s, project)
	if err != nil {
		return "", "", err
	}
	return p.Name, p.Schema, nil
}
