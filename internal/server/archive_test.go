package server

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"sync"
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

// TestOpenProjectsMigratesArchived pins decision 103's half of an
// upgrade: an archived project is served read-only, so the daemon's
// start opens its schema with the active ones, through the opener that
// migrates (Config.Open, as every opening for a connection), and
// ReleaseArchived then ends a claim the archive left in it. A project
// still being created is not opened.
func TestOpenProjectsMigratesArchived(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	e := mustDialTo(t, m.Server, erin, projB)
	erins := held(e, "erin's")
	// Archived behind the server, as by a daemon that stopped before its
	// release: the claim is still in the schema.
	if _, err := m.ctl.ArchiveProject(t.Context(), dana, projB); err != nil {
		t.Fatal(err)
	}
	e.hangUp()
	m.stores.closeAll()
	p, _ := m.ctl.ProjectNamed("proj-b")
	dsn, err := store.SchemaDSN(m.dsn, p.Schema)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	const creating = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	if _, err := m.ctl.AddProject(t.Context(), dana, store.NewProject{ID: creating, Name: "proj-d", Prefix: "pd",
		Account: "internal", Schema: "not_made_yet"}); err != nil {
		t.Fatal(err)
	}

	before := m.opened(projB)
	if err := m.OpenProjects(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := m.opened(projB) - before; got != 1 {
		t.Errorf("OpenProjects opened the archived project's schema %d times, want once, migrating it", got)
	}
	if got := m.opened(creating); got != 0 {
		t.Errorf("OpenProjects opened a project still being created %d times, want none", got)
	}
	// Then, as the daemon does before it listens, ReleaseArchived ends
	// the claim, in a schema now at this ariesd's migrations.
	if err := m.ReleaseArchived(t.Context(), m.asIs()); err != nil {
		t.Fatal(err)
	}
	var claims int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM claims WHERE principal IS NOT NULL`).Scan(&claims); err != nil {
		t.Fatal(err)
	}
	if claims != 0 {
		t.Errorf("%d claims left in the archived project after the start, want none (erin held %s)", claims, erins)
	}
	if bad := m.unopenedProjects(); len(bad) != 0 {
		t.Errorf("OpenProjects could not open %+v", bad)
	}
}

// TestArchivedReadsWriteNothing holds readOps to its name: every op it
// lets through to an archived project (decision 103) leaves the
// project's event log as it was, whatever its arguments, and so does a
// watch, with and without events. The session's presence note, which is
// bookkeeping and no event, is the one write a reader's connection makes
// (docs/server.md, Managing access). Only the event log is checked: a
// write that made history makes an event (rule 7, which writeOnce
// enforces), and the quiet bookkeeping the daemon does is not a
// reader's.
func TestArchivedReadsWriteNothing(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	a := mustDialTo(t, m.Server, alice, projA)
	made := mustAsk[proto.CreateResult](a, proto.OpCreate, proto.CreateArgs{Title: "read, never written"})
	a.hangUp()
	if _, err := m.ctl.ArchiveProject(t.Context(), dana, projA); err != nil {
		t.Fatal(err)
	}
	p, _ := m.ctl.ProjectNamed("proj-a")
	dsn, err := store.SchemaDSN(m.dsn, p.Schema)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	last := func() (seq int64) {
		t.Helper()
		if err := db.QueryRowContext(t.Context(), `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&seq); err != nil {
			t.Fatal(err)
		}
		return seq
	}
	ro := mustDialTo(t, m.Server, bob, projA)
	mustAsk[proto.ListResult](ro, proto.OpList, proto.ListArgs{}) // the presence note is made
	before := last()
	for op := range handlers {
		if !readOps[op] || op == proto.OpWatch {
			continue // watch pushes, and is asked below
		}
		for _, args := range []any{struct{}{}, map[string]any{"id": made.ID}} {
			_, _ = ask[json.RawMessage](ro, op, args)
			if got := last(); got != before {
				t.Errorf("%s with %v in the archived project wrote events %d to %d, want none", op, args, before+1, got)
				before = got
			}
		}
	}
	// A write a watch made on its own after its answer (w.until) is
	// not caught here: watch writes nothing at all, and what it pushes
	// is read from the store, not written to it.
	for _, args := range []proto.WatchArgs{{}, {Events: true}} {
		w := mustDialTo(t, m.Server, carol, projA)
		w.until(w.send(proto.OpWatch, args))
		if got := last(); got != before {
			t.Errorf("watch with %+v in the archived project wrote events %d to %d, want none", args, before+1, got)
			before = got
		}
		w.hangUp()
	}
}

