package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// item is the part of an inbox item a test compares.
type item struct {
	to, session string
	kind        InboxKind
	issue       IssueID
	from        string
}

func items(t *testing.T, s *Store, a Actor) []item {
	t.Helper()
	page, err := s.Inbox(t.Context(), a, true, MaxInboxLimit)
	if err != nil {
		t.Fatalf("Inbox(%s/%s): %v", a.Principal, a.Session, err)
	}
	var out []item
	for _, it := range page.Items {
		out = append(out, item{it.To, it.Session, it.Kind, it.Issue, it.From})
	}
	slices.Reverse(out) // oldest first reads better in a table
	return out
}

// register puts principals in the agents registry, which is what makes a
// principal known to mentions.
func register(t *testing.T, s *Store, as ...Actor) {
	t.Helper()
	for _, a := range as {
		if err := s.TouchAgent(t.Context(), a, ""); err != nil {
			t.Fatal(err)
		}
	}
}

var (
	alice2 = Actor{Principal: "alice", Session: "sess-a2", Machine: "desktop"}
	carol  = Actor{Principal: "carol", Session: "sess-c", Machine: "laptop-c"}
)

// Each kind of inbox item is created by the change that causes it, for
// the principal (or session) it concerns, and never for the actor itself.
func TestInboxKinds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// do makes the change; it returns the issue the items name.
		do     func(t *testing.T, s *Store, clk *clock) IssueID
		reader Actor
		want   []item
	}{
		{
			name: "reaper expiry tells the losing session",
			do: func(t *testing.T, s *Store, clk *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				clk.add(DefaultLease + time.Second)
				if _, err := s.ReapClaims(t.Context()); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: alice,
			want:   []item{{"alice", "sess-a", InboxClaimLost, "", "ariesd"}},
		},
		{
			name: "takeover after expiry tells the losing session",
			do: func(t *testing.T, s *Store, clk *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				clk.add(DefaultLease + time.Second)
				mustStart(t, s, bob, is.ID)
				return is.ID
			},
			reader: alice,
			want:   []item{{"alice", "sess-a", InboxClaimLost, "", "bob"}},
		},
		{
			name: "a close after expiry tells the losing session, as the reaper would have",
			do: func(t *testing.T, s *Store, clk *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				clk.add(DefaultLease + time.Second)
				if _, err := s.CloseIssue(t.Context(), bob, is.ID, 0, "dup"); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: alice,
			want:   []item{{"alice", "sess-a", InboxClaimLost, "", "bob"}},
		},
		{
			name: "an update out of progress after expiry tells the losing session",
			do: func(t *testing.T, s *Store, clk *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				clk.add(DefaultLease + time.Second)
				is, err := s.GetIssue(t.Context(), is.ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.UpdateIssue(t.Context(), bob, is.ID, is.Rev, IssuePatch{Status: ptr(StatusBlocked)}); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: alice,
			want:   []item{{"alice", "sess-a", InboxClaimLost, "", "bob"}},
		},
		{
			name: "a release after expiry by the holder's own session is not news",
			do: func(t *testing.T, s *Store, clk *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				clk.add(DefaultLease + time.Second)
				if _, err := s.HandoffIssue(t.Context(), alice, is.ID, 1, HandoffNote{Note: "parked"}, true, "", nil); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: alice,
		},
		{
			name: "takeover by another session of the same principal",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				if _, _, err := s.StartIssue(t.Context(), alice2, is.ID, 0, true); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: alice,
			want:   []item{{"alice", "sess-a", InboxClaimLost, "", "alice"}},
		},
		{
			name: "the same session starting again loses nothing",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				mustStart(t, s, alice, is.ID)
				return is.ID
			},
			reader: alice,
		},
		{
			name: "update assigns another principal",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				up, err := s.UpdateIssue(t.Context(), alice, is.ID, is.Rev, IssuePatch{Assignee: ptr("bob")})
				if err != nil {
					t.Fatal(err)
				}
				// Assigning bob again, or editing another field, says nothing new.
				if _, err := s.UpdateIssue(t.Context(), alice, is.ID, up.Rev, IssuePatch{Assignee: ptr("bob"), Title: ptr("x")}); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: bob,
			want:   []item{{"bob", "", InboxAssigned, "", "alice"}},
		},
		{
			name: "create assigned to another principal",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				return mustCreate(t, s, NewIssue{Title: "work", Assignee: "bob"}).ID
			},
			reader: bob,
			want:   []item{{"bob", "", InboxAssigned, "", "alice"}},
		},
		{
			name: "assigning yourself is not news",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work", Assignee: "alice"})
				mustStart(t, s, alice, is.ID)
				return is.ID
			},
			reader: alice,
		},
		{
			name: "mention of a known principal, not of strangers, emails or yourself",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				register(t, s, bob)
				is := mustCreate(t, s, NewIssue{Title: "work"})
				if _, err := s.AddComment(t.Context(), alice, is.ID,
					"@bob, take a look. cc @carol (not known), alice@example.com and @alice; again @bob.", ""); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: bob,
			want:   []item{{"bob", "", InboxMention, "", "alice"}},
		},
		{
			name: "a handoff to a principal, who is not also told of the mention",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				register(t, s, bob, carol)
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				if _, err := s.HandoffIssue(t.Context(), alice, is.ID, 0, HandoffNote{Note: "over to @bob, ask @carol", HandoffFields: HandoffFields{To: "bob"}}, true, "", nil); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: bob,
			want:   []item{{"bob", "", InboxHandoff, "", "alice"}},
		},
		{
			name: "finish hands off",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				mustStart(t, s, alice, is.ID)
				if _, _, err := s.FinishIssue(t.Context(), alice, is.ID, 0, Finish{
					Handoff: HandoffNote{Note: "done; deploy next", HandoffFields: HandoffFields{State: HandoffDone, To: "bob"}}}); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: bob,
			want:   []item{{"bob", "", InboxHandoff, "", "alice"}},
		},
		{
			name: "a handoff to yourself is not news",
			do: func(t *testing.T, s *Store, _ *clock) IssueID {
				is := mustCreate(t, s, NewIssue{Title: "work"})
				if _, err := s.HandoffIssue(t.Context(), alice, is.ID, 0, HandoffNote{Note: "note to self", HandoffFields: HandoffFields{To: "alice"}}, false, "", nil); err != nil {
					t.Fatal(err)
				}
				return is.ID
			},
			reader: alice,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, clk := clockStore(t)
			id := tc.do(t, s, clk)
			for i := range tc.want {
				tc.want[i].issue = id
			}
			if got := items(t, s, tc.reader); !slices.Equal(got, tc.want) {
				t.Errorf("Inbox(%s) = %+v\nwant %+v", tc.reader.Principal, got, tc.want)
			}
			assertGapless(t, s)
		})
	}
}

