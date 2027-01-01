package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ariesworx/aries/internal/safetext"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/version"
)

// The migration plan from the binary in hand (docs/design/kubernetes.md
// §8): what this binary would run at its start, read beside the running
// daemon, so that a Job that runs a new image before it replaces the old
// one knows by the exit status whether to take a dump. It is `status
// --schema`'s comparison, read the same way, with the exit status the
// decision.

// The plan's exit statuses beside 0, nothing to run; 1 is a failure to
// read the database and 2 a usage error, as for every command.
const (
	// exitPlanMigrate says this binary would run migrations at its
	// start: take a dump before it does.
	exitPlanMigrate = 10
	// exitPlanNewer says a schema is past every migration this binary
	// carries (store.ErrSchemaTooNew), which it refuses at its start.
	exitPlanNewer = 11
)

// The plan's words, in --json's "plan".
const (
	planNone    = "none"
	planMigrate = "migrate"
	planNewer   = "newer"
)

// newerFix is the plan's fix for a schema newer than the binary.
const newerFix = "run the release that migrated it, or restore the dump taken before that release (docs/server.md, Restore)"

// planReport is `migrations --plan --json`: status --schema's document
// and the plan made of it.
type planReport struct {
	schemasReport
	Plan string `json:"plan"`
	// Fix is what to do, with plan newer, which this binary refuses.
	Fix string `json:"fix,omitempty"`
	// carries is this binary's migrations, for the text's refusal.
	carries migrationSet
}

// planCmd runs `ariesd migrations --plan [--json | --out FILE] [--config
// FILE] [--dsn DSN]`.
func planCmd(ctx context.Context, env adminEnv, args []string) error {
	var fl server.Settings
	var cfgPath, outPath string
	var plan, asJSON bool
	fs := flag.NewFlagSet("migrations", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&plan, "plan", false, "compare this binary's migrations with the database's")
	fs.BoolVar(&asJSON, "json", false, "print one JSON document")
	fs.StringVar(&cfgPath, "config", "", "config file")
	fs.StringVar(&fl.DSN, "dsn", "", "the Postgres DSN, a postgres:// URL (no password)")
	fs.StringVar(&outPath, "out", "", "write the --json document to FILE, 0600, and exit 0 for none and migrate")
	if err := fs.Parse(args); err != nil {
		return usageError(err.Error())
	}
	switch {
	case fs.NArg() > 0:
		return usageError("migrations takes no arguments")
	case !plan:
		return usageError("--json, --out, --config and --dsn are for --plan")
	case asJSON && outPath != "":
		return usageError("--out writes the --json document to its file: give one or the other")
	}
	carries := migrationSet{}
	var err error
	if carries.project, err = store.Migrations(false); err == nil {
		carries.control, err = store.Migrations(true)
	}
	if err != nil {
		return err
	}
	schemas, err := readSchemas(ctx, env, fl, cfgPath)
	if err = schemaRefusalFor(err, "migrations --plan"); err != nil {
		// What was read is no plan: a schema not read may be behind.
		if asJSON {
			return printJSONOr(env, nil, err)
		}
		return err
	}
	doc := planDoc(version.Version, carries, schemas)
	if outPath != "" {
		return printPlanOut(env, doc, outPath)
	}
	return printPlan(env, doc, asJSON)
}

// printPlanOut writes the --json document to path and the text to
// stdout, for a Job's step in an image with no shell (the chart's
// pre-upgrade Job, docs/design/kubernetes.md §8), which cannot read an
// exit status of 10 as anything but a failure: so migrate exits 0, as
// none does, and the next step reads the file. newer still exits 11,
// which stops the Job, with the file written for it. The file is 0600
// (it names the server's schemas), made beside path and renamed into
// place, so a reader sees a whole document or none; a plan not read
// writes nothing.
func printPlanOut(env adminEnv, doc planReport, path string) error {
	b, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("encode the plan: %w", err)
	}
	if err := writeFileAtomic(path, append(safetext.JSON(b), '\n')); err != nil {
		return fmt.Errorf("write the plan to %s: %w; fix: give --out a path in a directory this user may write", safetext.From(path), err)
	}
	if err := printPlan(env, doc, false); err != nil && doc.Plan != planMigrate {
		return err
	}
	return nil
}

// writeFileAtomic writes b to path, 0600, through a temporary file in
// its directory renamed over it.
func writeFileAtomic(path string, b []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if err = f.Chmod(0o600); err != nil {
		return err
	}
	if _, err = f.Write(b); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// planDoc is the plan for schemas against the migrations carries lists:
// newer when any schema is past them, else migrate when any is behind.
func planDoc(v string, carries migrationSet, schemas []schemaAt) planReport {
	doc := planReport{schemasReport: schemasDoc(v, carries, schemas), Plan: planNone, carries: carries}
	for _, r := range doc.Schemas {
		switch {
		case r.Newer:
			doc.Plan, doc.Fix = planNewer, newerFix
		case len(r.ToRun) > 0 && doc.Plan == planNone:
			doc.Plan = planMigrate
		}
	}
	return doc
}

// printPlan writes the plan and returns its exit status: nil for none,
// else exitError. Text says what runs on stdout, and a newer schema as
// a refusal on stderr, a line for each and then the fix; --json prints
// the document alone, whatever the plan.
func printPlan(env adminEnv, doc planReport, asJSON bool) error {
	var code error
	switch doc.Plan {
	case planMigrate:
		code = exitError(exitPlanMigrate)
	case planNewer:
		code = exitError(exitPlanNewer)
	}
	if asJSON {
		b, err := json.Marshal(doc)
		if err != nil {
			return fmt.Errorf("encode the plan: %w", err)
		}
		if _, err := fmt.Fprintf(env.stdout, "%s\n", safetext.JSON(b)); err != nil {
			return err
		}
		return code
	}
	switch doc.Plan {
	case planNone:
		_, _ = fmt.Fprintf(env.stdout, "ariesd %s runs no migration at its start: no dump is needed\n", doc.Version)
	case planMigrate:
		n := 0
		for _, r := range doc.Schemas {
			n += len(r.ToRun)
		}
		word := "migrations"
		if n == 1 {
			word = "migration"
		}
		_, _ = fmt.Fprintf(env.stdout, "ariesd %s runs %d %s at its start: take a dump first\n", doc.Version, n, word)
		for _, r := range doc.Schemas {
			if len(r.ToRun) > 0 {
				_, _ = fmt.Fprintf(env.stdout, "  %s (schema %s): %s\n", r.Label, r.Schema, strings.Join(r.ToRun, " "))
			}
		}
	case planNewer:
		for _, r := range doc.Schemas {
			if !r.Newer {
				continue
			}
			names := doc.carries.project
			if r.Control {
				names = doc.carries.control
			}
			to := "none"
			if len(names) > 0 {
				to = names[len(names)-1]
			}
			_, _ = fmt.Fprintf(env.stderr, "ariesd: %s (schema %s) is at %s, newer than this ariesd %s, which runs to %s and refuses it\n",
				r.Label, r.Schema, r.Last, doc.Version, to)
		}
		_, _ = fmt.Fprintf(env.stderr, "ariesd: fix: %s\n", newerFix)
	}
	return code
}
