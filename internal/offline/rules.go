package offline

import (
	"context"
	"time"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/proto"
)

// The rules the CLI and the MCP server share about what is done without
// the server (domain-review.md L10, R7). Each side words what it says
// itself: a person's fix names commands, an agent's names tools.

// CurrentRev returns rev, or when it is 0 the issue's current rev, read
// through call (a show of id). An update is queued only with the rev it
// was based on, which only the server knows (design §18.3): when the
// read does not reach the server, needsRev is true, and the caller says
// that the update was not queued and to give the rev.
func CurrentRev(ctx context.Context, call func(ctx context.Context, op string, args, result any) error, id string, rev int64) (_ int64, needsRev bool, _ error) {
	if rev != 0 {
		return rev, false, nil
	}
	var cur proto.ShowResult
	if err := call(ctx, proto.OpShow, proto.ShowArgs{ID: id}, &cur); err != nil {
		return 0, client.Unreachable(err), err
	}
	return cur.Issue.Rev, false, nil
}

// NotFromCopy says why name, a read [RefusedOffline] names, is not
// answered from this machine's copy, and when the server was last
// reached, at last ([LastReachedLine]). A refusal adds it to the
// server's message.
func NotFromCopy(name string, last time.Time) string {
	return name + " is not answered from this machine's copy, since it says what others are doing now (" + LastReachedLine(last) + ")"
}
