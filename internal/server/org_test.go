package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// Organization memory is read with org and written by an org admin or a
// server admin from the session cli. A project outside the audience, and
// a member who is neither, is answered with no rows.
func TestOrgMemory(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	danaC := mustDialTo(t, m.Server, danaCLI, projA)
	aliceC := mustDialTo(t, m.Server, aliceCLI, projA)
	bobC := mustDialTo(t, m.Server, bobCLI, projA)
	carolB := mustDialTo(t, m.Server, carolCLI, projB)

	// A member learns nothing about which names are projects.
	for _, name := range []string{"proj-b", "no-such-project"} {
		_, perr := ask[proto.AudienceWriteResult](bobC, proto.OpMemoryGrant, proto.AudienceArgs{Project: name})
		if perr == nil || perr.Code != proto.CodeForbidden || !strings.HasPrefix(perr.Fix, proto.FixOrgMemory) {
			t.Fatalf("bob granting %s = %+v, want forbidden for an org admin", name, perr)
		}
	}

	// The role is a server admin's to grant, from a terminal.
	_, perr := ask[proto.OrgAdminWriteResult](aliceC, proto.OpOrgAdminGrant, proto.OrgAdminArgs{Name: "bob"})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Fix, "server admin") {
		t.Fatalf("alice granting the role = %+v, want a server admin's act", perr)
	}
	_, perr = ask[proto.OrgAdminWriteResult](mustDialTo(t, m.Server, dana, projA), proto.OpOrgAdminGrant, proto.OrgAdminArgs{Name: "alice"})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Fix, "own terminal") {
		t.Fatalf("dana's agent session granting the role = %+v, want the terminal", perr)
	}
	granted := mustAsk[proto.OrgAdminWriteResult](danaC, proto.OpOrgAdminGrant, proto.OrgAdminArgs{Name: "alice"})
	if !granted.Changed || granted.Name != "alice" || granted.Rev != 1 {
		t.Fatalf("grant alice = %+v, want changed at rev 1", granted)
	}
	again := mustAsk[proto.OrgAdminWriteResult](danaC, proto.OpOrgAdminGrant, proto.OrgAdminArgs{Name: "alice"})
	if again.Changed || again.Rev != granted.Rev {
		t.Fatalf("granting alice again = %+v, want unchanged", again)
	}
	listed := mustAsk[proto.OrgAdminListResult](aliceC, proto.OpOrgAdminList, proto.Empty{})
	if len(listed.Principals) != 1 || listed.Principals[0].Name != "alice" {
		t.Fatalf("org admins = %+v, want alice", listed.Principals)
	}

	// Nobody sees a note until the project is granted, except an org
	// admin or a server admin on a connection they already have.
	kept := mustAsk[proto.WriteResult](aliceC, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "deploy", Body: "from main"})
	if kept.Rev != 1 {
		t.Fatalf("set deploy = %+v, want rev 1", kept)
	}
	empty := mustAsk[proto.RecallResult](bobC, proto.OpOrg, proto.OrgArgs{})
	if len(empty.Memories) != 0 || empty.More != 0 {
		t.Fatalf("bob before the grant = %+v, want no rows", empty)
	}
	seen := mustAsk[proto.RecallResult](aliceC, proto.OpOrg, proto.OrgArgs{Key: "deploy"})
	if len(seen.Memories) != 1 || seen.Memories[0].Body != "from main" || seen.Memories[0].Scope != "server" {
		t.Fatalf("alice reading deploy = %+v", seen.Memories)
	}
	if far := mustAsk[proto.RecallResult](mustDialTo(t, m.Server, danaCLI, projB), proto.OpOrg, proto.OrgArgs{Key: "deploy"}); len(far.Memories) != 1 {
		t.Fatalf("a server admin on an ungranted project = %+v, want the note", far.Memories)
	}

	g := mustAsk[proto.AudienceWriteResult](aliceC, proto.OpMemoryGrant, proto.AudienceArgs{Project: "proj-a"})
	if !g.Changed || g.Name != "proj-a" || g.Project != projA {
		t.Fatalf("grant proj-a = %+v", g)
	}
	if again := mustAsk[proto.AudienceWriteResult](aliceC, proto.OpMemoryGrant, proto.AudienceArgs{Project: "proj-a"}); again.Changed {
		t.Fatalf("granting proj-a again = %+v, want unchanged", again)
	}
	got := mustAsk[proto.RecallResult](bobC, proto.OpOrg, proto.OrgArgs{Text: "main"})
	if len(got.Memories) != 1 || got.Memories[0].Key != "deploy" {
		t.Fatalf("bob after the grant = %+v, want deploy", got.Memories)
	}
	if other := mustAsk[proto.RecallResult](carolB, proto.OpOrg, proto.OrgArgs{}); len(other.Memories) != 0 {
		t.Fatalf("carol on proj-b = %+v, want no rows", other.Memories)
	}
	aud := mustAsk[proto.AudienceListResult](aliceC, proto.OpMemoryAudience, proto.Empty{})
	if len(aud.Projects) != 1 || aud.Projects[0].Name != "proj-a" || aud.Projects[0].Project != projA {
		t.Fatalf("audience = %+v, want proj-a", aud.Projects)
	}

	// The same text changes nothing. A stale rev conflicts. An issue
	// and a kind other than note are refused.
	same := mustAsk[proto.WriteResult](aliceC, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "deploy", Body: "from main"})
	if same.Rev != kept.Rev {
		t.Fatalf("setting the same body = %+v, want rev %d unchanged", same, kept.Rev)
	}
	updated := mustAsk[proto.WriteResult](aliceC, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "deploy", Body: "from the release branch"})
	if updated.Rev != kept.Rev+1 {
		t.Fatalf("replacing deploy = %+v, want rev %d", updated, kept.Rev+1)
	}
	_, perr = ask[proto.WriteResult](aliceC, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "deploy", Body: "elsewhere", Rev: kept.Rev})
	if perr == nil || perr.Code != proto.CodeConflict || !strings.Contains(perr.Fix, "aries org --key deploy") {
		t.Fatalf("a stale rev = %+v, want conflict naming aries org", perr)
	}
	issue := "ar-a1b2"
	_, perr = ask[proto.WriteResult](aliceC, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "deploy", Body: "x", Issue: &issue})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Fix, "project memory") {
		t.Fatalf("an issue on an organization memory = %+v", perr)
	}
	_, perr = ask[proto.WriteResult](aliceC, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "deploy", Body: "x", Kind: "lesson"})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Fix, "kind") {
		t.Fatalf("kind lesson = %+v, want note", perr)
	}
	_, perr = ask[proto.RecallResult](bobC, proto.OpRecall, proto.RecallArgs{Scope: "server"})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Fix, "aries org") {
		t.Fatalf("recall of server scope = %+v, want aries org", perr)
	}

	// An agent does not record one, even an org admin's session.
	_, perr = ask[proto.WriteResult](mustDialTo(t, m.Server, alice, projA), proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "deploy", Body: "no"})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Fix, "own terminal") {
		t.Fatalf("alice's agent session recording = %+v, want the terminal", perr)
	}

	pinned := mustAsk[proto.WriteResult](aliceC, proto.OpPin, proto.PinArgs{Scope: "server", Key: "deploy", Pinned: true})
	if pinned.Rev <= kept.Rev {
		t.Fatalf("pin = %+v, want a newer rev", pinned)
	}
	if row := mustAsk[proto.RecallResult](bobC, proto.OpOrg, proto.OrgArgs{Key: "deploy"}); len(row.Memories) != 1 || !row.Memories[0].Pinned {
		t.Fatalf("pinned deploy = %+v", row.Memories)
	}

	// A project that is not active is not granted.
	mustAsk[proto.ProjectResult](mustDialTo(t, m.Server, danaCLI, projA), proto.OpProjectArchive, proto.ProjectArgs{Project: projB})
	_, perr = ask[proto.AudienceWriteResult](aliceC, proto.OpMemoryGrant, proto.AudienceArgs{Project: "proj-b"})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Fix, "activate") {
		t.Fatalf("granting an archived project = %+v, want activate", perr)
	}
	_, perr = ask[proto.AudienceWriteResult](aliceC, proto.OpMemoryGrant, proto.AudienceArgs{Project: "missing"})
	if perr == nil || perr.Code != proto.CodeNotFound {
		t.Fatalf("granting an unknown project = %+v, want not found", perr)
	}

	gone := mustAsk[proto.WriteResult](danaC, proto.OpForget, proto.ForgetArgs{Scope: "server", Key: "deploy"})
	if gone.Rev <= pinned.Rev {
		t.Fatalf("forget = %+v, want a newer rev", gone)
	}
	if left := mustAsk[proto.RecallResult](bobC, proto.OpOrg, proto.OrgArgs{Key: "deploy"}); len(left.Memories) != 0 {
		t.Fatalf("after forget = %+v, want no rows", left.Memories)
	}
	revoked := mustAsk[proto.AudienceWriteResult](aliceC, proto.OpMemoryRevoke, proto.AudienceArgs{Project: "proj-a"})
	if !revoked.Changed || revoked.Project != projA {
		t.Fatalf("revoke proj-a = %+v", revoked)
	}
	if _, perr := ask[proto.AudienceWriteResult](aliceC, proto.OpMemoryRevoke, proto.AudienceArgs{Project: "proj-a"}); perr == nil || perr.Code != proto.CodeNotFound {
		t.Fatalf("revoking proj-a again = %+v, want not found", perr)
	}
	if role := mustAsk[proto.OrgAdminWriteResult](danaC, proto.OpOrgAdminRevoke, proto.OrgAdminArgs{Name: "alice"}); !role.Changed || role.Name != "alice" {
		t.Fatalf("revoke alice = %+v", role)
	}
}

