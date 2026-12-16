package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/pgtest"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// pgs are the package's Postgres servers: a test has one to itself while
// it runs, so the tests can run in parallel (pgtest.Pool).
var pgs = pgtest.NewPool("aries-server-")

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// peerHelperEnv, when set to a socket address, makes this test binary a
// child that dials it as another user (TestCheckPeerOtherUID); it then
// needs no database.
const peerHelperEnv = "ARIES_PEER_HELPER"

// statusHelperEnv, when set to a socket address, makes this test binary
// a child that asks that socket for the daemon's status as whatever user
// it runs as (TestCheckPeerKeepsStatusFromOtherUsers); it needs no
// database either.
const statusHelperEnv = "ARIES_STATUS_HELPER"

func run(m *testing.M) int {
	// A helper process is a child of one test and needs no database.
	if os.Getenv(peerHelperEnv) != "" || os.Getenv(statusHelperEnv) != "" {
		return m.Run()
	}
	// The tests import the client only for its request timeout
	// (TestClientWaitsLongerThanTheServer), and dial with none of it.
	defer clienttest.Isolate()()
	defer func() { _ = pgs.Close() }()
	pgs.Warm()
	return m.Run()
}

// pgOf returns the Postgres server t's test holds, or skips without
// Postgres.
func pgOf(t testing.TB) *pgtest.Server {
	t.Helper()
	srv, err := pgs.Server(t)
	if errors.Is(err, pgtest.ErrNoPostgres) {
		t.Skip("postgres is not on PATH: run scripts/install-postgres.sh to run the server tests")
	}
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	return srv
}

// newDatabase returns the DSN of a fresh database on the test's Postgres
// server, owned by the locked-down role it names, or skips without
// Postgres. The database is dropped when the test ends, after the
// cleanups of what the test opened on it.
func newDatabase(t testing.TB) string {
	t.Helper()
	pgOf(t)
	dsn, err := pgs.Database(t)
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}

// Templates of the databases newServerConfig and newMultiWith open: a
// project's schema, or the control store's, migrated in the default
// schema, which is all opening one writes (pgtest.Template). A test of
// migrating, or of opening an empty database, takes newDatabase's.
var (
	projectTemplate = &pgtest.Template{Name: "server_project", Build: func(ctx context.Context, dsn string) error {
		st, err := store.Open(ctx, dsn, store.Options{})
		if err != nil {
			return err
		}
		return st.Close()
	}}
	controlTemplate = &pgtest.Template{Name: "server_control", Build: func(ctx context.Context, dsn string) error {
		db, err := store.OpenDB(ctx, dsn, store.DBOptions{})
		if err != nil {
			return err
		}
		ctl, err := db.OpenControl(ctx, store.DefaultSchema, store.ControlOptions{})
		if err != nil {
			return errors.Join(err, db.Close())
		}
		return errors.Join(ctl.Close(), db.Close())
	}}
)

// newDatabaseFrom is newDatabase for a database copied from tpl.
func newDatabaseFrom(t testing.TB, tpl *pgtest.Template) string {
	t.Helper()
	pgOf(t)
	dsn, err := pgs.DatabaseFrom(t, tpl)
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}

// openDB opens the pool a daemon would on dsn's database, sized by lim,
// closed when t ends, after the stores t opened on it.
func openDB(t testing.TB, dsn string, lim Limits) *store.DB {
	t.Helper()
	lim = lim.WithDefaults()
	db, err := store.OpenDB(t.Context(), dsn, store.DBOptions{Conns: lim.DBConns})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close the DB: %v", err)
		}
	})
	return db
}

// patience is how long a test waits for something that must happen: an
// answer to a request, a connection the server closes, a condition it
// polls. Nothing is asserted of it. It only turns a hang into a failure
// that says what did not happen, so it is long: a request that takes a
// moment on an idle machine has taken more than ten seconds where the
// tests shared a processor and the database was short of memory, and a test that
// gave up then failed for the machine and not for the server.
const patience = time.Minute

const project = "00000000-0000-4000-8000-000000000001"

func newServer(t *testing.T) *Server {
	t.Helper()
	return newServerWith(t, Limits{})
}

// newServerWith is newServer with limits, the store's included.
func newServerWith(t *testing.T, lim Limits) *Server {
	t.Helper()
	s, _ := newServerDSN(t, lim)
	return s
}

// newServerDSN is newServerWith that also returns the store's DSN, for
// tests that plant rows the store would not write.
func newServerDSN(t *testing.T, lim Limits) (*Server, string) {
	t.Helper()
	return newServerClock(t, lim, nil)
}

// newServerClock is newServerDSN on a store that reads the time from
// now, or the real clock if now is nil.
func newServerClock(t *testing.T, lim Limits, now func() time.Time) (*Server, string) {
	t.Helper()
	return newServerConfig(t, Config{Limits: lim}, now)
}

// newServerConfig is newServerClock with the rest of cfg too: its store,
// project, version and peer check are the test's.
func newServerConfig(t *testing.T, cfg Config, now func() time.Time) (*Server, string) {
	t.Helper()
	lim := cfg.Limits
	dsn := newDatabaseFrom(t, projectTemplate)
	st, err := store.Open(t.Context(), dsn, store.Options{Prefix: "ar", Admins: []string{dana.Principal},
		Limits: lim.Limits, Now: now, IdemWindow: time.Duration(lim.IdemWindow), AwayMax: time.Duration(lim.AwayMax)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg.Store, cfg.Project, cfg.Version, cfg.PeerCheck = st, project, "v0.2.0", func(net.Conn) error { return nil }
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, dsn
}

var (
	alice = store.Actor{Principal: "alice", Session: "s-a", Machine: "laptop-a"}
	bob   = store.Actor{Principal: "bob", Session: "s-b", Machine: "laptop-b"}
	// dana is the test servers' admin (newServer).
	dana = store.Actor{Principal: "dana", Session: "s-d", Machine: "laptop-d"}
)

func call[R any](t *testing.T, s *Server, a store.Actor, op string, args any) (R, *proto.Error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	var out R
	res, perr := s.Route(t.Context(), a, op, raw)
	if perr != nil {
		return out, perr
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func mustCall[R any](t *testing.T, s *Server, a store.Actor, op string, args any) R {
	t.Helper()
	out, perr := call[R](t, s, a, op, args)
	if perr != nil {
		t.Fatalf("%s: %v", op, perr)
	}
	return out
}

// list gives each issue's type and parent, which `aries list` nests
// its rows by; ready leaves them out, so prime and the MCP ready tool
// stay the size they were.
func TestListCarriesTypeAndParent(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	epic := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "epic", Type: "epic"})
	child := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "child", Parent: epic.ID})
	list := mustCall[proto.ListResult](t, s, alice, proto.OpList, proto.ListArgs{})
	want := []proto.Summary{{ID: epic.ID, Title: "epic", Status: "open", Priority: 2, Type: "epic", OpenChildren: 1, TotalChildren: 1},
		{ID: child.ID, Title: "child", Status: "open", Priority: 2, Type: "task", Parent: epic.ID}}
	if !reflect.DeepEqual(list.Issues, want) {
		t.Fatalf("list = %+v, want %+v", list.Issues, want)
	}
	ready := mustCall[proto.ListResult](t, s, alice, proto.OpReady, proto.LimitArgs{})
	for _, sm := range ready.Issues {
		if sm.Type != "" || sm.Parent != "" || sm.TotalChildren != 0 {
			t.Errorf("ready gives %s type %q, parent %q and %d children, want none", sm.ID, sm.Type, sm.Parent, sm.TotalChildren)
		}
	}
}

