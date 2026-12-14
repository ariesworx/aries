package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func isSubscribeReason(err error, r SubscribeReason) bool {
	var se *SubscribeError
	return errors.As(err, &se) && se.Reason == r
}

func TestSubscribe(t *testing.T) {
	t.Parallel()
	w := newTargetWorld(t, Limits{})
	ctx := t.Context()
	got, err := w.s.Subscribe(ctx, erin, []string{"issue:" + string(w.empty), "epic:" + string(w.epic), "issue:" + string(w.empty)}, false)
	want := []string{"epic:" + string(w.epic), "issue:" + string(w.empty)}
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Subscribe = %v, %v; want %v", got, err, want)
	}
	// issue: and epic: name one subscription, to the issue.
	if got, err := w.s.Subscribe(ctx, erin, []string{"issue:" + string(w.epic)}, false); err != nil || !slices.Equal(got, want) {
		t.Fatalf("Subscribe again as issue: = %v, %v; want %v", got, err, want)
	}
	if got, err := w.s.Subscriptions(ctx, erin); err != nil || !slices.Equal(got, want) {
		t.Fatalf("Subscriptions = %v, %v; want %v", got, err, want)
	}
	// Another session of another principal has its own.
	if got, err := w.s.Subscriptions(ctx, dana); err != nil || len(got) != 0 {
		t.Fatalf("Subscriptions(dana) = %v, %v; want none", got, err)
	}
	got, err = w.s.Subscribe(ctx, erin, []string{"epic:" + string(w.epic), "issue:" + string(w.held)}, true)
	if want := []string{"issue:" + string(w.empty)}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("Subscribe drop = %v, %v; want %v", got, err, want)
	}
	// Subscribing is bookkeeping: it records no event.
	var n int
	if err := w.s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE principal = 'erin' AND op LIKE '%subscri%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("subscription events = %d, %v; want none", n, err)
	}
}

func TestSubscribeRefuses(t *testing.T) {
	t.Parallel()
	w := newTargetWorld(t, Limits{Subscriptions: 2})
	ctx := t.Context()
	stranger := Actor{Principal: "frank", Session: "sess-f", Machine: "laptop-f"}
	for _, tc := range []struct {
		name   string
		a      Actor
		topics []string
		reason SubscribeReason
	}{
		{"not a topic", erin, []string{"@admins"}, SubscribeTopic},
		{"a session id", erin, []string{"sess-b"}, SubscribeTopic},
		{"bad issue id", erin, []string{"issue:NOT AN ID"}, SubscribeTopic},
		{"empty", erin, []string{""}, SubscribeTopic},
		{"no issue", erin, []string{"issue:ar-zzzzzzzz"}, SubscribeNoIssue},
		{"epic of a task", erin, []string{"epic:" + string(w.held)}, SubscribeTopic},
		{"past the cap in one call", erin, []string{"issue:" + string(w.held), "issue:" + string(w.empty), "issue:" + string(w.assigned)}, SubscribeTooMany},
		{"no session", stranger, []string{"issue:" + string(w.held)}, SubscribeNoSession},
	} {
		_, err := w.s.Subscribe(ctx, tc.a, tc.topics, false)
		if !isSubscribeReason(err, tc.reason) {
			t.Errorf("%s: Subscribe = %v, want reason %s", tc.name, err, tc.reason)
		}
	}
	if _, err := w.s.Subscribe(ctx, erin, []string{"issue:ar-zzzzzzzz"}, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("no issue = %v, want ErrNotFound", err)
	}
	if _, err := w.s.Subscribe(ctx, erin, []string{"@admins"}, false); !errors.Is(err, ErrInvalid) {
		t.Errorf("not a topic = %v, want ErrInvalid", err)
	}
	// The cap counts the session's subscriptions after the change, so a
	// repeat is not counted twice and a third is refused whole.
	two := []string{"issue:" + string(w.held), "issue:" + string(w.empty)}
	if _, err := w.s.Subscribe(ctx, erin, two, false); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Subscribe(ctx, erin, two[:1], false); err != nil {
		t.Fatalf("a repeat at the cap = %v", err)
	}
	if _, err := w.s.Subscribe(ctx, erin, []string{"issue:" + string(w.assigned)}, false); !isSubscribeReason(err, SubscribeTooMany) {
		t.Fatalf("a third = %v, want too_many", err)
	}
	// Another session has a cap of its own.
	if _, err := w.s.Subscribe(ctx, dana, two, false); err != nil {
		t.Fatalf("another session = %v", err)
	}
	if got, _ := w.s.Subscriptions(ctx, erin); len(got) != 2 {
		t.Fatalf("after the refusal erin has %v", got)
	}
}

