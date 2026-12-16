package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

// TestArchivedRefusesAnAppliedKey pins what a resend meets when its
// first attempt applied and its answer was lost, and the project was
// archived before the resend (design §18.3): the archive's refusal,
// since an archived project refuses every write before the store, its
// idempotency lookup included. Nothing is applied twice, and once the
// project is activated again the same resend is given the first
// answer, within the idempotency window.
func TestArchivedRefusesAnAppliedKey(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	a := mustDialTo(t, m.Server, alice, projA)
	made := mustAsk[proto.CreateResult](a, proto.OpCreate, proto.CreateArgs{Title: "to retitle"})
	title := "retitled once"
	// Sent as the outbox replays an update: with its key, and with park.
	resend := proto.UpdateArgs{ID: made.ID, Rev: made.Rev, Title: &title, Idem: "k-lost-answer", Park: true}
	first := mustAsk[proto.UpdateResult](a, proto.OpUpdate, resend)
	// Its answer is lost; the project is archived meanwhile.
	d := mustDialTo(t, m.Server, dana, projB)
	mustAsk[proto.ProjectResult](d, proto.OpProjectArchive, proto.ProjectArgs{Project: "proj-a"})

	// The resend connects, as a member of an archived project does, and
	// is refused as a write to it.
	ro := mustDialTo(t, m.Server, alice, projA)
	if _, perr := ask[proto.UpdateResult](ro, proto.OpUpdate, resend); !archivedRefusal(perr, "proj-a") {
		t.Fatalf("the resend of an applied update to the archived project = %+v; want the archive's refusal", perr)
	}

	mustAsk[proto.ProjectResult](d, proto.OpProjectActivate, proto.ProjectArgs{Project: "proj-a"})
	again := mustAsk[proto.UpdateResult](ro, proto.OpUpdate, resend)
	if again.ID != first.ID || again.Rev != first.Rev {
		t.Errorf("the resend after the activation = %+v; want the first answer, %+v", again, first)
	}
	if sh := mustAsk[proto.ShowResult](ro, proto.OpShow, proto.ShowArgs{ID: made.ID}); sh.Issue.Rev != first.Rev || sh.Issue.Title != title {
		t.Errorf("the issue after the resends is at rev %d titled %q; want rev %d, %q, applied once", sh.Issue.Rev, sh.Issue.Title, first.Rev, title)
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

// holdArchive makes m's archives of project wait at stage until the
// returned release is called; reached is closed when one gets there.
// each, when not nil, runs at every stage of an archive of project, the
// held one before it waits. Archives of other projects go straight on.
func holdArchive(m *multi, stage, project string, each func(stage string)) (reached <-chan struct{}, release func()) {
	at, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	m.archiveHook = func(st, p string) {
		if p != project {
			return
		}
		if each != nil {
			each(st)
		}
		if st == stage {
			once.Do(func() { close(at) })
			<-resume
		}
	}
	return at, sync.OnceFunc(func() { close(resume) })
}

// answer is a request's answer, sent from the goroutine that waits for
// it.
type answer[T any] struct {
	res T
	err *proto.Error
}

// askAsync sends op on c and reads its answer from a goroutine of its
// own, returning where the answer arrives. Unlike ask, it never touches
// c.t: a connection that fails, or a frame that is not the answer,
// arrives as an answer whose err says so, so a test waiting on the
// channel is never left hanging by a goroutine that ended the test.
func askAsync[T any](c *conn, op string, args any) <-chan answer[T] {
	out := make(chan answer[T], 1)
	id := c.send(op, args)
	go func() {
		var a answer[T]
		defer func() { out <- a }()
		for {
			_ = c.nc.SetReadDeadline(time.Now().Add(patience))
			f, err := c.dec.Decode()
			switch {
			case err != nil:
				a.err = &proto.Error{Code: "test", Message: fmt.Sprintf("%s: read the answer: %v", op, err)}
				return
			case f.T != proto.FrameRes:
				continue
			case f.ID != id:
				a.err = &proto.Error{Code: "test", Message: fmt.Sprintf("%s: an answer to request %d, want %d", op, f.ID, id)}
			case f.Err != nil:
				a.err = f.Err
			default:
				if err := json.Unmarshal(f.OK, &a.res); err != nil {
					a.err = &proto.Error{Code: "test", Message: fmt.Sprintf("%s result: %v", op, err)}
				}
			}
			return
		}
	}()
	return out
}

// awaitReached waits for an archive to reach its held stage, and fails
// the test if its request answers first.
func awaitReached[T any](t *testing.T, reached <-chan struct{}, early <-chan answer[T]) {
	t.Helper()
	select {
	case <-reached:
	case a := <-early:
		t.Fatalf("the archive answered (%v) before it reached the stage it is held at", a.err)
	}
}

// TestActivateWaitsForAnArchive holds an archive between its control
// write and what follows it (the drop, the release of claims and the
// store's retire), and sends an activate meanwhile. The activate waits
// for the whole archive: when the archive is done, under its lock, the
// project is still archived. Then the activate writes, and the project
// ends active with its store not retired and its members writing, and
// the claim the archive released stays ended.
func TestActivateWaitsForAnArchive(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	var atDone store.ProjectState
	reached, release := holdArchive(m, archiveWritten, projA, func(st string) {
		if st == archiveDone {
			p, _ := m.ctl.ProjectNamed("proj-a")
			atDone = p.State
		}
	})
	b := mustDialTo(t, m.Server, bob, projA)
	id := held(b, "held as it is archived")
	d1, d2 := mustDialTo(t, m.Server, dana, projB), mustDialTo(t, m.Server, dana, projB)
	// After the dials: cleanups run last first, so the held archive goes
	// on before its connection's hang-up waits for it.
	t.Cleanup(release)

	archived := askAsync[proto.ProjectResult](d1, proto.OpProjectArchive, proto.ProjectArgs{Project: "proj-a"})
	awaitReached(t, reached, archived)
	activated := askAsync[proto.ProjectResult](d2, proto.OpProjectActivate, proto.ProjectArgs{Project: "proj-a"})
	select {
	case a := <-activated:
		t.Fatalf("the activate answered (%v) while the archive held its lock, want it to wait", a.err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	arch := <-archived
	if arch.err != nil {
		t.Fatalf("project.archive = %v", arch.err)
	}
	if a := <-activated; a.err != nil {
		t.Fatalf("project.activate = %v", a.err)
	}
	// The order, from the hook: the archive was done before the
	// activate wrote. The timer above does not tell it.
	if atDone != store.ProjectArchived {
		t.Errorf("proj-a was %s when the archive was done, want archived: the activate wrote before the archive's drop, release and retire", atDone)
	}
	if arch.res.Released != 1 {
		t.Errorf("the archive released %d claims, want bob's 1", arch.res.Released)
	}
	if p, _ := m.ctl.ProjectNamed("proj-a"); p.State != store.ProjectActive {
		t.Fatalf("proj-a ended %s, want active: the activate came last", p.State)
	}
	m.stores.mu.Lock()
	e := m.stores.entries[projA]
	retired := e != nil && e.gone == nil && e.retired
	m.stores.mu.Unlock()
	if retired {
		t.Error("proj-a is active, and its store is retired by the archive")
	}
	r := mustDialTo(t, m.Server, bob, projA)
	if who := claimOf(r, id); who != "" {
		t.Errorf("issue %s is held by %s after the archive, want its claim ended", id, who)
	}
	mustAsk[proto.CreateResult](r, proto.OpCreate, proto.CreateArgs{Title: "after both"})
}

// TestArchiveRereadsUnderItsLock holds an archive of proj-b, read as
// archived, before it takes its lock, while proj-b is activated and
// proj-a archived. The archive goes by proj-b's state under the lock,
// active and now the server's only one, and is refused: the server is
// never left with no active project.
func TestArchiveRereadsUnderItsLock(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	m.project(t, projC, "alice")
	if _, err := m.ctl.ArchiveProject(t.Context(), dana, projB); err != nil {
		t.Fatal(err)
	}
	reached, release := holdArchive(m, archiveBeforeLock, projB, nil)
	// d1 is to proj-b, which no archive below drops; d2's own connection
	// ends with the archive of proj-c, its last request.
	d1, d2 := mustDialTo(t, m.Server, dana, projB), mustDialTo(t, m.Server, dana, projC)
	t.Cleanup(release) // after the dials, so it runs before their hang-ups

	stale := askAsync[proto.ProjectResult](d1, proto.OpProjectArchive, proto.ProjectArgs{Project: "proj-b"})
	awaitReached(t, reached, stale)
	for _, step := range []struct{ op, project string }{
		{proto.OpProjectActivate, "proj-b"}, {proto.OpProjectArchive, "proj-a"}, {proto.OpProjectArchive, "proj-c"},
	} {
		if _, e := ask[proto.ProjectResult](d2, step.op, proto.ProjectArgs{Project: step.project}); e != nil {
			t.Fatalf("%s %s = %v", step.op, step.project, e)
		}
	}
	release()
	if a := <-stale; a.err == nil || a.err.Code != proto.CodeInvalid || !strings.Contains(a.err.Message, "proj-b is the server's only active project") {
		t.Errorf("the archive of proj-b, read as archived, then the only active one = %v, want refused", a.err)
	}
	if got := m.ctl.ActiveProjects(); got != 1 {
		t.Errorf("the server has %d active projects, want 1", got)
	}
}

// TestArchiveReleasesWhatItReadsUnderItsLock holds an archive of proj-b,
// read as archived, before it takes its lock, while proj-b is activated
// and a member takes a claim in it. The archive goes by proj-b's state
// under the lock, active, and so ends the claim.
func TestArchiveReleasesWhatItReadsUnderItsLock(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	if _, err := m.ctl.ArchiveProject(t.Context(), dana, projB); err != nil {
		t.Fatal(err)
	}
	reached, release := holdArchive(m, archiveBeforeLock, projB, nil)
	d1, d2 := mustDialTo(t, m.Server, dana, projA), mustDialTo(t, m.Server, dana, projA)
	t.Cleanup(release) // after the dials, so it runs before their hang-ups

	archived := askAsync[proto.ProjectResult](d1, proto.OpProjectArchive, proto.ProjectArgs{Project: "proj-b"})
	awaitReached(t, reached, archived)
	if _, e := ask[proto.ProjectResult](d2, proto.OpProjectActivate, proto.ProjectArgs{Project: "proj-b"}); e != nil {
		t.Fatalf("project.activate proj-b = %v", e)
	}
	erin1 := mustDialTo(t, m.Server, erin, projB)
	is, e := ask[proto.CreateResult](erin1, proto.OpCreate, proto.CreateArgs{Title: "held in a project archived meanwhile"})
	if e == nil {
		_, e = ask[proto.StartResult](erin1, proto.OpStart, proto.StartArgs{ID: is.ID, Lease: "1h"})
	}
	if e != nil {
		t.Fatalf("erin's claim in the activated proj-b = %v", e)
	}
	release()
	a := <-archived
	if a.err != nil {
		t.Fatalf("project.archive proj-b = %v", a.err)
	}
	if a.res.Released != 1 {
		t.Errorf("the archive released %d claims, want erin's 1: proj-b was active under its lock", a.res.Released)
	}
	if who := claimOf(mustDialTo(t, m.Server, erin, projB), is.ID); who != "" {
		t.Errorf("issue %s is held by %s after the archive, want its claim ended", is.ID, who)
	}
}

// TestActivateGivenUpWritesNothing holds an archive of proj-a after its
// write, and sends an activate whose request times out while it waits
// for the archive's lock. It is refused as unavailable, with the fix to
// run it again, and writes nothing: proj-a stays archived.
func TestActivateGivenUpWritesNothing(t *testing.T) {
	t.Parallel()
	m := adminWorld(t, Limits{})
	const timeout = 2 * time.Second
	m.cfg.RequestTimeout = timeout
	reached, release := holdArchive(m, archiveWritten, projA, nil)
	d1, d2 := mustDialTo(t, m.Server, dana, projB), mustDialTo(t, m.Server, dana, projB)
	t.Cleanup(release) // after the dials, so it runs before their hang-ups

	archived := askAsync[proto.ProjectResult](d1, proto.OpProjectArchive, proto.ProjectArgs{Project: "proj-a"})
	awaitReached(t, reached, archived)
	activated := askAsync[proto.ProjectResult](d2, proto.OpProjectActivate, proto.ProjectArgs{Project: "proj-a"})
	// Nothing tells the test when the activate's request has timed out
	// while it waits for the lock, so it sleeps past that, with a wide
	// margin: the activate opens the store before it waits, and under
	// load an opening that took up the timeout would end in another
	// error.
	time.Sleep(timeout + time.Second)
	release()
	if a := <-archived; a.err != nil {
		t.Fatalf("project.archive = %v", a.err)
	}
	a := <-activated
	if a.err == nil || a.err.Code != proto.CodeUnavailable || a.err.Message != "the request ended before project proj-a was activated" ||
		a.err.Fix != "run `aries admin project activate proj-a` again" {
		t.Errorf("an activate whose request ended while it waited = %+v, want unavailable, with the fix to run it again", a.err)
	}
	if p, _ := m.ctl.ProjectNamed("proj-a"); p.State != store.ProjectArchived {
		t.Errorf("proj-a ended %s, want archived: the activate that gave up writes nothing", p.State)
	}
}
