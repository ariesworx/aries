package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// TestArchivedReadOnly pins what an archived project is (decision 103):
// read-only. Its members and server admins connect to it and read it,
// and every op that would write to it is refused with a fix that names
// the activation; activated again, it takes writes and claims on the
// same connection.
func TestArchivedReadOnly(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	a := mustDialTo(t, m.Server, alice, projA)
	made := mustAsk[proto.CreateResult](a, proto.OpCreate, proto.CreateArgs{Title: "before the archive"})
	mustAsk[proto.CommentResult](a, proto.OpComment, proto.CommentArgs{ID: made.ID, Body: "kept"})
	d := mustDialTo(t, m.Server, dana, projB)
	mustAsk[proto.ProjectResult](d, proto.OpProjectArchive, proto.ProjectArgs{Project: "proj-a"})
	if !a.dropped() {
		t.Fatal("alice's connection to the archived project is still open")
	}

	// A member connects, and reads.
	ro := mustDialTo(t, m.Server, bob, projA)
	if l := mustAsk[proto.ListResult](ro, proto.OpList, proto.ListArgs{}); len(l.Issues) != 1 {
		t.Errorf("the archived project lists %d issues, want the 1 written before", len(l.Issues))
	}
	if sh := mustAsk[proto.ShowResult](ro, proto.OpShow, proto.ShowArgs{ID: made.ID}); sh.Issue.Title != "before the archive" {
		t.Errorf("show in the archived project = %+v", sh)
	}
	if cs := mustAsk[proto.CommentsResult](ro, proto.OpComments, proto.PageArgs{ID: made.ID}); len(cs.Comments) != 1 {
		t.Errorf("comments in the archived project = %+v, want the 1 written before", cs)
	}
	mustAsk[proto.InboxResult](ro, proto.OpInbox, proto.InboxArgs{})
	mustAsk[proto.DigestResult](ro, proto.OpDigest, proto.DigestArgs{})

	// Every op that writes is refused before it reaches the store,
	// whatever its arguments.
	for op := range handlers {
		if readOps[op] {
			continue
		}
		_, perr := ask[struct{}](ro, op, struct{}{})
		if !archivedRefusal(perr, "proj-a") {
			t.Errorf("%s in the archived project = %+v; want forbidden, naming the archive and its activation", op, perr)
		}
	}
	// A server admin connects too; anyone else is still forbidden, and a
	// project that is unknown is still not served.
	if w, _ := dialTo(t, m.Server, erin, projA); w.Err == nil || w.Err.Code != proto.CodeForbidden {
		t.Errorf("erin, no member of the archived project, is answered %+v, want forbidden", w.Err)
	}
	admin := mustDialTo(t, m.Server, dana, projA)
	if _, perr := ask[proto.CreateResult](admin, proto.OpCreate, proto.CreateArgs{Title: "by an admin"}); !archivedRefusal(perr, "proj-a") {
		t.Errorf("a server admin's create in the archived project = %+v, want the archive's refusal", perr)
	}
	// The admin ops are the server's, and ride a connection to an
	// archived project as to any: activate brings it back.
	back := mustAsk[proto.ProjectResult](admin, proto.OpProjectActivate, proto.ProjectArgs{Project: "proj-a"})
	if back.State != "active" {
		t.Fatalf("project.activate from a connection to the archived project = %+v", back)
	}

	// The connection that read takes writes and claims now.
	mustAsk[proto.CreateResult](ro, proto.OpCreate, proto.CreateArgs{Title: "after the activation"})
	if st := mustAsk[proto.StartResult](ro, proto.OpStart, proto.StartArgs{ID: made.ID}); st.Issue.ID != made.ID {
		t.Errorf("start after the activation = %+v", st)
	}
	if l := mustAsk[proto.ListResult](ro, proto.OpList, proto.ListArgs{}); len(l.Issues) != 2 {
		t.Errorf("the activated project lists %d issues, want 2", len(l.Issues))
	}
}

// archivedRefusal reports whether perr is the refusal of a write to the
// archived project name.
func archivedRefusal(perr *proto.Error, name string) bool {
	return perr != nil && perr.Code == proto.CodeForbidden &&
		strings.Contains(perr.Message, "project "+name+" is archived") &&
		strings.Contains(perr.Fix, "`aries admin project activate "+name+"`") &&
		!strings.HasPrefix(perr.Fix, proto.FixAsk)
}

// TestArchivedAccess pins who an archived project is open to: its
// members and the server's admins, as an active one; a member who
// leaves it, or a principal disabled, no longer.
func TestArchivedAccess(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	if _, err := m.ctl.ArchiveProject(t.Context(), dana, projA); err != nil {
		t.Fatal(err)
	}
	acc := m.ctl.Access("bob", projA)
	if acc.Active || !acc.Archived || acc.Project.ID != projA || acc.Role != store.RoleMember {
		t.Errorf("Access of a member to an archived project = %+v; want archived, not active, with the project and the role", acc)
	}
	if acc := m.ctl.Access("bob", "00000000-0000-4000-8000-00000000dead"); acc.Active || acc.Archived {
		t.Errorf("Access to an unknown project = %+v, want neither active nor archived", acc)
	}
	if _, err := m.ctl.RemoveMember(t.Context(), dana, "bob", projA); err != nil {
		t.Fatal(err)
	}
	if w, _ := dialTo(t, m.Server, bob, projA); w.Err == nil || w.Err.Code != proto.CodeForbidden {
		t.Errorf("bob, removed from the archived project, is answered %+v, want forbidden", w.Err)
	}
}

// TestProjectsListHidesArchived pins `aries admin project list`: an
// archived project is left out unless the request asks for all, for a
// server admin and for a member alike.
func TestProjectsListHidesArchived(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	if _, err := m.ctl.ArchiveProject(t.Context(), dana, projA); err != nil {
		t.Fatal(err)
	}
	names := func(r proto.ProjectsResult) []string {
		var out []string
		for _, p := range r.Projects {
			out = append(out, p.Name+"="+p.State)
		}
		return out
	}
	for _, tc := range []struct {
		who       store.Actor
		all       bool
		want      []string
		wantShort string
	}{
		{dana, false, []string{"proj-b=active"}, "a server admin, by default"},
		{dana, true, []string{"proj-a=archived", "proj-b=active"}, "a server admin, with all"},
		{carol, false, []string{"proj-b=active"}, "a member of both, by default"},
		{carol, true, []string{"proj-a=archived", "proj-b=active"}, "a member of both, with all"},
	} {
		c := mustDialTo(t, m.Server, tc.who, projB)
		got := names(mustAsk[proto.ProjectsResult](c, proto.OpProjects, proto.ProjectsArgs{All: tc.all}))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: projects = %v, want %v", tc.wantShort, got, tc.want)
		}
	}
	// A page counts only what the request lists.
	c := mustDialTo(t, m.Server, dana, projB)
	if r := mustAsk[proto.ProjectsResult](c, proto.OpProjects, proto.ProjectsArgs{AdminListArgs: proto.AdminListArgs{Limit: 1}}); r.More != 0 || len(r.Projects) != 1 {
		t.Errorf("one page of active projects = %+v, want proj-b and no more", r)
	}
}