func TestSendReachesSubscribers(t *testing.T) {
	t.Parallel()
	clk := &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	s := openStore(t, newDSN(t), Options{Now: clk.now})
	ctx := t.Context()
	for _, a := range []Actor{bob, carol, dana, erin} {
		if err := s.TouchAgent(ctx, a, "claude-code"); err != nil {
			t.Fatal(err)
		}
	}
	epic := mustCreate(t, s, NewIssue{Title: "epic", Type: TypeEpic}).ID
	child := mustCreate(t, s, NewIssue{Title: "child", ParentID: epic}).ID
	other := mustCreate(t, s, NewIssue{Title: "other"}).ID
	sub := func(a Actor, topic string) {
		t.Helper()
		if _, err := s.Subscribe(ctx, a, []string{topic}, false); err != nil {
			t.Fatal(err)
		}
	}
	sub(carol, "epic:"+string(epic))
	sub(dana, "issue:"+string(child))
	sub(erin, "issue:"+string(other))
	// A subscriber need not be live: the subscription is its intent, and
	// ends with its session.
	clk.add(AgentActiveFor + time.Minute)
	if err := s.TouchAgent(ctx, bob, "claude-code"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		to   string
		want []string
	}{
		{"epic:" + string(epic), []string{"carol", "dana"}},
		{"issue:" + string(epic), []string{"carol"}},
		{"issue:" + string(child), []string{"dana"}},
		{"issue:" + string(other), []string{"erin"}},
	} {
		sent, err := s.Send(ctx, bob, tc.to, "PR 464 merged; merge main")
		if err != nil || sent.Recipients != len(tc.want) {
			t.Errorf("Send(%s) = %+v, %v; want %d recipients", tc.to, sent, err, len(tc.want))
			continue
		}
		for _, p := range tc.want {
			a := map[string]Actor{"carol": carol, "dana": dana, "erin": erin}[p]
			page, err := s.Inbox(ctx, a, false, 1)
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("Inbox(%s) = %+v, %v", p, page, err)
			}
			// A topic's message names the topic's issue.
			if it := page.Items[0]; it.Kind != InboxMessage || it.Issue == "" || it.Issue != IssueID(tc.to[len("issue:"):]) && "epic:"+string(it.Issue) != tc.to {
				t.Errorf("Send(%s) gave %s %+v", tc.to, p, it)
			}
		}
	}
	// The session ends: its row leaves the registry, and its
	// subscriptions go with it.
	if _, err := s.w.ExecContext(ctx, `DELETE FROM agents WHERE principal = 'erin'`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Subscriptions(ctx, erin); err != nil || len(got) != 0 {
		t.Fatalf("after the session ended: %v, %v", got, err)
	}
	if _, err := s.Send(ctx, bob, "issue:"+string(other), "anyone?"); !isReason(err, MessageNoSession) {
		t.Fatalf("Send to a topic whose subscriber ended = %v, want no_session", err)
	}
}

func TestSubscriptionsEndWithPrune(t *testing.T) {
	t.Parallel()
	// sessions_per_principal drops the least recently seen session, and
	// its subscriptions with it.
	clk := &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	s := openStore(t, newDSN(t), Options{Now: clk.now, Limits: Limits{Sessions: 1}})
	ctx := t.Context()
	if err := s.TouchAgent(ctx, alice, "claude-code"); err != nil {
		t.Fatal(err)
	}
	is := mustCreate(t, s, NewIssue{Title: "one"}).ID
	if _, err := s.Subscribe(ctx, alice, []string{"issue:" + string(is)}, false); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Minute)
	if err := s.TouchAgent(ctx, alice2, "claude-code"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Subscriptions(ctx, alice); err != nil || len(got) != 0 {
		t.Fatalf("a dropped session's subscriptions = %v, %v; want none", got, err)
	}
}

func TestInboxCountsMessages(t *testing.T) {
	t.Parallel()
	w := newTargetWorld(t, Limits{})
	ctx := t.Context()
	before, err := w.s.Inbox(ctx, erin, false, 0)
	if err != nil || before.Messages != 0 {
		t.Fatalf("Inbox before = %+v, %v; want no messages", before, err)
	}
	for range 2 {
		if _, err := w.s.Send(ctx, bob, erin.Session, "hello"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.s.AddComment(ctx, bob, w.held, "@erin look", ""); err != nil {
		t.Fatal(err)
	}
	page, err := w.s.Inbox(ctx, erin, false, 0)
	if err != nil || page.Unread != before.Unread+3 || page.Messages != 2 {
		t.Fatalf("Inbox = unread %d, messages %d, %v; want %d and 2", page.Unread, page.Messages, err, before.Unread+3)
	}
}
