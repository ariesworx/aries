package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// A live claim held under another harness is not taken by --take unless
// the client can send a reason and gives one. The session that lost it
// is told, and its next change is refused, naming the taker. The same
// harness, a lapsed claim, and a client that cannot send a reason are
// not refused the take.
func TestClaimCourtesy(t *testing.T) {
	t.Parallel()
	s, clk := clockStore(t)
	ctx := t.Context()

	holder := Actor{Principal: "alice", Session: "s-claude", Machine: "laptop-a", EnforceTake: true}
	cursor := Actor{Principal: "alice", Session: "s-cursor", Machine: "laptop-a", EnforceTake: true}
	again := Actor{Principal: "alice", Session: "s-claude-2", Machine: "laptop-a", EnforceTake: true}
	other := Actor{Principal: "alice", Session: "s-other", Machine: "laptop-a", EnforceTake: true}
	for _, a := range []struct {
		actor   Actor
		harness string
	}{
		{holder, "claude-code"},
		{cursor, "cursor"},
		{again, "claude-code"},
		{other, "codex"},
	} {
		if err := s.TouchAgent(ctx, a.actor, a.harness); err != nil {
			t.Fatal(err)
		}
	}

	live := mustCreate(t, s, NewIssue{Title: "live"})
	if _, _, err := s.StartIssue(ctx, holder, live.ID, 0, false); err != nil {
		t.Fatal(err)
	}

	if _, _, err := s.StartIssue(ctx, cursor, live.ID, 0, true); !errors.As(err, new(*CourtesyError)) {
		t.Fatalf("take of a live other harness = %v, want *CourtesyError", err)
	}
	var courtesy *CourtesyError
	if _, _, err := s.StartIssue(ctx, cursor, live.ID, 0, true); !errors.As(err, &courtesy) ||
		courtesy.Harness != "claude-code" || courtesy.Holder.Session != holder.Session || courtesy.Holder.Principal != "alice" {
		t.Fatalf("courtesy = %+v, %v", courtesy, err)
	}
	if c, err := s.ClaimOf(ctx, live.ID); err != nil || c == nil || c.Epoch != 1 || c.Holder.Session != holder.Session {
		t.Fatalf("claim after the refused take = %+v, %v; want alice/s-claude epoch 1", c, err)
	}

	// The same harness still takes a live claim with no reason.
	same := mustCreate(t, s, NewIssue{Title: "same harness"})
	if _, _, err := s.StartIssue(ctx, holder, same.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, c, err := s.StartIssue(ctx, again, same.ID, 0, true); err != nil || c.Epoch != 2 || c.Holder.Session != again.Session {
		t.Fatalf("same harness take = %+v, %v", c, err)
	}

	cursor.TakeReason = "the claude session is stuck"
	got, c, err := s.StartIssue(ctx, cursor, live.ID, 0, true)
	if err != nil || c.Epoch != 2 || c.Holder.Session != cursor.Session {
		t.Fatalf("forced take = %+v, %v", c, err)
	}
	page, err := s.Inbox(ctx, holder, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	var lost *InboxItem
	for i := range page.Items {
		it := &page.Items[i]
		if it.Kind == InboxClaimLost && it.Issue == live.ID {
			lost = it
		}
	}
	if lost == nil || lost.Session != holder.Session || lost.From != "alice" ||
		!strings.Contains(lost.Body, "alice/s-cursor (cursor)") {
		t.Fatalf("claim.lost = %+v, want it for %s naming alice/s-cursor (cursor)", lost, holder.Session)
	}

	if _, err := s.UpdateIssue(ctx, holder, live.ID, got.Rev, IssuePatch{Title: ptr("still mine")}); !errors.As(err, new(*LostClaimError)) {
		t.Fatalf("displaced session's update = %v, want *LostClaimError", err)
	}
	var lostClaim *LostClaimError
	if _, err := s.UpdateIssue(ctx, holder, live.ID, got.Rev, IssuePatch{Title: ptr("still mine")}); !errors.As(err, &lostClaim) ||
		lostClaim.Taker.Principal != "alice" || lostClaim.Taker.Session != cursor.Session || lostClaim.Harness != "cursor" {
		t.Fatalf("lost claim = %+v, %v", lostClaim, err)
	}
	if _, err := s.AddComment(ctx, holder, live.ID, "kept", ""); err != nil {
		t.Fatalf("a comment from the displaced session = %v", err)
	}
	cur, err := s.GetIssue(ctx, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateIssue(ctx, other, live.ID, cur.Rev, IssuePatch{Title: ptr("from another session")}); err != nil {
		t.Fatalf("another session of the principal updates = %v", err)
	}

	evs, err := s.History(ctx, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	var after []byte
	for _, e := range evs {
		if e.Op == OpClaimTake && e.Actor.Session == cursor.Session {
			after = e.After
		}
	}
	var state map[string]any
	if json.Unmarshal(after, &state) != nil || state["session"] != cursor.Session || state["harness"] != "cursor" || state["fenced"] != true ||
		state["reason"] != cursor.TakeReason {
		t.Fatalf("claim.take after = %s, want the taker's session, harness, reason and fenced", after)
	}

	// A reason that is not one line is invalid, and the claim stays.
	bad := cursor
	bad.TakeReason = "a reason\nwith a newline"
	fresh := mustCreate(t, s, NewIssue{Title: "bad reason"})
	if _, _, err := s.StartIssue(ctx, holder, fresh.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartIssue(ctx, bad, fresh.ID, 0, true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a reason with a newline = %v, want ErrInvalid", err)
	}

	// Once the lease has lapsed, another harness takes it with no reason.
	clk.add(DefaultLease + time.Second)
	lapsed := cursor
	lapsed.TakeReason = ""
	if _, c, err := s.StartIssue(ctx, lapsed, fresh.ID, 0, true); err != nil || c.Holder.Session != cursor.Session {
		t.Fatalf("take after the lease = %+v, %v", c, err)
	}

	// A client that cannot send a reason is not refused. The session
	// that lost the claim still is, on its next change. Touch again:
	// the clock moved, and a session is live only when it was seen
	// within the lease it holds now.
	if err := s.TouchAgent(ctx, holder, "claude-code"); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchAgent(ctx, cursor, "cursor"); err != nil {
		t.Fatal(err)
	}
	old := mustCreate(t, s, NewIssue{Title: "protocol 12"})
	if _, _, err := s.StartIssue(ctx, holder, old.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	legacy := cursor
	legacy.EnforceTake = false
	legacy.TakeReason = ""
	if _, _, err := s.StartIssue(ctx, legacy, old.ID, 0, true); err != nil {
		t.Fatalf("a client that cannot send a reason takes = %v", err)
	}
	held, err := s.GetIssue(ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateIssue(ctx, holder, old.ID, held.Rev, IssuePatch{Title: ptr("still mine")}); !errors.As(err, new(*LostClaimError)) {
		t.Fatalf("update after an old client's take = %v, want *LostClaimError", err)
	}
}

// seenWithinLease is the parenthetical in "live (seen within its lease)".
func TestSeenWithinLease(t *testing.T) {
	t.Parallel()
	claimed := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	expires := claimed.Add(15 * time.Minute)
	if !seenWithinLease(claimed, claimed, expires, claimed.Add(time.Minute)) {
		t.Fatal("seen at the claim, a minute on, want live")
	}
	if seenWithinLease(claimed, claimed, expires, claimed.Add(15*time.Minute)) {
		t.Fatal("seen a lease ago, want not live")
	}
	if seenWithinLease(time.Time{}, claimed, expires, claimed) {
		t.Fatal("never seen, want not live")
	}
}
