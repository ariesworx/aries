package store

import (
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// A workflow may name the role @admins where it names principals, in ci
// and in a profile's approvers, and SetWorkflow takes it though no member
// has that name; a role it does not know, or a name with an @ in it, is
// refused naming the key.
func TestSetWorkflowTakesRoles(t *testing.T) {
	t.Parallel()
	members := []string{"alice", "bob", "dana"}
	s := openStore(t, newDSN(t), Options{
		IsMember: func(p string) bool { return slices.Contains(members, p) },
	})
	w := proto.Workflow{Version: 1, CI: []string{proto.RoleAdmins}, Types: map[string]proto.WorkflowProfile{
		"epic":    {Approve: &proto.WorkflowApprovers{Approvers: []string{proto.RoleAdmins}}},
		"feature": {Review: &proto.WorkflowApprovers{Approvers: []string{"bob", proto.RoleAdmins}}},
	}}
	if _, _, err := s.SetWorkflow(t.Context(), danaAdminCLI, w, 0); err != nil {
		t.Fatalf("SetWorkflow naming @admins = %v; want it set", err)
	}
	for _, tc := range []struct {
		name string
		w    proto.Workflow
		want string
	}{
		{"an unknown role in ci", proto.Workflow{Version: 1, CI: []string{"@owners"}}, "ci[0]"},
		{"an unknown role in approvers", proto.Workflow{Version: 1, Types: map[string]proto.WorkflowProfile{
			"epic": {Approve: &proto.WorkflowApprovers{Approvers: []string{"@everyone"}}}}}, "types.epic.approve.approvers[0]"},
		{"a role in capitals", proto.Workflow{Version: 1, CI: []string{"@Admins"}}, "ci[0]"},
	} {
		_, _, err := s.SetWorkflow(t.Context(), danaAdminCLI, tc.w, 0)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), proto.RoleAdmins) {
			t.Errorf("%s: SetWorkflow = %v; want ErrInvalid naming %q and the roles there are", tc.name, err, tc.want)
		}
	}
}

// An approval that names @admins is a gate the project's admins pass,
// the gate's creator among them: a project of one admin, whose sessions
// all run as that principal, approves its own epics from the session
// cli. The gate records the role, not the admins of the day, and waits
// for the admins, its creator among them.
func TestApprovalByAdminsRole(t *testing.T) {
	t.Parallel()
	s := newStore(t) // dana is the one admin
	ctx := t.Context()
	mustSetWorkflow(t, s, proto.Workflow{Version: 1, Types: map[string]proto.WorkflowProfile{
		"epic": {Approve: &proto.WorkflowApprovers{Approvers: []string{proto.RoleAdmins}}},
	}})
	epic, err := s.CreateIssue(ctx, dana, NewIssue{Title: "plan", Type: TypeEpic})
	if err != nil {
		t.Fatal(err)
	}
	gates, err := s.GatesHolding(ctx, epic.ID)
	if err != nil || len(gates) != 1 {
		t.Fatalf("GatesHolding(epic) = %+v, %v; want the approval gate", gates, err)
	}
	g := gates[0]
	if !slices.Equal(g.Approvers, []string{proto.RoleAdmins}) {
		t.Errorf("gate approvers = %v; want the role as written", g.Approvers)
	}
	if got := s.waitsFor(g); !slices.Equal(got, []string{"dana"}) {
		t.Errorf("waitsFor = %v; want dana, the admin who made it", got)
	}
	if _, err := s.PassGate(ctx, bobCLI, g.ID, "ok"); !gateErr(err, GateNotApprover) {
		t.Errorf("PassGate by bob, no admin = %v; want a GateError (not an approver)", err)
	}
	if _, err := s.PassGate(ctx, dana, g.ID, "ok"); !gateErr(err, GateNotPerson) {
		t.Errorf("PassGate by dana's agent = %v; want a GateError (not a person)", err)
	}
	if _, err := s.PassGate(ctx, danaCLI, g.ID, "plan approved"); err != nil {
		t.Fatalf("PassGate by dana, the admin who made the epic, from cli: %v", err)
	}
}

// The other admins are told that a gate naming @admins waits for them.
func TestAdminsRoleTellsAdmins(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSN(t), Options{Admins: []string{"dana", "erin"}})
	ctx := t.Context()
	mustSetWorkflow(t, s, proto.Workflow{Version: 1, Types: map[string]proto.WorkflowProfile{
		"epic": {Approve: &proto.WorkflowApprovers{Approvers: []string{proto.RoleAdmins}}},
	}})
	if _, err := s.CreateIssue(ctx, dana, NewIssue{Title: "plan", Type: TypeEpic}); err != nil {
		t.Fatal(err)
	}
	erinCLI := Actor{Principal: "erin", Session: proto.CLISession, Machine: "laptop-e"}
	page, err := s.Inbox(ctx, erinCLI, false, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].Kind != InboxGatePending {
		t.Errorf("erin's inbox = %+v, %v; want one gate.pending", page, err)
	}
	if page, err := s.Inbox(ctx, alice, false, 0); err != nil || len(page.Items) != 0 {
		t.Errorf("alice's inbox = %+v, %v; want nothing: she is no admin", page, err)
	}
}

// A ci list that names @admins lets whoever is an admin when the check is
// reported report it: issues made before a change of admins are not
// stranded, as they are when the workflow names the admin of the day.
func TestCheckReportedByAdminsRole(t *testing.T) {
	t.Parallel()
	var erinAdmin atomic.Bool
	s := openStore(t, newDSN(t), Options{IsAdmin: func(p string) bool { return p == "erin" && erinAdmin.Load() }})
	ctx := t.Context()
	mustSetWorkflow(t, s, proto.Workflow{Version: 1, CI: []string{proto.RoleAdmins}, Types: map[string]proto.WorkflowProfile{
		"bug": {Checks: []string{"landed"}},
	}})
	is := mustCreate(t, s, NewIssue{Title: "defect", Type: TypeBug})
	erinCLI := Actor{Principal: "erin", Session: proto.CLISession, Machine: "laptop-e"}
	if _, err := s.PassCheck(ctx, erinCLI, landed(is.ID)); !gateErr(err, GateNotApprover) {
		t.Fatalf("PassCheck by erin, not yet an admin = %v; want a GateError (not an approver)", err)
	}
	erinAdmin.Store(true)
	g, err := s.PassCheck(ctx, erinCLI, landed(is.ID))
	if err != nil {
		t.Fatalf("PassCheck by erin, now an admin = %v; want it passed", err)
	}
	if !slices.Equal(g.Approvers, []string{proto.RoleAdmins}) {
		t.Errorf("ci gate approvers = %v; want the role", g.Approvers)
	}
}
