package server

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// A message sent over the op reaches the session it names as an inbox
// item of kind message, from the sender, with its text.
func TestRouteSend(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	present(t, s, alice)
	got := mustCall[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: alice.Session, Text: "rebase on main first"})
	if got.ID == 0 || got.Recipients != 1 {
		t.Fatalf("send = %+v, want an id and one recipient", got)
	}
	in := mustCall[proto.InboxResult](t, s, alice, proto.OpInbox, proto.InboxArgs{})
	if len(in.Items) != 1 || in.Items[0].Kind != string(store.InboxMessage) || in.Items[0].From != "bob" ||
		in.Items[0].Body != "rebase on main first" || in.Items[0].Session != alice.Session || in.Items[0].ID != got.ID {
		t.Errorf("alice's inbox = %+v, want bob's message", in.Items)
	}
}

// present registers a's session, as its connection's hello does.
func present(t *testing.T, s *Server, a store.Actor) {
	t.Helper()
	if err := s.single.store.TouchSession(t.Context(), a, store.Client{}); err != nil {
		t.Fatal(err)
	}
}

// Each refusal of send has a code, and a fix that names the next step
// and opens with the proto.Fix phrase aries mcp reads it by.
func TestRouteSendRefusals(t *testing.T) {
	t.Parallel()
	s := newServerWith(t, Limits{Limits: store.Limits{MessageBytes: 30, MessagesPerHour: 2}})
	present(t, s, alice)
	present(t, s, bob)
	mustCall[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: alice.Session, Text: "one"})
	for _, tc := range []struct {
		name   string
		args   proto.SendArgs
		code   proto.Code
		fix    string
		phrase string
	}{
		{"too long", proto.SendArgs{To: alice.Session, Text: strings.Repeat("x", 31)}, proto.CodeInvalid, "message_bytes", proto.FixShorten},
		{"a secret", proto.SendArgs{To: alice.Session, Text: "AKIA" + "FAKEFAKEFAKEFAKE"}, proto.CodeInvalid, "remove the secret", proto.FixMessageSecret},
		{"nobody", proto.SendArgs{To: "sess-gone", Text: "hi"}, proto.CodeNotFound, "aries who", proto.FixCheckTarget},
		{"an unknown role", proto.SendArgs{To: "@humans", Text: "hi"}, proto.CodeInvalid, "@harness:NAME", proto.FixSendTo},
		{"its own session", proto.SendArgs{To: bob.Session, Text: "hi"}, proto.CodeInvalid, "another session", proto.FixSendOther},
		{"a role nobody holds", proto.SendArgs{To: "@harness:gemini-cli", Text: "hi"}, proto.CodeNotFound, "aries who", proto.FixCheckTarget},
		{"an issue nobody made", proto.SendArgs{To: "issue:tst-nope", Text: "hi"}, proto.CodeNotFound, "aries show", ""},
		{"no coordinators", proto.SendArgs{To: "@coordinators", Text: "hi"}, proto.CodeNotFound, "aries admin coordinator grant", proto.FixSendTo},
	} {
		_, e := call[proto.SendResult](t, s, bob, proto.OpSend, tc.args)
		if e == nil || e.Code != tc.code || !strings.Contains(e.Fix, tc.fix) || !hasPhrase(e.Fix, tc.phrase) {
			t.Errorf("%s: send = %+v, want code %s with a fix naming %q and opening %q", tc.name, e, tc.code, tc.fix, tc.phrase)
		}
	}
	mustCall[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: alice.Session, Text: "two"})
	if _, e := call[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: alice.Session, Text: "three"}); e == nil || e.Code != proto.CodeBusy ||
		!strings.Contains(e.Fix, "messages_per_hour") || !hasPhrase(e.Fix, proto.FixSendLater) {
		t.Errorf("third send = %+v, want busy with a fix naming messages_per_hour", e)
	}
}

// A target that names more sessions than one message may reach is
// refused whole, with a fix that opens with FixSendFewer.
func TestRouteSendTooMany(t *testing.T) {
	t.Parallel()
	s := newServerWith(t, Limits{Limits: store.Limits{MessageRecipients: 1}})
	// Session ids are the client's to name: two principals registered
	// under one id are two recipients.
	present(t, s, store.Actor{Principal: "alice", Session: "s-shared", Machine: "laptop"})
	present(t, s, store.Actor{Principal: "carol", Session: "s-shared", Machine: "desktop"})
	_, e := call[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: "s-shared", Text: "hi"})
	if e == nil || e.Code != proto.CodeInvalid || !hasPhrase(e.Fix, proto.FixSendFewer) {
		t.Errorf("send to two past a cap of one = %+v, want invalid opening %q", e, proto.FixSendFewer)
	}
}