// list counts a parent's open and total children, closed ones included
// though a default list does not show them; an issue with none carries
// neither field on the wire.
func TestListCountsChildren(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	parent := func(title string) string {
		return mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: title, Type: "epic"}).ID
	}
	child := func(p string, closed bool) {
		c := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "child", Parent: p})
		if closed {
			mustCall[proto.WriteResult](t, s, alice, proto.OpClose, proto.CloseArgs{ID: c.ID})
		}
	}
	mixed, none := parent("mixed"), parent("none")
	child(mixed, false)
	child(mixed, true)
	child(mixed, true)
	tests := []struct {
		name        string
		id          string
		open, total int
		wire        string
	}{
		{"open and closed children", mixed, 1, 3, `"open_children":1,"total_children":3`},
		{"no children", none, 0, 0, ""},
	}
	list := mustCall[proto.ListResult](t, s, alice, proto.OpList, proto.ListArgs{})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			i := slices.IndexFunc(list.Issues, func(sm proto.Summary) bool { return sm.ID == tc.id })
			if i < 0 {
				t.Fatalf("%s is not listed", tc.id)
			}
			sm := list.Issues[i]
			if sm.OpenChildren != tc.open || sm.TotalChildren != tc.total {
				t.Errorf("%s has %d/%d children, want %d/%d", tc.id, sm.OpenChildren, sm.TotalChildren, tc.open, tc.total)
			}
			b, err := json.Marshal(sm)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wire == "" && strings.Contains(string(b), "children") {
				t.Errorf("%s on the wire = %s, want no children fields", tc.id, b)
			}
			if tc.wire != "" && !strings.Contains(string(b), tc.wire) {
				t.Errorf("%s on the wire = %s, want %s", tc.id, b, tc.wire)
			}
		})
	}
}

func TestRouteRoundTrip(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	p1 := 1
	a := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "parent", Priority: &p1, Labels: []string{"x"}})
	b := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "blocker", Body: strings.Repeat("é", 400)})
	if a.Rev != 1 || !strings.HasPrefix(a.ID, "ar-") {
		t.Fatalf("create: %+v", a)
	}
	mustCall[proto.Empty](t, s, alice, proto.OpDepAdd, proto.DepArgs{From: a.ID, To: b.ID})

	ready := mustCall[proto.ListResult](t, s, alice, proto.OpReady, proto.LimitArgs{})
	if len(ready.Issues) != 1 || ready.Issues[0].ID != b.ID {
		t.Fatalf("ready: %+v", ready)
	}
	blocked := mustCall[proto.BlockedResult](t, s, alice, proto.OpBlocked, proto.LimitArgs{})
	if len(blocked.Issues) != 1 || blocked.Issues[0].ID != a.ID || blocked.Issues[0].BlockedBy[0] != b.ID {
		t.Fatalf("blocked: %+v", blocked)
	}

	compact := mustCall[proto.ShowResult](t, s, alice, proto.OpShow, proto.ShowArgs{ID: b.ID})
	if !compact.Issue.Truncated || len(compact.Issue.Body) > compactText+len("…") || !strings.HasSuffix(compact.Issue.Body, "…") {
		t.Fatalf("compact show: truncated=%v len=%d", compact.Issue.Truncated, len(compact.Issue.Body))
	}
	full := mustCall[proto.ShowResult](t, s, alice, proto.OpShow, proto.ShowArgs{ID: a.ID, Full: true})
	if full.Issue.Priority != 1 || len(full.Deps) != 1 || full.Issue.Labels[0] != "x" {
		t.Fatalf("show: %+v", full)
	}

	title := "renamed"
	u := mustCall[proto.WriteResult](t, s, bob, proto.OpUpdate, proto.UpdateArgs{ID: a.ID, Rev: 1, Title: &title})
	if u.Rev != 2 {
		t.Fatalf("update: %+v", u)
	}
	mustCall[proto.Empty](t, s, alice, proto.OpLabelAdd, proto.LabelArgs{ID: a.ID, Label: "y"})
	mustCall[proto.Empty](t, s, alice, proto.OpLabelRm, proto.LabelArgs{ID: a.ID, Label: "x"})
	c := mustCall[proto.CommentResult](t, s, bob, proto.OpComment, proto.CommentArgs{ID: a.ID, Body: "hello"})
	cs := mustCall[proto.CommentsResult](t, s, alice, proto.OpComments, proto.PageArgs{ID: a.ID})
	if len(cs.Comments) != 1 || cs.Comments[0].ID != c.ID || cs.Comments[0].Author != "bob" || cs.Comments[0].Session != "s-b" {
		t.Fatalf("comments: %+v", cs)
	}
	cl := mustCall[proto.WriteResult](t, s, alice, proto.OpClose, proto.CloseArgs{ID: b.ID, Reason: "done"})
	if cl.Rev != 2 {
		t.Fatalf("close: %+v", cl)
	}
	mustCall[proto.WriteResult](t, s, alice, proto.OpReopen, proto.ReopenArgs{ID: b.ID})
	mustCall[proto.Empty](t, s, alice, proto.OpDepRm, proto.DepArgs{From: a.ID, To: b.ID})

	list := mustCall[proto.ListResult](t, s, alice, proto.OpList, proto.ListArgs{Labels: []string{"y"}})
	if len(list.Issues) != 1 || list.Issues[0].Title != "renamed" {
		t.Fatalf("list: %+v", list)
	}
	h := mustCall[proto.HistoryResult](t, s, alice, proto.OpHistory, proto.PageArgs{ID: a.ID})
	var ops []string
	for _, e := range h.Events {
		ops = append(ops, e.Op+"/"+e.Principal)
	}
	want := "issue.create/alice dep.add/alice issue.update/bob label.add/alice label.remove/alice comment.add/bob dep.remove/alice"
	if got := strings.Join(ops, " "); got != want {
		t.Fatalf("history:\n got %s\nwant %s", got, want)
	}
}

