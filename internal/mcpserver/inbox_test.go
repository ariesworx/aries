package mcpserver

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ariesworx/aries/internal/proto"
)

// lines returns a result's text blocks after the first.
func lines(res *mcp.CallToolResult) []string {
	var out []string
	for _, c := range res.Content[1:] {
		if tc, ok := c.(*mcp.TextContent); ok {
			out = append(out, tc.Text)
		}
	}
	return out
}

func mention(id int64) proto.Push {
	return proto.Push{Op: proto.EvInbox, Item: &proto.InboxItem{ID: id, Kind: "mention"}}
}

// Pushed items are kept, and the next tool result says how many in one
// extra line, once; errors carry it too. The result itself is unchanged.
func TestInboxLine(t *testing.T) {
	t.Parallel()
	f := &fakeConn{reply: func(op string, _ any) (any, error) {
		if op == proto.OpClose {
			return nil, proto.Errf(proto.CodeNotFound, "find the id with `aries list`", "issue ar-x not found")
		}
		return proto.ListResult{Issues: []proto.Summary{}}, nil
	}}
	cs, _, s := connectServer(t, f)

	if res := callTool(t, cs, "ready", nil); len(lines(res)) != 0 {
		t.Fatalf("ready with nothing pushed carries %q", lines(res))
	}
	s.Push(mention(1))
	s.Push(mention(2))
	res := callTool(t, cs, "ready", nil)
	if got := lines(res); !slices.Equal(got, []string{"inbox: 2 new (call inbox)"}) {
		t.Fatalf("lines after two pushes = %q", got)
	}
	if text(t, res) != `{"issues":[]}` {
		t.Errorf("the result itself changed: %s", text(t, res))
	}
	if got := lines(callTool(t, cs, "ready", nil)); len(got) != 0 {
		t.Errorf("the line repeated: %q", got)
	}
	s.Push(mention(3))
	res = callTool(t, cs, "close", map[string]any{"id": "ar-x"})
	if !res.IsError || !slices.Equal(lines(res), []string{"inbox: 1 new (call inbox)"}) {
		t.Errorf("error result lines = %q (error %v)", lines(res), res.IsError)
	}
	// The inbox tool and prime show the inbox, so they reset the count
	// without the line.
	s.Push(mention(4))
	if got := lines(callTool(t, cs, "inbox", nil)); len(got) != 0 {
		t.Errorf("inbox carries %q", got)
	}
	if got := lines(callTool(t, cs, "ready", nil)); len(got) != 0 {
		t.Errorf("after inbox, ready carries %q", got)
	}
}

// The line counts the messages among the new items apart.
func TestInboxLineCountsMessages(t *testing.T) {
	t.Parallel()
	f := &fakeConn{reply: func(string, any) (any, error) { return proto.ListResult{Issues: []proto.Summary{}}, nil }}
	cs, _, s := connectServer(t, f)
	message := func(id int64) proto.Push {
		return proto.Push{Op: proto.EvInbox, Item: &proto.InboxItem{ID: id, Kind: "message", Issue: "ar-x"}}
	}
	for _, tc := range []struct {
		pushes []proto.Push
		want   string
	}{
		{[]proto.Push{mention(1), message(2)}, "inbox: 2 new, 1 message (call inbox)"},
		{[]proto.Push{message(3), message(4), mention(5)}, "inbox: 3 new, 2 messages (call inbox)"},
		{[]proto.Push{mention(6)}, "inbox: 1 new (call inbox)"},
	} {
		for _, p := range tc.pushes {
			s.Push(p)
		}
		if got := lines(callTool(t, cs, "ready", nil)); !slices.Equal(got, []string{tc.want}) {
			t.Errorf("lines = %q, want %q", got, tc.want)
		}
	}
}

