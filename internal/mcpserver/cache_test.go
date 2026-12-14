package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/proto"
)

// heldWork is a server with one issue alice holds, ar-1, and another she
// looked at, ar-2, whose title the test changes.
type heldWork struct{ title2 string }

func (h *heldWork) reply(op string, args any) (any, error) {
	working := proto.Summary{ID: "ar-1", Title: "Held work", Status: "in_progress", Priority: 1}
	switch op {
	case proto.OpStart:
		return proto.StartResult{Issue: proto.Issue{ID: "ar-1", Title: "Held work", Status: "in_progress", Body: "the plan"},
			Claim: &proto.Claim{Issue: "ar-1", By: "alice", Epoch: 1},
			Items: []proto.AcceptanceItem{{N: 1, Text: "tests pass"}}}, nil
	case proto.OpShow:
		if a := args.(proto.ShowArgs); a.ID == "ar-2" {
			return proto.ShowResult{Issue: proto.Issue{ID: "ar-2", Title: h.title2, Status: "open"}}, nil
		}
		return proto.ShowResult{}, proto.Errf(proto.CodeNotFound, "find the id with `aries list`", "issue not found")
	case proto.OpList:
		return proto.ListResult{Issues: []proto.Summary{working}}, nil
	case proto.OpReady:
		return proto.ListResult{Issues: []proto.Summary{{ID: "ar-3", Title: "Up next", Status: "open"}}}, nil
	case proto.OpInbox:
		return proto.InboxResult{Unread: 1, Items: []proto.InboxItem{{ID: 7, Kind: "handoff", Issue: "ar-1", From: "bob", Body: "over to you"}}}, nil
	case proto.OpRecall:
		return proto.RecallResult{Memories: []proto.Memory{{Key: "style", Body: "tabs", Scope: "project", Pinned: true}}}, nil
	case proto.OpDigest:
		return proto.DigestResult{Totals: proto.DigestTotals{Closed: 3}}, nil
	}
	return proto.Empty{}, nil
}

// lastLine is the last text of a result: the cached line, when it has
// one.
func lastLine(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	tc, ok := res.Content[len(res.Content)-1].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want text", res.Content[len(res.Content)-1])
	}
	return tc.Text
}

// TestCachedToolCalls is slice F3's gate for an agent (design §18.10):
// with the server down, prime and show of the work it holds answer from
// this machine's copy and say so in one terse line; inbox and digest do
// too; ready, blocked, list and who are refused, saying when the server
// was last reached; and a server that answers is always asked.
func TestCachedToolCalls(t *testing.T) {
	t.Parallel()
	h := &heldWork{title2: "Looked at"}
	conn := &fakeConn{}
	conn.reply = h.reply
	a := newAway(t, conn)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"prime", nil}, {"start", nil}, {"show", map[string]any{"id": "ar-2"}}, {"inbox", nil}, {"digest", nil},
	} {
		if res := callTool(t, a.cs, c.tool, c.args); res.IsError {
			t.Fatalf("%s with the server up: %s", c.tool, text(t, res))
		}
	}
	// A server that answers is asked, whatever is kept.
	h.title2 = "Renamed"
	if got := decodeText[Issue](t, callTool(t, a.cs, "show", map[string]any{"id": "ar-2"})); got.Title != "Renamed" {
		t.Errorf("show with the server up = %+v, want the server's answer", got)
	}

	drop(conn)
	a.net.set(true)
	isCached := func(tool string, res *mcp.CallToolResult) {
		t.Helper()
		line := lastLine(t, res)
		if res.IsError || !strings.HasPrefix(line, "cached: aries cannot reach its server, so this is this machine's copy from ") ||
			!strings.HasSuffix(line, "and may be out of date") {
			t.Errorf("%s with the server down = %q (error %v); want the cached answer, and the line that says so", tool, line, res.IsError)
		}
		if n := Tokens([]byte(line)); n > 50 {
			t.Errorf("%s: the cached line is %d tokens, want it terse", tool, n)
		}
	}

	res := callTool(t, a.cs, "prime", nil)
	p := decodeText[Prime](t, res)
	if res.IsError || len(p.Notices) == 0 || !strings.HasPrefix(p.Notices[0], "cached: ") || p.You != "alice" ||
		len(p.Working) != 1 || p.Working[0].ID != "ar-1" || len(p.Ready) != 0 || len(p.Memories) != 1 || p.Unread != 1 {
		t.Errorf("prime with the server down = %+v (error %v); want alice's work, memories and inbox from the cache, no ready issues, and a notice that says so", p, res.IsError)
	}
	if len(res.Content) != 1 {
		t.Errorf("prime with the server down has %d texts; want the notice inside it, and no line after", len(res.Content))
	}

	res = callTool(t, a.cs, "show", map[string]any{"id": "ar-1"})
	isCached("show of the held issue", res)
	if got := decodeText[Issue](t, res); got.Title != "Held work" || got.Body != "the plan" || len(got.Items) != 1 {
		t.Errorf("show of the held issue = %+v; want what start returned", got)
	}
	res = callTool(t, a.cs, "show", map[string]any{"id": "ar-2"})
	isCached("show of an issue looked at", res)
	if got := decodeText[Issue](t, res); got.Title != "Renamed" {
		t.Errorf("show of an issue looked at = %+v; want the newest answer kept", got)
	}
	res = callTool(t, a.cs, "inbox", nil)
	isCached("inbox", res)
	res = callTool(t, a.cs, "digest", nil)
	isCached("digest", res)

	if res := callTool(t, a.cs, "show", map[string]any{"id": "ar-9"}); !res.IsError || !strings.HasPrefix(text(t, res), "unavailable: ") {
		t.Errorf("show of an issue never looked at = %q (error %v); want the server's absence, as before", text(t, res), res.IsError)
	}
	for _, tool := range []string{"ready", "blocked", "list", "who"} {
		res := callTool(t, a.cs, tool, nil)
		got := text(t, res)
		if !res.IsError || !strings.Contains(got, "is not answered from this machine's copy") ||
			!strings.Contains(got, "server last reached ") || !strings.Contains(got, "carry on with the work you hold") {
			t.Errorf("%s with the server down = %q (error %v); want it refused, saying when the server was last reached, with a fix", tool, got, res.IsError)
		}
	}
}