func TestRouteErrors(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	a := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "a"})
	b := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "b"})
	title := "moved on"
	mustCall[proto.WriteResult](t, s, bob, proto.OpUpdate, proto.UpdateArgs{ID: a.ID, Rev: 1, Title: &title})
	mustCall[proto.Empty](t, s, alice, proto.OpDepAdd, proto.DepArgs{From: a.ID, To: b.ID})
	mustCall[proto.WriteResult](t, s, alice, proto.OpClose, proto.CloseArgs{ID: b.ID})
	stale := "stale"
	open := "blocked"
	missing := "ar-zzzzzzzz"

	tests := []struct {
		name    string
		op      string
		args    any
		code    proto.Code
		msg     string
		fix     string
		rawArgs string
	}{
		{name: "conflict names who and which rev", op: proto.OpUpdate, args: proto.UpdateArgs{ID: a.ID, Rev: 1, Title: &stale},
			code: proto.CodeConflict, msg: a.ID + " changed since rev 1 (now rev 2 by bob)", fix: "re-read with `aries show " + a.ID + "`"},
		{name: "close with stale rev", op: proto.OpClose, args: proto.CloseArgs{ID: a.ID, Rev: 1},
			code: proto.CodeConflict, msg: "changed since rev 1 (now rev 2 by bob)"},
		{name: "not found", op: proto.OpShow, args: proto.ShowArgs{ID: "ar-zzzzzzzz"},
			code: proto.CodeNotFound, msg: "issue ar-zzzzzzzz not found", fix: "aries list"},
		{name: "comments of a missing issue", op: proto.OpComments, args: proto.PageArgs{ID: "ar-zzzzzzzz"}, code: proto.CodeNotFound},
		{name: "history of a missing issue", op: proto.OpHistory, args: proto.PageArgs{ID: "ar-zzzzzzzz"}, code: proto.CodeNotFound},
		{name: "exists", op: proto.OpCreate, args: proto.CreateArgs{ID: b.ID, Title: "dup"},
			code: proto.CodeExists, msg: "issue " + b.ID + " already exists", fix: "omit --id"},
		{name: "cycle", op: proto.OpDepAdd, args: proto.DepArgs{From: b.ID, To: a.ID},
			code: proto.CodeCycle, msg: a.ID + " already depends on " + b.ID + ", so this would make a cycle", fix: "dep remove"},
		{name: "invalid title", op: proto.OpCreate, args: proto.CreateArgs{Title: " "},
			code: proto.CodeInvalid, msg: "title must be 1-500 bytes", fix: "`aries create -h`"},
		{name: "control characters in a title", op: proto.OpCreate, args: proto.CreateArgs{Title: "ok\x1b]0;pwned\x07\x1b[2J"},
			code: proto.CodeInvalid, msg: "title must be one line of UTF-8 without control", fix: "`aries create -h`"},
		{name: "invalid dep type", op: proto.OpDepAdd, args: proto.DepArgs{From: a.ID, To: b.ID, Type: "likes"},
			code: proto.CodeInvalid, fix: "`aries dep add -h`"},
		{name: "status on a closed issue", op: proto.OpUpdate, args: proto.UpdateArgs{ID: b.ID, Rev: 2, Status: &open},
			code: proto.CodeInvalid, msg: "is closed", fix: "aries reopen " + b.ID},
		{name: "close twice", op: proto.OpClose, args: proto.CloseArgs{ID: b.ID}, code: proto.CodeInvalid, fix: "nothing to do"},
		{name: "unknown op", op: "explode", args: struct{}{}, code: proto.CodeInvalid, msg: `unknown operation "explode"`},
		{name: "unknown field", op: proto.OpShow, rawArgs: `{"id":"ar-aaaa","colour":1}`, code: proto.CodeInvalid, msg: "colour"},
		// Last, so an update that wrongly succeeds moves no rev the rows
		// above expect.
		{name: "create under a missing parent", op: proto.OpCreate, args: proto.CreateArgs{Title: "orphan", Parent: missing},
			code: proto.CodeNotFound, msg: "parent: issue ar-zzzzzzzz not found", fix: "find the id with `aries list`"},
		{name: "update to a missing parent", op: proto.OpUpdate, args: proto.UpdateArgs{ID: a.ID, Rev: 2, Parent: &missing},
			code: proto.CodeNotFound, msg: "parent: issue ar-zzzzzzzz not found", fix: "find the id with `aries list`"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(tc.rawArgs)
			if tc.rawArgs == "" {
				var err error
				if raw, err = json.Marshal(tc.args); err != nil {
					t.Fatal(err)
				}
			}
			_, perr := s.Route(t.Context(), alice, tc.op, raw)
			if perr == nil {
				t.Fatal("succeeded")
			}
			if perr.Code != tc.code || !strings.Contains(perr.Message, tc.msg) || !strings.Contains(perr.Fix, tc.fix) {
				t.Fatalf("got %+v\nwant code %s, message containing %q, fix containing %q", perr, tc.code, tc.msg, tc.fix)
			}
			if perr.Fix == "" {
				t.Fatal("no fix line")
			}
		})
	}
}

// handshake plays the bridge and the client over net.Pipe: it sends frames
// to a connection s handles, and returns the first frame s writes back.
func handshake(t *testing.T, s *Server, frames ...*proto.Frame) (*proto.Frame, error) {
	t.Helper()
	srv, cli := net.Pipe()
	var wg sync.WaitGroup
	defer func() { _ = cli.Close(); wg.Wait() }()
	wg.Go(func() {
		defer func() { _ = srv.Close() }()
		s.handle(t.Context(), srv)
	})
	enc, dec := proto.NewEncoder(cli), proto.NewDecoder(cli)
	wg.Go(func() {
		for _, f := range frames {
			if enc.Encode(f) != nil {
				return
			}
		}
	})
	_ = cli.SetReadDeadline(time.Now().Add(patience))
	return dec.Decode()
}

