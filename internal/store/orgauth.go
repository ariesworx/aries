package store

import (
	"context"
	"errors"

	"github.com/ariesworx/aries/internal/proto"
)

// Who may write organization memory, grant a project the audience, or
// grant the org-admin role (docs/design/organization-memory.md §5). The
// decision is a pure function of the actor. The store reads the
// principal's kind and the org_admins row inside the write, so the index
// is a cache of a committed grant and not the lock.

// OrgAction is a write the organization role governs.
type OrgAction int

// The writes DecideOrg judges.
const (
	// OrgWrite is an organization memory, a pin, or an audience grant.
	OrgWrite OrgAction = iota
	// OrgGrantRole grants or revokes the org-admin role.
	OrgGrantRole
)

// OrgDecision is the actor DecideOrg sees. Kind empty is a person: a
// server of one project has no kinds, and a caller that names none is
// naming a person.
type OrgDecision struct {
	Kind        PrincipalKind
	Session     string
	ServerAdmin bool
	OrgAdmin    bool
	Disabled    bool
}

// OrgDenial is why DecideOrg refuses, or empty when it allows.
type OrgDenial string

// The refusals DecideOrg returns.
const (
	OrgDenialNone     OrgDenial = ""
	OrgDenialPerson   OrgDenial = "person"
	OrgDenialDisabled OrgDenial = "disabled"
	OrgDenialSession  OrgDenial = "session"
	OrgDenialRole     OrgDenial = "role"
	OrgDenialServer   OrgDenial = "server"
)

// DecideOrg reports whether d may do act. A non-person is refused before
// a disabled row, a disabled row before the session, and the session
// before the role. An empty kind is a person. A server admin may grant
// the role; an org admin may not.
func DecideOrg(d OrgDecision, act OrgAction) OrgDenial {
	if d.Kind != "" && d.Kind != KindPerson {
		return OrgDenialPerson
	}
	if d.Disabled {
		return OrgDenialDisabled
	}
	if d.Session != proto.CLISession {
		return OrgDenialSession
	}
	switch act {
	case OrgGrantRole:
		if !d.ServerAdmin {
			return OrgDenialServer
		}
	default:
		if !d.ServerAdmin && !d.OrgAdmin {
			return OrgDenialRole
		}
	}
	return OrgDenialNone
}

// opOrgMemory is the op a refusal of an organization memory write names.
const opOrgMemory Op = "memory.set"

// allowOrg refuses the write unless w's actor may do act. It reads the
// principal's row, when there is one, so the kind and the disabled state
// are the store's, and the org_admins row, so a grant revoked in this
// transaction is seen. A server admin the config names who has no row is
// a person when the actor names no kind.
func (w *cwtx) allowOrg(ctx context.Context, op Op, act OrgAction) error {
	d := OrgDecision{Kind: w.actor.Kind, Session: w.actor.Session, ServerAdmin: w.admin}
	switch p, err := readPrincipal(ctx, w.tx, w.actor.Principal); {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		return err
	default:
		d.Kind = p.Kind
		d.Disabled = p.State != PrincipalActive
	}
	if !d.ServerAdmin && !d.Disabled {
		row, err := readOrgAdmin(ctx, w.tx, w.actor.Principal)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		d.OrgAdmin = err == nil && row.Principal == w.actor.Principal
	}
	switch DecideOrg(d, act) {
	case OrgDenialNone:
		return nil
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