// inbox's sub and unsub change the session's topics before it lists the
// items, unsub first, and the result names the topics after them.
func TestInboxToolSubscribes(t *testing.T) {
	t.Parallel()
	f := &fakeConn{reply: func(op string, args any) (any, error) {
		switch op {
		case proto.OpSubscribe:
			a := args.(proto.SubscribeArgs)
			if a.Drop {
				return proto.SubscribeResult{Topics: []string{}}, nil
			}
			return proto.SubscribeResult{Topics: a.Topics}, nil
		case proto.OpInbox:
			return proto.InboxResult{Items: []proto.InboxItem{}, Unread: 2, Messages: 1}, nil
		}
		return nil, fmt.Errorf("unexpected %s", op)
	}}
	cs, _ := connect(t, f)
	res := callTool(t, cs, "inbox", map[string]any{"sub": []any{"epic:ar-e"}, "unsub": []any{"issue:ar-x"}})
	if res.IsError {
		t.Fatal(text(t, res))
	}
	var got Inbox
	if err := json.Unmarshal([]byte(text(t, res)), &got); err != nil {
		t.Fatal(err)
	}
	if got.Topics == nil || !slices.Equal(*got.Topics, []string{"epic:ar-e"}) || got.Messages != 1 || got.Unread != 2 {
		t.Errorf("inbox = %+v, want the topic and one message", got)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"subscribe", "subscribe", "inbox"}) {
		t.Fatalf("ops = %v", ops)
	}
	if a := f.calls[0].args.(proto.SubscribeArgs); !a.Drop || !slices.Equal(a.Topics, []string{"issue:ar-x"}) {
		t.Errorf("first subscribe = %+v, want the drop", a)
	}
	// A refused topic fails the call, with the agent's next step.
	f.reply = func(string, any) (any, error) {
		return nil, proto.Errf(proto.CodeInvalid, proto.FixSubscribe+", such as issue:ID or epic:ID, and subscribe again", "@admins is not a topic")
	}
	res = callTool(t, cs, "inbox", map[string]any{"sub": []any{"@admins"}})
	if !res.IsError || !strings.Contains(text(t, res), "correct it and call inbox again") {
		t.Errorf("a refused topic = %s", text(t, res))
	}
}

