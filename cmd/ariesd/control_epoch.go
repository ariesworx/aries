package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/store"
)

// controlNewEpoch is `ariesd control new-epoch [--project UUID]`: it gives
// a project's event log a new epoch (docs/design/event-export.md §4.1),
// after a restore from a dump, which ariesd does not see. A restored log
// numbers its next events with seqs a reader of the op events may already
// have, and the new epoch tells it the log is a new one. On a server of
// many projects it renews every project's, archived ones too, since a
// restore of the whole database brings each back, or the one --project
// names; on a server of one, that one's.
//
// It opens each store to write, so the writer's lock refuses a schema
// the daemon serves: it is run with ariesd stopped. It writes as
// store.OperatorPrincipal, and stops at the first project it cannot
// renew, having renewed those it printed; a rerun renews them again,
// which is harmless.
func controlNewEpoch(ctx context.Context, env adminEnv, args []string) (err error) {
	var fl server.Settings
	var cfgPath, project string
	fs, err := adminFlags("control new-epoch", args, &fl, &cfgPath, func(fs *flag.FlagSet) {
		fs.StringVar(&project, "project", "", "project UUID, on a server of many (default: every project)")
	})
	if err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usageError("control new-epoch takes no arguments: ariesd control new-epoch [--project UUID]")
	}
	s, err := server.ResolveSettings(fl, cfgPath, env.getenv)
	if err != nil {
		return err
	}
	actor := store.Actor{Principal: store.OperatorPrincipal, Session: "control-new-epoch-" + time.Now().UTC().Format("20060102T150405Z"), Machine: operatorMachine(s)}
	if s.ControlSchema == "" {
		if project != "" {
			return usageError("--project picks one project of a server of many; this server has no control_schema and holds the one in its DSN")
		}
		ch, err := newEpoch(ctx, env, fl, cfgPath, "", actor)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(env.stdout, "new epoch %s (was %s)\n", ch.Epoch, ch.Previous)
		return nil
	}
	ids := []string{project}
	if project == "" {
		if s.DSN == "" {
			return errors.New("no database DSN; fix: set $ARIESD_DSN or dsn: in the config file")
		}
		if ids, err = projectIDs(ctx, s); err != nil {
			return err
		}
	}
	for _, id := range ids {
		ch, err := newEpoch(ctx, env, fl, cfgPath, id, actor)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(env.stdout, "project %s: new epoch %s (was %s)\n", id, ch.Epoch, ch.Previous)
	}
	return nil
}

// newEpoch renews the epoch of project's store, as openAdminStore opens
// it to write.
func newEpoch(ctx context.Context, env adminEnv, fl server.Settings, cfgPath, project string, actor store.Actor) (_ store.LogEpochChange, err error) {
	st, err := openAdminStore(ctx, env, fl, cfgPath, project, false)
	if err != nil {
		return store.LogEpochChange{}, err
	}
	defer func() { err = closeStore(err, st) }()
	ch, err := st.NewLogEpoch(ctx, actor)
	if err != nil {
		return store.LogEpochChange{}, fmt.Errorf("%w; fix: check that Postgres is running and run it again (it is safe to rerun)", err)
	}
	return ch, nil
}

// projectIDs lists every project of a server of many, in any state.
func projectIDs(ctx context.Context, s server.Settings) ([]string, error) {
	ctl, err := openControl(ctx, s, nil, store.ControlOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	ps, err := ctl.Projects(ctx)
	if err = closeControl(err, ctl); err != nil {
		return nil, fmt.Errorf("read projects: %w; fix: check that Postgres is running", err)
	}
	if len(ps) == 0 {
		return nil, fmt.Errorf("the control store %s holds no project; fix: adopt this server's project with `ariesd control init --name NAME` first", s.ControlSchema)
	}
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	return ids, nil
}
