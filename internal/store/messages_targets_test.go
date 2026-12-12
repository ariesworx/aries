package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// targetWorld is a store with sessions of every kind a target can name:
// admins' sessions live and gone quiet, sessions under two harnesses, a
// second session of the sender's principal, and issues held, assigned
// and commented on, an epic with children and a grandchild among them.
type targetWorld struct {
	s                     *Store
	held, assigned, empty IssueID
	ownHeld               IssueID
	epic, task            IssueID
	// heldAssigned is held by carol and assigned to erin; goneHeld is
	// held by a session gone quiet; lapsed has a claim past its lease
	// that nothing reaped, and an assignee; handedOff has only a handoff
	// note on it.
	heldAssigned, goneHeld, lapsed, handedOff IssueID
}

var (
	bob2      = Actor{Principal: "bob", Session: "sess-b2", Machine: "laptop-b"}
	aliceGone = Actor{Principal: "alice", Session: "sess-a-old", Machine: "desktop"}
	danaGone  = Actor{Principal: "dana", Session: "sess-d-old", Machine: "laptop-d"}
)

func newTargetWorld(t *testing.T, lim Limits) targetWorld {
	t.Helper()
	clk := &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	s := openStore(t, newDSN(t), Options{Now: clk.now, Admins: []string{"alice"}, Limits: lim})
	ctx := t.Context()
	touch := func(a Actor, harness string) {
		t.Helper()
		if err := s.TouchAgent(ctx, a, harness); err != nil {
			t.Fatal(err)
		}
	}
	var w targetWorld
	w.s = s
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := s.w.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Sessions last seen past who's window are not live; one of them
	// holds an issue whose lease outlasts the window.
	touch(aliceGone, "claude-code")
	touch(danaGone, "cursor")
	w.goneHeld = mustCreate(t, s, NewIssue{Title: "held by a quiet session"}).ID
	if _, _, err := s.StartIssue(ctx, danaGone, w.goneHeld, 0, false); err != nil {
		t.Fatal(err)
	}
	clk.add(AgentActiveFor + time.Second)
	touch(alice, "")
	touch(alice2, "claude-code")
	touch(bob, "claude-code")
	touch(bob2, "claude-code")
	touch(carol, "cursor")
	touch(dana, "cursor")
	touch(erin, "codex")

	comment := func(a Actor, id IssueID) {
		t.Helper()
		if _, err := s.AddComment(ctx, a, id, "noted", ""); err != nil {
			t.Fatal(err)
		}
	}
	start := func(a Actor, id IssueID) {
		t.Helper()
		if _, _, err := s.StartIssue(ctx, a, id, 0, false); err != nil {
			t.Fatal(err)
		}
	}
	// held: carol holds it; dana and alice commented.
	w.held = mustCreate(t, s, NewIssue{Title: "held"}).ID
	start(carol, w.held)
	comment(dana, w.held)
	comment(alice, w.held)
	// assigned: nobody holds it; dana is its assignee; bob commented.
	w.assigned = mustCreate(t, s, NewIssue{Title: "assigned", Assignee: "dana"}).ID
	comment(bob, w.assigned)
	// empty: no claim, no assignee, no comment.
	w.empty = mustCreate(t, s, NewIssue{Title: "empty"}).ID
	// ownHeld: the sender's own session holds it, and nobody else is on it.
	w.ownHeld = mustCreate(t, s, NewIssue{Title: "mine"}).ID
	start(bob, w.ownHeld)
	// epic: alice commented on it; carol holds one child and commented on
	// the other, which dana is assigned; erin is assigned a grandchild.
	w.epic = mustCreate(t, s, NewIssue{Title: "epic", Type: TypeEpic}).ID
	comment(alice, w.epic)
	c1 := mustCreate(t, s, NewIssue{Title: "child one", ParentID: w.epic}).ID
	start(carol, c1)
	c2 := mustCreate(t, s, NewIssue{Title: "child two", ParentID: w.epic, Assignee: "dana"}).ID
	comment(carol, c2)
	mustCreate(t, s, NewIssue{Title: "grandchild", ParentID: c1, Assignee: "erin"})
	w.task = w.held
	// heldAssigned: carol holds it, and erin is its assignee all the same.
	w.heldAssigned = mustCreate(t, s, NewIssue{Title: "held and assigned"}).ID
	start(carol, w.heldAssigned)
	sql(`UPDATE issues SET assignee = 'erin' WHERE id = $1`, string(w.heldAssigned))
	// lapsed: carol's claim ran out and was not reaped; erin is assigned.
	w.lapsed = mustCreate(t, s, NewIssue{Title: "lapsed"}).ID
	start(carol, w.lapsed)
	sql(`UPDATE claims SET expires_at = $1 WHERE issue_id = $2`, clk.now().Add(-time.Second), string(w.lapsed))
	sql(`UPDATE issues SET assignee = 'erin' WHERE id = $1`, string(w.lapsed))
	// handedOff: erin took it and handed it off releasing it, which ends
	// the claim and the assignment and leaves the handoff note.
	w.handedOff = mustCreate(t, s, NewIssue{Title: "handed off"}).ID
	start(erin, w.handedOff)
	if _, err := s.HandoffIssue(ctx, erin, w.handedOff, 0, HandoffNote{Note: "over to you"}, true, "", nil); err != nil {
		t.Fatal(err)
	}
	return w
}

