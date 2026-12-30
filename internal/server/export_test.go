package server

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/clienttest"
	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/ariesworx/aries/internal/eventbus/cesink"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
)

// caught is a Publisher that keeps what it is given.
type caught struct {
	mu  sync.Mutex
	evs []eventbus.Event
}

func (c *caught) Publish(_ context.Context, e eventbus.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evs = append(c.evs, e)
}

func (c *caught) Close(context.Context) error { return nil }

// take returns the events of kind published since the last take of any
// kind, and forgets them all.
func (c *caught) take(kind string) []eventbus.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []eventbus.Event
	for _, e := range c.evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	c.evs = nil
	return out
}

// quietTel is a Telemetry as `ariesd serve` makes one with no OTEL_*
// variable: it exports nothing and measures nothing (Enabled is false),
// and says who as mode has it. With key, the stand-ins' key is made in a
// file of the test's; without, there is none.
func quietTel(t *testing.T, mode string, key bool) *telemetry.Telemetry {
	t.Helper()
	cfg := telemetry.Config{Version: "v0.2.0", Ops: Ops(), Principals: mode, Journal: true,
		Getenv: func(string) string { return "" }, Logger: slog.New(slog.DiscardHandler)}
	if key {
		cfg.KeyFile = filepath.Join(t.TempDir(), "principals.key")
	}
	tel, err := telemetry.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	if tel.Enabled() {
		t.Fatal("the telemetry measures, want it off")
	}
	return tel
}

