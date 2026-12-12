package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// A take across harnesses. Cloud harnesses share one principal, so
// start --take would take a claim a live session of another harness
// still holds. When the holder was seen within the lease and the
// harnesses differ, a client that can send a reason (Actor.EnforceTake)
// is refused unless Actor.TakeReason says why. The session that lost
// the claim is then refused its next change of the issue. A client that
// cannot send a reason is not refused the take. The same harness, a
// session that has not been seen within the lease, and a lapsed claim
// stay as they were.

// takeBy is what a claim.take records of the session taking it, and,
// when it displaces a live session of another harness, of that take.
type takeBy struct {
	holderHarness string
	takerHarness  string
	reason        string
	// fence says the displaced session may not change the issue while
	// this taker holds it.
	fence bool
}

// takerPhrase names who took a claim, with the harness when it is known:
// "alice/s-2" or "alice/s-2 (cursor)".
func takerPhrase(a Actor, n *takeBy) string {
	s := a.Principal + "/" + a.Session
	if n != nil && n.takerHarness != "" {
		s += " (" + n.takerHarness + ")"
	}
	return s
}

// takeAfter is a claim.take event's after state: the epoch, and the
// taker's session and harness when this attempt learned them.
func takeAfter(w *wtx, c claimRow) map[string]any {
	after := map[string]any{"epoch": c.Epoch, "expires_at": c.ExpiresAt}
	n := w.takeBy
	if n == nil {
		return after
	}
	after["session"] = w.actor.Session
	if n.takerHarness != "" {
		after["harness"] = n.takerHarness
	}
	if n.fence {
		after["fenced"] = true
		if n.reason != "" {
			after["reason"] = n.reason
		}
	}
	return after
}

// prepareTake notes the taker's harness for the claim.take this attempt
// is about to write, and refuses a take of a live claim another harness
// holds when the actor must give a reason and did not. c is the claim
// before the take. A renewal does not reach here. A first take only
// notes the harness.
func (w *wtx) prepareTake(ctx context.Context, c claimRow, take bool) error {
	if err := w.checkTakeReason(); err != nil {
		return err
	}
	taker, err := readSession(ctx, w.tx, w.actor)
	if err != nil {
		return err
	}
	note := &takeBy{takerHarness: taker.known.Harness}
	if c.Holder.Principal != "" {
		holder, err := readSession(ctx, w.tx, c.Holder)
		if err != nil {
			return err
		}
		note.holderHarness = holder.known.Harness
		live := c.active(w.now) && seenWithinLease(holder.seen, c.ClaimedAt, c.ExpiresAt, w.now)
		if take && c.Holder.Principal == w.actor.Principal && note.holderHarness != note.takerHarness && live {
			note.fence = true
			if w.actor.EnforceTake && w.actor.TakeReason == "" {
				return &CourtesyError{ID: c.Issue, Holder: c.Holder, Harness: note.holderHarness}
			}
			note.reason = w.actor.TakeReason
		}
	}
	w.takeBy = note
	return nil
}

// checkTakeReason refuses a reason that is not one line of safe text.
// An empty reason is the absence of one, which is not invalid.
func (w *wtx) checkTakeReason() error {
	if w.actor.TakeReason == "" {
		return nil
	}
	return checkLine("reason", w.actor.TakeReason, maxReason, true)
}

// seenWithinLease reports whether a session last seen at seen counts as
// live for a claim held from claimed until expires, read at now. A
// session with no registry row has a zero seen and is not live. The
// lease is how long the claim was given; a renewal lengthens it.
func seenWithinLease(seen, claimed, expires, now time.Time) bool {
	if seen.IsZero() {
		return false
	}
	lease := expires.Sub(claimed)
	if lease < MinLease {
		lease = MinLease
	}
	age := now.Sub(seen)
	return age >= 0 && age < lease
}

// readSession reads a's session, or an empty row when it was never seen.
func readSession(ctx context.Context, q querier, a Actor) (sessionRow, error) {
	row, err := readAgent(ctx, q, a)
	if errors.Is(err, sql.ErrNoRows) {
		return sessionRow{}, nil
	}
	return row, err
}

// fenceLost refuses w's actor a change of c when the claim.take that
// holds c now displaced that session across harnesses. Another session
// of the principal is not the one that lost it, and is allowed, as is
// a take this rule did not fence.
func (w *wtx) fenceLost(ctx context.Context, c claimRow) error {
	var before, after []byte
	err := w.tx.QueryRowContext(ctx, `SELECT before_state, after_state FROM events
  WHERE target = $1 AND op = $2 ORDER BY seq DESC LIMIT 1`, string(c.Issue), string(OpClaimTake)).Scan(&before, &after)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("claim take on %s: %w", c.Issue, err)
	}
	before, after = w.names.shownState(before), w.names.shownState(after)
	var aft map[string]any
	if len(after) == 0 || json.Unmarshal(after, &aft) != nil {
		return nil
	}
	fenced, _ := aft["fenced"].(bool)
	epoch, _ := aft["epoch"].(float64)
	if !fenced || int64(epoch) != c.Epoch {
		return nil
	}
	var bef map[string]any
	if len(before) == 0 || json.Unmarshal(before, &bef) != nil {
		return nil
	}
	h, _ := bef["holder"].(map[string]any)
	principal, _ := h["principal"].(string)
	session, _ := h["session"].(string)
	if principal != w.actor.Principal || session != w.actor.Session {
		return nil
	}
	harness, _ := aft["harness"].(string)
	return &LostClaimError{ID: c.Issue, Taker: c.Holder, Harness: harness}
}
