package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// The org-admin role and the audience (docs/design/organization-memory.md
// §5). The role is a row of org_admins, server-wide, not a project
// membership and not a name in admins:. A server admin holds the same
// powers without the row. Granting the role is a server admin's act.
// Granting a project the audience is an org admin's or a server admin's.
// Both are a person's, from the session cli.

// OrgAdmin is one principal who holds the org-admin role.
type OrgAdmin struct {
	Principal string    `json:"principal"`
	AddedBy   string    `json:"added_by"`
	AddedAt   time.Time `json:"added_at"`
	Rev       Rev       `json:"rev"`
}

// OrgAudience is one project's membership of the server scope's audience.
type OrgAudience struct {
	Project string    `json:"project"`
	AddedBy string    `json:"added_by"`
	AddedAt time.Time `json:"added_at"`
	Rev     Rev       `json:"rev"`
}

// Event operations. The target of a role event is principal:<name>, and
// of an audience event audience:<project id>, so neither parses as an
// issue id.
const (
	OpOrgAdminGrant  Op = "org_admin.grant"
	OpOrgAdminRevoke Op = "org_admin.revoke"
	OpMemoryGrant    Op = "memory.grant"
	OpMemoryRevoke   Op = "memory.revoke"
)

func orgAdminTarget(principal string) string { return "principal:" + principal }

func audienceTarget(project string) string { return "audience:" + project }

// IsOrgAdmin reports whether name holds the role and is not disabled.
// It reads memory only. A server admin does not need the role;
// [Control.IsServerAdmin] answers that.
func (c *Control) IsOrgAdmin(name string) bool {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	return c.ix.orgAdmins[name] && !c.ix.disabled[name]
}

// InAudience reports whether project may read organization memory. It
// reads memory only. Archiving a project does not drop the row; revoking
// it does.
func (c *Control) InAudience(project string) bool {
	c.ix.mu.RLock()
	defer c.ix.mu.RUnlock()
	return c.ix.audience[project]
}

// GrantOrgAdmin gives principal the role and reports whether this call
// added it. A second grant returns the row and writes nothing. The actor
// is a server admin, a person, in the session cli. An agent or a service,
// a disabled principal, and an unknown name are refused. Past
// ControlLimits.OrgAdmins the next new grant is refused.
func (c *Control) GrantOrgAdmin(ctx context.Context, actor Actor, principal string) (OrgAdmin, bool, error) {
	if err := validPrincipal(principal); err != nil {
		return OrgAdmin{}, false, err
	}
	var out OrgAdmin
	var changed bool
	err := c.write(ctx, actor, func(w *cwtx) error {
		changed = false
		if err := w.allowOrg(ctx, OpOrgAdminGrant, OrgGrantRole); err != nil {
			return err
		}
		p, err := readPrincipal(ctx, w.tx, principal)
		if err != nil {
			return err
		}
		if p.Kind != KindPerson {
			return fmt.Errorf("%w: the org-admin role is for a person, and %s is %s", ErrInvalid, principal, p.Kind)
		}
		if p.State != PrincipalActive {
			return fmt.Errorf("%w: principal %s is disabled", ErrInvalid, principal)
		}
		cur, err := readOrgAdmin(ctx, w.tx, principal)
		switch {
		case err == nil:
			out = cur
			return nil
		case !errors.Is(err, ErrNotFound):
			return err
		}
		if err := w.room(ctx, limitOrgAdmins, w.lim.OrgAdmins, `SELECT COUNT(*) FROM org_admins`); err != nil {
			return err
		}
		out = OrgAdmin{Principal: principal, AddedBy: w.actor.Principal, AddedAt: w.now, Rev: 1}
		if _, err := w.exec(ctx, `INSERT INTO org_admins (principal, added_by, added_at, rev) VALUES ($1, $2, $3, 1)`,
			out.Principal, out.AddedBy, out.AddedAt); err != nil {
			if isDuplicate(err) {
				return fmt.Errorf("%w: org admin %s: %w", errRetry, principal, err)
			}
			return fmt.Errorf("grant org admin %s: %w", principal, err)
		}
		changed = true
		w.indexed(func(ix *index) {
			if ix.orgAdmins == nil {
				ix.orgAdmins = map[string]bool{}
			}
			ix.orgAdmins[principal] = true
		})
		return w.event(ctx, OpOrgAdminGrant, orgAdminTarget(principal), nil, out)
	})
	if err != nil {
		return OrgAdmin{}, false, err
	}
	return out, changed, nil
}