// newServerEvents is a server of one project, as `ariesd serve` builds
// it with a sink: its requests, and its store's usage and log events,
// published to pub, saying who as tel does.
func newServerEvents(t *testing.T, tel *telemetry.Telemetry, pub eventbus.Publisher) *Server {
	t.Helper()
	ex := NewExporter(pub, tel)
	st, err := store.Open(t.Context(), newDatabase(t), store.Options{Prefix: "ar", Admins: []string{dana.Principal},
		Observer: StoreObserver(StoreHooks{Telemetry: tel, Events: ex}, nil, project)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s, err := New(Config{Store: st, Project: project, Version: "v0.2.0", PeerCheck: func(net.Conn) error { return nil },
		Telemetry: tel, Events: ex, ReapInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// dialHarness connects a over a pipe, its hello naming harness.
func dialHarness(t *testing.T, s *Server, a store.Actor, harness string) *conn {
	t.Helper()
	srv, cli := net.Pipe()
	c := &conn{t: t, enc: proto.NewEncoder(cli), dec: proto.NewDecoder(cli), nc: cli}
	t.Cleanup(func() { _ = cli.Close(); c.wg.Wait() })
	c.wg.Go(func() { s.handle(t.Context(), srv) })
	c.wg.Go(func() {
		_ = c.enc.Encode(&proto.Frame{T: proto.FrameBridge, Principal: a.Principal})
		_ = c.enc.Encode(&proto.Frame{T: proto.FrameHello, Proto: proto.Proto, Project: project, Session: a.Session, Machine: a.Machine, Harness: harness})
	})
	if w := c.read(); w.T != proto.FrameWelcome || w.Err != nil {
		t.Fatalf("welcome: %+v", w)
	}
	return c
}

// askTraced sends op with the trace context traceparent and returns its
// answer's frame.
func askTraced(c *conn, op string, args any, traceparent string) *proto.Frame {
	c.t.Helper()
	c.nextID++
	f, err := proto.Request(c.nextID, op, args)
	if err != nil {
		c.t.Fatal(err)
	}
	f.Traceparent = traceparent
	c.wg.Go(func() { _ = c.enc.Encode(f) })
	for {
		r := c.read()
		if r.T == proto.FrameRes && r.ID == c.nextID {
			return r
		}
	}
}

// Every routed request emits request.completed once it is answered, with
// telemetry off: its op from the server's own list (else other), its
// result (ok or the refusal's code), its project, the connection's
// harness, people as stand-ins, the subject control for an admin op, and
// the caller's trace and span ids when it brought them.
func TestExportRequests(t *testing.T) {
	t.Parallel()
	tel := quietTel(t, telemetry.PrincipalsPseudonym, true)
	pub := &caught{}
	s := newServerEvents(t, tel, pub)
	c := dialHarness(t, s, alice, "claude-code")
	pub.take("")
	pa, _ := tel.StandIn(alice.Principal)
	sa, _ := tel.SessionHandle(alice.Session)

	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	steps := []struct {
		name    string
		do      func()
		op      string
		result  string
		subject string
		traced  bool
	}{
		{"a create", func() { mustAsk[proto.CreateResult](c, proto.OpCreate, proto.CreateArgs{Title: "a"}) },
			proto.OpCreate, "ok", project, false},
		{"a refused show", func() { _, _ = ask[proto.ShowResult](c, proto.OpShow, proto.ShowArgs{ID: "ar-none"}) },
			proto.OpShow, string(proto.CodeNotFound), project, false},
		{"an op the server does not know", func() { _, _ = ask[proto.WriteResult](c, "no.such.op", struct{}{}) },
			telemetry.Other, string(proto.CodeInvalid), project, false},
		{"an admin op", func() {
			_, _ = ask[proto.WriteResult](c, proto.OpProjectArchive, proto.ProjectArgs{Project: "x"})
		}, proto.OpProjectArchive, string(proto.CodeInvalid), eventbus.SubjectControl, false},
		{"a traced list", func() {
			if r := askTraced(c, proto.OpList, proto.ListArgs{}, tp); r.Err != nil {
				t.Fatalf("list: %v", r.Err)
			}
		}, proto.OpList, "ok", project, true},
	}
	for _, st := range steps {
		st.do()
		evs := pub.take(eventbus.KindRequestCompleted)
		if len(evs) != 1 {
			t.Fatalf("%s: %d request.completed events, want 1: %+v", st.name, len(evs), evs)
		}
		e, r := evs[0], evs[0].Request
		if r.Op != st.op || r.Result != st.result || r.Project != project || e.Subject != st.subject {
			t.Errorf("%s: op %q result %q project %q subject %q, want %q %q %q %q", st.name, r.Op, r.Result, r.Project, e.Subject,
				st.op, st.result, project, st.subject)
		}
		if r.Principal != pa || r.Session != sa.String() || r.Harness != "claude-code" {
			t.Errorf("%s: principal %q session %q harness %q, want %q %q claude-code", st.name, r.Principal, r.Session, r.Harness, pa, sa)
		}
		if r.DurationMS < 0 || e.OccurredAt.IsZero() {
			t.Errorf("%s: duration %dms at %v", st.name, r.DurationMS, e.OccurredAt)
		}
		wantTrace, wantSpan := "", ""
		if st.traced {
			wantTrace, wantSpan = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
		}
		if e.TraceID != wantTrace || e.SpanID != wantSpan || r.TraceID != wantTrace || r.SpanID != wantSpan {
			t.Errorf("%s: trace %q span %q (payload %q %q), want %q %q", st.name, e.TraceID, e.SpanID, r.TraceID, r.SpanID, wantTrace, wantSpan)
		}
	}
}

// A harness the server does not list is other; a hello naming none
// leaves it out.
func TestExportRequestHarness(t *testing.T) {
	t.Parallel()
	pub := &caught{}
	s := newServerEvents(t, nil, pub)
	for _, tc := range []struct{ hello, want string }{{"", ""}, {"Not A Harness", telemetry.Other}, {"codex", "codex"}} {
		c := dialHarness(t, s, alice, tc.hello)
		pub.take("")
		mustAsk[proto.ListResult](c, proto.OpList, proto.ListArgs{})
		evs := pub.take(eventbus.KindRequestCompleted)
		if len(evs) != 1 || evs[0].Request.Harness != tc.want {
			t.Errorf("hello harness %q: events %+v, want one of harness %q", tc.hello, evs, tc.want)
		}
	}
}

// Each write's events are exported once it commits, as log.event: seq,
// op, the kind of target and the issue's id, never its states; a usage
// write is exported as usage.recorded for each harness and model, its
// tokens summed, (other) for an unpriced model and the five-minute
// cache writes apart from the hour's; a refused write exports nothing.
func TestExportLogAndUsage(t *testing.T) {
	t.Parallel()
	pub := &caught{}
	s := newServerEvents(t, nil, pub)
	c := dialPipe(t, s, alice)
	pub.take("")

	is := mustAsk[proto.CreateResult](c, proto.OpCreate, proto.CreateArgs{Title: "a"})
	evs := pub.take(eventbus.KindLogEvent)
	if len(evs) != 1 {
		t.Fatalf("create: %d log events, want 1: %+v", len(evs), evs)
	}
	if l := evs[0].Log; l.Op != string(store.OpIssueCreate) || l.TargetKind != "issue" || l.Issue != string(is.ID) || l.Seq <= 0 ||
		evs[0].Subject != project || evs[0].OccurredAt.IsZero() {
		t.Errorf("create's log event = %+v at %v, want issue.create of issue %s", l, evs[0].OccurredAt, is.ID)
	}
	// The log's epoch, and the id that names the event for good, as the
	// op events gives them (event-export.md §4.1).
	epoch, err := s.single.store.(*store.Store).LogEpoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if l := evs[0].Log; l.Epoch != epoch || evs[0].EventID != fmt.Sprintf("%s:%s:%d", project, epoch, l.Seq) {
		t.Errorf("create's log event has epoch %q and id %q, want %q and PROJECT:EPOCH:SEQ", l.Epoch, evs[0].EventID, epoch)
	}

	if _, perr := ask[proto.WriteResult](c, proto.OpCreate, proto.CreateArgs{}); perr == nil {
		t.Fatal("a create with no title was taken")
	}
	if evs := pub.take(eventbus.KindLogEvent); len(evs) != 0 {
		t.Errorf("a refused create exported %+v", evs)
	}

	n := func(v int64) *int64 { return &v }
	now := time.Now().UTC()
	rec := func(id, harness string, in, out, cw, cw1h, cr int64) proto.UsageRecord {
		return proto.UsageRecord{Harness: harness, RequestID: id, Model: "made-up-model", At: now, Granularity: "request",
			Tokens: proto.Tokens{Input: n(in), Output: n(out), CacheWrite: n(cw), CacheWrite1h: n(cw1h), CacheRead: n(cr)}}
	}
	mustAsk[proto.UsageResult](c, proto.OpUsage, proto.UsageArgs{Records: []proto.UsageRecord{
		rec("r1", "claude-code", 1, 2, 10, 4, 100), rec("r2", "claude-code", 3, 4, 20, 0, 200), rec("r3", "someone-elses", 5, 6, 7, 7, 8),
		// Two harnesses no event names, with one model: one event, other.
		rec("r4", "another-one", 1, 1, 3, 1, 2),
	}})
	all := func() []eventbus.Event {
		pub.mu.Lock()
		defer pub.mu.Unlock()
		return slices.Clone(pub.evs)
	}()
	var usage []eventbus.UsageRecorded
	var logged []eventbus.LogEvent
	for _, e := range all {
		switch e.Kind {
		case eventbus.KindUsageRecorded:
			usage = append(usage, *e.Usage)
		case eventbus.KindLogEvent:
			logged = append(logged, *e.Log)
		}
	}
	pub.take("")
	slices.SortFunc(usage, func(a, b eventbus.UsageRecorded) int { return strings.Compare(a.Harness, b.Harness) })
	want := []eventbus.UsageRecorded{
		{Harness: "claude-code", Model: store.UsageOther, InputTokens: 4, OutputTokens: 6, CacheReadTokens: 300,
			CacheWriteTokens: 26, CacheWrite1hTokens: 4, Records: 2},
		{Harness: telemetry.Other, Model: store.UsageOther, InputTokens: 6, OutputTokens: 7, CacheReadTokens: 10,
			CacheWriteTokens: 2, CacheWrite1hTokens: 8, Records: 2},
	}
	if !slices.Equal(usage, want) {
		t.Errorf("usage.recorded = %+v, want %+v", usage, want)
	}
	if len(logged) != 1 || logged[0].Op != string(store.OpUsageAdd) || logged[0].TargetKind != "usage" || logged[0].Issue != "" {
		t.Errorf("usage's log events = %+v, want one usage.add of target usage", logged)
	}

	// The same batch again stores nothing, and exports no usage.
	mustAsk[proto.UsageResult](c, proto.OpUsage, proto.UsageArgs{Records: []proto.UsageRecord{rec("r1", "claude-code", 1, 2, 10, 4, 100)}})
	if evs := pub.take(eventbus.KindUsageRecorded); len(evs) != 0 {
		t.Errorf("a batch already stored exported %+v", evs)
	}
}

// People in events follow telemetry: principals:, as spans do: the
// stand-ins with pseudonym, the name with name, nothing with omit, and
// nothing with pseudonym and no key rather than a name; with no
// Telemetry at all, nothing.
func TestExportPrincipals(t *testing.T) {
	t.Parallel()
	keyed := quietTel(t, telemetry.PrincipalsPseudonym, true)
	pa, _ := keyed.StandIn(alice.Principal)
	sa, _ := keyed.SessionHandle(alice.Session)
	for _, tc := range []struct {
		name               string
		tel                *telemetry.Telemetry
		principal, session string
	}{
		{"pseudonym", keyed, pa, sa.String()},
		{"pseudonym with no key", quietTel(t, telemetry.PrincipalsPseudonym, false), "", ""},
		{"name", quietTel(t, telemetry.PrincipalsName, true), alice.Principal, alice.Session},
		{"omit", quietTel(t, telemetry.PrincipalsOmit, true), "", ""},
		{"no telemetry", nil, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pub := &caught{}
			s := newServerEvents(t, tc.tel, pub)
			c := dialPipe(t, s, alice)
			pub.take("")
			mustAsk[proto.CreateResult](c, proto.OpCreate, proto.CreateArgs{Title: "a"})
			pub.mu.Lock()
			evs := slices.Clone(pub.evs)
			pub.mu.Unlock()
			if len(evs) != 2 {
				t.Fatalf("%d events, want a log event and a request's: %+v", len(evs), evs)
			}
			for _, e := range evs {
				var p, ss string
				switch e.Kind {
				case eventbus.KindLogEvent:
					p, ss = e.Log.Principal, e.Log.Session
				case eventbus.KindRequestCompleted:
					p, ss = e.Request.Principal, e.Request.Session
				}
				if p != tc.principal || ss != tc.session {
					t.Errorf("%s says principal %q session %q, want %q %q", e.Kind, p, ss, tc.principal, tc.session)
				}
			}
			// No name anywhere, unless the setting asks for names.
			if tc.principal != alice.Principal {
				b, err := json.Marshal(evs)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(b), `"`+alice.Principal+`"`) || strings.Contains(string(b), `"`+alice.Session+`"`) {
					t.Errorf("an event names alice or her session: %s", b)
				}
			}
		})
	}
}

// takesOnly is a Publisher whose sink takes only kind, as cesink's
// events.kinds can have it.
type takesOnly struct {
	caught
	kind string
}

func (p *takesOnly) Takes(kind string) bool { return kind == p.kind }

// An event of a kind the sink does not take is never built: with
// events.kinds naming requests alone, a write publishes no log event and
// a usage write no usage, and the requests are published as ever.
func TestExportKinds(t *testing.T) {
	t.Parallel()
	pub := &takesOnly{kind: eventbus.KindRequestCompleted}
	s := newServerEvents(t, nil, pub)
	c := dialPipe(t, s, alice)
	mustAsk[proto.CreateResult](c, proto.OpCreate, proto.CreateArgs{Title: "a"})
	n := int64(1)
	mustAsk[proto.UsageResult](c, proto.OpUsage, proto.UsageArgs{Records: []proto.UsageRecord{{Harness: "claude-code", RequestID: "r1",
		Model: "m", At: time.Now().UTC(), Granularity: "request", Tokens: proto.Tokens{Input: &n}}}})
	pub.mu.Lock()
	defer pub.mu.Unlock()
	var kinds []string
	for _, e := range pub.evs {
		kinds = append(kinds, e.Kind)
	}
	if want := []string{eventbus.KindRequestCompleted, eventbus.KindRequestCompleted}; !slices.Equal(kinds, want) {
		t.Errorf("published %v, want only the two requests", kinds)
	}
}

// countDrops is a cesink.Metrics that counts what was dropped.
type countDrops struct{ n atomic.Int64 }

func (m *countDrops) Sent(string, int)             {}
func (m *countDrops) Dropped(_, _ string, n int)   { m.n.Add(int64(n)) }
func (m *countDrops) Posted(string, time.Duration) {}

// Publishing never makes a request wait: against a target that takes the
// connection and never answers, with a queue of one, every request is
// answered as fast as with no sink, and the sink drops and counts what
// it cannot hold.
func TestExportNeverWaitsForAStuckSink(t *testing.T) {
	t.Parallel()
	drops := &countDrops{}
	p, err := cesink.Open(cesink.Config{URL: "http://" + clienttest.SilentPort(t) + "/", Buffer: 1, BatchEvents: 1,
		BatchBytes: cesink.MinBatchBytes, Rate: cesink.MaxRate, FlushInterval: time.Millisecond, Timeout: cesink.MaxTimeout,
		DrainTimeout: 10 * time.Millisecond, Metrics: drops})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = p.Close(ctx)
	})
	s := newServerEvents(t, nil, p)
	c := dialPipe(t, s, alice)
	mustAsk[proto.CreateResult](c, proto.OpCreate, proto.CreateArgs{Title: "a"})
	const requests = 50
	start := time.Now()
	for range requests {
		mustAsk[proto.ListResult](c, proto.OpList, proto.ListArgs{})
	}
	// Each POST would wait cesink.MaxTimeout; requests that waited on
	// one would take minutes, not seconds.
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("%d requests took %s with a stuck sink", requests, took)
	}
	if drops.n.Load() == 0 {
		t.Error("the stuck sink dropped nothing, want what its queue of one could not hold dropped")
	}
}