func TestHandshake(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	bridge := &proto.Frame{T: proto.FrameBridge, Principal: "alice"}
	hello := func(p int, proj, session string) *proto.Frame {
		return &proto.Frame{T: proto.FrameHello, Version: "v0.1.0", Proto: p, Project: proj, Session: session, Machine: "m"}
	}
	tests := []struct {
		name    string
		frames  []*proto.Frame
		code    proto.Code // "" means welcomed
		closed  bool       // no reply at all
		session string
	}{
		{name: "welcome with client session", frames: []*proto.Frame{bridge, hello(proto.Proto, project, "s-mine")}, session: "s-mine"},
		{name: "protocol 4 too old", frames: []*proto.Frame{bridge, hello(4, project, "s-4")}, code: proto.CodeVersion},
		{name: "protocol 3 too old", frames: []*proto.Frame{bridge, hello(3, project, "s-3")}, code: proto.CodeVersion},
		{name: "protocol 2 too old", frames: []*proto.Frame{bridge, hello(2, project, "s-old")}, code: proto.CodeVersion},
		{name: "welcome assigns a session", frames: []*proto.Frame{bridge, hello(proto.Proto, project, "")}, session: "s-"},
		{name: "protocol too new", frames: []*proto.Frame{bridge, hello(proto.ProtoMax+1, project, "")}, code: proto.CodeVersion},
		{name: "protocol 1 too old", frames: []*proto.Frame{bridge, hello(1, project, "")}, code: proto.CodeVersion},
		{name: "other project", frames: []*proto.Frame{bridge, hello(proto.Proto, "00000000-0000-4000-8000-000000000002", "")}, code: proto.CodeNotFound},
		{name: "request before hello", frames: []*proto.Frame{bridge, {T: proto.FrameReq, ID: 1, Op: "show"}}, code: proto.CodeInvalid},
		{name: "no bridge frame", frames: []*proto.Frame{hello(proto.Proto, project, "")}, closed: true},
		{name: "C1 control in the machine", frames: []*proto.Frame{bridge,
			{T: proto.FrameHello, Proto: proto.Proto, Project: project, Session: "s", Machine: "m\u009b2J"}}, code: proto.CodeInvalid},
		{name: "bidi control in the session", frames: []*proto.Frame{bridge, hello(proto.Proto, project, "s\u202e")}, code: proto.CodeInvalid},
		// Each forged bridge frame is followed by a valid hello, so the
		// connection closes because the principal is checked, not for want
		// of a hello (T-6).
		{name: "client forges principal", frames: []*proto.Frame{{T: proto.FrameBridge, Principal: "Robert'); DROP"}, hello(proto.Proto, project, "")}, closed: true},
		{name: "empty principal", frames: []*proto.Frame{{T: proto.FrameBridge}, hello(proto.Proto, project, "")}, closed: true},
		{name: "principal with a newline", frames: []*proto.Frame{{T: proto.FrameBridge, Principal: "alice\nbob"}, hello(proto.Proto, project, "")}, closed: true},
		{name: "valid principal in a hello frame", frames: []*proto.Frame{{T: proto.FrameHello, Principal: "alice"}, hello(proto.Proto, project, "")}, closed: true},
		{name: "reaper principal reserved", frames: []*proto.Frame{{T: proto.FrameBridge, Principal: "ariesd"}, hello(proto.Proto, project, "")}, closed: true},
		{name: "importer principal reserved", frames: []*proto.Frame{{T: proto.FrameBridge, Principal: "import"}, hello(proto.Proto, project, "")}, closed: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := handshake(t, s, tc.frames...)
			if tc.closed {
				if err == nil {
					t.Fatalf("got a reply: %+v", f)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if f.T != proto.FrameWelcome || f.Version != "v0.2.0" || f.Min != proto.ProtoMin || f.Max != proto.ProtoMax {
				t.Fatalf("welcome: %+v", f)
			}
			if tc.code == "" {
				if f.Err != nil || !strings.HasPrefix(f.Session, tc.session) || f.Principal != "alice" {
					t.Fatalf("welcome: %+v (err %v)", f, f.Err)
				}
				return
			}
			if f.Err == nil || f.Err.Code != tc.code || f.Err.Fix == "" {
				t.Fatalf("got %+v, want refusal %s with a fix", f.Err, tc.code)
			}
		})
	}
}

// TestServeRefusesPeer checks that a connection whose socket peer fails
// the peer check gets nothing: no welcome, and no agent row, even with a
// valid bridge frame and hello behind it.
func TestServeRefusesPeer(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	checked := 0
	s.cfg.PeerCheck = func(net.Conn) error {
		checked++
		return errors.New("peer uid 65534 is not the daemon's uid 1000")
	}
	f, err := handshake(t, s, &proto.Frame{T: proto.FrameBridge, Principal: "alice"},
		&proto.Frame{T: proto.FrameHello, Version: "v0.2.0", Proto: proto.Proto, Project: project, Session: "s-refused", Machine: "m"})
	if err == nil {
		t.Fatalf("refused peer got a reply: %+v", f)
	}
	if checked != 1 {
		t.Errorf("peer check ran %d times, want 1", checked)
	}
	who, perr := call[proto.WhoResult](t, s, bob, proto.OpWho, proto.WhoArgs{})
	if perr != nil {
		t.Fatal(perr)
	}
	for _, a := range who.Agents {
		if a.Session == "s-refused" {
			t.Errorf("refused peer registered an agent: %+v", a)
		}
	}
}

// acceptResult is one answer to a fakeListener's Accept.
type acceptResult struct {
	c   net.Conn
	err error
}

// fakeListener answers each Accept with the next result sent on next,
// and with net.ErrClosed once it is closed.
type fakeListener struct {
	next      chan acceptResult
	closed    chan struct{}
	closeOnce sync.Once
}

func newFakeListener() *fakeListener {
	return &fakeListener{next: make(chan acceptResult), closed: make(chan struct{})}
}

func (l *fakeListener) Accept() (net.Conn, error) {
	select {
	case r := <-l.next:
		return r.c, r.err
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *fakeListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *fakeListener) Addr() net.Addr { return &net.UnixAddr{Name: "fake.sock", Net: "unix"} }

// An Accept error that may pass is logged and retried. Any other ends
// Serve promptly, though the reaper runs and a client is connected: it
// closes the listener and the connections, stops the reaper, and returns
// the error.
func TestServeAcceptErrors(t *testing.T) {
	t.Parallel()
	emfile := &net.OpError{Op: "accept", Net: "unix", Err: os.NewSyscallError("accept", syscall.EMFILE)}
	broken := errors.New("listener broke")
	tests := []struct {
		name  string
		steps []error // each Accept's answer in turn; nil is a client that completes its handshake
		warns int     // retries logged
	}{
		{name: "a lasting error ends Serve", steps: []error{broken}},
		{name: "running out of descriptors is retried", steps: []error{emfile, emfile, broken}, warns: 2},
		{name: "a lasting error closes the connections", steps: []error{nil, broken}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t)
			var logs bytes.Buffer // read only once Serve has returned
			s.cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
			l := newFakeListener()
			ctx, cancel := context.WithCancel(t.Context())
			served := make(chan error, 1)
			var wg sync.WaitGroup
			wg.Go(func() { served <- s.Serve(ctx, l) })
			// A Serve that hangs is ended through ctx, so that it returns
			// before the test does.
			t.Cleanup(func() { cancel(); wg.Wait() })
			timeout := time.After(patience)
			for i, step := range tc.steps {
				r := acceptResult{err: step}
				var cli net.Conn
				if step == nil {
					r.c, cli = net.Pipe()
					_ = cli.SetDeadline(time.Now().Add(patience))
				}
				select {
				case l.next <- r:
				case <-timeout:
					t.Fatalf("Serve stopped accepting before step %d (%v)", i, step)
				}
				if cli == nil {
					continue
				}
				enc, dec := proto.NewEncoder(cli), proto.NewDecoder(cli)
				if err := enc.Encode(&proto.Frame{T: proto.FrameBridge, Principal: alice.Principal}); err != nil {
					t.Fatal(err)
				}
				if err := enc.Encode(&proto.Frame{T: proto.FrameHello, Proto: proto.Proto, Project: project, Session: alice.Session,
					Machine: alice.Machine}); err != nil {
					t.Fatal(err)
				}
				if w, err := dec.Decode(); err != nil || w.Err != nil {
					t.Fatalf("welcome = %+v, %v", w, err)
				}
			}
			select {
			case err := <-served:
				if !errors.Is(err, broken) {
					t.Errorf("Serve = %v, want %v", err, broken)
				}
			case <-timeout:
				t.Fatal("Serve did not return after a lasting Accept error")
			}
			select {
			case <-l.closed:
			default:
				t.Error("Serve returned with the listener open")
			}
			if got := strings.Count(logs.String(), "level=WARN"); got != tc.warns {
				t.Errorf("%d warnings, want %d:\n%s", got, tc.warns, logs.String())
			}
		})
	}
}

// lateListener models a connection accepted just as Serve stops. Its
// first Accept returns first. Its second waits until Serve has closed the
// listener and then first, the connection it holds, and returns late; any
// later Accept fails with net.ErrClosed. Only Serve calls Accept.
type lateListener struct {
	first, late net.Conn
	firstClosed <-chan struct{}
	closed      chan struct{}
	closeOnce   sync.Once
	accepts     int
}

func (l *lateListener) Accept() (net.Conn, error) {
	l.accepts++
	switch l.accepts {
	case 1:
		return l.first, nil
	case 2:
		<-l.closed
		<-l.firstClosed
		return l.late, nil
	}
	return nil, net.ErrClosed
}

func (l *lateListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *lateListener) Addr() net.Addr { return &net.UnixAddr{Name: "late.sock", Net: "unix"} }

// signalConn is a net.Conn that closes closed when it is first closed.
type signalConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *signalConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// welcome runs a's side of the handshake on c, and returns the refusal or
// the failure that kept a from being welcomed.
func welcome(c net.Conn, a store.Actor) error {
	enc, dec := proto.NewEncoder(c), proto.NewDecoder(c)
	if err := enc.Encode(&proto.Frame{T: proto.FrameBridge, Principal: a.Principal}); err != nil {
		return err
	}
	if err := enc.Encode(&proto.Frame{T: proto.FrameHello, Proto: proto.Proto, Project: project, Session: a.Session,
		Machine: a.Machine}); err != nil {
		return err
	}
	f, err := dec.Decode()
	if err != nil {
		return err
	}
	if f.Err != nil {
		return f.Err
	}
	return nil
}

// A connection accepted as Serve stops, after it closed the connections
// it held, is closed too: Serve returns at once, rather than wait for
// that client to leave or its connection to idle out.
func TestServeClosesConnectionAcceptedAsItStops(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	firstSrv, firstCli := net.Pipe()
	lateSrv, lateCli := net.Pipe()
	first := &signalConn{Conn: firstSrv, closed: make(chan struct{})}
	l := &lateListener{first: first, late: lateSrv, firstClosed: first.closed, closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Go(func() { served <- s.Serve(ctx, l) })
	// Closing the clients ends their handlers, so that a Serve waiting for
	// them returns before the test does.
	t.Cleanup(func() {
		cancel()
		_ = firstCli.Close()
		_ = lateCli.Close()
		wg.Wait()
	})
	for _, c := range []net.Conn{firstCli, lateCli} {
		_ = c.SetDeadline(time.Now().Add(patience))
	}
	if err := welcome(firstCli, alice); err != nil {
		t.Fatalf("first client's handshake: %v", err)
	}
	// The late client is welcomed only if Serve serves its connection.
	wg.Go(func() { _ = welcome(lateCli, bob) })
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve = %v, want nil", err)
		}
	case <-time.After(patience):
		t.Fatal("Serve did not return after ctx ended: it serves the connection accepted as it stopped")
	}
}

