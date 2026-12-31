package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/version"
)

// schemaFix is how to run `status --schema` where a refusal names no
// other fix: as the daemon's user, which alone reads the config file,
// and, where the AppArmor profiles are loaded, under the operator's,
// since the bridge's, which plain `ariesd status` runs under with SSH
// on, reaches no database.
func schemaFix(cmd string) string {
	return "fix: run it as the user ariesd runs as, under the operator's AppArmor profile where the profiles are loaded: " +
		"sudo -u aries -H sh -c 'cd /var/lib/aries && aa-exec -p ariesd-admin -- ariesd " + cmd + "'"
}

// pgFix is the fix for a database `status --schema` could not read that
// refused it nothing.
const pgFix = "fix: check that Postgres is running and that the DSN ariesd's config file names reaches it, then retry"

// schemaRefusal gives err a fix where it has none: the operator's
// profile for a permission refused, which is what the bridge's AppArmor
// profile does to a connection, and otherwise Postgres itself.
func schemaRefusal(err error) error { return schemaRefusalFor(err, "status --schema") }

// schemaRefusalFor is schemaRefusal for the command cmd ("migrations
// --plan"), which the operator's fix runs again.
func schemaRefusalFor(err error, cmd string) error {
	switch {
	case err == nil || strings.Contains(err.Error(), "fix:"):
		return err
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("read the schemas: %w; %s", err, schemaFix(cmd))
	}
	return fmt.Errorf("read the schemas: %w; %s", err, pgFix)
}

// schemaStatus runs `ariesd status --schema`: how far each schema the
// daemon serves has migrated, as each schema's own table records it,
// beside the migrations this binary carries. It reads the database
// read-only, as `upgrade --check` does, so it answers with the daemon
// stopped, and with one of another version running.
func schemaStatus(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string, asJSON bool) error {
	carries := migrationSet{}
	var err error
	if carries.project, err = store.Migrations(false); err == nil {
		carries.control, err = store.Migrations(true)
	}
	if err != nil {
		return err
	}
	schemas, err := readSchemas(ctx, env, fl, cfgPath)
	err = schemaRefusal(err)
	if asJSON {
		return printJSONOr(env, schemasDoc(version.Version, carries, schemas), err)
	}
	if len(schemas) > 0 {
		// What was read before the error, such as the control store's
		// line when the projects cannot be listed.
		printSchemas(env.stdout, version.Version, carries, schemas)
	}
	return err
}

// schemasReport is `status --schema --json`.
type schemasReport struct {
	// Version is this binary's, whose migrations ToRun and Newer are of.
	Version string         `json:"version"`
	Schemas []schemaReport `json:"schemas"`
}

// schemaReport is one schema, as its table records it.
type schemaReport struct {
	Label   string `json:"label"`
	Schema  string `json:"schema"`
	Control bool   `json:"control"`
	// Version is the last migration's number, 0 for none; Last its name
	// and AppliedAt when it ran, in RFC 3339 and UTC.
	Version   int    `json:"version"`
	Last      string `json:"last,omitempty"`
	AppliedAt string `json:"applied_at,omitempty"`
	// ToRun is what this binary would run at its start, and Newer that
	// the schema is past every migration it carries, which it refuses.
	ToRun []string `json:"to_run,omitempty"`
	Newer bool     `json:"newer,omitempty"`
}

// schemasDoc reports schemas against the migrations carries lists.
func schemasDoc(v string, carries migrationSet, schemas []schemaAt) schemasReport {
	doc := schemasReport{Version: v, Schemas: make([]schemaReport, 0, len(schemas))}
	for _, sc := range schemas {
		names := carries.project
		if sc.control {
			names = carries.control
		}
		r := schemaReport{Label: sc.label, Schema: sc.schema, Control: sc.control, Version: sc.version}
		if n := len(sc.applied); n > 0 {
			r.Last = sc.applied[n-1].Name
			r.AppliedAt = sc.applied[n-1].AppliedAt.UTC().Format(time.RFC3339)
		}
		switch {
		case sc.version > len(names):
			r.Newer = true
		case sc.version < len(names):
			r.ToRun = names[max(sc.version, 0):]
		}
		doc.Schemas = append(doc.Schemas, r)
	}
	return doc
}

// printSchemas writes `status --schema`: a line naming this binary,
// then a line for each schema with its last migration and when it ran,
// and what this binary would make of it.
func printSchemas(w io.Writer, v string, carries migrationSet, schemas []schemaAt) {
	_, _ = fmt.Fprintf(w, "ariesd %s, and the schemas as their tables record them:\n", v)
	for _, r := range schemasDoc(v, carries, schemas).Schemas {
		at := "none run"
		if r.Last != "" {
			at = r.Last + ", applied " + r.AppliedAt
		}
		var then string
		switch {
		case r.Newer:
			names := carries.project
			if r.Control {
				names = carries.control
			}
			to := "none"
			if len(names) > 0 {
				to = names[len(names)-1]
			}
			then = "; newer than this ariesd, which runs to " + to + " and refuses it"
		case len(r.ToRun) > 0:
			then = "; this ariesd runs " + strings.Join(r.ToRun, " ") + " at its start"
		}
		_, _ = fmt.Fprintf(w, "  %s (schema %s): %s%s\n", r.Label, r.Schema, at, then)
	}
}
