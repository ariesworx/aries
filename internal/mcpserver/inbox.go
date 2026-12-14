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
	mu     sync.Mutex // guards n, msgs and resync
	n      int
	msgs   int // messages among n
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
		if p.Item != nil && p.Item.Kind == messageKind {
			s.pushed.msgs++
		}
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
	n, msgs, resync := s.pushed.n, s.pushed.msgs, s.pushed.resync
	s.pushed.n, s.pushed.msgs, s.pushed.resync = 0, 0, false
	switch {
	case resync:
		return "inbox: new items (call inbox)"
	case n > 0 && msgs > 0:
		return fmt.Sprintf("inbox: %d new, %d %s (call inbox)", n, msgs, plural(msgs, "message", "messages"))
	case n > 0:
		return fmt.Sprintf("inbox: %d new (call inbox)", n)
	}
	return ""
}

// messageKind is the kind of an inbox item that is a message.
const messageKind = "message"

// plural is one for n == 1, and many otherwise.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// watch asks c's server to push this session's inbox. A server without
// the inbox refuses, and there is nothing to push; a dropped connection
// shows up in the call that follows.
func watch(ctx context.Context, c Conn) {
	_ = c.Call(ctx, proto.OpWatch, proto.WatchArgs{}, nil)
}

// InboxIn is the inbox tool's input. With ID it shows that item alone,
// read or not, with its text whole.
type InboxIn struct {
	Ack []int64 `json:"ack,omitempty"` // ids to mark read first
	ID  int64   `json:"id,omitempty" jsonschema:"one item, whole"`
	// Sub and Unsub change this session's topics, issue:ID or epic:ID,
	// whose messages it then gets (docs/design/messages.md, slice E).
	Sub   []string `json:"sub,omitempty"`
	Unsub []string `json:"unsub,omitempty"`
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

// inboxOneJSON bounds the body of the one item inbox shows by its id, as
// marshaled: what MaxResultTokens leaves once the rest of the result is
// paid for. A 4000-byte message of plain text fits whole; one of mostly
// quotes, backslashes or <>&, which marshal to several bytes each, is
// still cut, and `aries inbox` at a terminal prints it whole.
const inboxOneJSON = MaxResultTokens*3 - 600

// inboxOneLimit is how many of the newest items, read or not, inbox
// looks through for the id it is given: the server's most for one page.
const inboxOneLimit = 100

// inboxWhole is what a list that cut an item says, in the result.
const inboxWhole = "a cut item is whole in inbox with its id"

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
	// Messages counts the unread messages among Unread.
	Messages int  `json:"messages,omitempty"`
	Acked    int  `json:"acked,omitempty"`
	More     bool `json:"more,omitempty"`
	// Topics is this session's topics after a sub or unsub, [] when none
	// is left, and absent when neither was asked; at most shownTopics,
	// with TopicCount the whole count when it cut some.
	Topics     *[]string `json:"topics,omitempty"`
	TopicCount int       `json:"topic_count,omitempty"`
	// NotSubscribed is each of the call's sub and unsub that the server
	// refused while something else in the call applied, its message
	// opening "sub: " or "unsub: ", with the next step.
	NotSubscribed []toolErr `json:"not_subscribed,omitempty"`
	// NotAcked says why the items asked to be acked were not: the
	// project is archived, and read-only (decision 103).
	NotAcked string `json:"not_acked,omitempty"`
	// Whole says how to read an item the list cut (inboxWhole).
	Whole string `json:"whole,omitempty"`
}

// archivedAck is Inbox.NotAcked when the project is archived: an agent
// asked to ack reads its items all the same, and is told to stop asking.
const archivedAck = "the project is archived and read-only, so nothing can be acked: read the items, do not ack them again, and tell the user"

// shownTopics is how many topics an inbox result names, and shownTopics
// / 2 how many prime does: subscriptions_per_session may be raised to
// 1,000, which would pass MaxResultTokens alone.
const shownTopics = 20

// shown returns at most n of topics, and the whole count when it cut
// some, or 0.
func shown(topics []string, n int) ([]string, int) {
	if topics == nil {
		topics = []string{}
	}
	if len(topics) <= n {
		return topics, 0
	}
	return topics[:n], len(topics)
}

// inboxLimit is how many items the inbox tool asks for.
const inboxLimit = 20

