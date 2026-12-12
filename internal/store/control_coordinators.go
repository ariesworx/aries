package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

// The role @coordinators (docs/design/messages.md §3.1): a row of
// coordinators for each principal and project, beside members rather
// than a third role, so a principal stays a member or an admin and may
// also coordinate. A project admin grants it in the projects they
// administer, and a server admin in any; the grantee must be a member,
// and ending the membership ends the grant in the same write
// ([Control.RemoveMember]). A project's store asks who holds it through
// Options.ListCoordinators, which the daemon answers from the index.

// Coordinator is one principal who holds the role @coordinators in one
// project.
type Coordinator struct {
	Principal string `json:"principal"`
	// Project is the project's id.
	Project   string    `json:"project"`
	GrantedBy string    `json:"granted_by"`
	GrantedAt time.Time `json:"granted_at"`
	Rev       Rev       `json:"rev"`
}

// IsCoordinator reports whether principal holds the role in project, is
// active, and is still a member. It reads memory only.
func (c *Control) IsCoordinator(principal, project string) bool {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	return c.coordinates(membership{principal, project})
}

// coordinates is IsCoordinator for a caller that holds ix.mu.
func (c *Control) coordinates(m membership) bool {
	_, member := c.ix.roles[m]
	return c.ix.coordinators[m] && member && c.ix.active[m.principal]
}

// ProjectCoordinators returns the active principals who hold the role in
// project, by name ([Options.ListCoordinators]). It reads memory only.
func (c *Control) ProjectCoordinators(project string) []string {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	var out []string
	for m := range c.ix.coordinators {
		if m.project == project && c.coordinates(m) {
			out = append(out, m.principal)
		}
	}
	slices.Sort(out)
	return out
}

// GrantCoordinator gives principal the role in project and reports
// whether this call added it. A second grant returns the row and writes
// nothing. The actor is an admin of the project or a server admin. The
// principal must exist, be active and be a member of the project; past
// ControlLimits.Coordinators the next new grant is refused.
func (c *Control) GrantCoordinator(ctx context.Context, actor Actor, principal, project string) (Coordinator, bool, error) {
	if err := validMember(principal, project); err != nil {
		return Coordinator{}, false, err
	}
	var out Coordinator
	var changed bool
	err := c.write(ctx, actor, func(w *cwtx) error {
		changed = false
		if err := w.projectAdmin(ctx, OpCoordinatorGrant, principal, project); err != nil {
			return err
		}
		p, err := readPrincipal(ctx, w.tx, principal)
		if err != nil {
			return err
		}
		if p.State != PrincipalActive {
			return fmt.Errorf("%w: principal %s is disabled", ErrInvalid, principal)
		}
		switch _, err := readMember(ctx, w.tx, principal, project); {
		case errors.Is(err, ErrNotFound):
			return fmt.Errorf("%w: %s is not a member of project %s; add them as a member first", ErrInvalid, principal, project)
		case err != nil:
			return err
		}
		cur, err := readCoordinator(ctx, w.tx, principal, project)
		switch {
		case err == nil:
			out = cur
			return nil
		case !errors.Is(err, ErrNotFound):
			return err
		}
		if err := w.room(ctx, limitCoordinators, w.lim.Coordinators, `SELECT COUNT(*) FROM coordinators WHERE project = $1`, project); err != nil {
			return err
		}
		out = Coordinator{Principal: principal, Project: project, GrantedBy: w.actor.Principal, GrantedAt: w.now, Rev: 1}
		if _, err := w.exec(ctx, `INSERT INTO coordinators (principal, project, granted_by, granted_at, rev) VALUES ($1, $2, $3, $4, 1)`,
			principal, project, out.GrantedBy, out.GrantedAt); err != nil {
			if isDuplicate(err) {
				return fmt.Errorf("%w: coordinator %s of %s: %w", errRetry, principal, project, err)
			}
			return fmt.Errorf("grant coordinator %s of %s: %w", principal, project, err)
		}
		changed = true
		w.indexed(func(ix *index) {
			if ix.coordinators == nil {
				ix.coordinators = map[membership]bool{}
			}
			ix.coordinators[membership{principal, project}] = true
		})
		return w.event(ctx, OpCoordinatorGrant, memberTarget(principal, project), nil, out)
	})
	if err != nil {
		return Coordinator{}, false, err
	}
	return out, changed, nil
}