// RevokeOrgAdmin takes the role from principal and returns the row it
// removed. A principal who does not hold it is ErrNotFound. Revoking the
// last org admin is allowed: a server admin still holds the powers.
func (c *Control) RevokeOrgAdmin(ctx context.Context, actor Actor, principal string) (OrgAdmin, error) {
	if err := validPrincipal(principal); err != nil {
		return OrgAdmin{}, err
	}
	var out OrgAdmin
	err := c.write(ctx, actor, func(w *cwtx) error {
		if err := w.allowOrg(ctx, OpOrgAdminRevoke, OrgGrantRole); err != nil {
			return err
		}
		cur, err := readOrgAdmin(ctx, w.tx, principal)
		if err != nil {
			return err
		}
		if _, err := w.exec(ctx, `DELETE FROM org_admins WHERE principal = $1`, principal); err != nil {
			return fmt.Errorf("revoke org admin %s: %w", principal, err)
		}
		out = cur
		w.indexed(func(ix *index) { delete(ix.orgAdmins, principal) })
		return w.event(ctx, OpOrgAdminRevoke, orgAdminTarget(principal), cur, nil)
	})
	if err != nil {
		return OrgAdmin{}, err
	}
	return out, nil
}

// OrgAdmins returns who holds the role, by principal. The actor is a
// server admin or an org admin, a person, in the session cli.
func (c *Control) OrgAdmins(ctx context.Context, actor Actor) ([]OrgAdmin, error) {
	if err := c.allowOrgRead(ctx, actor, OpOrgAdminGrant); err != nil {
		return nil, err
	}
	return c.orgAdmins(ctx)
}

// GrantAudience lets project read organization memory and reports whether
// this call added it. The project must exist and be active. One that is
// still being created or is archived is refused, and the fix is to
// activate it. A project already in the audience is returned unchanged,
// with no event. An unknown project is ErrNotFound.
func (c *Control) GrantAudience(ctx context.Context, actor Actor, project string) (OrgAudience, bool, error) {
	if err := validProjectID(project); err != nil {
		return OrgAudience{}, false, err
	}
	var out OrgAudience
	var changed bool
	err := c.write(ctx, actor, func(w *cwtx) error {
		changed = false
		if err := w.allowOrg(ctx, OpMemoryGrant, OrgWrite); err != nil {
			return err
		}
		p, err := readProject(ctx, w.tx, project)
		if err != nil {
			return err
		}
		if p.State != ProjectActive {
			return fmt.Errorf("%w: project %s is %s; activate it, then grant it", ErrInvalid, project, p.State)
		}
		cur, err := readAudience(ctx, w.tx, project)
		switch {
		case err == nil:
			out = cur
			return nil
		case !errors.Is(err, ErrNotFound):
			return err
		}
		scope := ServerScope()
		out = OrgAudience{Project: project, AddedBy: w.actor.Principal, AddedAt: w.now, Rev: 1}
		if _, err := w.exec(ctx, `INSERT INTO org_audience (scope_kind, scope_id, project, added_by, added_at, rev)
  VALUES ($1, $2, $3, $4, $5, 1)`, scope.Kind, scope.ID, project, out.AddedBy, out.AddedAt); err != nil {
			if isDuplicate(err) {
				return fmt.Errorf("%w: audience %s: %w", errRetry, project, err)
			}
			return fmt.Errorf("grant audience %s: %w", project, err)
		}
		changed = true
		w.indexed(func(ix *index) {
			if ix.audience == nil {
				ix.audience = map[string]bool{}
			}
			ix.audience[project] = true
		})
		return w.event(ctx, OpMemoryGrant, audienceTarget(project), nil, out)
	})
	if err != nil {
		return OrgAudience{}, false, err
	}
	return out, changed, nil
}

// RevokeAudience drops project from the audience and returns the row it
// removed. A project that is not in the audience is ErrNotFound. A project
// that has since been archived is still removed: the row is the audience,
// not the project's state.
func (c *Control) RevokeAudience(ctx context.Context, actor Actor, project string) (OrgAudience, error) {
	if err := validProjectID(project); err != nil {
		return OrgAudience{}, err
	}
	var out OrgAudience
	err := c.write(ctx, actor, func(w *cwtx) error {
		if err := w.allowOrg(ctx, OpMemoryRevoke, OrgWrite); err != nil {
			return err
		}
		cur, err := readAudience(ctx, w.tx, project)
		if err != nil {
			return err
		}
		scope := ServerScope()
		if _, err := w.exec(ctx, `DELETE FROM org_audience WHERE scope_kind = $1 AND scope_id = $2 AND project = $3`,
			scope.Kind, scope.ID, project); err != nil {
			return fmt.Errorf("revoke audience %s: %w", project, err)
		}
		out = cur
		w.indexed(func(ix *index) { delete(ix.audience, project) })
		return w.event(ctx, OpMemoryRevoke, audienceTarget(project), cur, nil)
	})
	if err != nil {
		return OrgAudience{}, err
	}
	return out, nil
}