// An unsub that leaves no topic says so with topics: [], not by leaving
// topics out, which says nothing changed. A sub refused after the unsub
// was applied does not fail the call: the result says what was refused,
// with the next step, and lists the items.
func TestInboxToolSubscribePartly(t *testing.T) {
	t.Parallel()
	f := &fakeConn{reply: func(op string, args any) (any, error) {
		switch op {
		case proto.OpSubscribe:
			if args.(proto.SubscribeArgs).Drop {
				return proto.SubscribeResult{Topics: []string{}}, nil
			}
			return nil, proto.Errf(proto.CodeInvalid, proto.FixUnsubscribe+" no longer wanted first", "a session may hold 20 subscriptions")
		case proto.OpInbox:
			return proto.InboxResult{Items: []proto.InboxItem{}, Unread: 0}, nil
		}
		return nil, fmt.Errorf("unexpected %s", op)
	}}
	cs, _ := connect(t, f)
	body := text(t, callTool(t, cs, "inbox", map[string]any{"unsub": []any{"issue:ar-x"}}))
	if !strings.Contains(body, `"topics":[]`) {
		t.Errorf("unsub of the last topic = %s, want topics: []", body)
	}
	res := callTool(t, cs, "inbox", map[string]any{"unsub": []any{"issue:ar-x"}, "sub": []any{"issue:ar-y"}})
	if res.IsError {
		t.Fatalf("a sub refused after the unsub applied failed the call: %s", text(t, res))
	}
	var got Inbox
	if err := json.Unmarshal([]byte(text(t, res)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.NotSubscribed) != 1 || !strings.HasPrefix(got.NotSubscribed[0].Message, "sub: ") ||
		!strings.Contains(got.NotSubscribed[0].Fix, "unsub") || got.Topics == nil {
		t.Errorf("inbox = %+v, want the refused sub with its next step and the topics after the unsub", got)
	}

	// The ack applies, the unsub is refused, and the sub is still sent,
	// since the two are independent: the result says which half was
	// refused, and names the topics after the sub.
	f.reply = func(op string, args any) (any, error) {
		switch op {
		case proto.OpAck:
			return proto.AckResult{Acked: 1}, nil
		case proto.OpSubscribe:
			if args.(proto.SubscribeArgs).Drop {
				return nil, proto.Errf(proto.CodeInvalid, proto.FixSubscribe+", such as issue:ID or epic:ID, and subscribe again", "@admins is not a topic")
			}
			return proto.SubscribeResult{Topics: []string{"issue:ar-y"}}, nil
		case proto.OpInbox:
			return proto.InboxResult{Items: []proto.InboxItem{}, Unread: 0}, nil
		}
		return nil, fmt.Errorf("unexpected %s", op)
	}
	res = callTool(t, cs, "inbox", map[string]any{"ack": []any{7}, "unsub": []any{"@admins"}, "sub": []any{"issue:ar-y"}})
	if res.IsError {
		t.Fatalf("an unsub refused after the ack applied failed the call: %s", text(t, res))
	}
	got = Inbox{}
	if err := json.Unmarshal([]byte(text(t, res)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.NotSubscribed) != 1 || !strings.HasPrefix(got.NotSubscribed[0].Message, "unsub: ") ||
		strings.Contains(got.NotSubscribed[0].Fix, "with sub") || got.Topics == nil || !slices.Equal(*got.Topics, []string{"issue:ar-y"}) || got.Acked != 1 {
		t.Errorf("inbox = %+v, want the ack, the refused unsub and the sub's topics", got)
	}
	// Both halves refused after the ack: each is reported, and the topics
	// are read with an empty subscribe.
	f.reply = func(op string, args any) (any, error) {
		switch op {
		case proto.OpAck:
			return proto.AckResult{Acked: 1}, nil
		case proto.OpSubscribe:
			if len(args.(proto.SubscribeArgs).Topics) == 0 {
				return proto.SubscribeResult{Topics: []string{"issue:ar-z"}}, nil
			}
			return nil, proto.Errf(proto.CodeNotFound, proto.FixSubscribe+" whose issue exists, and subscribe again", "no issue ar-q")
		case proto.OpInbox:
			return proto.InboxResult{Items: []proto.InboxItem{}, Unread: 0}, nil
		}
		return nil, fmt.Errorf("unexpected %s", op)
	}
	got = Inbox{}
	if err := json.Unmarshal([]byte(text(t, callTool(t, cs, "inbox", map[string]any{"ack": []any{7}, "unsub": []any{"issue:ar-q"}, "sub": []any{"issue:ar-q"}}))), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.NotSubscribed) != 2 || got.Topics == nil || !slices.Equal(*got.Topics, []string{"issue:ar-z"}) {
		t.Errorf("inbox = %+v, want both refusals and the topics read", got)
	}
	// Nothing applied: a refusal fails the call, as before.
	if res := callTool(t, cs, "inbox", map[string]any{"sub": []any{"issue:ar-q"}}); !res.IsError {
		t.Errorf("a lone refused sub = %s, want an error", text(t, res))
	}
}

// subscriptions_per_session may be raised to 1,000: inbox and prime name
// some of the topics, say how many there are, and stay in budget.
func TestTopicsStayInBudget(t *testing.T) {
	t.Parallel()
	var many []string
	for i := range 1000 {
		many = append(many, fmt.Sprintf("epic:aries-%08d", i))
	}
	f := &fakeConn{who: "alice", reply: func(op string, _ any) (any, error) {
		switch op {
		case proto.OpSubscribe:
			return proto.SubscribeResult{Topics: many}, nil
		case proto.OpInbox:
			return proto.InboxResult{Items: []proto.InboxItem{}, Unread: 0}, nil
		}
		return proto.ListResult{}, nil
	}}
	cs, _ := connect(t, f)
	body := text(t, callTool(t, cs, "inbox", map[string]any{"sub": []any{"epic:aries-00000999"}}))
	var got Inbox
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if Tokens([]byte(body)) > MaxResultTokens || got.TopicCount != 1000 || got.Topics == nil || len(*got.Topics) == 0 {
		t.Errorf("inbox = %d tokens, %d topics of %d", Tokens([]byte(body)), len(*got.Topics), got.TopicCount)
	}
	p, err := BuildPrime(t.Context(), f, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	if Tokens(b) > MaxPrimeTokens || Tokens([]byte(p.Text())) > MaxPrimeTokens || p.TopicCount != 1000 || !p.More {
		t.Errorf("prime = %d tokens as JSON, %d as text, %d topics of %d, more %v", Tokens(b), Tokens([]byte(p.Text())), len(p.Topics), p.TopicCount, p.More)
	}
	if !strings.Contains(p.Text(), " of 1000)\n") {
		t.Errorf("prime's text does not say how many topics there are:\n%s", p.Text())
	}
}

// aries mcp watches on each new connection, and again after a resync.
func TestWatchOnEachConnection(t *testing.T) {
	t.Parallel()
	ok := func(string, any) (any, error) { return proto.ListResult{}, nil }
	first := &fakeConn{reply: func(string, any) (any, error) { return nil, errLost }}
	second := &fakeConn{reply: ok}
	cs, _, s := connectServer(t, first, second)
	callTool(t, cs, "ready", nil) // first drops; the retry dials second
	if first.watches != 1 || second.watches != 1 {
		t.Fatalf("watches = %d, %d; want one per connection", first.watches, second.watches)
	}
	callTool(t, cs, "ready", nil)
	if second.watches != 1 {
		t.Fatalf("watched again without a resync: %d", second.watches)
	}
	s.Push(proto.Push{Op: proto.EvResync})
	res := callTool(t, cs, "ready", nil)
	if second.watches != 2 {
		t.Errorf("watches after a resync = %d, want 2", second.watches)
	}
	if got := lines(res); !slices.Equal(got, []string{"inbox: new items (call inbox)"}) {
		t.Errorf("lines after a resync = %q", got)
	}
}

// inbox acks the ids given, then lists what is unread, compact and
// capped.
func TestInboxTool(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	var items []proto.InboxItem
	for i := range 60 {
		items = append(items, proto.InboxItem{ID: int64(100 - i), Session: "s-test", Kind: "mention", Issue: "ar-a1b2",
			Body: strings.Repeat("b", 200), From: "bob", At: at})
	}
	f := &fakeConn{reply: func(op string, args any) (any, error) {
		switch op {
		case proto.OpAck:
			return proto.AckResult{Acked: len(args.(proto.AckArgs).IDs)}, nil
		case proto.OpInbox:
			n := args.(proto.InboxArgs).Limit
			return proto.InboxResult{Items: items[:min(n, len(items))], Unread: 61}, nil
		}
		return nil, fmt.Errorf("unexpected %s", op)
	}}
	cs, _ := connect(t, f)
	res := callTool(t, cs, "inbox", map[string]any{"ack": []any{7, 8}})
	if res.IsError {
		t.Fatal(text(t, res))
	}
	body := text(t, res)
	var got Inbox
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if Tokens([]byte(body)) > MaxResultTokens || got.Unread != 61 || got.Acked != 2 || !got.More || len(got.Items) == 0 {
		t.Fatalf("inbox = %d tokens, %+v", Tokens([]byte(body)), got)
	}
	if it := got.Items[0]; it != (InboxItem{ID: 100, Kind: "mention", Issue: "ar-a1b2", From: "bob", At: "2026-10-07T12:00Z",
		Body: strings.Repeat("b", 200)}) {
		t.Errorf("first item = %+v", it)
	}
	if ops := f.ops(); !slices.Equal(ops, []string{"ack", "inbox"}) {
		t.Errorf("ops = %v, want ack then inbox", ops)
	}
	if a := f.calls[0].args.(proto.AckArgs); !slices.Equal(a.IDs, []int64{7, 8}) || a.All {
		t.Errorf("ack args = %+v", a)
	}
}

// In an archived project the ack is refused (decision 103): the inbox
// tool lists the items all the same and says why none was acked, so an
// agent is not left calling it again; any other refusal of the ack still
// fails the call.
func TestInboxToolArchived(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	item := proto.InboxItem{ID: 7, Session: "s-test", Kind: "mention", Issue: "ar-a1b2", Body: "read me", From: "bob", At: at}
	for _, tc := range []struct {
		name    string
		ackErr  error
		wantErr bool
	}{
		{"archived", proto.Errf(proto.CodeForbidden, proto.FixArchived+", or have a server admin bring it back with `aries admin project activate acme`",
			"project acme is archived, and read-only"), false},
		{"other refusal", proto.Errf(proto.CodeForbidden, "ask an aries admin", "no"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeConn{reply: func(op string, _ any) (any, error) {
				switch op {
				case proto.OpAck:
					return nil, tc.ackErr
				case proto.OpInbox:
					return proto.InboxResult{Items: []proto.InboxItem{item}, Unread: 1}, nil
				}
				return nil, fmt.Errorf("unexpected %s", op)
			}}
			cs, _ := connect(t, f)
			res := callTool(t, cs, "inbox", map[string]any{"ack": []any{7}})
			if res.IsError != tc.wantErr {
				t.Fatalf("inbox with the ack refused: error %t, want %t: %s", res.IsError, tc.wantErr, text(t, res))
			}
			if tc.wantErr {
				return
			}
			var got Inbox
			if err := json.Unmarshal([]byte(text(t, res)), &got); err != nil {
				t.Fatal(err)
			}
			if got.Acked != 0 || got.Unread != 1 || len(got.Items) != 1 || got.NotAcked != archivedAck {
				t.Errorf("inbox in an archived project = %+v; want the item listed, nothing acked, and why", got)
			}
		})
	}
}

// A message may be 4000 bytes, and each of its quotes, backslashes and
// <>& costs several bytes once marshaled, so one item alone could pass
// MaxResultTokens. The inbox tool cuts a long body and says so; the
// short ones are left whole.
func TestInboxToolCutsALongMessage(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	long := strings.Repeat(`"\<>&`, 800) // 4000 bytes, about 22 KB marshaled
	f := &fakeConn{reply: func(op string, _ any) (any, error) {
		if op == proto.OpInbox {
			return proto.InboxResult{Items: []proto.InboxItem{
				{ID: 2, Session: "s-test", Kind: "message", Body: long, From: "bob", At: at},
				{ID: 1, Kind: "issue.mentioned", Issue: "ar-a1b2", Body: "short", From: "bob", At: at},
			}, Unread: 2}, nil
		}
		return nil, fmt.Errorf("unexpected %s", op)
	}}
	cs, _ := connect(t, f)
	res := callTool(t, cs, "inbox", nil)
	if res.IsError {
		t.Fatal(text(t, res))
	}
	body := text(t, res)
	if n := Tokens([]byte(body)); n > MaxResultTokens {
		t.Fatalf("inbox with one 4000-byte message = %d tokens, over %d", n, MaxResultTokens)
	}
	var got Inbox
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 2 {
		t.Fatalf("items = %+v, want both", got.Items)
	}
	if m := got.Items[0]; !m.Cut || !strings.HasSuffix(m.Body, "…") || !strings.HasPrefix(long, strings.TrimSuffix(m.Body, "…")) {
		t.Errorf("the message = %+v, want a prefix of its text, cut and marked so", m)
	}
	if s := got.Items[1]; s.Cut || s.Body != "short" {
		t.Errorf("the short item = %+v, want it whole", s)
	}
}

// cutMarshaled's bound is what json.Marshal writes, for text of every
// kind of character it escapes, and it cuts nothing that already fits.
func TestCutMarshaled(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		strings.Repeat("a", 4000), strings.Repeat(`"`, 4000), strings.Repeat(`\`, 4000), strings.Repeat("<>&", 1333),
		strings.Repeat("\x01\n\t", 1333), strings.Repeat("é€😀", 400), strings.Repeat(" ", 1333), "short", "",
	} {
		got, c := cutMarshaled(s, inboxBodyJSON)
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		whole, _ := json.Marshal(s)
		switch {
		case len(b)-2 > inboxBodyJSON:
			t.Errorf("cutMarshaled(%.12q…) marshals to %d bytes, over %d", s, len(b)-2, inboxBodyJSON)
		case c != (len(whole)-2 > inboxBodyJSON):
			t.Errorf("cutMarshaled(%.12q…) cut = %v, but whole it marshals to %d bytes", s, c, len(whole)-2)
		case !c && got != s:
			t.Errorf("cutMarshaled(%.12q…) changed text it did not cut", s)
		}
	}
}

// prime shows the unread count and the newest items, and lists the
// issues whose claims this session lost, from its unread claim.lost items.
func TestPrimeInbox(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		inbox   func() (any, error)
		unread  int
		lost    []string
		text    []string
		missing []string
	}{
		{
			name: "lost claims and mentions",
			inbox: func() (any, error) {
				return proto.InboxResult{Unread: 5, Items: []proto.InboxItem{
					{ID: 9, Kind: "claim.lost", Issue: "ar-2", Body: "lease expired", From: "ariesd", At: at},
					{ID: 8, Kind: "mention", Issue: "ar-3", Body: "@alice look", From: "bob", At: at},
					{ID: 7, Kind: "claim.lost", Issue: "ar-4", Body: "taken by bob/s-b", From: "bob", At: at},
					{ID: 6, Kind: "assigned", Issue: "ar-5", Body: "Fix it", From: "bob", At: at},
				}}, nil
			},
			unread: 5, lost: []string{"ar-2", "ar-4"},
			text: []string{"lost claim (start it again before writing to it; stop if another holds it): ar-2 ar-4", "inbox: 5 unread (call inbox)",
				"  #9 claim.lost ar-2 from ariesd: \"lease expired\"", "  #8 mention ar-3 from bob: \"@alice look\""},
		},
		{
			name:    "empty",
			inbox:   func() (any, error) { return proto.InboxResult{Items: []proto.InboxItem{}}, nil },
			missing: []string{"inbox:", "lost claim"},
		},
		{
			name: "a server without the inbox",
			inbox: func() (any, error) {
				return nil, proto.Errf(proto.CodeInvalid, "upgrade aries to match the server", `unknown operation "inbox"`)
			},
			missing: []string{"inbox:", "lost claim"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeConn{who: "alice", reply: func(op string, _ any) (any, error) {
				if op == proto.OpInbox {
					return tc.inbox()
				}
				return proto.ListResult{Issues: []proto.Summary{}}, nil
			}}
			p, err := BuildPrime(t.Context(), f, "v0.2.0")
			if err != nil {
				t.Fatal(err)
			}
			if p.Unread != tc.unread || !slices.Equal(p.Lost, tc.lost) || len(p.Inbox) > primeInbox {
				t.Fatalf("prime unread %d, lost %v, %d items; want %d, %v, at most %d", p.Unread, p.Lost, len(p.Inbox),
					tc.unread, tc.lost, primeInbox)
			}
			txt := p.Text()
			for _, want := range tc.text {
				if !strings.Contains(txt, want) {
					t.Errorf("prime text lacks %q:\n%s", want, txt)
				}
			}
			for _, not := range tc.missing {
				if strings.Contains(txt, not) {
					t.Errorf("prime text has %q:\n%s", not, txt)
				}
			}
		})
	}
}