func TestBridgeFrameOnlyFirst(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	srv, cli := net.Pipe()
	var wg sync.WaitGroup
	defer func() { _ = cli.Close(); wg.Wait() }()
	wg.Go(func() { s.handle(t.Context(), srv); _ = srv.Close() })
	enc, dec := proto.NewEncoder(cli), proto.NewDecoder(cli)
	wg.Go(func() {
		_ = enc.Encode(&proto.Frame{T: proto.FrameBridge, Principal: "alice"})
		_ = enc.Encode(&proto.Frame{T: proto.FrameHello, Proto: proto.Proto, Project: project})
	})
	if f, err := dec.Decode(); err != nil || f.Err != nil {
		t.Fatalf("welcome: %v %+v", err, f)
	}
	wg.Go(func() { _ = enc.Encode(&proto.Frame{T: proto.FrameBridge, Principal: "root"}) })
	f, err := dec.Decode()
	if err != nil {
		t.Fatal(err)
	}
	if f.T != proto.FrameRes || f.Err == nil || f.Err.Code != proto.CodeInvalid {
		t.Fatalf("second bridge frame: %+v", f)
	}
	if _, err := dec.Decode(); err == nil {
		t.Fatal("connection stayed open")
	}
}

func TestListen(t *testing.T) {
	t.Parallel()
	// Not t.TempDir, whose path can be too long for a unix socket.
	base, err := os.MkdirTemp("", "sfl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })

	sock := filepath.Join(base, "run", "d.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Dir(sock))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v %v", fi.Mode(), err)
	}
	if _, err := Listen(sock); err == nil || !strings.Contains(err.Error(), "another ariesd") {
		t.Fatalf("second listener: %v", err)
	}
	if err := CheckPeer(mustDial(t, sock, l)); err != nil {
		t.Fatalf("own uid refused: %v", err)
	}
	_ = l.Close()

	// A stale socket file (no listener) is replaced.
	stale := filepath.Join(base, "run", "stale.sock")
	staleSocket(t, stale)
	l2, err := Listen(stale)
	if err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	_ = l2.Close()

	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o755); err != nil { //nolint:gosec // deliberately too open
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil { //nolint:gosec // deliberately too open
		t.Fatal(err)
	}
	if _, err := Listen(filepath.Join(open, "d.sock")); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("open directory: %v", err)
	}
}

// staleSocket leaves a socket file at path that nothing listens on.
//
// Closing a listener is not enough, with other tests starting processes
// beside this one: a child forked while the listener was open holds a
// copy of its descriptor until it execs, and the socket accepts
// connections for as long as any copy is open. So it waits until the
// kernel refuses them.
func staleSocket(t *testing.T, path string) {
	t.Helper()
	ul, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ul.SetUnlinkOnClose(false)
	_ = ul.Close()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		c, err := net.Dial("unix", path)
		if err != nil {
			return
		}
		_ = c.Close()
		if time.Now().After(deadline) {
			t.Fatalf("%s still accepts connections 10s after its listener was closed", path)
		}
	}
}

// A stale socket is replaced even while processes are being started: the
// ones forked in the meantime hold the closed listener open for a moment.
func TestListenStaleSocketBesideForks(t *testing.T) {
	t.Parallel()
	truePath, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("no true to start: %v", err)
	}
	base, err := os.MkdirTemp("", "sfl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = exec.Command(truePath).Run() //nolint:gosec // the system's true
				}
			}
		})
	}
	defer func() { close(stop); wg.Wait() }()
	for i := range 100 {
		stale := filepath.Join(base, fmt.Sprintf("s%d.sock", i))
		staleSocket(t, stale)
		l, err := Listen(stale)
		if err != nil {
			t.Fatalf("stale socket %d: %v", i, err)
		}
		_ = l.Close()
	}
}

func mustDial(t *testing.T, path string, l net.Listener) net.Conn {
	t.Helper()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			accepted <- nil
			return
		}
		accepted <- c
	}()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	sc := <-accepted
	if sc == nil {
		t.Fatal("accept failed")
	}
	t.Cleanup(func() { _ = sc.Close() })
	return sc
}

func TestBridgeUnavailable(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	err := Bridge(t.Context(), filepath.Join(t.TempDir(), "none.sock"), "alice", "", strings.NewReader(""), &out)
	if err == nil {
		t.Fatal("bridged to nothing")
	}
	f, derr := proto.NewDecoder(strings.NewReader(out.String())).Decode()
	if derr != nil || f.T != proto.FrameWelcome || f.Err == nil || f.Err.Code != proto.CodeUnavailable ||
		!strings.Contains(f.Err.Fix, "systemctl start ariesd") {
		t.Fatalf("refusal: %+v %v", f, derr)
	}
	out.Reset()
	if err := Bridge(t.Context(), "/nonexistent", "Bad Name", "", strings.NewReader(""), &out); err == nil {
		t.Fatal("bad principal accepted")
	}
	if !strings.Contains(out.String(), `"c":"auth"`) {
		t.Fatalf("refusal: %s", out.String())
	}
	// S-15: no key may authenticate as the server's own principals, the
	// upgrade's probe among them.
	for _, p := range append([]string{ProbePrincipal}, store.ReservedPrincipals...) {
		out.Reset()
		if err := Bridge(t.Context(), "/nonexistent", p, "", strings.NewReader(""), &out); err == nil {
			t.Fatalf("reserved principal %q accepted", p)
		}
		if !strings.Contains(out.String(), `"c":"auth"`) || !strings.Contains(out.String(), "reserved") {
			t.Fatalf("refusal of %q: %s", p, out.String())
		}
	}
}

func TestResolveSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("good.yaml", "dsn: postgres://aries:pw@127.0.0.1:5432/aries\nsocket: /run/x/s.sock\nproject: "+project+"\n", 0o600)
	loose := write("loose.yaml", "dsn: postgres://aries:pw@127.0.0.1:5432/aries\n", 0o644)
	nopw := write("nopw.yaml", "dsn: postgres://aries@127.0.0.1:5432/aries\n", 0o644)
	unknown := write("unknown.yaml", "dns: typo\n", 0o600)
	unit := write("unit.yaml", "systemd_unit: ariesd.service\n", 0o600)
	badUnit := write("badunit.yaml", "systemd_unit: --no-block\n", 0o600)
	releases := write("releases.yaml", "releases: https://releases.example.com/aries\n", 0o600)
	dumps := write("dumps.yaml", "upgrade_dumps: /srv/aries-dumps\n", 0o600)
	relDumps := write("reldumps.yaml", "upgrade_dumps: dumps\n", 0o600)
	logs := write("logs.yaml", "log_level: warn\nlog_format: json\n", 0o600)
	admins := write("admins.yaml", "admins: [alice, bob]\n", 0o600)
	reserved := write("reserved.yaml", "admins: [ariesd]\n", 0o600)
	account := write("account.yaml", "account: acme-2026\n", 0o600)
	badAccount := write("badaccount.yaml", "account: Acme Corp\n", 0o600)
	// Cases that set no file name this one, so that a DefaultConfigFile
	// on the host cannot change their outcome.
	empty := write("empty.yaml", "", 0o600)
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }

	tests := []struct {
		name  string
		flags Settings
		path  string
		env   map[string]string
		check func(Settings) bool
		err   string
	}{
		{name: "file", path: good, check: func(s Settings) bool {
			return s.Socket == "/run/x/s.sock" && s.Project == project && s.Prefix == "ar" && strings.Contains(s.DSN, "pw@")
		}},
		{name: "env beats file", path: good, env: map[string]string{EnvSocket: "/run/env.sock"},
			check: func(s Settings) bool { return s.Socket == "/run/env.sock" }},
		{name: "flag beats env", path: good, flags: Settings{Socket: "/run/flag.sock"}, env: map[string]string{EnvSocket: "/run/env.sock"},
			check: func(s Settings) bool { return s.Socket == "/run/flag.sock" }},
		{name: "config from env", env: map[string]string{EnvConfig: good}, check: func(s Settings) bool { return s.Project == project }},
		{name: "defaults from an empty file", path: empty, check: func(s Settings) bool { return s.Socket == DefaultSocket && s.Prefix == "ar" }},
		{name: "password in flag refused", flags: Settings{DSN: "postgres://u:secret@h:1/d"}, err: "process list"}, //nolint:gosec // an invented password, which must be refused
		{name: "password parameter in flag refused", flags: Settings{DSN: "postgres://u@h:1/d?password=secret"}, err: "process list"},
		{name: "a DSN of another form refused", flags: Settings{DSN: "u@tcp(h:1)/d"}, err: "not a postgres:// URL"},
		{name: "password in a loose file refused", path: loose, err: "chmod 600"},
		{name: "loose file without password", path: nopw, check: func(s Settings) bool { return s.DSN != "" }},
		{name: "unknown key refused", path: unknown, err: "dns"},
		{name: "systemd unit", path: unit, check: func(s Settings) bool { return s.SystemdUnit == "ariesd.service" }},
		{name: "option-like unit refused", path: badUnit, err: "is not a unit name"},
		{name: "releases from file", path: releases, check: func(s Settings) bool { return s.Releases == "https://releases.example.com/aries" }},
		{name: "no releases by default", path: empty, check: func(s Settings) bool { return s.Releases == "" }},
		{name: "upgrade dumps from file", path: dumps, check: func(s Settings) bool { return s.UpgradeDumps == "/srv/aries-dumps" }},
		{name: "relative upgrade dumps refused", path: relDumps, err: "upgrade_dumps \"dumps\" is not an absolute path"},
		{name: "log settings default", path: empty, check: func(s Settings) bool { return s.LogLevel == "info" && s.LogFormat == "text" }},
		{name: "log settings from file", path: logs, check: func(s Settings) bool { return s.LogLevel == "warn" && s.LogFormat == "json" }},
		{name: "log level env beats file", path: logs, env: map[string]string{EnvLogLevel: "debug"},
			check: func(s Settings) bool { return s.LogLevel == "debug" && s.LogFormat == "json" }},
		{name: "log format flag beats env", path: logs, flags: Settings{LogFormat: "text"}, env: map[string]string{EnvLogFormat: "json"},
			check: func(s Settings) bool { return s.LogFormat == "text" }},
		{name: "unknown log level refused", path: empty, flags: Settings{LogLevel: "loud"}, err: "log level"},
		{name: "unknown log format refused", path: empty, flags: Settings{LogFormat: "xml"}, err: "log format"},
		{name: "named file must exist", path: filepath.Join(dir, "missing.yaml"), err: "no such file"},
		{name: "no admins by default", path: empty, check: func(s Settings) bool { return len(s.Admins) == 0 }},
		{name: "admins from file", path: admins, check: func(s Settings) bool { return slices.Equal(s.Admins, []string{"alice", "bob"}) }},
		{name: "admins env beats file", path: admins, env: map[string]string{EnvAdmins: "dana, erin"},
			check: func(s Settings) bool { return slices.Equal(s.Admins, []string{"dana", "erin"}) }},
		{name: "reserved admin refused", path: reserved, err: `admin "ariesd"`},
		{name: "reserved admin in env refused", path: empty, env: map[string]string{EnvAdmins: "import"}, err: `admin "import"`},
		{name: "probe principal as admin refused", path: empty, env: map[string]string{EnvAdmins: ProbePrincipal}, err: `admin "ariesd-upgrade"`},
		{name: "invalid admin refused", path: empty, env: map[string]string{EnvAdmins: "Not Valid"}, err: "is not a principal name"},
		{name: "account defaults to internal", path: empty, check: func(s Settings) bool { return s.Account == "internal" }},
		{name: "account from file", path: account, check: func(s Settings) bool { return s.Account == "acme-2026" }},
		{name: "account not a code name refused", path: badAccount, err: `account "Acme Corp" is not a code name`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env = tc.env
			s, err := ResolveSettings(tc.flags, tc.path, getenv)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("got %v, want error containing %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !tc.check(s) {
				t.Fatalf("settings: %+v", s)
			}
		})
	}

	// Only a host without a DefaultConfigFile can show that ResolveSettings
	// goes on without one.
	t.Run("no default file", func(t *testing.T) {
		if _, err := os.Stat(DefaultConfigFile); !errors.Is(err, fs.ErrNotExist) {
			t.Skipf("needs a host without %s", DefaultConfigFile)
		}
		s, err := ResolveSettings(Settings{}, "", func(string) string { return "" })
		if err != nil || s.Socket != DefaultSocket || s.Prefix != "ar" {
			t.Errorf(`ResolveSettings(Settings{}, "", no environment) = socket %q, prefix %q, %v; want %q, "ar", nil`,
				s.Socket, s.Prefix, err, DefaultSocket)
		}
	})
}

// The bridge's socket comes from where ResolveSettings takes it, and the
// file is read as strictly, but no other setting is checked: the bridge
// uses none, and checking them compiled expressions each `ariesd stdio`
// then held.
func TestResolveSocket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("good.yaml", "dsn: postgres://aries:pw@127.0.0.1:5432/aries\nsocket: /run/x/s.sock\n", 0o600)
	empty := write("empty.yaml", "", 0o600)
	loose := write("loose.yaml", "dsn: postgres://aries:pw@127.0.0.1:5432/aries\nsocket: /run/x/s.sock\n", 0o644)
	unknown := write("unknown.yaml", "sokcet: /run/x/s.sock\n", 0o600)
	others := write("others.yaml", "socket: /run/x/s.sock\nsystemd_unit: --no-block\nadmins: [ariesd]\naccount: Acme Corp\nlog_level: loud\n", 0o600)

	tests := []struct {
		name, flag, path string
		env              map[string]string
		want, err        string
	}{
		{name: "file", path: good, want: "/run/x/s.sock"},
		{name: "env beats file", path: good, env: map[string]string{EnvSocket: "/run/env.sock"}, want: "/run/env.sock"},
		{name: "flag beats env", path: good, flag: "/run/flag.sock", env: map[string]string{EnvSocket: "/run/env.sock"}, want: "/run/flag.sock"},
		{name: "config from env", env: map[string]string{EnvConfig: good}, want: "/run/x/s.sock"},
		{name: "default from an empty file", path: empty, want: DefaultSocket},
		{name: "other settings are not checked", path: others, want: "/run/x/s.sock"},
		{name: "password in a loose file refused", path: loose, err: "chmod 600"},
		{name: "unknown key refused", path: unknown, err: "sokcet"},
		{name: "named file must exist", path: filepath.Join(dir, "missing.yaml"), err: "no such file"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ResolveSocket(tc.flag, tc.path, func(k string) string { return tc.env[k] })
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("ResolveSocket(%q, %s, %v) = %q, %v; want an error containing %q", tc.flag, tc.path, tc.env, got, err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("ResolveSocket(%q, %s, %v) = %q, %v; want %q, nil", tc.flag, tc.path, tc.env, got, err, tc.want)
			}
		})
	}
}