// A session subscribes to a topic over the op subscribe, and a message
// to the topic reaches it, naming the topic's issue; the inbox counts
// it among the unread messages. Each refusal has a code and a fix that
// opens with the phrase aries mcp reads it by.
func TestRouteSubscribe(t *testing.T) {
	t.Parallel()
	s := newServerWith(t, Limits{Limits: store.Limits{Subscriptions: 1}})
	present(t, s, alice)
	present(t, s, bob)
	is := mustCall[proto.CreateResult](t, s, bob, proto.OpCreate, proto.CreateArgs{Title: "the topic"})
	other := mustCall[proto.CreateResult](t, s, bob, proto.OpCreate, proto.CreateArgs{Title: "another"})
	topic := "issue:" + is.ID
	got := mustCall[proto.SubscribeResult](t, s, alice, proto.OpSubscribe, proto.SubscribeArgs{Topics: []string{topic}})
	if len(got.Topics) != 1 || got.Topics[0] != topic {
		t.Fatalf("subscribe = %+v, want %s", got, topic)
	}
	if got := mustCall[proto.SubscribeResult](t, s, alice, proto.OpSubscribe, proto.SubscribeArgs{}); len(got.Topics) != 1 {
		t.Fatalf("subscribe with no topics = %+v, want the list", got)
	}
	sent := mustCall[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: topic, Text: "PR 464 merged; merge main"})
	if sent.Recipients != 1 {
		t.Fatalf("send to the topic = %+v, want alice alone", sent)
	}
	in := mustCall[proto.InboxResult](t, s, alice, proto.OpInbox, proto.InboxArgs{})
	if in.Messages != 1 || len(in.Items) == 0 || in.Items[0].Issue != is.ID || in.Items[0].Kind != string(store.InboxMessage) {
		t.Errorf("alice's inbox = %+v, want one message on %s", in, is.ID)
	}
	for _, tc := range []struct {
		name   string
		args   proto.SubscribeArgs
		code   proto.Code
		phrase string
	}{
		{"not a topic", proto.SubscribeArgs{Topics: []string{"@admins"}}, proto.CodeInvalid, proto.FixSubscribe},
		{"an epic that is not", proto.SubscribeArgs{Topics: []string{"epic:" + other.ID}}, proto.CodeInvalid, proto.FixSubscribe},
		{"no issue", proto.SubscribeArgs{Topics: []string{"issue:tst-nope"}}, proto.CodeNotFound, proto.FixSubscribe},
		{"past the cap", proto.SubscribeArgs{Topics: []string{"issue:" + other.ID}}, proto.CodeInvalid, proto.FixUnsubscribe},
	} {
		_, e := call[proto.SubscribeResult](t, s, alice, proto.OpSubscribe, tc.args)
		if e == nil || e.Code != tc.code || !hasPhrase(e.Fix, tc.phrase) {
			t.Errorf("%s: subscribe = %+v, want code %s with a fix opening %q", tc.name, e, tc.code, tc.phrase)
		}
	}
	// A session not in the registry is told to reconnect.
	gone := store.Actor{Principal: "carol", Session: "sess-gone", Machine: "laptop"}
	if _, e := call[proto.SubscribeResult](t, s, gone, proto.OpSubscribe, proto.SubscribeArgs{Topics: []string{topic}}); e == nil ||
		e.Code != proto.CodeInvalid || !hasPhrase(e.Fix, proto.FixReconnect) {
		t.Errorf("subscribe from a session not registered = %+v, want invalid opening %q", e, proto.FixReconnect)
	}
	got = mustCall[proto.SubscribeResult](t, s, alice, proto.OpSubscribe, proto.SubscribeArgs{Topics: []string{topic}, Drop: true})
	if len(got.Topics) != 0 {
		t.Fatalf("drop = %+v, want none", got)
	}
}

// A topic's subscribers past recipients_per_message are skipped, not
// refused, and the result counts them.
func TestRouteSendSkipsSubscribers(t *testing.T) {
	t.Parallel()
	s := newServerWith(t, Limits{Limits: store.Limits{MessageRecipients: 1}})
	is := mustCall[proto.CreateResult](t, s, bob, proto.OpCreate, proto.CreateArgs{Title: "the topic"})
	for _, a := range []store.Actor{alice, {Principal: "carol", Session: "sess-c", Machine: "laptop"}} {
		present(t, s, a)
		mustCall[proto.SubscribeResult](t, s, a, proto.OpSubscribe, proto.SubscribeArgs{Topics: []string{"issue:" + is.ID}})
	}
	got := mustCall[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: "issue:" + is.ID, Text: "PR 464 merged"})
	if got.Recipients != 1 || got.Skipped != 1 {
		t.Errorf("send = %+v, want one reached and one skipped", got)
	}
}