// decodeText decodes a result's first text, its JSON.
func decodeText[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(text(t, res)), &v); err != nil {
		t.Fatalf("decode %q: %v", text(t, res), err)
	}
	return v
}

// emptyCache is a principal's cache on this machine that holds nothing.
func emptyCache(t *testing.T) *offline.Cache {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory: 0700 is owner-only
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	return offline.Open(dir, "SHA256:hostkey", "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f",
		offline.Options{Now: func() time.Time { return now }}).Cache("alice")
}

// A stand-in for the server whose copy lacks the answer fails with a
// typed error and a fix, even one given no error of its own: prime, and
// the tools that read through it (show, inbox, digest), never return a
// nil result with no error (ar-niq77avd).
func TestFromCacheMissIsAnError(t *testing.T) {
	t.Parallel()
	isRefusal := func(what string, err error) {
		t.Helper()
		pe, ok := errors.AsType[*proto.Error](err)
		if !ok || pe.Code != proto.CodeUnavailable || pe.Fix == "" {
			t.Errorf("%s with nothing kept = %v; want an unavailable error with a fix", what, err)
		}
	}
	s := New(Options{Version: "v0.2.0", RenewEvery: -1})
	t.Cleanup(func() { _ = s.Close() })
	fc := &fromCache{cache: emptyCache(t), principal: "alice", session: "s-1"}
	p, err := s.prime(t.Context(), fc)
	if p != nil {
		t.Errorf("prime with nothing kept = %+v; want no result", p)
	}
	isRefusal("prime", err)

	for _, c := range []struct {
		op           string
		args, result any
	}{
		{proto.OpShow, proto.ShowArgs{ID: "ar-1"}, &proto.ShowResult{}},
		{proto.OpInbox, proto.InboxArgs{}, &proto.InboxResult{}},
		{proto.OpDigest, proto.DigestArgs{}, &proto.DigestResult{}},
	} {
		isRefusal(c.op, fc.Call(t.Context(), c.op, c.args, c.result))
	}

	// Given the error that said the server was not reached, it fails
	// with that one.
	away := errors.New("server not reached")
	fc.err = away
	if _, err := s.prime(t.Context(), fc); !errors.Is(err, away) {
		t.Errorf("prime with nothing kept = %v; want the error it was given", err)
	}
}

// A tool whose handler returns a nil pointer and no error is answered
// with an error, never a panic in mark.
func TestNilResultIsAnError(t *testing.T) {
	t.Parallel()
	cs, _, s := connectServer(t, &fakeConn{})
	add(s, tool{name: "nilprime", desc: "test", ann: readOnly},
		func(context.Context, Conn, struct{}) (*Prime, error) { return nil, nil })
	res := callTool(t, cs, "nilprime", nil)
	if !res.IsError || !strings.Contains(text(t, res), "no result") {
		t.Errorf("nilprime = %q (error %v); want an error saying it had no result", text(t, res), res.IsError)
	}
}