// subscribeTopics sends in.Unsub and then in.Sub, each its own
// subscribe, and sets out.Topics to the session's topics after them. The
// two are independent, so a refusal of one does not stop the other: each
// refusal (invalid or not_found) is reported in out.NotSubscribed,
// labeled with its half, and when neither half went through the topics
// are read with an empty subscribe. Only when nothing in the call applied
// (no ack, no half) is a refusal returned as the call's error; any other
// error is returned as it is.
func subscribeTopics(ctx context.Context, c Conn, in InboxIn, out *Inbox) error {
	var refused []error
	for _, ch := range []struct {
		name   string
		topics []string
		drop   bool
	}{{"unsub", in.Unsub, true}, {"sub", in.Sub, false}} {
		if len(ch.topics) == 0 {
			continue
		}
		var r proto.SubscribeResult
		err := c.Call(ctx, proto.OpSubscribe, proto.SubscribeArgs{Topics: ch.topics, Drop: ch.drop}, &r)
		pe, _ := errors.AsType[*proto.Error](err)
		switch {
		case err == nil:
			topics, total := shown(r.Topics, shownTopics)
			out.Topics, out.TopicCount = &topics, total
		case pe != nil && (pe.Code == proto.CodeInvalid || pe.Code == proto.CodeNotFound):
			refused = append(refused, err)
			e := explain(err)
			e.Message = ch.name + ": " + e.Message
			out.NotSubscribed = append(out.NotSubscribed, e)
		default:
			return err
		}
	}
	if len(refused) == 0 {
		return nil
	}
	if out.Acked == 0 && out.Topics == nil {
		return refused[0] // nothing applied: the call changed nothing
	}
	if out.Topics == nil {
		var r proto.SubscribeResult
		if err := c.Call(ctx, proto.OpSubscribe, proto.SubscribeArgs{}, &r); err == nil {
			topics, total := shown(r.Topics, shownTopics)
			out.Topics, out.TopicCount = &topics, total
		}
	}
	return nil
}

// inbox is the inbox tool: it acks in.Ack, then lists the unread items,
// dropping the oldest until the result fits MaxResultTokens; or, with
// in.ID, shows that item alone. An ack refused because the project is
// archived does not fail the tool: the items are still listed, with
// NotAcked saying why, so that an agent that sees them unread does not
// ask again and again.
func inbox(ctx context.Context, c Conn, in InboxIn) (Inbox, error) {
	if in.ID < 0 { // before any ack: a refused call changes nothing
		return Inbox{}, proto.Errf(proto.CodeInvalid, "give an id that inbox listed, or none to list the unread items",
			fmt.Sprintf("inbox item %d: an id is a positive number", in.ID))
	}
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
	if err := subscribeTopics(ctx, c, in, &out); err != nil {
		return Inbox{}, err
	}
	if in.ID > 0 {
		return inboxOne(ctx, c, in.ID, out)
	}
	var r proto.InboxResult
	if err := c.Call(ctx, proto.OpInbox, proto.InboxArgs{Limit: inboxLimit}, &r); err != nil {
		return Inbox{}, err
	}
	out.Items, out.Unread, out.Messages = compactItems(r.Items), r.Unread, r.Messages
	out.More = len(out.Items) < r.Unread
	out.fit()
	for _, it := range out.Items {
		if it.Cut {
			out.Whole = inboxWhole
			break
		}
	}
	return out, nil
}

// inboxOne shows item id alone, read or not, with its body cut only past
// inboxOneJSON. The protocol has no read of one item, so it looks
// through the newest inboxOneLimit; an older one is refused.
func inboxOne(ctx context.Context, c Conn, id int64, out Inbox) (Inbox, error) {
	var r proto.InboxResult
	if err := c.Call(ctx, proto.OpInbox, proto.InboxArgs{All: true, Limit: inboxOneLimit}, &r); err != nil {
		return Inbox{}, err
	}
	for _, it := range r.Items {
		if it.ID == id {
			body, cut := cutMarshaled(it.Body, inboxOneJSON)
			out.Items = []InboxItem{{ID: it.ID, Kind: it.Kind, Issue: it.Issue, From: it.From, At: stamp(it.At), Body: body, Cut: cut}}
			out.Unread, out.Messages = r.Unread, r.Messages
			return out, nil
		}
	}
	return Inbox{}, proto.Errf(proto.CodeInvalid,
		fmt.Sprintf("call inbox for the ids of the newest items; the user sees older ones with `aries inbox --all -n %d`", inboxOneLimit),
		fmt.Sprintf("inbox item %d is not among your newest %d items; call inbox for their ids", id, inboxOneLimit))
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
