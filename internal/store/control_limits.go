package store

import (
	"context"
	"fmt"
)

// ControlLimits bound the rows of the control database (rule 18). Zero
// fields take [DefaultControlLimits]. A row past a limit is refused with
// a [*ControlLimitError].
type ControlLimits struct {
	// Projects caps the projects on the server, in every state: an
	// archived project keeps its schema.
	Projects int `yaml:"projects_per_server"`
	// Principals caps the principals on the server, disabled ones
	// included.
	Principals int `yaml:"principals_per_server"`
	// PrincipalsPerCreator caps the principals one principal who is no
	// server admin may create, disabled ones included. Principals are
	// never deleted and their names are the whole server's, so without it
	// one project admin could use up Principals.
	PrincipalsPerCreator int `yaml:"principals_per_creator"`
	// Keys caps the public keys of one principal.
	Keys int `yaml:"keys_per_principal"`
	// Members caps the principals with a role in one project.
	Members int `yaml:"members_per_project"`
	// Identities caps the identities of one principal, bound, open or
	// lapsed: the accounts at providers a person signs in with.
	Identities int `yaml:"identities_per_principal"`
	// Invites caps the open invitations on the server: those no sign-in
	// has bound and that have not lapsed.
	Invites int `yaml:"invites_per_server"`
	// Grants caps the live sign-ins of one principal: those neither
	// ended nor past their end, one for each machine and client it signed
	// in on.
	Grants int `yaml:"grants_per_principal"`
	// TrustRules caps the trust rules on the server, and
	// TrustRulesPerPrincipal those of one service principal.
	TrustRules             int `yaml:"trust_rules_per_server"`
	TrustRulesPerPrincipal int `yaml:"trust_rules_per_principal"`
	// GrantsPerTrustRule caps the live sign-ins one trust rule gives at
	// once: the jobs of a matrix, each with a token of its own.
	GrantsPerTrustRule int `yaml:"grants_per_trust_rule"`
	// OrgMemories caps the organization memories one principal may author
	// at one scope key, tombstones included. Replacing one is no new
	// memory. It is not memories_per_scope: that key is the project
	// store's, and the two structs share one limits: map.
	OrgMemories int `yaml:"org_memories_per_scope"`
	// OrgAdmins caps the principals who hold org admin, disabled ones
	// included. The audience has no cap of its own: a project is granted
	// once, and Projects already bounds projects.
	OrgAdmins int `yaml:"org_admins_per_server"`
	// Coordinators caps the principals who hold the role @coordinators
	// in one project (docs/design/messages.md §3.1), disabled ones
	// included.
	Coordinators int `yaml:"coordinators_per_project"`
}

// DefaultControlLimits are the limits a zero field takes.
var DefaultControlLimits = ControlLimits{Projects: 500, Principals: 5000, PrincipalsPerCreator: 500, Keys: 20, Members: 1000,
	Identities: 8, Invites: 1000, Grants: 64, TrustRules: 1000, TrustRulesPerPrincipal: 16, GrantsPerTrustRule: 64,
	OrgMemories: 1000, OrgAdmins: 20, Coordinators: 20}

// The limits' names, as a [*ControlLimitError] gives them.
const (
	limitProjects   = "projects_per_server"
	limitPrincipals = "principals_per_server"
	limitPerCreator = "principals_per_creator"
	limitKeys       = "keys_per_principal"
	limitMembers    = "members_per_project"
	limitIdentities = "identities_per_principal"
	limitInvites    = "invites_per_server"
	limitGrants     = "grants_per_principal"
	// The trust rules' (slice N5).
	limitTrustRules        = "trust_rules_per_server"
	limitTrustPerPrincipal = "trust_rules_per_principal"
	limitGrantsPerRule     = "grants_per_trust_rule"
	limitOrgMemories       = "org_memories_per_scope"
	limitOrgAdmins         = "org_admins_per_server"
	limitCoordinators      = "coordinators_per_project"
)

// withDefaults returns l with each zero field set from
// DefaultControlLimits.
func (l ControlLimits) withDefaults() ControlLimits {
	d := DefaultControlLimits
	for _, f := range []struct{ v, d *int }{
		{&l.Projects, &d.Projects}, {&l.Principals, &d.Principals}, {&l.PrincipalsPerCreator, &d.PrincipalsPerCreator},
		{&l.Keys, &d.Keys}, {&l.Members, &d.Members}, {&l.Identities, &d.Identities}, {&l.Invites, &d.Invites},
		{&l.Grants, &d.Grants}, {&l.TrustRules, &d.TrustRules}, {&l.TrustRulesPerPrincipal, &d.TrustRulesPerPrincipal},
		{&l.GrantsPerTrustRule, &d.GrantsPerTrustRule}, {&l.OrgMemories, &d.OrgMemories},
		{&l.OrgAdmins, &d.OrgAdmins}, {&l.Coordinators, &d.Coordinators},
	} {
		if *f.v == 0 {
			*f.v = *f.d
		}
	}
	return l
}

// Validate refuses, with ErrInvalid, a negative limit. Zero is valid: it
// means the default.
func (l ControlLimits) Validate() error {
	for _, f := range []struct {
		name string
		v    int
	}{
		{limitProjects, l.Projects}, {limitPrincipals, l.Principals}, {limitPerCreator, l.PrincipalsPerCreator},
		{limitKeys, l.Keys}, {limitMembers, l.Members}, {limitIdentities, l.Identities}, {limitInvites, l.Invites},
		{limitGrants, l.Grants}, {limitTrustRules, l.TrustRules}, {limitTrustPerPrincipal, l.TrustRulesPerPrincipal},
		{limitGrantsPerRule, l.GrantsPerTrustRule}, {limitOrgMemories, l.OrgMemories},
		{limitOrgAdmins, l.OrgAdmins}, {limitCoordinators, l.Coordinators},
	} {
		if f.v < 0 {
			return fmt.Errorf("%w: limit %s is %d; give a positive number, or leave it out for the default", ErrInvalid, f.name, f.v)
		}
	}
	return nil
}

