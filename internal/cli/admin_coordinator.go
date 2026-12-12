package cli

import (
	"context"
	"fmt"

	"github.com/ariesworx/aries/internal/proto"
)

// The role @coordinators (docs/design/messages.md §3.1): the members of a
// project a message to @coordinators reaches, granted by the project's
// admin or a server admin from their own terminal.

const coordinatorUsage = "admin coordinator grant NAME [--project P] | revoke NAME [--project P] | list [--project P]"

func adminCoordinator(ctx context.Context, r *runner, args []string) error {
	const usage = coordinatorUsage
	fs := r.newFlags("admin coordinator")
	project := fs.String("project", "", "the project: a UUID or a name (default: this repository's)")
	pos, err := parse(fs, args, usage)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return usagef(usage, "admin coordinator needs grant, revoke or list")
	}
	switch pos[0] {
	case "list":
		if len(pos) != 1 {
			return usagef(usage, "coordinator list takes no arguments; name a project with --project")
		}
		var out proto.CoordinatorListResult
		if err := r.call(ctx, proto.OpCoordinatorList, proto.CoordinatorListArgs{Project: *project}, &out); err != nil {
			return err
		}
		if out.Coordinators == nil {
			out.Coordinators = []proto.CoordinatorRow{}
		}
		if r.json {
			r.emit(out)
			return nil
		}
		if len(out.Coordinators) == 0 {
			_, _ = fmt.Fprintf(r.env.Stdout, "no coordinators in %s\n", esc(out.ProjectName))
		}
		for _, c := range out.Coordinators {
			_, _ = fmt.Fprintf(r.env.Stdout, "%s granted by %s %s\n", esc(c.Name), esc(c.GrantedBy), when(c.GrantedAt))
		}
		return nil
	case "grant", "revoke":
		if len(pos) != 2 {
			return usagef(usage, "coordinator %s needs one principal, such as bob", pos[0])
		}
		op := proto.OpCoordinatorGrant
		if pos[0] == "revoke" {
			op = proto.OpCoordinatorRevoke
		}
		var out proto.CoordinatorWriteResult
		if err := r.call(ctx, op, proto.CoordinatorArgs{Name: pos[1], Project: *project}, &out); err != nil {
			return err
		}
		if r.json {
			r.emit(out)
			return nil
		}
		what := "revoked"
		if pos[0] == "grant" {
			what = "granted"
			if !out.Changed {
				what = "unchanged"
			}
		}
		_, _ = fmt.Fprintf(r.env.Stdout, "%s %s in %s\n", esc(out.Name), what, esc(out.ProjectName))
		return nil
	default:
		return usagef(usage, "unknown coordinator command %q", pos[0])
	}
}
