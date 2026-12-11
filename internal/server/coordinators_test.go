package server

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// A project's admin grants and revokes the role @coordinators from the
// CLI; a member may not, nor list it; the grantee must be a member; and
// a message to @coordinators reaches the coordinator's live sessions.
func TestCoordinatorOps(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	aliceC := mustDialTo(t, m.Server, aliceCLI, projA)
	bobC := mustDialTo(t, m.Server, bobCLI, projA)

	_, perr := ask[proto.CoordinatorWriteResult](bobC, proto.OpCoordinatorGrant, proto.CoordinatorArgs{Name: "bob"})
	if perr == nil || perr.Code != proto.CodeForbidden {
		t.Fatalf("a member granting = %+v; want forbidden", perr)
	}
	_, perr = ask[proto.CoordinatorListResult](bobC, proto.OpCoordinatorList, proto.CoordinatorListArgs{})
	if perr == nil || perr.Code != proto.CodeForbidden {
		t.Fatalf("a member listing = %+v; want forbidden", perr)
	}
	_, perr = ask[proto.CoordinatorWriteResult](aliceC, proto.OpCoordinatorGrant, proto.CoordinatorArgs{Name: "frank"})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Message, "not a member") {
		t.Fatalf("granting a non-member = %+v; want invalid naming membership", perr)
	}

	granted := mustAsk[proto.CoordinatorWriteResult](aliceC, proto.OpCoordinatorGrant, proto.CoordinatorArgs{Name: "carol"})
	if !granted.Changed || granted.Name != "carol" || granted.Project != projA || granted.ProjectName != "proj-a" || granted.Rev != 1 {
		t.Fatalf("grant carol = %+v; want changed in proj-a at rev 1", granted)
	}
	if again := mustAsk[proto.CoordinatorWriteResult](aliceC, proto.OpCoordinatorGrant, proto.CoordinatorArgs{Name: "carol"}); again.Changed {
		t.Errorf("granting carol again = %+v; want unchanged", again)
	}
	listed := mustAsk[proto.CoordinatorListResult](aliceC, proto.OpCoordinatorList, proto.CoordinatorListArgs{})
	if len(listed.Coordinators) != 1 || listed.Coordinators[0].Name != "carol" || listed.Coordinators[0].GrantedBy != "alice" {
		t.Fatalf("coordinators = %+v; want carol, granted by alice", listed)
	}

	// The project's store resolves @coordinators from the control store.
	// A request waits for the hello's note of carol's session.
	mustAsk[proto.WhoResult](mustDialTo(t, m.Server, carol, projA), proto.OpWho, proto.WhoArgs{})
	sent := mustAsk[proto.SendResult](bobC, proto.OpSend, proto.SendArgs{To: store.RoleCoordinators, Text: "rebase onto main"})
	if sent.Recipients != 1 {
		t.Fatalf("send to @coordinators = %+v; want carol's session", sent)
	}

	gone := mustAsk[proto.CoordinatorWriteResult](aliceC, proto.OpCoordinatorRevoke, proto.CoordinatorArgs{Name: "carol"})
	if !gone.Changed || gone.Name != "carol" {
		t.Fatalf("revoke carol = %+v", gone)
	}
	_, perr = ask[proto.CoordinatorWriteResult](aliceC, proto.OpCoordinatorRevoke, proto.CoordinatorArgs{Name: "carol"})
	if perr == nil || perr.Code != proto.CodeNotFound || !strings.Contains(perr.Fix, "aries admin coordinator list") {
		t.Fatalf("revoking again = %+v; want not found, naming the list", perr)
	}
	_, perr = ask[proto.SendResult](bobC, proto.OpSend, proto.SendArgs{To: store.RoleCoordinators, Text: "anyone?"})
	if perr == nil || perr.Code != proto.CodeNotFound || !strings.Contains(perr.Fix, "aries admin coordinator grant NAME") {
		t.Fatalf("send to @coordinators with none = %+v; want not found, naming the grant", perr)
	}
}

// A server of one project refuses the ops, and its fix names the
// config's coordinators: list.
func TestCoordinatorOpsOneProject(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	for _, tc := range []struct {
		op   string
		args any
	}{
		{proto.OpCoordinatorList, proto.CoordinatorListArgs{}},
		{proto.OpCoordinatorGrant, proto.CoordinatorArgs{Name: "bob"}},
	} {
		_, perr := call[proto.CoordinatorListResult](t, s, dana, tc.op, tc.args)
		if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Message, "this server holds one project") ||
			!strings.Contains(perr.Fix, "coordinators: in ariesd's config") {
			t.Errorf("%s on a server of one project = %+v; want invalid, with a fix naming coordinators:", tc.op, perr)
		}
	}
}

// coordinators_per_project refuses one more with invalid, and a fix that
// names the list and the revoke.
func TestCoordinatorCapRefusal(t *testing.T) {
	t.Parallel()
	lim := Limits{}
	lim.Control.Coordinators = 1
	m := adminWorld(t, lim)
	aliceC := mustDialTo(t, m.Server, aliceCLI, projA)
	mustAsk[proto.CoordinatorWriteResult](aliceC, proto.OpCoordinatorGrant, proto.CoordinatorArgs{Name: "bob"})
	_, perr := ask[proto.CoordinatorWriteResult](aliceC, proto.OpCoordinatorGrant, proto.CoordinatorArgs{Name: "carol"})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Fix, "aries admin coordinator revoke NAME") ||
		!strings.Contains(perr.Fix, "coordinators_per_project") {
		t.Fatalf("past the cap = %+v; want invalid, with a fix naming the revoke and the limit", perr)
	}
}