// recipientsOf lists the sessions that received the message whose body
// is text, as principal/session, sorted.
func recipientsOf(t *testing.T, s *Store, text string) []string {
	t.Helper()
	rows, err := s.r.QueryContext(t.Context(), `SELECT to_principal, to_session FROM inbox WHERE kind = $1 AND body = $2`,
		string(InboxMessage), text)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var p, sess string
		if err := rows.Scan(&p, &sess); err != nil {
			t.Fatal(err)
		}
		out = append(out, p+"/"+sess)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func sessionsOf(as ...Actor) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.Principal+"/"+a.Session)
	}
	slices.Sort(out)
	return out
}

// Each role and topic reaches the live sessions it names, each once,
// never the sender's own session, and never a session gone quiet.
func TestSendToTargets(t *testing.T) {
	t.Parallel()
	w := newTargetWorld(t, Limits{})
	for i, tc := range []struct {
		name string
		from Actor
		to   string
		want []Actor
	}{
		{"the admins' live sessions", bob, "@admins", []Actor{alice, alice2}},
		{"an admin's other sessions", alice, "@admins", []Actor{alice2}},
		{"a harness's live sessions", bob, "@harness:cursor", []Actor{carol, dana}},
		{"the sender's other session under the harness", bob, "@harness:claude-code", []Actor{alice2, bob2}},
		{"the holder and the commenters' live sessions", bob, "issue:" + string(w.held), []Actor{carol, dana, alice, alice2}},
		{"the assignee when nobody holds it, and the sender's other session", bob, "issue:" + string(w.assigned), []Actor{dana, bob2}},
		{"the epic and its direct children, each session once", bob, "epic:" + string(w.epic), []Actor{alice, alice2, carol, dana}},
		{"the epic's sender is left out", carol, "epic:" + string(w.epic), []Actor{alice, alice2, dana}},
		{"a held issue's assignee is left out", bob, "issue:" + string(w.heldAssigned), []Actor{carol}},
		{"the holder's session even when it is not live", bob, "issue:" + string(w.goneHeld), []Actor{danaGone}},
		{"a lapsed claim falls back to the assignee", bob, "issue:" + string(w.lapsed), []Actor{erin}},
		{"a handoff note counts as a comment", bob, "issue:" + string(w.handedOff), []Actor{erin}},
	} {
		text := fmt.Sprintf("message %d", i)
		sent, err := w.s.Send(t.Context(), tc.from, tc.to, text)
		if err != nil {
			t.Errorf("%s: Send(%s) = %v", tc.name, tc.to, err)
			continue
		}
		want := sessionsOf(tc.want...)
		if got := recipientsOf(t, w.s, text); !slices.Equal(got, want) {
			t.Errorf("%s: %s reached %v, want %v", tc.name, tc.to, got, want)
		}
		if sent.Recipients != len(want) {
			t.Errorf("%s: Send(%s) reports %d recipients, want %d", tc.name, tc.to, sent.Recipients, len(want))
		}
	}
}

// @admins reaches the admins a server of many projects lists
// (Options.IsAdmin with ListAdmins) as well as Options.Admins, and still
// reaches them where IsAdmin alone is given.
func TestSendToAdminsListed(t *testing.T) {
	t.Parallel()
	isCarol := func(p string) bool { return p == "carol" }
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{"listed", Options{Admins: []string{"alice"}, IsAdmin: isCarol, ListAdmins: func() []string { return []string{"carol", "alice"} }}},
		{"IsAdmin alone", Options{Admins: []string{"alice"}, IsAdmin: isCarol}},
	} {
		s := openStore(t, newDSN(t), tc.opts)
		register(t, s, alice, bob, carol, dana)
		sent, err := s.Send(t.Context(), bob, "@admins", "to the admins")
		if got, want := recipientsOf(t, s, "to the admins"), sessionsOf(alice, carol); err != nil || sent.Recipients != 2 || !slices.Equal(got, want) {
			t.Errorf("%s: Send(@admins) = %+v, %v, reaching %v; want %v", tc.name, sent, err, got, want)
		}
	}
}

