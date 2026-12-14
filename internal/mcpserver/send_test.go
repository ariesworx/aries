package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// The send tool passes to and text to the op send as they are, and
// answers with the first item's id and how many sessions it reached.
func TestSendTool(t *testing.T) {
	t.Parallel()
	f := &fakeConn{reply: func(op string, _ any) (any, error) {
		if op == proto.OpSend {
			return proto.SendResult{ID: 41, Recipients: 2}, nil
		}
		return nil, fmt.Errorf("unexpected %s", op)
	}}
	cs, _ := connect(t, f)
	res := callTool(t, cs, "send", map[string]any{"to": "issue:ar-a1b2", "text": "the PR is open"})
	if res.IsError {
		t.Fatal(text(t, res))
	}
	if got := text(t, res); got != `{"id":41,"recipients":2}` {
		t.Errorf("send = %s", got)
	}
	calls := f.callsOf(proto.OpSend)
	if len(calls) != 1 {
		t.Fatalf("send calls = %+v", calls)
	}
	if a, ok := calls[0].(proto.SendArgs); !ok || a != (proto.SendArgs{To: "issue:ar-a1b2", Text: "the PR is open"}) {
		t.Errorf("send args = %#v", calls[0])
	}
	if res := callTool(t, cs, "send", map[string]any{"to": "s-1"}); !res.IsError {
		t.Errorf("send without text = %s, want refused", text(t, res))
	}
}

// A message dropped with the connection may have reached its sessions:
// send is not sent again on the new connection, which would deliver it
// twice.
func TestSendNotRetried(t *testing.T) {
	t.Parallel()
	first := &fakeConn{reply: func(string, any) (any, error) { return nil, errLost }}
	second := &fakeConn{reply: func(string, any) (any, error) { return proto.SendResult{ID: 1, Recipients: 1}, nil }}
	cs, _ := connect(t, first, second)
	res := callTool(t, cs, "send", map[string]any{"to": "s-1", "text": "hi"})
	if got := text(t, res); !res.IsError || !strings.HasSuffix(got, "\nfix: "+sendLostStep) {
		t.Fatalf("send over a dropped connection = %s, want refused, saying it may have been delivered", got)
	}
	if n := len(second.callsOf(proto.OpSend)); n != 0 {
		t.Errorf("send was sent again on the new connection, %d times", n)
	}
}

// With an outbox, as aries mcp always has one, a send whose connection
// dropped after it went out may have been delivered: the agent is told
// not to send it again, never to call it again later, and nothing is
// queued. One whose dial failed never went out, and is to be sent later.
func TestSendLostWithAnOutbox(t *testing.T) {
	t.Parallel()
	a := newAway(t, &fakeConn{reply: func(op string, args any) (any, error) {
		if op == proto.OpSend {
			return nil, errLost
		}
		return okReply(op, args)
	}})
	if res := callTool(t, a.cs, "ready", nil); res.IsError {
		t.Fatalf("ready before the drop: %s", text(t, res))
	}
	res := callTool(t, a.cs, "send", map[string]any{"to": "s-1", "text": "hi"})
	if got := text(t, res); !res.IsError || !strings.HasSuffix(got, "\nfix: "+sendLostStep) {
		t.Errorf("send lost after it went out = %q, want the fix %q", got, sendLostStep)
	}
	if l := a.list(t); len(l.Pending) != 0 {
		t.Errorf("the outbox holds %+v, want nothing", l.Pending)
	}

	a.net.set(true) // the redial fails: the next send never goes out
	res = callTool(t, a.cs, "send", map[string]any{"to": "s-1", "text": "hi"})
	if got := text(t, res); !res.IsError || !strings.Contains(got, "this was not queued") || !strings.Contains(got, "call it again later") {
		t.Errorf("send with the server away = %q, want it not queued and to be called again later", got)
	}
	if l := a.list(t); len(l.Pending) != 0 {
		t.Errorf("the outbox holds %+v, want nothing", l.Pending)
	}
}

