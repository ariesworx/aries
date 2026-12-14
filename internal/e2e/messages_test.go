package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/mcpserver"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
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
		return len(got) == 2 && got[1] == "inbox: 2 new, 2 messages (call inbox)"
	})
	text := ag.ok("inbox", nil)
	if !strings.Contains(text, `"untrusted"`) {
		t.Errorf("the inbox lacks the untrusted framing: %s", text)
	}
	box := decode[mcpserver.Inbox](t, text)
	if box.Unread != 2 || box.Messages != 2 || len(box.Items) != 2 {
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

// An agent subscribes to an epic with the inbox tool's sub; a
// coordinator's one notice to the epic's topic reaches it, naming the
// epic, and its next tool result counts the message. prime names its
// topics. aries subscribe lists, adds and drops a session's topics.
func TestSubscriptions(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-alice"
	bob.env["CLAUDE_CODE_SESSION_ID"] = "cc-bob"
	epic := strings.TrimSpace(bob.ok("create", "Release v1.0.0", "-t", "epic"))
	child := strings.TrimSpace(bob.ok("create", "Write the notes", "--parent", epic))
	ag := alice.mcp("v0.2.0")
	ag.ok("prime", nil)

	box := decode[mcpserver.Inbox](t, ag.ok("inbox", map[string]any{"sub": []any{"epic:" + epic}}))
	if box.Topics == nil || len(*box.Topics) != 1 || (*box.Topics)[0] != "epic:"+epic {
		t.Fatalf("inbox sub = %+v, want the epic's topic", box)
	}
	sent := decode[proto.SendResult](t, bob.ok("send", "epic:"+epic, "PR 464 merged; merge main if you touch internal/guard", "--json"))
	if sent.Recipients != 1 {
		t.Fatalf("send to the epic = %+v, want alice's session", sent)
	}
	waitFor(t, "the push", func() bool {
		got := ag.content("who", nil)
		return len(got) == 2 && got[1] == "inbox: 1 new, 1 message (call inbox)"
	})
	box = decode[mcpserver.Inbox](t, ag.ok("inbox", nil))
	if box.Messages != 1 || len(box.Items) != 1 || box.Items[0].Issue != epic || box.Items[0].From != "bob" {
		t.Fatalf("inbox = %+v, want bob's notice on %s", box, epic)
	}
	if p := decode[mcpserver.Prime](t, ag.ok("prime", nil)); p.Messages != 1 || len(p.Topics) != 1 || p.Topics[0] != "epic:"+epic {
		t.Errorf("prime = %+v, want one message and the epic's topic", p)
	}

	if got := bob.ok("subscribe"); got != "no topics\n" {
		t.Errorf("subscribe with none = %q", got)
	}
	if got := bob.ok("subscribe", "issue:"+child); got != "issue:"+child+"\n" {
		t.Errorf("subscribe = %q", got)
	}
	if got := decode[proto.SubscribeResult](t, bob.ok("subscribe", "--json")); len(got.Topics) != 1 {
		t.Errorf("subscribe --json = %+v", got)
	}
	if got := bob.ok("subscribe", "--drop", "issue:"+child); got != "no topics\n" {
		t.Errorf("subscribe --drop = %q", got)
	}
	if e := bob.refused(proto.CodeInvalid, "subscribe", "@admins"); !strings.HasPrefix(e.Fix, proto.FixSubscribe) {
		t.Errorf("subscribe to a role = %+v, want the fix", e)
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

// A message to @coordinators reaches the live sessions of the project's
// coordinators, from the send tool and from aries send; with none, the
// tool tells the agent to send to a session id instead.
func TestMessageCoordinators(t *testing.T) {
	t.Parallel()
	w := adminWorld(t)
	w.member("bob", project, store.RoleMember)
	w.member("carol", project, store.RoleMember)
	dana, bob, carol := w.newUser("dana", ""), w.newUser("bob", ""), w.newUser("carol", "")
	bob.env["CLAUDE_CODE_SESSION_ID"] = "cc-bob"
	carol.env["CLAUDE_CODE_SESSION_ID"] = "cc-carol"
	coordinator, worker := bob.mcp("v0.2.0"), carol.mcp("v0.2.0")
	coordinator.ok("prime", nil)

	out, isErr := worker.call("send", map[string]any{"to": "@coordinators", "text": "PR 12 is open"})
	if !isErr || !strings.Contains(out, "send to a session id") {
		t.Errorf("send to @coordinators with none = %s", out)
	}

	dana.ok("admin", "coordinator", "grant", "bob")
	if got := decode[mcpserver.Sent](t, worker.ok("send", map[string]any{"to": "@coordinators", "text": "PR 12 is open"})); got.Recipients != 1 {
		t.Errorf("send tool to @coordinators = %+v, want bob's session", got)
	}
	if got := decode[proto.SendResult](t, carol.ok("send", "@coordinators", "CI is green", "--json")); got.Recipients != 1 {
		t.Errorf("aries send @coordinators = %+v, want bob's session", got)
	}
	box := decode[mcpserver.Inbox](t, coordinator.ok("inbox", nil))
	if len(box.Items) != 2 || box.Items[0].Body != "CI is green" || box.Items[1].Body != "PR 12 is open" || box.Items[1].From != "carol" {
		t.Errorf("the coordinator's inbox = %+v", box.Items)
	}
}

// A message whose answer is lost with the connection was delivered, and
// aries send says it may have been and not to send it again; one that
// never reached the server, which was away, says to send it when the
// server answers. Neither is queued.
func TestMessageLostOrUnsent(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-alice"
	alice.ok("who") // registers cc-alice

	w.dropReplyTo(proto.OpSend)
	r := bob.run("v0.2.0", "send", "cc-alice", "rebase on main")
	if r.code != 1 || !strings.Contains(r.stderr, "it may have been delivered") || !strings.Contains(r.stderr, "do not send it again") ||
		strings.Contains(r.stderr, "run it again") {
		t.Errorf("send whose answer was lost = exit %d\n%s", r.code, r.stderr)
	}
	in := decode[proto.InboxResult](t, alice.ok("inbox", "--json"))
	if len(in.Items) != 1 || in.Items[0].Body != "rebase on main" {
		t.Errorf("alice's inbox = %+v, want the message the server applied", in.Items)
	}

	w.stop()
	r = bob.run("v0.2.0", "send", "cc-alice", "then run the tests")
	if r.code != 1 || !strings.Contains(r.stderr, "this was not queued for later") || !strings.Contains(r.stderr, "run it again when the server answers") ||
		strings.Contains(r.stderr, "may have been delivered") {
		t.Errorf("send with the server away = exit %d\n%s", r.code, r.stderr)
	}
	w.start()
	if out := bob.ok("outbox"); !strings.Contains(out, "bob's outbox is empty") {
		t.Errorf("a send was queued:\n%s", out)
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
	if r.code != 1 || !strings.Contains(r.stderr, "fix: send to a session id, @admins, @coordinators,") {
		t.Errorf("send to no target = exit %d\n%s", r.code, r.stderr)
	}

	out, isErr := ag.call("send", map[string]any{"to": "cc-nobody", "text": "hello"})
	if !isErr || !strings.Contains(out, "call who") {
		t.Errorf("send tool to nobody = %s", out)
	}
}