// TestActivateKeepsAReadersStore pins that an activation undoes the
// archive's retirement of the store: a reader that held the archived
// project's store open is still there when it is activated, and when it
// leaves the store stays open as an active project's, to close when
// idle, not at once as an archived one's.
func TestActivateKeepsAReadersStore(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	d := mustDialTo(t, m.Server, dana, projB)
	ro := mustDialTo(t, m.Server, bob, projA)
	// Archived behind the server, and the store retired under the reader,
	// as an archive leaves it when a reader connected while it ran.
	if _, err := m.ctl.ArchiveProject(t.Context(), dana, projA); err != nil {
		t.Fatal(err)
	}
	m.stores.retire(projA)
	mustAsk[proto.ListResult](ro, proto.OpList, proto.ListArgs{})
	if back := mustAsk[proto.ProjectResult](d, proto.OpProjectActivate, proto.ProjectArgs{Project: "proj-a"}); back.State != "active" {
		t.Fatalf("project.activate = %+v", back)
	}
	ro.hangUp()
	m.stores.closeWhere("test", func(*entry) bool { return false }) // waits for any closing
	if !m.stores.has(projA) {
		t.Error("the activated project's store closed as its reader left, want it kept until idle")
	}
	if strings.Contains(m.log.String(), "reason=archived") {
		t.Errorf("the activated project's store was closed as archived:\n%s", m.log)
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

// TestProjectsListsArchived pins what `aries admin project list` reads:
// an archived project, with its state, to a server admin and to a
// member of it alike, which the command leaves out unless --all
// (decision 103; the e2e TestAdminEndsAccess). A project still being
// created is not listed to a member.
func TestProjectsListsArchived(t *testing.T) {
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
		who  store.Actor
		want []string
	}{
		{dana, []string{"proj-a=archived", "proj-b=active"}},
		{carol, []string{"proj-a=archived", "proj-b=active"}},
		{erin, []string{"proj-b=active"}},
	} {
		c := mustDialTo(t, m.Server, tc.who, projB)
		if got := names(mustAsk[proto.ProjectsResult](c, proto.OpProjects, proto.AdminListArgs{})); !slices.Equal(got, tc.want) {
			t.Errorf("projects for %s = %v, want %v", tc.who.Principal, got, tc.want)
		}
	}
}

// TestArchiveAndActivateTogether sends an archive and an activate of one
// project at once, while a member reads it. However they are ordered,
// the project ends in one state and its store and connections match it:
// active, with the store not retired and its members writing; or
// archived and read-only. An activate never lands between an archive's
// write and its drop, release and retire (s.archiving).
func TestArchiveAndActivateTogether(t *testing.T) {
	t.Parallel()
	for range 10 {
		m := adminWorld(t, Limits{})
		ro := mustDialTo(t, m.Server, bob, projA)
		mustAsk[proto.ListResult](ro, proto.OpList, proto.ListArgs{}) // the store is open
		conns := []*conn{mustDialTo(t, m.Server, dana, projB), mustDialTo(t, m.Server, dana, projB)}
		var wg sync.WaitGroup
		for i, op := range []string{proto.OpProjectArchive, proto.OpProjectActivate} {
			wg.Go(func() {
				if _, e := ask[proto.ProjectResult](conns[i], op, proto.ProjectArgs{Project: "proj-a"}); e != nil {
					t.Errorf("%s = %v", op, e)
				}
			})
		}
		wg.Wait()
		p, _ := m.ctl.ProjectNamed("proj-a")
		m.stores.mu.Lock()
		e := m.stores.entries[projA]
		retired := e != nil && e.gone == nil && e.retired
		m.stores.mu.Unlock()
		b := mustDialTo(t, m.Server, bob, projA)
		_, werr := ask[proto.CreateResult](b, proto.OpCreate, proto.CreateArgs{Title: "after both"})
		switch p.State {
		case store.ProjectActive:
			if retired {
				t.Error("proj-a is active, and its store is retired by the archive")
			}
			if werr != nil {
				t.Errorf("a write to the active proj-a = %v, want it to land", werr)
			}
		case store.ProjectArchived:
			if !archivedRefusal(werr, "proj-a") {
				t.Errorf("a write to the archived proj-a = %v, want the archive's refusal", werr)
			}
		default:
			t.Fatalf("proj-a ended %s", p.State)
		}
		b.hangUp()
	}
}