// inbox with an id shows that item alone with its text whole, read or
// not: a 4000-byte message, which the list cuts.
func TestInboxToolShowsOneWhole(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	long := strings.Repeat("rebase on main, then run the e2e tests again. ", 87)[:4000]
	read := at.Add(time.Minute)
	f := &fakeConn{reply: func(op string, args any) (any, error) {
		if op != proto.OpInbox {
			return nil, fmt.Errorf("unexpected %s", op)
		}
		items := []proto.InboxItem{{ID: 3, Kind: "issue.mentioned", Issue: "ar-a1b2", Body: "short", From: "carol", At: at}}
		if a := args.(proto.InboxArgs); a.All {
			items = append(items, proto.InboxItem{ID: 2, Session: "s-test", Kind: "message", Body: long, From: "bob", At: at, ReadAt: &read})
		}
		return proto.InboxResult{Items: items, Unread: 1}, nil
	}}
	cs, _ := connect(t, f)
	res := callTool(t, cs, "inbox", map[string]any{"id": 2})
	if res.IsError {
		t.Fatal(text(t, res))
	}
	body := text(t, res)
	if n := Tokens([]byte(body)); n > MaxResultTokens {
		t.Fatalf("one 4000-byte message = %d tokens, over %d", n, MaxResultTokens)
	}
	var got Inbox
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].ID != 2 || got.Items[0].Body != long || got.Items[0].Cut || got.Whole != "" {
		t.Errorf("inbox id 2 = %+v, want the message alone, whole", got)
	}
	if !strings.Contains(body, `"untrusted"`) {
		t.Errorf("one item lacks the untrusted framing: %s", body)
	}
	if a, ok := f.callsOf(proto.OpInbox)[0].(proto.InboxArgs); !ok || !a.All || a.Limit != inboxOneLimit {
		t.Errorf("inbox args = %#v, want all of the newest %d", f.callsOf(proto.OpInbox)[0], inboxOneLimit)
	}

	res = callTool(t, cs, "inbox", map[string]any{"id": 9})
	if !res.IsError || !strings.Contains(text(t, res), "inbox item 9") {
		t.Errorf("an id not in the inbox = %s, want refused naming it", text(t, res))
	}
	// Every refusal says what to do next (rule 11), this one too.
	_, err := inbox(t.Context(), f, InboxIn{ID: 9})
	if pe, ok := errors.AsType[*proto.Error](err); !ok || pe.Fix == "" || !strings.Contains(pe.Fix, "aries inbox --all") {
		t.Errorf("an id not in the inbox = %v, want a refusal whose fix names aries inbox --all", err)
	}
	res = callTool(t, cs, "inbox", map[string]any{"id": -2, "ack": []int64{3}})
	if !res.IsError || !strings.Contains(text(t, res), "-2") {
		t.Errorf("a negative id = %s, want refused", text(t, res))
	}
	if n := len(f.callsOf(proto.OpAck)); n != 0 {
		t.Errorf("a call refused for its id acked %d times first, want nothing acked", n)
	}
}

