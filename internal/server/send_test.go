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

// Each refusal of send has a code and a fix that names the next step.
func TestRouteSendRefusals(t *testing.T) {
	t.Parallel()
	s := newServerWith(t, Limits{Limits: store.Limits{MessageBytes: 30, MessagesPerHour: 2}})
	present(t, s, alice)
	mustCall[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: alice.Session, Text: "one"})
	for _, tc := range []struct {
		name string
		args proto.SendArgs
		code proto.Code
		fix  string
	}{
		{"too long", proto.SendArgs{To: alice.Session, Text: strings.Repeat("x", 31)}, proto.CodeInvalid, "message_bytes"},
		{"a secret", proto.SendArgs{To: alice.Session, Text: "AKIA" + "FAKEFAKEFAKEFAKE"}, proto.CodeInvalid, "remove the secret"},
		{"nobody", proto.SendArgs{To: "sess-gone", Text: "hi"}, proto.CodeNotFound, "aries who"},
		{"an unknown role", proto.SendArgs{To: "@humans", Text: "hi"}, proto.CodeInvalid, "@harness:NAME"},
		{"a role nobody holds", proto.SendArgs{To: "@harness:gemini-cli", Text: "hi"}, proto.CodeNotFound, "aries who"},
		{"an issue nobody made", proto.SendArgs{To: "issue:tst-nope", Text: "hi"}, proto.CodeNotFound, "aries show"},
	} {
		_, e := call[proto.SendResult](t, s, bob, proto.OpSend, tc.args)
		if e == nil || e.Code != tc.code || !strings.Contains(e.Fix, tc.fix) {
			t.Errorf("%s: send = %+v, want code %s with a fix naming %q", tc.name, e, tc.code, tc.fix)
		}
	}
	mustCall[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: alice.Session, Text: "two"})
	if _, e := call[proto.SendResult](t, s, bob, proto.OpSend, proto.SendArgs{To: alice.Session, Text: "three"}); e == nil || e.Code != proto.CodeBusy ||
		!strings.Contains(e.Fix, "messages_per_hour") {
		t.Errorf("third send = %+v, want busy with a fix naming messages_per_hour", e)
	}
}
