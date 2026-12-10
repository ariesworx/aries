package e2e

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/cli"
	"github.com/ariesworx/aries/internal/proto"
)

// TestClaimCourtesyAcrossHarnesses is two sessions of one principal, in
// two harnesses. A live holder keeps the claim against --take. --force
// with a reason takes it, the holder is told with claim.lost, and that
// session's next change is refused, naming who took it. History and who
// name the taker's harness and session.
func TestClaimCourtesyAcrossHarnesses(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	const principal = "worker"
	holder := &harnessSeat{name: "claude", session: "cc-holder-0001", harness: "claude-code",
		shell: map[string]string{"CLAUDE_CODE_SESSION_ID": "cc-holder-0001"}}
	taker := &harnessSeat{name: "grok", session: "bc-taker-0001", harness: "cursor", hook: "cursor",
		shell: map[string]string{"CURSOR_CONVERSATION_ID": "bc-taker-0001", "CURSOR_AGENT": "1"}}
	for _, s := range []*harnessSeat{holder, taker} {
		s.u = w.newUser(principal, "")
		s.prepare(t)
		s.runHook(t)
	}
	holder.issue = strings.TrimSpace(holder.u.ok("create", "Shared work"))
	holder.u.ok("start", holder.issue)

	refused := taker.u.run("v0.2.0", "start", holder.issue, "--take", "--json")
	e := cliError(t, refused.stdout)
	if refused.code != cli.ExitFailure || e.Code != proto.CodeConflict ||
		!strings.Contains(e.Fix, principal) || !strings.Contains(e.Fix, "claude-code") || !strings.Contains(e.Fix, holder.session) {
		t.Fatalf("--take of a live other harness: exit %d\n%s%s\nwant a conflict whose fix names %s, claude-code and %s",
			refused.code, refused.stdout, refused.stderr, principal, holder.session)
	}
	bare := taker.u.run("v0.2.0", "start", holder.issue, "--take", "--force")
	if bare.code != cli.ExitUsage || !strings.Contains(bare.stderr, "--reason") {
		t.Fatalf("--take --force without a reason: exit %d\n%s%s", bare.code, bare.stdout, bare.stderr)
	}
	if claim := heldClaim(t, holder.u, holder.issue); claim.Session != holder.session || claim.Epoch != 1 {
		t.Fatalf("after the refused takes, claim = %+v, want %s epoch 1", claim, holder.session)
	}

	taker.u.ok("start", holder.issue, "--take", "--force", "--reason", "the claude session is stuck")
	moved := heldClaim(t, taker.u, holder.issue)
	if moved.By != principal || moved.Session != taker.session || moved.Epoch != 2 {
		t.Fatalf("after the forced take, claim = %+v, want %s/%s epoch 2", moved, principal, taker.session)
	}
	lost := inboxItem(t, holder.u, "claim.lost", holder.issue)
	if lost.Session != holder.session || !strings.Contains(lost.Body, principal+"/"+taker.session+" (cursor)") {
		t.Fatalf("claim.lost = %+v, want session %s naming %s/%s (cursor)", lost, holder.session, principal, taker.session)
	}

	wrote := holder.u.run("v0.2.0", "update", holder.issue, "--title", "still mine", "--json")
	we := cliError(t, wrote.stdout)
	if wrote.code != cli.ExitFailure || we.Code != proto.CodeConflict ||
		!strings.Contains(we.Fix, principal) || !strings.Contains(we.Fix, "cursor") || !strings.Contains(we.Fix, taker.session) {
		t.Fatalf("the displaced session's update: exit %d\n%s%s\nwant a conflict whose fix names %s, cursor and %s",
			wrote.code, wrote.stdout, wrote.stderr, principal, taker.session)
	}
	if holder.u.ok("comment", holder.issue, "kept") == "" {
		t.Fatal("a comment from the displaced session produced no id")
	}

	hist := holder.u.ok("history", holder.issue)
	if !strings.Contains(hist, taker.session+" (cursor)") {
		t.Fatalf("history lacks the taker's session and harness:\n%s", hist)
	}
	events := decode[proto.HistoryResult](t, holder.u.ok("history", holder.issue, "--json"))
	var found bool
	for _, ev := range events.Events {
		if ev.Op == "claim.take" && ev.Session == taker.session && strings.Contains(string(ev.After), `"harness":"cursor"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("history JSON has no claim.take by %s naming cursor: %+v", taker.session, events.Events)
	}

	who := decode[proto.WhoResult](t, holder.u.ok("who", "--json"))
	var row *proto.Agent
	for i := range who.Agents {
		a := &who.Agents[i]
		if a.Principal == principal && a.Session == taker.session {
			row = a
		}
	}
	if row == nil || row.Harness != "cursor" || len(row.Claims) != 1 || row.Claims[0] != holder.issue {
		t.Fatalf("who taker = %+v, want cursor holding %s", row, holder.issue)
	}
	text := holder.u.ok("who")
	if !strings.Contains(text, principal+"/"+taker.session+" on laptop-test (cursor)") || !strings.Contains(text, holder.issue) {
		t.Fatalf("aries who lacks the taker's harness and session:\n%s", text)
	}
}
