package store

import (
	"errors"
	"testing"
	"time"
)

// @coordinators reaches the live sessions of the project's coordinators,
// from the config's list and the daemon's, each once, but the sender's
// own; a session not seen within who's window is not live.
func TestSendToCoordinators(t *testing.T) {
	t.Parallel()
	c := &clock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}
	var listed []string
	s := openStore(t, newDSN(t), Options{Now: c.now, Coordinators: []string{"alice"},
		ListCoordinators: func() []string { return listed }})
	ctx := t.Context()
	stale := Actor{Principal: "carol", Session: "sess-old", Machine: "laptop-c"}
	register(t, s, stale)
	c.add(AgentActiveFor + time.Minute)
	register(t, s, alice)
	if _, err := s.Send(ctx, alice, "@coordinators", "hi"); !isReason(err, MessageOwnSession) {
		t.Errorf("only the sender's own session among them = %v; want own_session", err)
	}
	register(t, s, alice2, bob, carol)
	listed = []string{"carol", "alice"}
	sent, err := s.Send(ctx, bob, "@coordinators", "rebase onto main")
	if err != nil || sent.Recipients != 3 {
		t.Fatalf("Send(@coordinators) = %+v, %v; want alice's two sessions and carol's live one", sent, err)
	}
	for _, a := range []Actor{alice, alice2, carol} {
		if got := items(t, s, a); len(got) != 1 || got[0].kind != InboxMessage || got[0].from != "bob" {
			t.Errorf("%s/%s's inbox = %+v; want bob's message", a.Principal, a.Session, got)
		}
	}
	if got := items(t, s, stale); len(got) != 0 {
		t.Errorf("a session past who's window got %+v", got)
	}
	if got := items(t, s, bob); len(got) != 0 {
		t.Errorf("bob, who coordinates nothing, got %+v", got)
	}
	// alice2 sends: alice's other session and carol's get it, alice2 not.
	if sent, err := s.Send(ctx, alice2, "@coordinators", "done"); err != nil || sent.Recipients != 2 {
		t.Errorf("Send(@coordinators) from a coordinator = %+v, %v; want the other two", sent, err)
	}

	listed = nil
	none := openStore(t, newDSN(t), Options{})
	register(t, none, alice)
	if _, err := none.Send(ctx, alice, "@coordinators", "hi"); !isReason(err, MessageNoCoordinator) || !errors.Is(err, ErrNotFound) {
		t.Errorf("a project with no coordinator = %v; want no_coordinator, not found", err)
	}
	gone := openStore(t, newDSN(t), Options{Coordinators: []string{"carol"}})
	register(t, gone, alice)
	if _, err := gone.Send(ctx, alice, "@coordinators", "hi"); !isReason(err, MessageNoCoordinator) {
		t.Errorf("a coordinator with no live session = %v; want no_coordinator", err)
	}
}

// More live coordinators' sessions than recipients_per_message is
// refused whole, the sender's own not counted.
func TestSendToCoordinatorsCapped(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSN(t), Options{Coordinators: []string{"alice", "carol"}, Limits: Limits{MessageRecipients: 2}})
	register(t, s, alice, alice2, carol)
	if sent, err := s.Send(t.Context(), alice, "@coordinators", "hi"); err != nil || sent.Recipients != 2 {
		t.Errorf("two others at a cap of 2 = %+v, %v; want both", sent, err)
	}
	if _, err := s.Send(t.Context(), bob, "@coordinators", "hi"); !isReason(err, MessageRecipients) {
		t.Errorf("three at a cap of 2 = %v; want recipients", err)
	}
}

// A near miss of the role's name is no role, and is refused as one.
func TestSendCoordinatorsNearMiss(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSN(t), Options{Coordinators: []string{"alice"}})
	register(t, s, alice, bob)
	for _, to := range []string{"@coordinator", "@Coordinators", "@coordinators:alice"} {
		if _, err := s.Send(t.Context(), bob, to, "hi"); !isReason(err, MessageTarget) {
			t.Errorf("Send(%s) = %v; want target", to, err)
		}
	}
}