func TestRouteWork(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	a := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "first", Acceptance: "it works"})
	b := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "second"})

	st := mustCall[proto.StartResult](t, s, alice, proto.OpStart, proto.StartArgs{})
	if st.Issue.ID != a.ID || st.Issue.Status != "in_progress" || st.Issue.Assignee != "alice" ||
		st.Issue.Acceptance != "it works" || st.Handoff != nil {
		t.Fatalf("start: %+v", st)
	}
	h := mustCall[proto.WriteResult](t, s, alice, proto.OpHandoff, proto.HandoffArgs{ID: a.ID, Note: "half done", Release: true})
	if h.ID != a.ID || h.Rev != 3 {
		t.Fatalf("handoff: %+v", h)
	}
	st = mustCall[proto.StartResult](t, s, bob, proto.OpStart, proto.StartArgs{ID: a.ID})
	if st.Issue.Assignee != "bob" || st.Handoff == nil || st.Handoff.Body != "half done" ||
		st.Handoff.Kind != "handoff" || st.Handoff.Author != "alice" {
		t.Fatalf("start after handoff: %+v %+v", st.Issue, st.Handoff)
	}
	p0 := 0
	f := mustCall[proto.FinishResult](t, s, bob, proto.OpFinish, proto.FinishArgs{ID: a.ID, Reason: "done", Handoff: "all yours", Ticked: []int{1},
		Discovered: []proto.Discovered{{Title: "follow-up", Type: "bug", Priority: &p0}}})
	if f.ID != a.ID || len(f.Created) != 1 {
		t.Fatalf("finish: %+v", f)
	}
	show := mustCall[proto.ShowResult](t, s, bob, proto.OpShow, proto.ShowArgs{ID: f.Created[0]})
	if show.Issue.Type != "bug" || show.Issue.Priority != 0 || len(show.Deps) != 1 ||
		show.Deps[0].To != a.ID || show.Deps[0].Type != "discovered-from" {
		t.Fatalf("discovered: %+v", show)
	}
	cs := mustCall[proto.CommentsResult](t, s, bob, proto.OpComments, proto.PageArgs{ID: a.ID})
	if len(cs.Comments) != 2 || cs.Comments[1].Kind != "handoff" || cs.Comments[1].Body != "all yours" {
		t.Fatalf("comments: %+v", cs)
	}

	// Errors: alice holds b; bob is pointed at the next ready issue.
	mustCall[proto.StartResult](t, s, alice, proto.OpStart, proto.StartArgs{ID: b.ID})
	tests := []struct {
		name string
		a    store.Actor
		op   string
		args any
		code proto.Code
		msg  string
		fix  string
	}{
		{name: "start held names the next ready", a: bob, op: proto.OpStart, args: proto.StartArgs{ID: b.ID},
			code: proto.CodeConflict, msg: b.ID + " is in progress by alice; next ready: " + f.Created[0],
			fix: "take that one with `aries start " + f.Created[0] + "`"},
		{name: "finish held", a: bob, op: proto.OpFinish, args: proto.FinishArgs{ID: b.ID},
			code: proto.CodeForbidden, msg: b.ID + " is held by alice (session s-a) until ", fix: "ask alice to hand it off"},
		{name: "release held", a: bob, op: proto.OpHandoff, args: proto.HandoffArgs{ID: b.ID, Note: "x", Release: true},
			code: proto.CodeForbidden, msg: "only the holder or an admin may change it", fix: "`aries comment " + b.ID + "` works on any issue"},
		{name: "start closed", a: bob, op: proto.OpStart, args: proto.StartArgs{ID: a.ID},
			code: proto.CodeInvalid, msg: "is closed", fix: "aries reopen " + a.ID},
		{name: "finish closed", a: bob, op: proto.OpFinish, args: proto.FinishArgs{ID: a.ID}, code: proto.CodeInvalid, fix: "nothing to do"},
		{name: "start missing", a: bob, op: proto.OpStart, args: proto.StartArgs{ID: "ar-zzzzzzzz"},
			code: proto.CodeNotFound, msg: "issue ar-zzzzzzzz not found"},
		{name: "bad discovered", a: alice, op: proto.OpFinish, args: proto.FinishArgs{ID: b.ID, Discovered: []proto.Discovered{{Title: "x", Type: "story"}}},
			code: proto.CodeInvalid, msg: "story", fix: "`aries finish -h`"},
		{name: "empty note", a: alice, op: proto.OpHandoff, args: proto.HandoffArgs{ID: b.ID}, code: proto.CodeInvalid, msg: "comment must be"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, perr := call[proto.Empty](t, s, tc.a, tc.op, tc.args)
			if perr == nil {
				t.Fatal("succeeded")
			}
			if perr.Code != tc.code || !strings.Contains(perr.Message, tc.msg) || !strings.Contains(perr.Fix, tc.fix) || perr.Fix == "" {
				t.Fatalf("got %+v\nwant code %s, message containing %q, fix containing %q", perr, tc.code, tc.msg, tc.fix)
			}
		})
	}

	// Nothing left to start.
	mustCall[proto.StartResult](t, s, bob, proto.OpStart, proto.StartArgs{})
	_, perr := call[proto.Empty](t, s, bob, proto.OpStart, proto.StartArgs{})
	if perr == nil || perr.Code != proto.CodeNotFound || perr.Message != "nothing is ready to start" || !strings.Contains(perr.Fix, "aries blocked") {
		t.Fatalf("nothing ready: %+v", perr)
	}
	_, perr = call[proto.Empty](t, s, bob, proto.OpStart, proto.StartArgs{ID: b.ID})
	if perr == nil || !strings.Contains(perr.Message, "nothing else is ready") {
		t.Fatalf("held with nothing ready: %+v", perr)
	}
}

