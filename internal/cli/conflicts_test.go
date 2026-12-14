package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/outbox"
	"github.com/ariesworx/aries/internal/proto"
)

func TestPrintConflicts(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	c := proto.Conflict{ID: 3, Issue: "ar-a1", Field: "title", BaseRev: 4, Base: "Fix login", Mine: "Fix the login redirect",
		Theirs: "Fix login\nand logout", By: "alice", TheirsBy: "bob", TheirsAt: now.Add(-3 * time.Hour),
		ParkedAt: now.Add(-2 * time.Hour), Advice: "theirs is from bob, who holds the issue; take theirs"}
	proposed := c
	proposed.Proposal = &proto.Proposal{Choice: "text", Text: "Fix the login and logout redirects", Why: "keeps both", By: "agent-7"}
	tests := []struct {
		name string
		cs   []proto.Conflict
		next int64
		want string
	}{
		{"none", nil, 0, "no open conflicts\n"},
		{"one", []proto.Conflict{c}, 0, `#3 ar-a1 title: alice's update from rev 4, parked 2h ago, against bob's of 3h ago
  base:   Fix login
  mine:   Fix the login redirect
  theirs: Fix login\nand logout
  advice: theirs is from bob, who holds the issue; take theirs
resolve with ` + "`aries resolve N --mine|--theirs|--text TEXT|--accept`; `aries conflicts N` shows one whole" + `
`},
		{"a proposal, and more", []proto.Conflict{proposed}, 3, `#3 ar-a1 title: alice's update from rev 4, parked 2h ago, against bob's of 3h ago
  base:   Fix login
  mine:   Fix the login redirect
  theirs: Fix login\nand logout
  advice: theirs is from bob, who holds the issue; take theirs
  proposed by agent-7: text: Fix the login and logout redirects (keeps both)
more: ` + "`aries conflicts --after 3`" + `
resolve with ` + "`aries resolve N --mine|--theirs|--text TEXT|--accept`; `aries conflicts N` shows one whole" + `
`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			printConflicts(&b, proto.ConflictsResult{Conflicts: tc.cs, Next: tc.next}, now)
			if b.String() != tc.want {
				t.Errorf("printConflicts:\n%s\nwant:\n%s", b.String(), tc.want)
			}
		})
	}
}

// TestPrintConflict: one conflict, asked for by number, shows each side
// whole, on lines of its own.
func TestPrintConflict(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	resolved := now.Add(-time.Hour)
	c := proto.Conflict{ID: 3, Issue: "ar-a1", Field: "body", BaseRev: 4, Base: "one\ntwo", Mine: "one\ntwo, mine",
		Theirs: "one, theirs\ntwo", By: "alice", TheirsBy: "bob", TheirsAt: now.Add(-3 * time.Hour),
		ParkedAt: now.Add(-2 * time.Hour), Resolution: "theirs", ResolvedBy: "carol", ResolvedAt: &resolved}
	var b bytes.Buffer
	printConflict(&b, c, now)
	want := `#3 ar-a1 body: alice's update from rev 4, parked 2h ago, against bob's of 3h ago
resolved: theirs, by carol 1h ago
--- base (rev 4)
one
two
--- mine (alice)
one
two, mine
--- theirs (bob)
one, theirs
two
`
	if b.String() != want {
		t.Errorf("printConflict:\n%s\nwant:\n%s", b.String(), want)
	}
}

// TestShowSaysConflicts: show names an issue's open conflicts, and where
// to see them.
func TestShowSaysConflicts(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	printIssue(&b, proto.ShowResult{Issue: proto.Issue{ID: "ar-a1", Title: "t", Status: "open", Type: "task", Rev: 3},
		Conflicts: []proto.Conflict{{ID: 3, Field: "title"}, {ID: 4, Field: "body"}}})
	if want := "conflicts: 2 open (title, body): `aries conflicts ar-a1`\n"; !strings.Contains(b.String(), want) {
		t.Errorf("printIssue:\n%s\nwant a line %q", b.String(), want)
	}
}

func TestReplayLineParked(t *testing.T) {
	t.Parallel()
	got := replayLine(outbox.Report{Delivered: 3, Parked: 1})
	if want := "outbox: delivered 3 (1 parked conflicts for a person to resolve: `aries conflicts`)"; got != want {
		t.Errorf("replayLine = %q, want %q", got, want)
	}
}

// What waits for another kind of session is counted among what still
// waits, and said to be that session's to send.
func TestReplayLineElsewhere(t *testing.T) {
	t.Parallel()
	got := replayLine(outbox.Report{Delivered: 1, Pending: 2, Elsewhere: 2})
	if want := "outbox: delivered 1, 2 still waiting (2 of them queued in another kind of session, which alone sends them) (see `aries outbox`)"; got != want {
		t.Errorf("replayLine = %q, want %q", got, want)
	}
}

// An update that held a field with an open conflict says so, naming the
// conflict and the person's command.
func TestParkedLine(t *testing.T) {
	t.Parallel()
	got := parkedLine(proto.ParkedField{Field: "title", Conflict: 7})
	if want := "title held: conflict 7 is open, your value kept as its proposal; a person resolves it (aries resolve 7)"; got != want {
		t.Errorf("parkedLine = %q, want %q", got, want)
	}
	if got := parkedLine(proto.ParkedField{Field: "ti\x1btle", Conflict: 1}); strings.ContainsRune(got, '\x1b') {
		t.Errorf("parkedLine printed a control character: %q", got)
	}
}

// A write kept as a comment, because the issue moved on while it waited,
// is delivered, and the line says so and where to read why.
func TestReplayLineKept(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rep  outbox.Report
		want string
	}{
		{outbox.Report{Delivered: 2, Kept: 1},
			"outbox: delivered 2 (1 kept as a comment, as the issue moved on while it waited: `aries inbox` says why)"},
		{outbox.Report{Delivered: 3, Parked: 1, Kept: 1},
			"outbox: delivered 3 (1 parked conflicts for a person to resolve: `aries conflicts`; 1 kept as a comment, as the issue moved on while it waited: `aries inbox` says why)"},
	} {
		if got := replayLine(tc.rep); got != tc.want {
			t.Errorf("replayLine(%+v) = %q, want %q", tc.rep, got, tc.want)
		}
	}
}