// The status report shows the sink: its URL's host alone, what waits,
// and what it sent and dropped; a server without one shows none.
func TestStatusShowsTheSink(t *testing.T) {
	t.Parallel()
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(tg.Close)
	p, err := cesink.Open(cesink.Config{URL: tg.URL + "/events?sig=secret", FlushInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	s := newServerEvents(t, nil, p)
	mustAsk[proto.CreateResult](dialPipe(t, s, dana), proto.OpCreate, proto.CreateArgs{Title: "a"})
	var ev *proto.EventsStatus
	deadline := time.Now().Add(10 * time.Second)
	for {
		// The report `ariesd status` and `aries admin status` share.
		ev = s.serverStatus().Events
		if ev == nil || ev.Sent >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if want := strings.TrimPrefix(tg.URL, "http://"); ev == nil || ev.Host != want || ev.Sent < 2 || ev.Dropped != 0 {
		t.Errorf("status's events = %+v, want host %s and the create's events sent", ev, want)
	}

	if ev := newServerEvents(t, nil, nil).serverStatus().Events; ev != nil {
		t.Errorf("a server without a sink reports one: %+v", ev)
	}
}

// Without a sink there is no exporter, so a request builds no event.
func TestNewExporterWithoutASink(t *testing.T) {
	t.Parallel()
	for _, p := range []eventbus.Publisher{nil, eventbus.NopPublisher{}, (*eventbus.NopPublisher)(nil)} {
		if x := NewExporter(p, nil); x != nil {
			t.Errorf("NewExporter(%T) = %v, want nil", p, x)
		}
	}
	if x := NewExporter(&caught{}, nil); x == nil {
		t.Error("NewExporter of a sink = nil")
	}
}

// The harnesses an event may name are the agents of `aries setup`.
func TestHarnessesAreSetupAgents(t *testing.T) {
	t.Parallel()
	if got, want := slices.Sorted(slices.Values(Harnesses)), slices.Sorted(maps.Keys(agentsetup.Agents)); !slices.Equal(got, want) {
		t.Errorf("Harnesses = %v, want aries setup's agents %v", got, want)
	}
}

// A log event's target kind comes from its op where the op settles it,
// else from a target that is an issue's id, else other: never from a
// lock's name or a memory's key.
func TestTargetKind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		op     store.Op
		target string
		want   string
	}{
		{store.OpIssueCreate, "ar-abcd1234", "issue"},
		{store.OpCommentAdd, "ar-abcd1234", "issue"},
		{store.OpClaimTake, "ar-abcd1234", "issue"},
		{store.OpGatePass, "ar-abcd1234", "gate"},
		{store.OpBriefBind, "ar-abcd1234", "brief"},
		{store.OpLockAcquire, store.LockTarget("ar-abcd1234"), "lock"},
		{store.OpMemoryCreate, store.MemoryTarget("x"), "memory"},
		{store.OpMemoryGrant, "audience:p", "audience"},
		{store.OpMessageSend, "issue:ar-abcd1234", "inbox"},
		{store.OpUsageAdd, store.UsageTarget, "usage"},
		{store.OpHoursLog, "x", "hours"},
		{store.OpPriceSet, store.PriceTarget, "price"},
		{store.OpPlanSet, store.PlanTarget, "plan"},
		{store.OpWorkflowSet, "workflow", "workflow"},
		{store.OpCoordinatorGrant, "p/alice", "coordinator"},
		{store.OpConflictPark, "ar-abcd1234", "conflict"},
		{store.OpClockStep, store.ClockTarget, "clock"},
		{store.OpAdminOverride, "ar-abcd1234", "issue"},
		// An issue's op whose target is not an issue's id names none.
		{store.OpAdminOverride, "alice", telemetry.Other},
		// An op the list does not know is other, whatever its target.
		{"made.up", "ar-abcd1234", telemetry.Other},
		{store.OpMemberSet, "p/alice", telemetry.Other},
	} {
		if got := targetKind(tc.op, tc.target); got != tc.want {
			t.Errorf("targetKind(%s, %q) = %q, want %q", tc.op, tc.target, got, tc.want)
		}
	}
}

// Every op of internal/store's events.go is classified, in opTargets or
// otherOps and not both, by a parse of the file: an op added there fails
// this until it is, and is exported as other meanwhile.
func TestTargetKindsCoverEveryOp(t *testing.T) {
	t.Parallel()
	path := filepath.Join("..", "store", "events.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ops []store.Op
	for _, d := range file.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, sp := range gd.Specs {
			vs := sp.(*ast.ValueSpec)
			if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "Op" {
				continue
			}
			for _, v := range vs.Values {
				lit, ok := v.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("an Op constant of %s is no string literal; change this test to read it", path)
				}
				op, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				ops = append(ops, store.Op(op))
			}
		}
	}
	if len(ops) < 60 {
		t.Fatalf("found %d ops in %s, fewer than the store has; the parse is wrong", len(ops), path)
	}
	for _, op := range ops {
		_, listed := opTargets[op]
		other := slices.Contains(otherOps, op)
		switch {
		case !listed && !other:
			t.Errorf("store op %s is in neither opTargets nor otherOps (internal/server/export.go): give it its target's kind", op)
		case listed && other:
			t.Errorf("store op %s is in both opTargets and otherOps", op)
		}
	}
	for op := range opTargets {
		if !slices.Contains(ops, op) {
			t.Errorf("opTargets names %s, which is no op of %s", op, path)
		}
	}
}