func TestRouteClaims(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	a := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "work"})

	st := mustCall[proto.StartResult](t, s, alice, proto.OpStart, proto.StartArgs{ID: a.ID, Lease: "2h"})
	if c := st.Claim; c == nil || c.Epoch != 1 || c.By != "alice" || c.Session != alice.Session ||
		time.Until(c.ExpiresAt) < 119*time.Minute {
		t.Fatalf("start claim: %+v", st.Claim)
	}
	show := mustCall[proto.ShowResult](t, s, bob, proto.OpShow, proto.ShowArgs{ID: a.ID})
	if show.Claim == nil || show.Claim.Epoch != 1 {
		t.Fatalf("show claim: %+v", show.Claim)
	}
	// Renewing every session's claims is for a person's terminal (S-12).
	_, perr := call[proto.Empty](t, s, alice, proto.OpRenew, proto.RenewArgs{Lease: "3d", All: true})
	if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Fix, "aries away") {
		t.Fatalf("renew all from an agent session: %+v", perr)
	}
	aliceCLI := store.Actor{Principal: "alice", Session: proto.CLISession, Machine: "laptop-a"}
	r := mustCall[proto.ClaimsResult](t, s, aliceCLI, proto.OpRenew, proto.RenewArgs{Lease: "3d", All: true})
	if len(r.Claims) != 1 || time.Until(r.Claims[0].ExpiresAt) < 71*time.Hour {
		t.Fatalf("renew: %+v", r)
	}
	if _, perr := call[proto.Empty](t, s, alice, proto.OpRenew, proto.RenewArgs{Lease: "25h"}); perr == nil ||
		!strings.Contains(perr.Fix, "1m to 24h") {
		t.Fatalf("renew own claims for 25h: %+v", perr)
	}

	// Another session of alice takes over only with take; the first
	// session's finish is then fenced off by its epoch.
	alice2 := store.Actor{Principal: "alice", Session: "s-a2", Machine: "desktop"}
	_, perr = call[proto.Empty](t, s, alice2, proto.OpStart, proto.StartArgs{ID: a.ID})
	if perr == nil || perr.Code != proto.CodeConflict || perr.Message != a.ID+" is held by your session s-a" ||
		!strings.Contains(perr.Fix, "`aries start "+a.ID+" --take`") {
		t.Fatalf("takeover without take: %+v", perr)
	}
	if st := mustCall[proto.StartResult](t, s, alice2, proto.OpStart, proto.StartArgs{ID: a.ID, Take: true}); st.Claim.Epoch != 2 {
		t.Fatalf("takeover: %+v", st.Claim)
	}
	_, perr = call[proto.Empty](t, s, alice, proto.OpFinish, proto.FinishArgs{ID: a.ID, Epoch: 1})
	if perr == nil || perr.Code != proto.CodeConflict ||
		perr.Message != "your claim on "+a.ID+" (epoch 1) was lost; it is now epoch 2, held by alice/s-a2" ||
		!strings.Contains(perr.Fix, "aries comment "+a.ID) {
		t.Fatalf("stale finish: %+v", perr)
	}
	for _, l := range []string{"5s", "25h", "8d", "soon"} {
		_, perr := call[proto.Empty](t, s, alice, proto.OpStart, proto.StartArgs{ID: a.ID, Lease: l})
		if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Fix, "1m to 24h") {
			t.Fatalf("lease %q: %+v", l, perr)
		}
	}
	mustCall[proto.FinishResult](t, s, alice2, proto.OpFinish, proto.FinishArgs{ID: a.ID, Epoch: 2})
	if show := mustCall[proto.ShowResult](t, s, bob, proto.OpShow, proto.ShowArgs{ID: a.ID}); show.Claim != nil {
		t.Fatalf("claim after finish: %+v", show.Claim)
	}
	s.Reap(t.Context()) // nothing expired: a no-op
}

// A welcomed connection registers its session, with the hello's
// harness, client version and protocol; a harness or version the store
// would refuse is dropped, not fatal. The upgrade's health probe is
// welcomed but is no agent, so it is not registered.
func TestHandshakeRegistersAgent(t *testing.T) {
	t.Parallel()
	s, dsn := newServerDSN(t, Limits{})
	bridge := func(p string) *proto.Frame { return &proto.Frame{T: proto.FrameBridge, Principal: p} }
	hello := func(session, harness, version string) *proto.Frame {
		return &proto.Frame{T: proto.FrameHello, Version: version, Proto: proto.Proto, Project: project, Session: session,
			Machine: "laptop-a", Harness: harness}
	}
	for _, fs := range [][]*proto.Frame{
		{bridge("alice"), hello("s-1", "claude-code", "v0.11.0")},
		{bridge("bob"), hello("s-2", "Not A Harness", "(devel)")},
		{bridge(ProbePrincipal), hello("upgrade-probe", "", "v0.4.0")},
	} {
		if f, err := handshake(t, s, fs...); err != nil || f.Err != nil {
			t.Fatalf("handshake: %v %+v", err, f)
		}
	}
	who := mustCall[proto.WhoResult](t, s, alice, proto.OpWho, proto.WhoArgs{})
	got := map[string]string{}
	for _, a := range who.Agents {
		got[a.Principal+"/"+a.Session+" on "+a.Machine] = a.Harness
	}
	want := map[string]string{"alice/s-1 on laptop-a": "claude-code", "bob/s-2 on laptop-a": ""}
	if !maps.Equal(got, want) {
		t.Fatalf("who after handshakes = %v, want %v", got, want)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clients := map[string]string{}
	rows, err := db.QueryContext(t.Context(), `SELECT principal, session, client_version, proto FROM agents`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p, sess, v string
		var n int
		if err := rows.Scan(&p, &sess, &v, &n); err != nil {
			t.Fatal(err)
		}
		clients[p+"/"+sess] = fmt.Sprintf("%s %d", v, n)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	wantClients := map[string]string{"alice/s-1": fmt.Sprintf("v0.11.0 %d", proto.Proto), "bob/s-2": fmt.Sprintf(" %d", proto.Proto)}
	if !maps.Equal(clients, wantClients) {
		t.Errorf("clients recorded = %q, want %q", clients, wantClients)
	}
}

func TestRouteWho(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	a := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "work"})
	mustCall[proto.StartResult](t, s, alice, proto.OpStart, proto.StartArgs{ID: a.ID})
	// renew keeps a session present, holding claims or not.
	mustCall[proto.ClaimsResult](t, s, alice, proto.OpRenew, proto.RenewArgs{})
	mustCall[proto.ClaimsResult](t, s, bob, proto.OpRenew, proto.RenewArgs{})

	who := mustCall[proto.WhoResult](t, s, bob, proto.OpWho, proto.WhoArgs{Since: "1h"})
	if len(who.Agents) != 2 || who.Now.IsZero() {
		t.Fatalf("who = %+v, want two agents and the server's now", who)
	}
	for _, ag := range who.Agents {
		var want []string
		if ag.Principal == "alice" {
			want = []string{a.ID}
		}
		if !slices.Equal(ag.Claims, want) || ag.LastSeen.IsZero() || ag.Started.IsZero() {
			t.Errorf("who agent %+v, want claims %v and times", ag, want)
		}
	}
	for _, since := range []string{"soon", "8d", "-1h"} {
		_, perr := call[proto.WhoResult](t, s, bob, proto.OpWho, proto.WhoArgs{Since: since})
		if perr == nil || perr.Code != proto.CodeInvalid || !strings.Contains(perr.Fix, "7d") {
			t.Errorf("who since %q = %+v, want invalid with a fix naming 7d", since, perr)
		}
	}
}

func TestNewLogger(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		level, format string
		want, notWant string
	}{
		{"text hides debug", "info", "text", "level=INFO msg=shown", "hidden"},
		{"debug shows debug", "debug", "text", "msg=hidden", ""},
		{"json", "info", "json", `"msg":"shown"`, "hidden"},
		{"warn hides info", "warn", "text", "", "shown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log, err := NewLogger(&buf, tc.level, tc.format)
			if err != nil {
				t.Fatal(err)
			}
			log.Debug("hidden")
			log.Info("shown")
			got := buf.String()
			if tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("NewLogger(%q, %q) wrote %q, want it to contain %q", tc.level, tc.format, got, tc.want)
			}
			if tc.notWant != "" && strings.Contains(got, tc.notWant) {
				t.Errorf("NewLogger(%q, %q) wrote %q, want no %q", tc.level, tc.format, got, tc.notWant)
			}
		})
	}
	if _, err := NewLogger(io.Discard, "loud", "text"); err == nil {
		t.Error("NewLogger accepted level loud")
	}
}

// NewLogger points the journal at the store's reserved principals, so
// the reaper's name stays in a later sentence.
func TestNewLoggerLeavesReservedNames(t *testing.T) {
	t.Parallel()
	for _, name := range store.ReservedPrincipals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			log, err := NewLogger(&buf, "info", "json")
			if err != nil {
				t.Fatal(err)
			}
			log.Info("reaped", "by", name)
			log.Info("wait until " + name + " restarts")
			var later struct {
				Msg string `json:"msg"`
			}
			found := false
			for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
				if err := json.Unmarshal([]byte(line), &later); err != nil {
					t.Fatalf("line %q: %v", line, err)
				}
				if later.Msg == "wait until "+name+" restarts" {
					found = true
				}
			}
			if !found {
				t.Fatalf("the reserved name was scrubbed from the later sentence:\n%s", buf.String())
			}
		})
	}
}
