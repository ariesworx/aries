package mcpserver

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ariesworx/aries/internal/proto"
)

// heartbeat is a session's heartbeat file as a test sets it.
type heartbeat struct {
	mu   sync.Mutex
	at   time.Time
	seen bool
}

func (h *heartbeat) last() (time.Time, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.at, h.seen
}

func (h *heartbeat) touch(t time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.at, h.seen = t, true
}

// idleServer is a session holding ar-a1b2 on a fake clock, whose server
// answers renew with idle as its mcp_idle. hb is nil for a harness with
// no heartbeat.
func idleServer(t *testing.T, idle string, hb *heartbeat) (*mcp.ClientSession, *Server, *fakeConn, *clock) {
	t.Helper()
	f := &fakeConn{who: "alice", reply: func(op string, _ any) (any, error) {
		held := []proto.Claim{{Issue: "ar-a1b2", Epoch: 1}}
		switch op {
		case proto.OpStart:
			return proto.StartResult{Issue: proto.Issue{ID: "ar-a1b2", Type: "task"}, Claim: &held[0]}, nil
		case proto.OpRenew:
			return proto.ClaimsResult{Claims: held, Idle: idle}, nil
		}
		return proto.WriteResult{ID: "ar-a1b2", Rev: 2}, nil
	}}
	d := &dialer{conns: []*fakeConn{f}}
	clk := &clock{t: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	opts := Options{Version: "v0.2.0", Dial: d.dial}
	if hb != nil {
		opts.Heartbeat = hb.last
	}
	s := New(opts)
	s.now = clk.now
	t.Cleanup(func() { _ = s.Close() })
	st, ct := mcp.NewInMemoryTransports()
	if _, err := s.MCP().Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	callTool(t, cs, "start", map[string]any{"id": "ar-a1b2"})
	return cs, s, f, clk
}

// renews counts the renew calls f has had.
func renews(f *fakeConn) int {
	n := 0
	for _, op := range f.ops() {
		if op == proto.OpRenew {
			n++
		}
	}
	return n
}

// renewAt moves the clock by d and renews, and says whether a renew went
// to the server.
func renewAt(t *testing.T, s *Server, f *fakeConn, clk *clock, d time.Duration) bool {
	t.Helper()
	before := renews(f)
	clk.add(d)
	s.Renew(t.Context())
	return renews(f) > before
}

// A session whose heartbeat has been seen renews while it was at work
// within the idle window, and stops once it was not; work again renews
// again.
func TestRenewStopsWhenIdle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		idle string // the server's mcp_idle; "" an older server
		want time.Duration
	}{
		{"default", "", proto.DefaultMCPIdle},
		{"server's", "1h", time.Hour},
		{"server's least", "15m", 15 * time.Minute},
		{"server's, not whole hours", "1h30m", 90 * time.Minute},
		{"server's most", "1d", 24 * time.Hour},
		{"below the bounds", "1m", proto.DefaultMCPIdle},
		{"above the bounds", "48h", proto.DefaultMCPIdle},
		{"unreadable", "soon", proto.DefaultMCPIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hb := &heartbeat{}
			_, s, f, clk := idleServer(t, tc.idle, hb)
			hb.touch(clk.now())
			// The first renewal learns the server's window.
			if !renewAt(t, s, f, clk, time.Minute) {
				t.Fatal("no renewal a minute after work")
			}
			if !renewAt(t, s, f, clk, tc.want-2*time.Minute) {
				t.Fatalf("no renewal a minute inside the idle window, %s", tc.want)
			}
			if renewAt(t, s, f, clk, time.Minute) {
				t.Fatalf("renewed at the end of the idle window, %s", tc.want)
			}
			if renewAt(t, s, f, clk, time.Hour) {
				t.Fatal("renewed an hour past the idle window")
			}
			hb.touch(clk.now())
			if !renewAt(t, s, f, clk, time.Minute) {
				t.Fatal("no renewal after the session worked again")
			}
		})
	}
}

// An aries tool call is work, whatever the heartbeat says.
func TestRenewToolCallIsWork(t *testing.T) {
	t.Parallel()
	hb := &heartbeat{}
	cs, s, f, clk := idleServer(t, "", hb)
	hb.touch(clk.now())
	clk.add(proto.DefaultMCPIdle - time.Minute)
	callTool(t, cs, "comment", map[string]any{"id": "ar-a1b2", "body": "still at it"})
	if !renewAt(t, s, f, clk, proto.DefaultMCPIdle-time.Minute) {
		t.Fatal("no renewal within the idle window of a tool call")
	}
	if renewAt(t, s, f, clk, time.Minute) {
		t.Fatal("renewed at the end of the idle window of the last tool call")
	}
}

// Until the session's heartbeat has been seen, it renews as before there
// was one: a harness without aries's hooks keeps its claims while its
// process lives.
func TestRenewWithoutHeartbeat(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		hb   *heartbeat
	}{
		{"no heartbeat option", nil},
		{"heartbeat never touched", &heartbeat{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, s, f, clk := idleServer(t, "15m", tc.hb)
			for range 3 {
				if !renewAt(t, s, f, clk, 10*time.Hour) {
					t.Fatal("a session with no heartbeat stopped renewing")
				}
			}
		})
	}
}

// A session idle past the window still delivers what its outbox holds:
// the renewal tick dials for it, and the new connection sends it, but no
// renew goes out (docs/design/idle-claims.md).
func TestIdleSessionSendsWhatWaits(t *testing.T) {
	t.Parallel()
	second := &fakeConn{reply: okReply}
	a := newAway(t, &fakeConn{reply: okReply}, second)
	clk := &clock{t: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	hb := &heartbeat{}
	hb.touch(clk.now())
	a.srv.now = clk.now
	a.srv.opts.Heartbeat = hb.last
	callTool(t, a.cs, "ready", nil)
	drop(a.net.conns[0])
	a.net.set(true)
	callTool(t, a.cs, "handoff", map[string]any{"id": "ar-1", "note": "half done"})
	if len(a.list(t).Pending) != 1 {
		t.Fatal("the handoff did not wait in the outbox while the server was away")
	}
	clk.add(2 * proto.DefaultMCPIdle)
	a.net.set(false)
	a.srv.Renew(t.Context())
	got := second.ops()
	if !slices.Equal(got, []string{proto.OpHandoff}) {
		t.Errorf("an idle session's renewal tick carried %v, want the handoff once and no renew", got)
	}
	a.srv.Renew(t.Context()) // nothing waits now: idle, it sends nothing more
	if got := second.ops(); !slices.Equal(got, []string{proto.OpHandoff}) {
		t.Errorf("after a second idle tick the connection carried %v, want the handoff once", got)
	}
	if n := len(a.list(t).Pending); n != 0 {
		t.Errorf("%d entries still wait after the tick", n)
	}
}
