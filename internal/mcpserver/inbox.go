package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ariesworx/aries/internal/proto"
)

// The inbox in an agent session. aries mcp watches on every connection it
// opens, so the server pushes the session's new inbox items as they
// happen. It keeps count, and the next tool result carries one extra
// line, "inbox: N new (call inbox)": the agent hears of a lost claim or a
// handoff without spending a turn to poll for it.

// pushed counts what the server pushed since the agent was last told.
type pushed struct {
	mu     sync.Mutex // guards n and resync
	n      int
	resync bool
}

// Push takes one event the server pushed. It runs on the connection's
// reader goroutine, so it only counts: it must not block or call the
// connection.
func (s *Server) Push(p proto.Push) {
	s.pushed.mu.Lock()
	defer s.pushed.mu.Unlock()
	switch p.Op {
	case proto.EvInbox:
		s.pushed.n++
	case proto.EvResync:
		// Pushes stopped: some items were not counted, and the next
		// call watches again.
		s.pushed.resync = true
		s.link.rewatch.Store(true)
	}
}

// notice returns the line for the next tool result, or "", and resets
// the count.
func (s *Server) notice() string {
	s.pushed.mu.Lock()
	defer s.pushed.mu.Unlock()
	n, resync := s.pushed.n, s.pushed.resync
	s.pushed.n, s.pushed.resync = 0, false
	switch {
	case resync:
		return "inbox: new items (call inbox)"
	case n > 0:
		return fmt.Sprintf("inbox: %d new (call inbox)", n)
	}
	return ""
}

// watch asks c's server to push this session's inbox. A server without
// the inbox refuses, and there is nothing to push; a dropped connection
// shows up in the call that follows.
func watch(ctx context.Context, c Conn) {
	_ = c.Call(ctx, proto.OpWatch, proto.WatchArgs{}, nil)
}

// InboxIn is the inbox tool's input.
type InboxIn struct {
	Ack []int64 `json:"ack,omitempty"` // ids to mark read first
}

// InboxItem is one inbox item, compact. At is in UTC, to the minute.
// Cut says Body was cut to inboxBodyJSON: a message may be 4000 bytes.
type InboxItem struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"`
	Issue string `json:"issue,omitempty"`
	From  string `json:"from"`
	At    string `json:"at"`
	Body  string `json:"body"`
	Cut   bool   `json:"cut,omitempty"`
}

// inboxBodyJSON bounds one item's body as marshaled, in bytes: about 500
// tokens, so one item, whatever its text, is well under MaxResultTokens.
// Every kind but a message quotes at most 200 bytes and is never cut.
const inboxBodyJSON = 1500

// cutMarshaled returns the longest prefix of s, on a rune boundary,
// whose marshaled form with the "…" it then ends in is at most n bytes,
// and whether it cut anything. It counts each rune as encoding/json
// writes it, HTML escaping included, so text of quotes, backslashes or
// <>& is cut sooner than plain text.
func cutMarshaled(s string, n int) (string, bool) {
	const ellipsis = 3 // "…" in UTF-8, which json writes as it is
	total, end := 0, -1
	for i, r := range s {
		w := jsonRuneLen(r)
		if total+w > n-ellipsis && end < 0 {
			end = i
		}
		total += w
	}
	if total <= n || end < 0 {
		return s, false
	}
	return s[:end] + "…", true
}

// jsonRuneLen is how many bytes encoding/json writes for r in a string.
func jsonRuneLen(r rune) int {
	switch {
	case r == '"' || r == '\\' || r == '\n' || r == '\r' || r == '\t' || r == '\b' || r == '\f':
		return 2
	case r < 0x20 || r == '<' || r == '>' || r == '&' || r == ' ' || r == ' ' || r == utf8.RuneError:
		return 6
	}
	return utf8.RuneLen(r)
}

// Inbox is the unread items, newest first. More says some were left out.
type Inbox struct {
	untrusted
	Items  []InboxItem `json:"items"`
	Unread int         `json:"unread"`
	Acked  int         `json:"acked,omitempty"`
	More   bool        `json:"more,omitempty"`
	// NotAcked says why the items asked to be acked were not: the
	// project is archived, and read-only (decision 103).
	NotAcked string `json:"not_acked,omitempty"`
}

// archivedAck is Inbox.NotAcked when the project is archived: an agent
// asked to ack reads its items all the same, and is told to stop asking.
const archivedAck = "the project is archived and read-only, so nothing can be acked: read the items, do not ack them again, and tell the user"

// inboxLimit is how many items the inbox tool asks for.
const inboxLimit = 20

// inbox is the inbox tool: it acks in.Ack, then lists the unread items,
// dropping the oldest until the result fits MaxResultTokens. An ack
// refused because the project is archived does not fail the tool: the
// items are still listed, with NotAcked saying why, so that an agent
// that sees them unread does not ask again and again.
func inbox(ctx context.Context, c Conn, in InboxIn) (Inbox, error) {
	var out Inbox
	if len(in.Ack) > 0 {
		var r proto.AckResult
		err := c.Call(ctx, proto.OpAck, proto.AckArgs{IDs: in.Ack}, &r)
		pe, _ := errors.AsType[*proto.Error](err)
		switch {
		case pe != nil && pe.Code == proto.CodeForbidden && strings.HasPrefix(pe.Fix, proto.FixArchived):
			out.NotAcked = archivedAck
		case err != nil:
			return Inbox{}, err
		default:
			out.Acked = r.Acked
		}
	}
	var r proto.InboxResult
	if err := c.Call(ctx, proto.OpInbox, proto.InboxArgs{Limit: inboxLimit}, &r); err != nil {
		return Inbox{}, err
	}
	out.Items, out.Unread = compactItems(r.Items), r.Unread
	out.More = len(out.Items) < r.Unread
	out.fit()
	return out, nil
}

// fit drops the oldest items, leaving at least one, until r is under
// MaxResultTokens, and sets More if it dropped any.
func (r *Inbox) fit() {
	dropLast(&r.Items, &r.More, func() bool { return size(r) <= MaxResultTokens })
}

func compactItems(items []proto.InboxItem) []InboxItem {
	out := []InboxItem{}
	for _, it := range items {
		body, c := cutMarshaled(it.Body, inboxBodyJSON)
		out = append(out, InboxItem{ID: it.ID, Kind: it.Kind, Issue: it.Issue, From: it.From, At: stamp(it.At), Body: body, Cut: c})
	}
	return out
}