// ControlLimitError refuses a new row when the control store holds Max
// of them already. Limit names the limit as ariesd's settings do
// (projects_per_server, principals_per_server, principals_per_creator,
// keys_per_principal, members_per_project, identities_per_principal,
// invites_per_server, grants_per_principal, trust_rules_per_server,
// trust_rules_per_principal, grants_per_trust_rule,
// org_memories_per_scope, org_admins_per_server,
// coordinators_per_project). It wraps ErrInvalid.
type ControlLimitError struct {
	Limit string
	Max   int
}

func (e *ControlLimitError) Error() string {
	switch e.Limit {
	case limitProjects:
		return fmt.Sprintf("%v: the server keeps at most %d projects", ErrInvalid, e.Max)
	case limitPrincipals:
		return fmt.Sprintf("%v: the server keeps at most %d principals", ErrInvalid, e.Max)
	case limitPerCreator:
		return fmt.Sprintf("%v: a principal who is no server admin creates at most %d principals", ErrInvalid, e.Max)
	case limitKeys:
		return fmt.Sprintf("%v: a principal keeps at most %d keys", ErrInvalid, e.Max)
	case limitMembers:
		return fmt.Sprintf("%v: a project keeps at most %d members", ErrInvalid, e.Max)
	case limitIdentities:
		return fmt.Sprintf("%v: a principal keeps at most %d identities, bound, open or lapsed", ErrInvalid, e.Max)
	case limitInvites:
		return fmt.Sprintf("%v: the server keeps at most %d open invitations", ErrInvalid, e.Max)
	case limitGrants:
		return fmt.Sprintf("%v: a principal keeps at most %d live sign-ins", ErrInvalid, e.Max)
	case limitTrustRules:
		return fmt.Sprintf("%v: the server keeps at most %d trust rules", ErrInvalid, e.Max)
	case limitTrustPerPrincipal:
		return fmt.Sprintf("%v: a principal keeps at most %d trust rules", ErrInvalid, e.Max)
	case limitGrantsPerRule:
		return fmt.Sprintf("%v: a trust rule gives at most %d live sign-ins at once", ErrInvalid, e.Max)
	case limitOrgAdmins:
		return fmt.Sprintf("%v: the server keeps at most %d org admins", ErrInvalid, e.Max)
	case limitCoordinators:
		return fmt.Sprintf("%v: a project keeps at most %d coordinators", ErrInvalid, e.Max)
	}
	return fmt.Sprintf("%v: past the limit %s, %d", ErrInvalid, e.Limit, e.Max)
}

// Unwrap makes errors.Is(err, ErrInvalid) hold.
func (e *ControlLimitError) Unwrap() error { return ErrInvalid }

// room refuses, with a *ControlLimitError, one more row when count, a
// query that counts the rows a limit bounds, already gives most.
func (w *cwtx) room(ctx context.Context, limit string, most int, count string, args ...any) error {
	var n int
	if err := w.tx.QueryRowContext(ctx, count, args...).Scan(&n); err != nil {
		return fmt.Errorf("count %s: %w", limit, err)
	}
	if n >= most {
		return &ControlLimitError{Limit: limit, Max: most}
	}
	return nil
}

// TakenKind says what a [*TakenError] found in use.
type TakenKind string

// The kinds a [*TakenError] gives.
const (
	// TakenProjectID: a project has the id, with other settings.
	TakenProjectID TakenKind = "project id"
	// TakenProjectName: another project has the name.
	TakenProjectName TakenKind = "project name"
	// TakenSchema: another project has the schema.
	TakenSchema TakenKind = "schema"
	// TakenPrincipal: a principal has the name.
	TakenPrincipal TakenKind = "principal name"
	// TakenKey: another principal has the key.
	TakenKey TakenKind = "key"
)

// TakenError refuses a new project, principal or key whose Value, of the
// Kind given, is in use. For a key it does not say whose it is. It wraps
// ErrConflict.
type TakenError struct {
	Kind  TakenKind
	Value string
	// Elsewhere says the key is another principal's outside the store
	// (Control.KeysElsewhere), not by a row of it. The message is the
	// same either way.
	Elsewhere bool
}

func (e *TakenError) Error() string {
	switch e.Kind {
	case TakenProjectID:
		return fmt.Sprintf("project %s already exists with another name, prefix, account or database", e.Value)
	case TakenKey:
		return fmt.Sprintf("key %s already belongs to another principal", e.Value)
	}
	return fmt.Sprintf("%s %q is taken", e.Kind, e.Value)
}

// Unwrap makes errors.Is(err, ErrConflict) hold.
func (e *TakenError) Unwrap() error { return ErrConflict }

// LastAdminError refuses disabling Principal, the last server admin who
// is not disabled: nobody could then enable anyone, or do anything else
// only a server admin may, without a shell on the server (decision 20).
// It wraps ErrInvalid.
type LastAdminError struct {
	Principal string
}

func (e *LastAdminError) Error() string {
	return fmt.Sprintf("%v: %s is the last server admin who is not disabled", ErrInvalid, e.Principal)
}

// Unwrap makes errors.Is(err, ErrInvalid) hold.
func (e *LastAdminError) Unwrap() error { return ErrInvalid }
