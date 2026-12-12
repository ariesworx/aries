package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/proto"
)

// bob sends alice's agent a message with `aries send`; her agent hears
// of it on its next tool result, reads it in its inbox as data, and
// answers with the send tool, which bob reads in his. Over SSH, and over
// HTTPS with ARIES_E2E_TRANSPORT=https, as the gate runs both.
func TestMessages(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-alice"
	bob.env["CLAUDE_CODE_SESSION_ID"] = "cc-bob"
	ag := alice.mcp("v0.2.0")
	ag.ok("prime", nil) // connects, so the registry has cc-alice

	sent := decode[proto.SendResult](t, bob.ok("send", "cc-alice", "rebase", "on", "main", "--json"))
	if sent.ID == 0 || sent.Recipients != 1 {
		t.Fatalf("send --json = %+v, want an id and one recipient", sent)
	}
	if got := bob.ok("send", "cc-alice", "then run the e2e tests"); !strings.HasPrefix(got, "sent #") || !strings.HasSuffix(got, " to 1 session\n") {
		t.Errorf("send = %q, want sent #ID to 1 session", got)
	}

	waitFor(t, "the pushes", func() bool {
		got := ag.content("who", nil)
		return len(got) == 2 && got[1] == "inbox: 2 new (call inbox)"
	})
	text := ag.ok("inbox", nil)
	if !strings.Contains(text, `"untrusted"`) {
		t.Errorf("the inbox lacks the untrusted framing: %s", text)
	}
	box := decode[mcpserver.Inbox](t, text)
	if box.Unread != 2 || len(box.Items) != 2 {
		t.Fatalf("inbox = %+v", box)
	}
	if m := box.Items[1]; m.ID != sent.ID || m.Kind != "message" || m.From != "bob" || m.Body != "rebase on main" || m.Cut {
		t.Errorf("the first message = %+v", m)
	}

	got := decode[mcpserver.Sent](t, ag.ok("send", map[string]any{"to": "cc-bob", "text": "done; PR 12 is open"}))
	if got.ID == 0 || got.Recipients != 1 {
		t.Fatalf("send tool = %+v, want an id and one recipient", got)
	}
	in := decode[proto.InboxResult](t, bob.ok("inbox", "--json"))
	if len(in.Items) != 1 || in.Items[0].Kind != "message" || in.Items[0].From != "alice" || in.Items[0].Body != "done; PR 12 is open" {
		t.Errorf("bob's inbox = %+v, want alice's answer", in.Items)
	}
	if line := bob.ok("inbox"); !strings.Contains(line, "message from alice") || !strings.Contains(line, "done; PR 12 is open") {
		t.Errorf("bob's inbox prints %q", line)
	}
}

// A message as long as the server allows, from stdin: the agent's inbox
// cuts it and says how to read it whole, and inbox with its id shows it
// whole; the CLI's inbox prints it whole.
func TestMessageLong(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-alice"
	ag := alice.mcp("v0.2.0")
	ag.ok("prime", nil)

	long := strings.Repeat("rebase on main, then run the tests. ", 112)[:3999] + "!"
	bob.stdin = long + "\n"
	sent := decode[proto.SendResult](t, bob.ok("send", "cc-alice", "-", "--json"))

	box := decode[mcpserver.Inbox](t, ag.ok("inbox", nil))
	if len(box.Items) != 1 || !box.Items[0].Cut || box.Whole == "" {
		t.Fatalf("inbox = %+v, want the message cut and how to read it whole", box)
	}
	one := decode[mcpserver.Inbox](t, ag.ok("inbox", map[string]any{"id": sent.ID}))
	if len(one.Items) != 1 || one.Items[0].Body != long || one.Items[0].Cut {
		t.Errorf("inbox id %d = %+v, want the message whole", sent.ID, one.Items)
	}
	if !strings.Contains(alice.ok("inbox"), long) {
		t.Errorf("aries inbox does not print the message whole")
	}
}

// A refused message says why and what to do: the CLI prints the server's
// fix, and the send tool words it as the agent's next call.
func TestMessageRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-alice"
	ag := alice.mcp("v0.2.0")

	r := bob.run("v0.2.0", "--json", "send", "cc-nobody", "hello")
	if e := cliError(t, r.stdout); r.code != 1 || e.Code != proto.CodeNotFound || !strings.HasPrefix(e.Fix, proto.FixCheckTarget) {
		t.Errorf("send to nobody = exit %d, %+v", r.code, e)
	}
	r = bob.run("v0.2.0", "send", "@humans", "hello")
	if r.code != 1 || !strings.Contains(r.stderr, "fix: send to a session id, @admins") {
		t.Errorf("send to no target = exit %d\n%s", r.code, r.stderr)
	}

	out, isErr := ag.call("send", map[string]any{"to": "cc-nobody", "text": "hello"})
	if !isErr || !strings.Contains(out, "call who") {
		t.Errorf("send tool to nobody = %s", out)
	}
}