// A server of one project has no organization memory.
func TestOrgNeedsManyProjects(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	_, perr := call[proto.RecallResult](t, s, alice, proto.OpOrg, proto.OrgArgs{})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Message, "this server holds one project") ||
		!strings.Contains(perr.Fix, "aries remember") {
		t.Fatalf("org on one project = %+v", perr)
	}
	_, perr = call[proto.WriteResult](t, s, aliceCLI, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "k", Body: "v"})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Message, "this server holds one project") {
		t.Fatalf("remember server on one project = %+v", perr)
	}
}

// prime shows pinned organization notes only to a project in the audience,
// ahead of that project's own pinned memories, and within the same limit.
// start does not show them.
func TestPrimeOrg(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	danaC := mustDialTo(t, m.Server, danaCLI, projA)
	aliceC := mustDialTo(t, m.Server, aliceCLI, projA)
	mustAsk[proto.WriteResult](danaC, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "org-pin", Body: "from the organization", Pinned: new(true)})
	mustAsk[proto.WriteResult](danaC, proto.OpRemember, proto.RememberArgs{Scope: "server", Key: "org-note", Body: "unpinned"})
	mustAsk[proto.WriteResult](aliceC, proto.OpRemember, proto.RememberArgs{Key: "proj-pin", Body: "from the project", Pinned: new(true)})

	before := mustAsk[proto.RecallResult](aliceC, proto.OpRecall, proto.RecallArgs{Prime: true, Limit: 10})
	if len(before.Memories) != 1 || before.Memories[0].Key != "proj-pin" {
		t.Fatalf("prime before the grant = %+v, want only the project pin", before.Memories)
	}
	mustAsk[proto.AudienceWriteResult](danaC, proto.OpMemoryGrant, proto.AudienceArgs{Project: "proj-a"})
	got := mustAsk[proto.RecallResult](aliceC, proto.OpRecall, proto.RecallArgs{Prime: true, Limit: 10})
	if len(got.Memories) != 2 || got.Memories[0].Key != "org-pin" || got.Memories[0].Scope != "server" || got.Memories[1].Key != "proj-pin" {
		t.Fatalf("prime after the grant = %+v, want the organization pin, then the project's", got.Memories)
	}
	one := mustAsk[proto.RecallResult](aliceC, proto.OpRecall, proto.RecallArgs{Prime: true, Limit: 1})
	if len(one.Memories) != 1 || one.Memories[0].Key != "org-pin" {
		t.Fatalf("prime of one = %+v, want the organization pin alone", one.Memories)
	}
	other := mustAsk[proto.RecallResult](mustDialTo(t, m.Server, carolCLI, projB), proto.OpRecall, proto.RecallArgs{Prime: true})
	for _, mem := range other.Memories {
		if mem.Scope == "server" {
			t.Fatalf("prime on an ungranted project includes %s", mem.Key)
		}
	}
	id := mustAsk[proto.CreateResult](aliceC, proto.OpCreate, proto.CreateArgs{Title: "work"}).ID
	started := mustAsk[proto.StartResult](aliceC, proto.OpStart, proto.StartArgs{ID: id})
	for _, mem := range started.Memories {
		if mem.Scope == "server" {
			t.Fatalf("start includes %s; organization memory stays out of start", mem.Key)
		}
	}
}