// Audience returns the projects that may read organization memory, by
// project id. The actor is a server admin or an org admin, a person, in
// the session cli.
func (c *Control) Audience(ctx context.Context, actor Actor) ([]OrgAudience, error) {
	if err := c.allowOrgRead(ctx, actor, OpMemoryGrant); err != nil {
		return nil, err
	}
	scope := ServerScope()
	rows, err := c.s.r.QueryContext(ctx, `SELECT project, added_by, added_at, rev FROM org_audience
  WHERE scope_kind = $1 AND scope_id = $2 ORDER BY project`, scope.Kind, scope.ID)
	if err != nil {
		return nil, fmt.Errorf("audience: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OrgAudience
	for rows.Next() {
		a, err := scanAudience(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("audience: %w", err)
	}
	return out, nil
}

// allowOrgRead is allowOrg for a list, which takes no write lock. It
// reads the index the grants maintain.
func (c *Control) allowOrgRead(ctx context.Context, actor Actor, op Op) error {
	d := OrgDecision{Kind: actor.Kind, Session: actor.Session, ServerAdmin: c.IsServerAdmin(actor.Principal)}
	switch p, err := readPrincipal(ctx, c.s.r, actor.Principal); {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		return err
	default:
		d.Kind = p.Kind
		d.Disabled = p.State != PrincipalActive
	}
	if !d.ServerAdmin {
		d.OrgAdmin = c.IsOrgAdmin(actor.Principal)
	}
	reason := DecideOrg(d, OrgWrite)
	if reason == OrgDenialNone {
		return nil
	}
	// A list refusal uses the same error a write would.
	w := &cwtx{wtx: &wtx{actor: actor}}
	switch reason {
	case OrgDenialPerson:
		return w.denied(op, "", "", AccessOrgPerson)
	case OrgDenialDisabled:
		return w.denied(op, "", "", AccessOrgDisabled)
	case OrgDenialSession:
		return w.denied(op, "", "", AccessOrgSession)
	case OrgDenialServer:
		return w.denied(op, "", "", AccessOrgRoleGrant)
	default:
		return w.denied(op, "", "", AccessOrgRole)
	}
}

func (c *Control) orgAdmins(ctx context.Context) ([]OrgAdmin, error) {
	rows, err := c.s.r.QueryContext(ctx, `SELECT principal, added_by, added_at, rev FROM org_admins ORDER BY principal`)
	if err != nil {
		return nil, fmt.Errorf("org admins: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OrgAdmin
	for rows.Next() {
		a, err := scanOrgAdmin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("org admins: %w", err)
	}
	return out, nil
}

func readOrgAdmin(ctx context.Context, q querier, principal string) (OrgAdmin, error) {
	a, err := scanOrgAdmin(q.QueryRowContext(ctx, `SELECT principal, added_by, added_at, rev FROM org_admins WHERE principal = $1`, principal))
	if errors.Is(err, sql.ErrNoRows) {
		return OrgAdmin{}, fmt.Errorf("org admin %s: %w", principal, ErrNotFound)
	}
	if err != nil {
		return OrgAdmin{}, fmt.Errorf("org admin %s: %w", principal, err)
	}
	return a, nil
}

func readAudience(ctx context.Context, q querier, project string) (OrgAudience, error) {
	scope := ServerScope()
	a, err := scanAudience(q.QueryRowContext(ctx, `SELECT project, added_by, added_at, rev FROM org_audience
  WHERE scope_kind = $1 AND scope_id = $2 AND project = $3`, scope.Kind, scope.ID, project))
	if errors.Is(err, sql.ErrNoRows) {
		return OrgAudience{}, fmt.Errorf("audience %s: %w", project, ErrNotFound)
	}
	if err != nil {
		return OrgAudience{}, fmt.Errorf("audience %s: %w", project, err)
	}
	return a, nil
}

func scanOrgAdmin(sc scanner) (OrgAdmin, error) {
	var a OrgAdmin
	if err := sc.Scan(&a.Principal, &a.AddedBy, &a.AddedAt, &a.Rev); err != nil {
		return OrgAdmin{}, err
	}
	a.AddedAt = a.AddedAt.UTC()
	return a, nil
}

func scanAudience(sc scanner) (OrgAudience, error) {
	var a OrgAudience
	if err := sc.Scan(&a.Project, &a.AddedBy, &a.AddedAt, &a.Rev); err != nil {
		return OrgAudience{}, err
	}
	a.AddedAt = a.AddedAt.UTC()
	return a, nil
}
