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

// On a ci gate @admins is a person's role, at their own terminal: an
// admin's service principal, an agent that is an admin, and an admin in
// a CI job's session do not report as it. Only a person at cli does, as
// `aries land` reports landed.
func TestAdminsRoleReportsOnlyInPerson(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSN(t), Options{Admins: []string{"dana", "svc", "bot", "erin"}})
	ctx := t.Context()
	mustSetWorkflow(t, s, proto.Workflow{Version: 1, CI: []string{proto.RoleAdmins}, Types: map[string]proto.WorkflowProfile{
		"bug": {Checks: []string{"landed"}},
	}})
	for _, tc := range []struct {
		name  string
		actor Actor
		want  GateReason // "" passes
	}{
		{"a service admin from a CI job", Actor{Principal: "svc", Kind: KindService, Session: proto.CISession, Machine: "runner-1"}, GateNotApprover},
		{"a service admin at cli", Actor{Principal: "svc", Kind: KindService, Session: proto.CLISession, Machine: "runner-1"}, GateNotApprover},
		{"an agent admin", Actor{Principal: "bot", Kind: KindAgent, Session: "sess-bot", Machine: "m"}, GateNotCI},
		{"a person admin in session ci", Actor{Principal: "erin", Session: proto.CISession, Machine: "laptop-e"}, GateNotApprover},
		{"a person admin from an agent's session", Actor{Principal: "erin", Kind: KindPerson, Session: "sess-e", Machine: "laptop-e"}, GateNotApprover},
		{"a person admin at cli", Actor{Principal: "dana", Kind: KindPerson, Session: proto.CLISession, Machine: "laptop-d"}, ""},
	} {
		is := mustCreate(t, s, NewIssue{Title: tc.name, Type: TypeBug})
		_, err := s.PassCheck(ctx, tc.actor, landed(is.ID))
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: PassCheck = %v; want it passed", tc.name, err)
		case tc.want != "" && !gateErr(err, tc.want):
			t.Errorf("%s: PassCheck = %v; want a GateError (%s)", tc.name, err, tc.want)
		}
	}
}

// A human gate naming @admins: a service principal that is an admin
// decides none (it is no person); approvers named beside the role pass
// it too; and approvers left empty still bar the gate's creator, as
// decision 68 has it, where the role does not.
func TestAdminsRoleHumanGate(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSN(t), Options{Admins: []string{"dana", "erin", "svc"}})
	ctx := t.Context()
	mustSetWorkflow(t, s, proto.Workflow{Version: 1, Types: map[string]proto.WorkflowProfile{
		"epic":    {Approve: &proto.WorkflowApprovers{Approvers: []string{"bob", proto.RoleAdmins}}},
		"feature": {Approve: &proto.WorkflowApprovers{Approvers: []string{}}},
	}})
	gateOf := func(typ IssueType) IssueID {
		is, err := s.CreateIssue(ctx, dana, NewIssue{Title: "plan", Type: typ})
		if err != nil {
			t.Fatal(err)
		}
		gs, err := s.GatesHolding(ctx, is.ID)
		if err != nil || len(gs) != 1 {
			t.Fatalf("GatesHolding(%s) = %+v, %v; want its approval gate", typ, gs, err)
		}
		return gs[0].ID
	}
	erinCLI := Actor{Principal: "erin", Session: proto.CLISession, Machine: "laptop-e"}
	svcCLI := Actor{Principal: "svc", Kind: KindService, Session: proto.CLISession, Machine: "runner-1"}
	carolCLI := Actor{Principal: "carol", Session: proto.CLISession, Machine: "laptop-c"}
	for _, tc := range []struct {
		name  string
		typ   IssueType
		actor Actor
		want  GateReason
	}{
		{"mixed: bob, named", TypeEpic, bobCLI, ""},
		{"mixed: dana, an admin and the creator", TypeEpic, danaCLI, ""},
		{"mixed: carol, neither", TypeEpic, carolCLI, GateNotApprover},
		{"mixed: a service admin", TypeEpic, svcCLI, GateNotHuman},
		{"empty: dana, the creator", TypeFeature, danaCLI, GateNotApprover},
		{"empty: erin, another admin", TypeFeature, erinCLI, ""},
	} {
		_, err := s.PassGate(ctx, tc.actor, gateOf(tc.typ), "ok")
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: PassGate = %v; want it passed", tc.name, err)
		case tc.want != "" && !gateErr(err, tc.want):
			t.Errorf("%s: PassGate = %v; want a GateError (%s)", tc.name, err, tc.want)
		}
	}
}

// gate.pending for a gate naming @admins goes to at most
// approvers_per_gate principals, the ones the gate names first: named
// approvers can push every admin out at the cap.
func TestAdminsRoleFanOutCapped(t *testing.T) {
	t.Parallel()
	var admins []string
	for i := range 15 {
		admins = append(admins, "admin"+string(rune('a'+i)))
	}
	s := openStore(t, newDSN(t), Options{Admins: admins, Limits: Limits{GateApprovers: 3}})
	g := Gate{Kind: GateHuman, Approvers: []string{proto.RoleAdmins}, CreatedBy: "admina"}
	if got := s.waitsFor(g); !slices.Equal(got, []string{"admina", "adminb", "adminc"}) {
		t.Errorf("waitsFor(@admins) = %v; want the first 3 admins", got)
	}
	g.Approvers = []string{"bob", "carol", "erin", proto.RoleAdmins}
	if got := s.waitsFor(g); !slices.Equal(got, []string{"bob", "carol", "erin"}) {
		t.Errorf("waitsFor(bob, carol, erin, @admins) = %v; want the named three alone", got)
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