// The server workflow is a floor an org admin sets. A project set that
// drops a required check is refused. Create still uses the project document.
func TestServerWorkflowFloor(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	danaC := mustDialTo(t, m.Server, danaCLI, projA)
	const serverDoc = `{"version":1,"types":{"default":{"checks":["landed"],"acceptance":["Tests run"]},"epic":{"approve":{"approvers":["bob"]}}}}`
	_, perr := ask[proto.WorkflowSetResult](mustDialTo(t, m.Server, bobCLI, projA), proto.OpWorkflowSet,
		proto.WorkflowSetArgs{Workflow: json.RawMessage(serverDoc), Scope: "server"})
	if perr == nil || perr.Code != proto.CodeForbidden || !strings.Contains(perr.Fix, "`aries workflow set --server FILE`") {
		t.Fatalf("a member setting the server workflow = %+v", perr)
	}
	set := mustAsk[proto.WorkflowSetResult](danaC, proto.OpWorkflowSet, proto.WorkflowSetArgs{Workflow: json.RawMessage(serverDoc), Scope: "server"})
	if set.Rev != 1 || !set.Changed {
		t.Fatalf("server workflow = %+v, want rev 1", set)
	}
	aliceC := mustDialTo(t, m.Server, aliceCLI, projA)
	loose := `{"version":1,"types":{"default":{"checks":["build"]}}}`
	_, perr = ask[proto.WorkflowSetResult](aliceC, proto.OpWorkflowSet, proto.WorkflowSetArgs{Workflow: json.RawMessage(loose)})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Message, "landed") || !strings.Contains(perr.Fix, "rev 1") {
		t.Fatalf("a project set that drops landed = %+v", perr)
	}
	kept := `{"version":1,"types":{"default":{"checks":["landed","build"],"acceptance":["Design note"]}}}`
	proj := mustAsk[proto.WorkflowSetResult](aliceC, proto.OpWorkflowSet, proto.WorkflowSetArgs{Workflow: json.RawMessage(kept)})
	if proj.Rev != 1 || !proj.Changed {
		t.Fatalf("a project set that keeps landed = %+v", proj)
	}
	made := mustAsk[proto.CreateResult](aliceC, proto.OpCreate, proto.CreateArgs{Title: "work"})
	if made.Items != 1 {
		t.Fatalf("create's items = %d, want the project document's one item; the floor is not merged at create yet", made.Items)
	}
}