// What a role or topic is refused for, with its reason, and that a
// refusal delivers nothing.
func TestSendTargetRefusals(t *testing.T) {
	t.Parallel()
	w := newTargetWorld(t, Limits{})
	for _, tc := range []struct {
		name, to string
		reason   MessageReason
		want     error
		says     string
	}{
		{"an unknown role", "@humans", MessageTarget, ErrInvalid, "@admins, @coordinators, @harness:NAME"},
		{"coordinators, of whom there are none", "@coordinators", MessageNoCoordinator, ErrNotFound, "no coordinators"},
		{"a harness with no name", "@harness:", MessageTarget, ErrInvalid, "harness"},
		{"a harness name that cannot be", "@harness:Cursor", MessageTarget, ErrInvalid, "harness"},
		{"a harness nobody runs", "@harness:gemini-cli", MessageNoSession, ErrNotFound, "@harness:gemini-cli names no live session"},
		{"an issue id that cannot be", "issue:not an id", MessageTarget, ErrInvalid, "issue id"},
		{"an issue nobody made", "issue:tst-nope", MessageNoIssue, ErrNotFound, "no issue tst-nope"},
		{"an epic nobody made", "epic:tst-nope", MessageNoIssue, ErrNotFound, "no issue tst-nope"},
		{"an epic that is not one", "epic:" + string(w.task), MessageTarget, ErrInvalid, "not an epic"},
		{"an issue nobody is on", "issue:" + string(w.empty), MessageNoSession, ErrNotFound, "names no live session"},
		{"an issue only the sender's session holds", "issue:" + string(w.ownHeld), MessageOwnSession, ErrInvalid, "your own session"},
	} {
		_, err := w.s.Send(t.Context(), bob, tc.to, "hello "+tc.name)
		if !isReason(err, tc.reason) || !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: Send(%s) = %v, want reason %s, %v, saying %q", tc.name, tc.to, err, tc.reason, tc.want, tc.says)
		}
		if got := recipientsOf(t, w.s, "hello "+tc.name); len(got) != 0 {
			t.Errorf("%s: a refused send reached %v", tc.name, got)
		}
	}
}

// A role or topic naming more sessions than recipients_per_message is
// refused whole; one that names as many, counted once each, is sent.
func TestSendTargetRecipientsCap(t *testing.T) {
	t.Parallel()
	w := newTargetWorld(t, Limits{MessageRecipients: 4})
	// The epic names carol twice (a holder and a commenter): counted once.
	if sent, err := w.s.Send(t.Context(), bob, "epic:"+string(w.epic), "to four"); err != nil || sent.Recipients != 4 {
		t.Errorf("Send to the epic's four = %+v, %v; want four recipients", sent, err)
	}
	w2 := newTargetWorld(t, Limits{MessageRecipients: 1})
	_, err := w2.s.Send(t.Context(), bob, "@harness:cursor", "to two")
	if !isReason(err, MessageRecipients) || !strings.Contains(err.Error(), "more than 1 sessions") {
		t.Errorf("Send to two past a cap of one = %v, want reason recipients naming the count", err)
	}
	if got := recipientsOf(t, w2.s, "to two"); len(got) != 0 {
		t.Errorf("a refused send reached %v", got)
	}
}

// The sender's own session among a target's rows does not count toward
// the cap, nor hide one session past it: with a cap of two, the
// sender's session and two others is sent, and with three others it is
// refused. The sender's session sorts among the first rows read.
func TestSendTargetCapLeavesOutTheSender(t *testing.T) {
	t.Parallel()
	w := newTargetWorld(t, Limits{MessageRecipients: 2})
	ctx := t.Context()
	// claude-code: alice2, bob (the sender) and bob2.
	if sent, err := w.s.Send(ctx, bob, "@harness:claude-code", "own and two"); err != nil || sent.Recipients != 2 {
		t.Errorf("Send to the sender's session and two others = %+v, %v; want two recipients", sent, err)
	}
	if err := w.s.TouchAgent(ctx, Actor{Principal: "erin", Session: "sess-e2", Machine: "laptop-e"}, "claude-code"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Send(ctx, bob, "@harness:claude-code", "own and three"); !isReason(err, MessageRecipients) {
		t.Errorf("Send to the sender's session and three others past a cap of two = %v, want reason recipients", err)
	}
	if got := recipientsOf(t, w.s, "own and three"); len(got) != 0 {
		t.Errorf("a refused send reached %v", got)
	}
}
