package mcpserver

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ariesworx/aries/internal/proto"
)

// A tool call's session can change after the process started: the first
// call dials, and a later call whose session differs closes that
// connection and dials again. Metadata is handed to Align, and a thread
// id that is not a string is not a panic.
func TestAlignRedialsWhenTheSessionChanges(t *testing.T) {
	t.Parallel()
	first := &fakeConn{session: "s-test", reply: func(string, any) (any, error) {
		return proto.ListResult{}, nil
	}}
	second := &fakeConn{session: "bc-1", reply: func(string, any) (any, error) {
		return proto.ListResult{}, nil
	}}
	cs, d, s := connectServer(t, first, second)
	want := "s-test"
	var got mcp.Meta
	s.opts.Align = func(meta map[string]any) string {
		got = meta
		return want
	}
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "ready", Meta: mcp.Meta{"threadId": "th-1", "other": 1}}); err != nil {
		t.Fatal(err)
	}
	if d.n != 1 || first.closes != 0 {
		t.Fatalf("first call dialed %d and closed %d, want one dial and no close", d.n, first.closes)
	}
	if got["threadId"] != "th-1" {
		t.Fatalf("Align meta = %v, want threadId", got)
	}
	want = "bc-1"
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "ready"}); err != nil {
		t.Fatal(err)
	}
	if d.n != 2 || first.closes != 1 {
		t.Fatalf("second call dialed %d and closed the first %d times, want a redial", d.n, first.closes)
	}
}
