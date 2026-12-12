package proto

import "time"

// The role @coordinators (docs/design/messages.md §3.1): the members of a
// project a message to @coordinators reaches. The grants live in the
// control store, so a server of one project takes a coordinators: list in
// its config instead. Granting and revoking are a project admin's or a
// server admin's act from their own terminal, never an agent's (rule
// 12). New in protocol 14.
const (
	OpCoordinatorGrant  = "coordinator.grant"  // CoordinatorArgs → CoordinatorWriteResult
	OpCoordinatorRevoke = "coordinator.revoke" // CoordinatorArgs → CoordinatorWriteResult
	OpCoordinatorList   = "coordinator.list"   // CoordinatorListArgs → CoordinatorListResult
)

// CoordinatorArgs grants or revokes the role. Name is the principal;
// Project is a project's name or id, the connection's own when empty.
type CoordinatorArgs struct {
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
}

// CoordinatorWriteResult is one grant or revoke. Changed is false when
// the principal already held the role.
type CoordinatorWriteResult struct {
	Name        string `json:"name"`
	Project     string `json:"project"`
	ProjectName string `json:"project_name"`
	Rev         int64  `json:"rev"`
	Changed     bool   `json:"changed"`
}

// CoordinatorListArgs names the project whose coordinators to list, the
// connection's own when empty.
type CoordinatorListArgs struct {
	Project string `json:"project,omitempty"`
}

// CoordinatorRow is one principal who holds the role.
type CoordinatorRow struct {
	Name      string    `json:"name"`
	GrantedBy string    `json:"granted_by"`
	GrantedAt time.Time `json:"granted_at"`
}

// CoordinatorListResult is a project's coordinators, by name.
type CoordinatorListResult struct {
	Project      string           `json:"project"`
	ProjectName  string           `json:"project_name"`
	Coordinators []CoordinatorRow `json:"coordinators"`
}
