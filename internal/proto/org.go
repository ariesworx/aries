package proto

// Organization memory (docs/design/organization-memory.md). The notes
// live in the control store, so a server of one project has none. org
// reads them and is open to an agent; the grants are an admin's act
// from their own terminal.
const (
	OpOrg            = "org"              // OrgArgs → RecallResult
	OpMemoryGrant    = "memory.grant"     // AudienceArgs → AudienceWriteResult
	OpMemoryRevoke   = "memory.revoke"    // AudienceArgs → AudienceWriteResult
	OpMemoryAudience = "memory.audience"  // Empty → AudienceListResult
	OpOrgAdminGrant  = "org_admin.grant"  // OrgAdminArgs → OrgAdminWriteResult
	OpOrgAdminRevoke = "org_admin.revoke" // OrgAdminArgs → OrgAdminWriteResult
	OpOrgAdminList   = "org_admin.list"   // Empty → OrgAdminListResult
)

// OrgArgs selects organization memories. Key returns that one whole;
// Text matches the key or body; Tag matches one tag. Limit 0 takes the
// server's default.
type OrgArgs struct {
	Key   string `json:"key,omitempty"`
	Tag   string `json:"tag,omitempty"`
	Text  string `json:"text,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// AudienceArgs grants or revokes the project's place in the audience.
// Project is the project's name, which the server resolves.
type AudienceArgs struct {
	Project string `json:"project"`
}

// AudienceWriteResult is one grant or revoke. Changed is false when the
// project was already granted, or was not in the audience.
type AudienceWriteResult struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Rev     int64  `json:"rev"`
	Changed bool   `json:"changed"`
}

// AudienceProject is one granted project.
type AudienceProject struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Rev     int64  `json:"rev"`
}

// AudienceListResult is the granted projects, oldest first.
type AudienceListResult struct {
	Projects []AudienceProject `json:"projects"`
}

// OrgAdminArgs grants or revokes the org-admin role.
type OrgAdminArgs struct {
	Name string `json:"name"`
}

// OrgAdminWriteResult is one grant or revoke of the role. Changed is
// false when the principal already held it, or did not.
type OrgAdminWriteResult struct {
	Name    string `json:"name"`
	Rev     int64  `json:"rev"`
	Changed bool   `json:"changed"`
}

// OrgAdminRow is one principal who holds the role.
type OrgAdminRow struct {
	Name string `json:"name"`
	Rev  int64  `json:"rev"`
}

// OrgAdminListResult is the principals who hold the role, oldest first.
type OrgAdminListResult struct {
	Principals []OrgAdminRow `json:"principals"`
}