// A list that cuts an item says how to read it whole; one that cuts
// nothing does not.
func TestInboxToolSaysHowToReadWhole(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	body := strings.Repeat("x", 4000)
	f := &fakeConn{reply: func(string, any) (any, error) {
		return proto.InboxResult{Items: []proto.InboxItem{{ID: 7, Session: "s-test", Kind: "message", Body: body, From: "bob", At: at}}, Unread: 1}, nil
	}}
	cs, _ := connect(t, f)
	var got Inbox
	if err := json.Unmarshal([]byte(text(t, callTool(t, cs, "inbox", nil))), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || !got.Items[0].Cut || got.Whole != inboxWhole {
		t.Errorf("a cut list = %+v, want the item cut and whole %q", got, inboxWhole)
	}

	short := &fakeConn{reply: func(string, any) (any, error) {
		return proto.InboxResult{Items: []proto.InboxItem{{ID: 8, Kind: "message", Body: "hi", From: "bob", At: at}}, Unread: 1}, nil
	}}
	cs, _ = connect(t, short)
	if b := text(t, callTool(t, cs, "inbox", nil)); strings.Contains(b, `"whole"`) {
		t.Errorf("a list with nothing cut says how to read it whole: %s", b)
	}
}

// send's refusals become the agent's next step, by the phrase each fix
// opens with (internal/server's sendErr, held there by TestRouteSendRefusals).
func TestExplainSendRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  *proto.Error
		want string
	}{
		{"too long", proto.Errf(proto.CodeInvalid, proto.FixShorten+" and send it again, or ask the server admin to raise message_bytes", "the message is 5000 bytes"),
			"shorten the text and call send again"},
		{"a secret", proto.Errf(proto.CodeInvalid, proto.FixMessageSecret+" and send it again; share a secret another way", "the message looks like it holds a secret"),
			"never send a secret: send the rest, naming where the secret is kept (a vault path or an environment variable) instead"},
		{"no target", proto.Errf(proto.CodeInvalid, proto.FixSendTo+"a session id, @admins, @harness:NAME, issue:ID or epic:ID", `"@humans" is no target`),
			sendToStep},
		{"its own session", proto.Errf(proto.CodeInvalid, proto.FixSendOther+"; `aries who` lists the sessions at work", "the target names only your own session"),
			sendToStep},
		{"too many", proto.Errf(proto.CodeInvalid, proto.FixSendFewer+", or ask the server admin to raise recipients_per_message", "the target names more than 50 sessions"),
			"the target names more sessions than one message may reach: send to a narrower one, such as a session id from who"},
		{"nobody at work", proto.Errf(proto.CodeNotFound, proto.FixCheckTarget+" with `aries who`", "no session at work has that id"),
			"no session the target names is at work now: call who to see who is, or comment on the issue instead"},
		{"no coordinators", proto.Errf(proto.CodeNotFound, proto.FixSendTo+"a session id instead (`aries who` lists the sessions at work); a project admin grants the role with `aries admin coordinator grant NAME`",
			"no live session holds the role @coordinators"),
			"nobody the role names is at work now: call who, and send to a session id instead; granting the role is a person's act"},
		{"no issue", proto.Errf(proto.CodeNotFound, "check the issue id with `aries show ID`, then send again", "issue ar-x not found"),
			"find the id with list or ready"},
		{"past the hour's cap", proto.Errf(proto.CodeBusy, proto.FixSendLater+": the cap counts the last hour", "you sent 120 messages in the last hour"),
			`you have sent as many messages as the server allows in an hour: do not send again now; comment on the issue instead, or tell the user, quoting the server: "send it later: the cap counts the last hour"`},
	} {
		if got := explain(tc.err).Fix; got != tc.want {
			t.Errorf("%s: fix = %q\nwant        %q", tc.name, got, tc.want)
		}
	}
}

// Each refusal of a subscription is worded as the agent's next call, by
// the phrase its fix opens with (internal/server's subscribeErr, held
// there by TestRouteSubscribe).
func TestExplainSubscribeRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  *proto.Error
		want string
	}{
		{"not a topic", proto.Errf(proto.CodeInvalid, proto.FixSubscribe+", such as issue:ID or epic:ID, and subscribe again", "@admins is not a topic"),
			"a topic is issue:ID or epic:ID, epic: only for an epic: correct it and call inbox with sub again"},
		{"no issue", proto.Errf(proto.CodeNotFound, proto.FixSubscribe+" whose issue exists (`aries show ID`), and subscribe again", "no issue ar-x"),
			"no such issue: check the id with show, then call inbox with sub again"},
		{"past the cap", proto.Errf(proto.CodeInvalid, proto.FixUnsubscribe+" no longer wanted first", "a session may hold 20 subscriptions"),
			"call inbox with unsub for topics you no longer need, then sub again"},
		{"no session", proto.Errf(proto.CodeInvalid, proto.FixReconnect+", which registers this session again", "session s-1 has not connected to this project"),
			"the server dropped this session after a long quiet spell, and its topics with it: tell the user to restart aries mcp, which registers it again, then call inbox with sub again"},
	} {
		if got := explain(tc.err).Fix; got != tc.want {
			t.Errorf("%s: fix = %q\nwant        %q", tc.name, got, tc.want)
		}
	}
}
