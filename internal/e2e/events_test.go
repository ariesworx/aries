package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// `aries events` reads the project's log by seq through the op events:
// a page with the log's epoch and head, each event an export's fields,
// another's message a stub; a later page starts after the seq given.
// Over SSH, and over HTTPS with ARIES_E2E_TRANSPORT=https, as the gate
// runs both.
func TestEvents(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, bob := w.newUser("alice", ""), w.newUser("bob", "")
	alice.env["CLAUDE_CODE_SESSION_ID"] = "cc-alice"
	ag := alice.mcp("v0.2.0")
	ag.ok("prime", nil) // connects, so the registry has cc-alice
	id := strings.TrimSpace(alice.ok("create", "an issue"))
	bob.ok("send", "cc-alice", "a message")

	page := decode[proto.EventsResult](t, alice.ok("events", "--json"))
	if len(page.Events) == 0 || len(page.Epoch) != 32 || page.Head != page.Events[len(page.Events)-1].Seq {
		t.Fatalf("events --json = %+v, want the log with its epoch and head", page)
	}
	var created, sent *proto.LogEvent
	for i, e := range page.Events {
		switch e.Op {
		case "issue.create":
			created = &page.Events[i]
		case "message.send":
			sent = &page.Events[i]
		}
	}
	if created == nil || created.Issue != id || created.TargetKind != "issue" || created.At == nil || created.Epoch != page.Epoch {
		t.Errorf("the create = %+v, want issue %s", created, id)
	}
	if sent == nil || sent.At != nil || sent.Principal != "" {
		t.Errorf("bob's message as alice reads the log = %+v, want a stub", sent)
	}

	after := decode[proto.EventsResult](t, alice.ok("events", "--after", "1", "--limit", "1", "--json"))
	if len(after.Events) != 1 || after.Events[0].Seq != 2 || after.Head != page.Head {
		t.Errorf("events --after 1 --limit 1 = %+v, want seq 2 and head %d", after, page.Head)
	}
	text := alice.ok("events")
	if !strings.HasPrefix(text, "epoch "+page.Epoch+"  head ") || !strings.Contains(text, "issue.create") || !strings.Contains(text, "(not shown)") {
		t.Errorf("events prints %q", text)
	}
}