func mustStart(t *testing.T, s *Store, a Actor, id IssueID) {
	t.Helper()
	if _, _, err := s.StartIssue(t.Context(), a, id, 0, false); err != nil {
		t.Fatalf("start %s as %s/%s: %v", id, a.Principal, a.Session, err)
	}
}

// An item is written with its cause or not at all: a change that fails,
// before or at commit, leaves no item and pushes nothing.
func TestInboxRollsBackWithItsCause(t *testing.T) {
	t.Parallel()
	s, _ := clockStore(t)
	ctx := t.Context()
	register(t, s, bob)
	w := s.Watch("bob", "sess-b")
	defer w.Close()
	is := mustCreate(t, s, NewIssue{Title: "work"})
	mustStart(t, s, alice, is.ID)

	// A finish whose discovered issue names a missing parent fails as a
	// whole, handoff item and all.
	_, _, err := s.FinishIssue(ctx, alice, is.ID, 0, Finish{
		Handoff:    HandoffNote{Note: "over to @bob", HandoffFields: HandoffFields{To: "bob"}},
		Discovered: []NewIssue{{Title: "orphan", ParentID: "tst-nope"}}})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("FinishIssue with a missing parent = %v, want ErrNotFound", err)
	}
	// A comment whose transaction fails at commit leaves no mention.
	s.beforeCommit = func(context.Context) error { return errors.New("injected commit failure") }
	_, err = s.AddComment(ctx, alice, is.ID, "@bob look", "")
	s.beforeCommit = nil
	if err == nil {
		t.Fatal("AddComment with a failing commit succeeded")
	}
	if got := items(t, s, bob); len(got) != 0 {
		t.Errorf("Inbox(bob) after failed changes = %+v, want none", got)
	}
	select {
	case <-w.Ready():
		got, _, over := w.Take()
		t.Errorf("failed changes pushed %+v (overflow %v)", got, over)
	default:
	}
	if h, err := s.LastHandoff(ctx, is.ID); err != nil || h != nil {
		t.Errorf("LastHandoff after a failed finish = %+v, %v; want none", h, err)
	}
}

