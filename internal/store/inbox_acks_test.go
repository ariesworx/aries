package store

import (
	"fmt"
	"testing"
	"time"
)

// ackRows counts the inbox_acks rows.
func ackRows(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.r.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM inbox_acks`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Sessions are the client's to name, so a loop of new sessions each
// acking every item must not grow inbox_acks without end (rule 18). The
// ack that reaches acks_per_item marks the item read for every session,
// as of its first ack, and deletes its ack rows: an item never holds as
// many rows as the cap.
func TestAcksPerItemCap(t *testing.T) {
	t.Parallel()
	const items, sessions = 5, 40
	for _, cap := range []int{1, 2, 7} {
		t.Run(fmt.Sprintf("cap %d", cap), func(t *testing.T) {
			t.Parallel()
			clk := &clock{t: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)}
			s := openStore(t, newDSN(t), Options{Now: clk.now, Limits: Limits{AcksPerItem: cap}})
			ctx := t.Context()
			register(t, s, alice)
			is := mustCreate(t, s, NewIssue{Title: "acks"})
			for i := range items {
				if _, err := s.AddComment(ctx, bob, is.ID, fmt.Sprintf("@alice %d", i), ""); err != nil {
					t.Fatal(err)
				}
			}
			first := clk.now().UTC()
			// None of these sessions is in the agents registry, so each
			// sees what it has not acked itself.
			for i := range sessions {
				a := Actor{Principal: "alice", Session: fmt.Sprintf("s-%d", i), Machine: "loop"}
				n, err := s.AckInbox(ctx, a, nil, true)
				if err != nil {
					t.Fatalf("AckInbox(%s) = %v", a.Session, err)
				}
				// Each session acks every item until the cap's ack marks
				// them read for every session.
				want := items
				if i >= cap {
					want = 0
				}
				if n != want {
					t.Fatalf("AckInbox(%s) = %d, want %d", a.Session, n, want)
				}
				if got := ackRows(t, s); got > items*(cap-1) {
					t.Fatalf("after %d sessions inbox_acks has %d rows, past %d items × (cap %d − 1)", i+1, got, items, cap)
				}
				clk.add(time.Minute)
			}
			fresh := Actor{Principal: "alice", Session: "s-fresh", Machine: "loop"}
			p, err := s.Inbox(ctx, fresh, true, 0)
			if err != nil || p.Unread != 0 || len(p.Items) != items {
				t.Fatalf("Inbox(fresh) = %+v, %v; want %d items, none unread", p, err, items)
			}
			for _, it := range p.Items {
				if it.ReadAt == nil || !it.ReadAt.Equal(first) {
					t.Errorf("item %d read at %v, want the first ack's time %v", it.ID, it.ReadAt, first)
				}
			}
			// The keep window still starts at the first ack.
			clk.add(30*24*time.Hour - time.Duration(sessions)*time.Minute + time.Second)
			n, err := s.Prune(ctx, 7*24*time.Hour, 30*24*time.Hour)
			if err != nil || n.Inbox != items {
				t.Fatalf("Prune = %+v, %v; want the %d items gone 30 days after the first ack", n, err, items)
			}
		})
	}
}

// A session that starts after another session acked an item counts it
// read, as of that ack, and takes no ack row for it. Items acked after it
// started, and items nobody acked, stay unread for it. A session with no
// row in the agents registry has no start and sees what it has not acked.
func TestInboxNewSessionSeesEarlierAcksAsRead(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	ctx := t.Context()
	register(t, s, alice)
	is := mustCreate(t, s, NewIssue{Title: "handoffs"})
	if _, err := s.AddComment(ctx, bob, is.ID, "@alice acted on", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddComment(ctx, bob, is.ID, "@alice nobody read", ""); err != nil {
		t.Fatal(err)
	}
	page, err := s.Inbox(ctx, alice, false, 0)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("Inbox(alice) = %+v, %v", page, err)
	}
	acted, untouched := page.Items[1].ID, page.Items[0].ID
	acked := clk.now().UTC()
	if n, err := s.AckInbox(ctx, alice, []int64{acted}, false); err != nil || n != 1 {
		t.Fatalf("AckInbox(alice) = %d, %v", n, err)
	}

	clk.add(time.Hour)
	register(t, s, alice2)
	rows := ackRows(t, s)
	p, err := s.Inbox(ctx, alice2, true, 0)
	if err != nil || p.Unread != 1 || len(p.Items) != 2 {
		t.Fatalf("Inbox(new session) = %+v, %v; want 2 items, 1 unread", p, err)
	}
	for _, it := range p.Items {
		switch it.ID {
		case acted:
			if it.ReadAt == nil || !it.ReadAt.Equal(acked) {
				t.Errorf("acted-on item read at %v, want the earlier ack's %v", it.ReadAt, acked)
			}
		case untouched:
			if it.ReadAt != nil {
				t.Errorf("item nobody acked is read at %v for the new session", it.ReadAt)
			}
		}
	}
	if n, err := s.AckInbox(ctx, alice2, []int64{acted}, false); err != nil || n != 0 {
		t.Fatalf("AckInbox(new session, already read) = %d, %v; want 0", n, err)
	}
	if got := ackRows(t, s); got != rows {
		t.Fatalf("inbox_acks went from %d to %d rows; an item read before the session started takes no row", rows, got)
	}

	// An ack after the new session started leaves the item unread for it.
	clk.add(time.Minute)
	if n, err := s.AckInbox(ctx, alice, []int64{untouched}, false); err != nil || n != 1 {
		t.Fatalf("AckInbox(alice, later) = %d, %v", n, err)
	}
	if p, err := s.Inbox(ctx, alice2, false, 0); err != nil || p.Unread != 1 || len(p.Items) != 1 || p.Items[0].ID != untouched {
		t.Fatalf("Inbox(new session) after a later ack = %+v, %v; want the later-acked item unread", p, err)
	}

	// A session that never registered has no start.
	stranger := Actor{Principal: "alice", Session: "sess-unregistered", Machine: "phone"}
	if p, err := s.Inbox(ctx, stranger, false, 0); err != nil || p.Unread != 2 {
		t.Fatalf("Inbox(unregistered) = %+v, %v; want both unread", p, err)
	}
}