// RevokeCoordinator takes the role in project from principal and
// returns the row it removed. Who may is as for GrantCoordinator. A
// principal who does not hold it is ErrNotFound.
func (c *Control) RevokeCoordinator(ctx context.Context, actor Actor, principal, project string) (Coordinator, error) {
	if err := validMember(principal, project); err != nil {
		return Coordinator{}, err
	}
	var out Coordinator
	err := c.write(ctx, actor, func(w *cwtx) error {
		if err := w.projectAdmin(ctx, OpCoordinatorRevoke, principal, project); err != nil {
			return err
		}
		cur, err := w.endCoordinator(ctx, principal, project)
		out = cur
		return err
	})
	if err != nil {
		return Coordinator{}, err
	}
	return out, nil
}

// endCoordinator deletes principal's grant in project and records it:
// ErrNotFound when there is none. The caller has checked the actor.
func (w *cwtx) endCoordinator(ctx context.Context, principal, project string) (Coordinator, error) {
	cur, err := readCoordinator(ctx, w.tx, principal, project)
	if err != nil {
		return Coordinator{}, err
	}
	if _, err := w.exec(ctx, `DELETE FROM coordinators WHERE principal = $1 AND project = $2`, principal, project); err != nil {
		return Coordinator{}, fmt.Errorf("revoke coordinator %s of %s: %w", principal, project, err)
	}
	w.indexed(func(ix *index) { delete(ix.coordinators, membership{principal, project}) })
	return cur, w.event(ctx, OpCoordinatorRevoke, memberTarget(principal, project), cur, nil)
}

// Coordinators returns who holds the role in project, by principal,
// disabled principals included; none for a project that has none or
// does not exist. Reads are not guarded: the caller decides who may
// list them.
func (c *Control) Coordinators(ctx context.Context, project string) ([]Coordinator, error) {
	if err := validProjectID(project); err != nil {
		return nil, err
	}
	rows, err := c.s.r.QueryContext(ctx, coordinatorSelect+` WHERE project = $1 ORDER BY principal`, project)
	if err != nil {
		return nil, fmt.Errorf("coordinators: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Coordinator
	for rows.Next() {
		co, err := scanCoordinator(rows)
		if err != nil {
			return nil, fmt.Errorf("coordinators: %w", err)
		}
		out = append(out, co)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("coordinators: %w", err)
	}
	return out, nil
}

const coordinatorSelect = `SELECT principal, project, granted_by, granted_at, rev FROM coordinators`

func readCoordinator(ctx context.Context, q querier, principal, project string) (Coordinator, error) {
	co, err := scanCoordinator(q.QueryRowContext(ctx, coordinatorSelect+` WHERE principal = $1 AND project = $2`, principal, project))
	if errors.Is(err, sql.ErrNoRows) {
		return Coordinator{}, fmt.Errorf("coordinator %s of %s: %w", principal, project, ErrNotFound)
	}
	if err != nil {
		return Coordinator{}, fmt.Errorf("coordinator %s of %s: %w", principal, project, err)
	}
	return co, nil
}

func scanCoordinator(sc scanner) (Coordinator, error) {
	var co Coordinator
	if err := sc.Scan(&co.Principal, &co.Project, &co.GrantedBy, &co.GrantedAt, &co.Rev); err != nil {
		return Coordinator{}, err
	}
	co.GrantedAt = co.GrantedAt.UTC()
	return co, nil
}

// loadCoordinators reads every grant for the index.
func loadCoordinators(ctx context.Context, q querier) (map[membership]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT principal, project FROM coordinators`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[membership]bool{}
	for rows.Next() {
		var m membership
		if err := rows.Scan(&m.principal, &m.project); err != nil {
			return nil, err
		}
		out[m] = true
	}
	return out, rows.Err()
}