func TestInboxListAndAck(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	ctx := t.Context()
	register(t, s, alice)
	a := mustCreate(t, s, NewIssue{Title: "a"})
	b := mustCreate(t, s, NewIssue{Title: "b"})
	// One item for alice's session, two for alice anywhere.
	mustStart(t, s, alice, a.ID)
	clk.add(DefaultLease + time.Second)
	mustStart(t, s, bob, a.ID)
	if _, err := s.CreateIssue(ctx, bob, NewIssue{Title: "c", Assignee: "alice"}); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Second)
	if _, err := s.AddComment(ctx, bob, b.ID, "@alice "+strings.Repeat("long ", 100), ""); err != nil {
		t.Fatal(err)
	}

	page, err := s.Inbox(ctx, alice, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	kinds := func(p InboxPage) []InboxKind {
		var out []InboxKind
		for _, it := range p.Items {
			out = append(out, it.Kind)
		}
		return out
	}
	if want := []InboxKind{InboxMention, InboxAssigned, InboxClaimLost}; !slices.Equal(kinds(page), want) || page.Unread != 3 {
		t.Fatalf("Inbox(alice) = %v, %d unread; want %v newest first, 3 unread", kinds(page), page.Unread, want)
	}
	if m := page.Items[0]; len(m.Body) > InboxBodyMax+len("…") || !strings.HasPrefix(m.Body, "@alice long") || m.Issue != b.ID ||
		m.From != "bob" || m.At.IsZero() || m.ReadAt != nil {
		t.Errorf("mention item = %+v, want a cut body naming %s from bob", m, b.ID)
	}
	// Another session sees the principal's items, not the first session's.
	other, err := s.Inbox(ctx, alice2, false, 0)
	if err != nil || !slices.Equal(kinds(other), []InboxKind{InboxMention, InboxAssigned}) {
		t.Fatalf("Inbox(alice2) = %v, %v; want the two principal-wide items", kinds(other), err)
	}
	if lim, err := s.Inbox(ctx, alice, false, 1); err != nil || len(lim.Items) != 1 || lim.Unread != 3 {
		t.Fatalf("Inbox(limit 1) = %+v, %v; want one item and 3 unread", lim, err)
	}

	// bob cannot ack alice's items; alice acks one, then the rest.
	if n, err := s.AckInbox(ctx, bob, []int64{page.Items[0].ID}, false); err != nil || n != 0 {
		t.Fatalf("AckInbox(bob, alice's item) = %d, %v; want 0", n, err)
	}
	seq := lastSeq(t, s)
	if n, err := s.AckInbox(ctx, alice, []int64{page.Items[0].ID}, false); err != nil || n != 1 {
		t.Fatalf("AckInbox(one) = %d, %v; want 1", n, err)
	}
	if lastSeq(t, s) != seq {
		t.Error("ack recorded an event; reading mail is not history")
	}
	if p, _ := s.Inbox(ctx, alice, false, 0); p.Unread != 2 || len(p.Items) != 2 {
		t.Fatalf("after one ack: %d unread, %d items; want 2, 2", p.Unread, len(p.Items))
	}
	if p, _ := s.Inbox(ctx, alice, true, 0); len(p.Items) != 3 || p.Items[0].ReadAt == nil {
		t.Fatalf("Inbox(all) = %+v; want 3 items, the first read", p.Items)
	}
	// Alice's ack is hers. The other session still has both principal-wide
	// items, and cannot see the session item.
	if p, _ := s.Inbox(ctx, alice2, false, 0); p.Unread != 2 || !slices.Equal(kinds(p), []InboxKind{InboxMention, InboxAssigned}) {
		t.Fatalf("Inbox(alice2) after alice's ack = %v, %d unread; want the mention and the assignment", kinds(p), p.Unread)
	}
	if n, err := s.AckInbox(ctx, alice2, nil, true); err != nil || n != 2 {
		t.Fatalf("AckInbox(alice2, all) = %d, %v; want 2 (alice2 cannot see alice's session item)", n, err)
	}
	if n, err := s.AckInbox(ctx, alice, nil, true); err != nil || n != 2 {
		t.Fatalf("AckInbox(alice, all) = %d, %v; want 2", n, err)
	}
	if p, _ := s.Inbox(ctx, alice, false, 0); p.Unread != 0 || len(p.Items) != 0 {
		t.Fatalf("after ack all: %+v", p)
	}

	for _, tc := range []struct {
		name string
		ids  []int64
		all  bool
	}{
		{"nothing to ack", nil, false},
		{"ids and all", []int64{1}, true},
		{"bad id", []int64{0}, false},
		{"too many", make([]int64, MaxInboxLimit+1), false},
	} {
		if _, err := s.AckInbox(ctx, alice, tc.ids, tc.all); !errors.Is(err, ErrInvalid) {
			t.Errorf("AckInbox(%s) = %v, want ErrInvalid", tc.name, err)
		}
	}
	if _, err := s.Inbox(ctx, alice, false, MaxInboxLimit+1); !errors.Is(err, ErrInvalid) {
		t.Errorf("Inbox(limit too big) = %v, want ErrInvalid", err)
	}
}

// Migration 0006 adds inbox_acks and leaves a principal-wide read_at
// read for every session. Replaying it on a schema that already holds
// such a row does not reopen that mail.
func TestMigrateInboxAcks(t *testing.T) {
	t.Parallel()
	dsn := newDSN(t)
	s := openStore(t, dsn, Options{})
	ctx := t.Context()
	register(t, s, alice)
	is := mustCreate(t, s, NewIssue{Title: "old"})
	if _, err := s.AddComment(ctx, bob, is.ID, "@alice before", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.ExecContext(ctx, `UPDATE inbox SET read_at = NOW() WHERE to_principal = 'alice'`); err != nil {
		t.Fatal(err)
	}
	// Back to the schema before 0006: undo it and every migration after
	// it, newest first, so that opening the store runs them again.
	var version int
	if err := s.w.QueryRowContext(ctx, `SELECT version FROM schema_migrations WHERE name = '0006_inbox_acks'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP TABLE subscriptions`,                              // 0012
		`DROP INDEX events_idem_kept`,                           // 0011
		`DROP INDEX events_op_principal_at`,                     // 0007
		`ALTER TABLE inbox ALTER COLUMN body TYPE VARCHAR(512)`, // 0007
		`DROP TABLE inbox_acks`,                                 // 0006
	} {
		if _, err := s.w.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.w.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= $1`, version); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, dsn, Options{})
	for _, a := range []Actor{alice, alice2} {
		p, err := s.Inbox(ctx, a, true, 0)
		if err != nil || p.Unread != 0 || len(p.Items) != 1 || p.Items[0].ReadAt == nil {
			t.Fatalf("Inbox(%s) after migration = %+v, %v; want the old read still read", a.Session, p, err)
		}
	}
}

// An acknowledgement is the session's, for a person and for an agent.
// Another session of the same principal still sees the item, a second
// ack of the same session marks nothing, and a read_at left by an older
// server stays read for every session.
func TestInboxAckIsPerSession(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	ctx := t.Context()
	register(t, s, alice)
	is := mustCreate(t, s, NewIssue{Title: "shared"})
	if _, err := s.AddComment(ctx, bob, is.ID, "@alice both harnesses", ""); err != nil {
		t.Fatal(err)
	}
	page, err := s.Inbox(ctx, alice, false, 0)
	if err != nil || page.Unread != 1 || len(page.Items) != 1 {
		t.Fatalf("Inbox(alice) = %+v, %v; want one unread mention", page, err)
	}
	id := page.Items[0].ID

	person := alice
	person.Kind = KindPerson
	seq := lastSeq(t, s)
	if n, err := s.AckInbox(ctx, person, []int64{id}, false); err != nil || n != 1 {
		t.Fatalf("AckInbox(person) = %d, %v; want 1", n, err)
	}
	if n, err := s.AckInbox(ctx, person, []int64{id}, false); err != nil || n != 0 {
		t.Fatalf("AckInbox(same session again) = %d, %v; want 0", n, err)
	}
	if lastSeq(t, s) != seq {
		t.Fatal("ack recorded an event; reading mail is not history")
	}
	if n, err := s.AckInbox(ctx, person, nil, true); err != nil || n != 0 || lastSeq(t, s) != seq {
		t.Fatalf("AckInbox(all, already read) = %d, %v; want 0 and no event", n, err)
	}

	other := alice2
	other.Kind = KindAgent
	got, err := s.Inbox(ctx, other, true, 0)
	if err != nil || got.Unread != 1 || len(got.Items) != 1 || got.Items[0].ID != id || got.Items[0].ReadAt != nil {
		t.Fatalf("Inbox(other session) = %+v, %v; want the mention unread", got, err)
	}
	own, err := s.Inbox(ctx, person, true, 0)
	if err != nil || own.Unread != 0 || len(own.Items) != 1 || own.Items[0].ReadAt == nil {
		t.Fatalf("Inbox(acker, all) = %+v, %v; want the mention read", own, err)
	}
	if n, err := s.AckInbox(ctx, other, []int64{id}, false); err != nil || n != 1 {
		t.Fatalf("AckInbox(agent session) = %d, %v; want 1", n, err)
	}
	if p, err := s.Inbox(ctx, other, false, 0); err != nil || p.Unread != 0 || len(p.Items) != 0 {
		t.Fatalf("Inbox(other) after its ack = %+v, %v; want nothing unread", p, err)
	}

	// A row an older server marked read (read_at, no session ack) stays
	// read for every session, including one that has not connected before.
	if _, err := s.AddComment(ctx, bob, is.ID, "@alice already read", ""); err != nil {
		t.Fatal(err)
	}
	legacy, err := s.Inbox(ctx, alice, false, 0)
	if err != nil || len(legacy.Items) != 1 {
		t.Fatalf("Inbox before the legacy read = %+v, %v", legacy, err)
	}
	legacyID := legacy.Items[0].ID
	readAt := clk.now().UTC()
	if _, err := s.w.ExecContext(ctx, `UPDATE inbox SET read_at = $1 WHERE id = $2`, readAt, legacyID); err != nil {
		t.Fatal(err)
	}
	fresh := Actor{Principal: "alice", Session: "sess-new", Machine: "phone", Kind: KindPerson}
	for _, a := range []Actor{alice, alice2, fresh} {
		p, err := s.Inbox(ctx, a, true, 0)
		if err != nil {
			t.Fatal(err)
		}
		var item *InboxItem
		for i := range p.Items {
			if p.Items[i].ID == legacyID {
				item = &p.Items[i]
			}
		}
		// The two sessions that acked the first mention have nothing
		// unread. A session that has not still has that mention. The
		// legacy item is read for all three.
		wantUnread := 0
		if a.Session == fresh.Session {
			wantUnread = 1
		}
		if item == nil || item.ReadAt == nil || p.Unread != wantUnread {
			t.Fatalf("Inbox(%s) = %+v, %v; want the legacy item read and %d unread", a.Session, p, err, wantUnread)
		}
		if n, err := s.AckInbox(ctx, a, []int64{legacyID}, false); err != nil || n != 0 {
			t.Fatalf("AckInbox(%s, legacy) = %d, %v; want 0", a.Session, n, err)
		}
	}

	// A session ack does not set the principal-wide read, so the cap
	// keeps counting only items nobody has read. Two acked items and a
	// new one stay under a cap of 2 for the session that has not acked.
	capped := openStore(t, newDSN(t), Options{Limits: Limits{InboxUnread: 2, Notices: 10}})
	register(t, capped, alice)
	issue := mustCreate(t, capped, NewIssue{Title: "cap"})
	for _, body := range []string{"@alice one", "@alice two"} {
		if _, err := capped.AddComment(ctx, bob, issue.ID, body, ""); err != nil {
			t.Fatal(err)
		}
	}
	mine, err := capped.Inbox(ctx, alice, false, 0)
	if err != nil || mine.Unread != 2 {
		t.Fatalf("Inbox before the cap = %+v, %v", mine, err)
	}
	if n, err := capped.AckInbox(ctx, alice, nil, true); err != nil || n != 2 {
		t.Fatalf("AckInbox(all) = %d, %v; want 2", n, err)
	}
	if _, err := capped.AddComment(ctx, bob, issue.ID, "@alice three", ""); err != nil {
		t.Fatal(err)
	}
	still, err := capped.Inbox(ctx, alice2, false, 0)
	if err != nil || still.Unread != 3 {
		t.Fatalf("Inbox(other) under the cap = %+v, %v; want 3 unread", still, err)
	}
	for _, it := range still.Items {
		if it.ReadAt != nil {
			t.Errorf("item %d was marked read for every session", it.ID)
		}
	}

	// A session ack and a principal-wide read are both reads for the keep
	// window: past it the items are gone, which bounds the table.
	clk.add(31 * 24 * time.Hour)
	n, err := s.Prune(ctx, 7*24*time.Hour, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if n.Inbox != 2 {
		t.Errorf("Prune removed %d items, want the session-acked mention and the legacy read", n.Inbox)
	}
	if p, err := s.Inbox(ctx, alice, true, 0); err != nil || len(p.Items) != 0 {
		t.Fatalf("Inbox after Prune = %+v, %v; want nothing", p, err)
	}
}

// The keep window starts at the first ack. A later ack, such as a new
// session's ack --all, does not extend the item, and the item's ack rows
// go with it.
func TestInboxKeepStartsAtTheFirstAck(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	ctx := t.Context()
	register(t, s, alice)
	is := mustCreate(t, s, NewIssue{Title: "keep"})
	if _, err := s.AddComment(ctx, bob, is.ID, "@alice held", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := s.AckInbox(ctx, alice, nil, true); err != nil || n != 1 {
		t.Fatalf("first ack = %d, %v; want 1", n, err)
	}
	clk.add(20 * 24 * time.Hour)
	if n, err := s.AckInbox(ctx, alice2, nil, true); err != nil || n != 1 {
		t.Fatalf("later ack = %d, %v; want 1", n, err)
	}
	// 31 days after the first ack, 11 after the second. The keep is 30
	// days, so only the first ack is past it.
	clk.add(11 * 24 * time.Hour)
	n, err := s.Prune(ctx, 7*24*time.Hour, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if n.Inbox != 1 {
		t.Fatalf("Prune removed %d, want the item; a later ack must not extend it", n.Inbox)
	}
	if p, err := s.Inbox(ctx, alice2, true, 0); err != nil || len(p.Items) != 0 {
		t.Fatalf("Inbox after Prune = %+v, %v; want the item gone", p, err)
	}
	var acks int
	if err := s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbox_acks`).Scan(&acks); err != nil || acks != 0 {
		t.Fatalf("inbox_acks = %d, %v; want the rows deleted with the item", acks, err)
	}
}

// A watch receives each new item for its principal and session as it is
// committed; its bounded queue overflows instead of blocking the writer.
func TestWatch(t *testing.T) {
	t.Parallel()
	// More notices than one sender may send a minute by default, so the
	// queue can overflow.
	s := openStore(t, newDSN(t), Options{Limits: Limits{Notices: 2 * WatchQueue}})
	ctx := t.Context()
	register(t, s, bob)
	wb := s.Watch("bob", "sess-b")
	defer wb.Close()
	wa := s.Watch("alice", "sess-a")
	defer wa.Close()

	is := mustCreate(t, s, NewIssue{Title: "work"})
	if _, err := s.AddComment(ctx, alice, is.ID, "@bob one", ""); err != nil {
		t.Fatal(err)
	}
	<-wb.Ready()
	got, _, over := wb.Take()
	if over || len(got) != 1 || got[0].Kind != InboxMention || got[0].ID == 0 || got[0].Issue != is.ID {
		t.Fatalf("Take() = %+v, %v; want one mention with its id", got, over)
	}
	select {
	case <-wa.Ready():
		t.Errorf("alice's watch got bob's item")
	default:
	}

	// More items than the queue holds: the watch says it overflowed, once,
	// and gets nothing more until replaced.
	for range WatchQueue + 1 {
		if _, err := s.AddComment(ctx, alice, is.ID, "@bob again", ""); err != nil {
			t.Fatal(err)
		}
	}
	<-wb.Ready()
	if got, _, over := wb.Take(); !over || len(got) != 0 {
		t.Fatalf("Take() after overflow = %d items, overflow %v; want none and true", len(got), over)
	}
	if _, err := s.AddComment(ctx, alice, is.ID, "@bob after", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wb.Ready():
		got, _, over := wb.Take()
		t.Fatalf("an overflowed watch got %d items (overflow %v)", len(got), over)
	default:
	}
	w2 := s.Watch("bob", "other-session")
	defer w2.Close()
	if _, err := s.AddComment(ctx, alice, is.ID, "@bob fresh", ""); err != nil {
		t.Fatal(err)
	}
	<-w2.Ready()
	if got, _, over := w2.Take(); over || len(got) != 1 {
		t.Fatalf("a new watch Take() = %+v, %v; want one item", got, over)
	}
	w2.Close()
	if _, err := s.AddComment(ctx, alice, is.ID, "@bob closed", ""); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := w2.Take(); len(got) != 0 {
		t.Fatalf("a closed watch got %+v", got)
	}
}

// Structured handoff fields are stored with the note and returned by
// LastHandoff; each is checked against a strict pattern.
func TestStructuredHandoff(t *testing.T) {
	t.Parallel()
	s, _ := clockStore(t)
	ctx := t.Context()
	is := mustCreate(t, s, NewIssue{Title: "work"})
	mustStart(t, s, alice, is.ID)
	f := HandoffFields{State: HandoffPartial, Next: "wire the CLI", Branch: "feature/tst-ab12-work",
		Worktree: "/home/alice/src/work", To: "bob"}
	if _, err := s.HandoffIssue(ctx, alice, is.ID, 0, HandoffNote{Note: "half done", HandoffFields: f}, false, "", nil); err != nil {
		t.Fatal(err)
	}
	h, err := s.LastHandoff(ctx, is.ID)
	if err != nil || h == nil || h.Body != "half done" || h.Author != "alice" || h.HandoffFields != f {
		t.Fatalf("LastHandoff = %+v, %v; want the note with %+v", h, err, f)
	}
	// A later plain handoff has no fields of its own.
	if _, err := s.HandoffIssue(ctx, alice, is.ID, 0, HandoffNote{Note: "later"}, false, "", nil); err != nil {
		t.Fatal(err)
	}
	if h, err := s.LastHandoff(ctx, is.ID); err != nil || h.Body != "later" || h.HandoffFields != (HandoffFields{}) {
		t.Fatalf("LastHandoff after a plain note = %+v, %v", h, err)
	}

	bad := []struct {
		name string
		h    HandoffNote
	}{
		{"unknown state", HandoffNote{Note: "n", HandoffFields: HandoffFields{State: "maybe"}}},
		{"next with a newline", HandoffNote{Note: "n", HandoffFields: HandoffFields{Next: "a\nb"}}},
		{"next too long", HandoffNote{Note: "n", HandoffFields: HandoffFields{Next: strings.Repeat("x", 501)}}},
		{"branch like an option", HandoffNote{Note: "n", HandoffFields: HandoffFields{Branch: "-D"}}},
		{"branch with a space", HandoffNote{Note: "n", HandoffFields: HandoffFields{Branch: "a b"}}},
		{"branch too long", HandoffNote{Note: "n", HandoffFields: HandoffFields{Branch: strings.Repeat("b", 256)}}},
		{"worktree with a control character", HandoffNote{Note: "n", HandoffFields: HandoffFields{Worktree: "/tmp/\x1b[2J"}}},
		{"worktree too long", HandoffNote{Note: "n", HandoffFields: HandoffFields{Worktree: "/" + strings.Repeat("w", 1024)}}},
		{"to who is not a principal", HandoffNote{Note: "n", HandoffFields: HandoffFields{To: "Bob Smith"}}},
		{"invalid UTF-8", HandoffNote{Note: "n", HandoffFields: HandoffFields{Next: "\xff"}}},
		{"fields without a note", HandoffNote{HandoffFields: HandoffFields{State: HandoffDone}}},
	}
	seq := lastSeq(t, s)
	for _, tc := range bad {
		if _, err := s.HandoffIssue(ctx, alice, is.ID, 0, tc.h, false, "", nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("HandoffIssue(%s) = %v, want ErrInvalid", tc.name, err)
		}
		if _, _, err := s.FinishIssue(ctx, alice, is.ID, 0, Finish{Handoff: tc.h}); !errors.Is(err, ErrInvalid) {
			t.Errorf("FinishIssue(%s) = %v, want ErrInvalid", tc.name, err)
		}
	}
	if lastSeq(t, s) != seq {
		t.Error("refused handoffs wrote events")
	}
}

// The reaper's claim.lost tells the session that held the claim to start
// the issue again before writing to it: a stalled `aries mcp` session
// stops renewing (docs/design/idle-claims.md), and when it resumes, the
// issue is most likely still free.
func TestReapClaimLostSaysStartAgain(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	is := mustCreate(t, s, NewIssue{Title: "work"})
	mustStart(t, s, alice, is.ID)
	clk.add(DefaultLease + time.Second)
	if _, err := s.ReapClaims(t.Context()); err != nil {
		t.Fatal(err)
	}
	page, err := s.Inbox(t.Context(), alice, true, MaxInboxLimit)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Kind != InboxClaimLost {
		t.Fatalf("Inbox(alice) = %+v, want one claim.lost", page.Items)
	}
	if b := page.Items[0].Body; !strings.Contains(b, "lease expired") || !strings.Contains(b, "start it again before writing to it") {
		t.Errorf("claim.lost body %q does not say to start it again before writing", b)
	}
}
