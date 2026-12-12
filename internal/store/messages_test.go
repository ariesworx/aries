package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// A message to a session is an inbox item for that session alone, from
// the sender, with the text whole: another session of the recipient's
// principal does not see it, the sender is told how many it reached,
// and the write records one message.send event that holds no text.
func TestSendToSession(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	register(t, s, alice, alice2, bob)
	// Longer than the 512 an item's body held before migration 0007.
	text := "the migration in " + strings.Repeat("ar-1 ", 790) + "is yours next"
	sent, err := s.Send(ctx, bob, alice2.Session, text)
	if err != nil {
		t.Fatalf("Send to %s: %v", alice2.Session, err)
	}
	if sent.Recipients != 1 || sent.ID == 0 {
		t.Errorf("Send = %+v, want one recipient and an id", sent)
	}
	page, err := s.Inbox(ctx, alice2, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("alice2's inbox = %+v, want the message", page.Items)
	}
	it := page.Items[0]
	if it.Kind != InboxMessage || it.From != "bob" || it.Session != alice2.Session || it.Body != text || it.Issue != "" {
		t.Errorf("item = %+v, want a message from bob to %s with the whole text", it, alice2.Session)
	}
	if got := items(t, s, alice); len(got) != 0 {
		t.Errorf("alice's other session sees %+v, want nothing", got)
	}
	var after string
	if err := s.r.QueryRowContext(ctx, `SELECT after_state FROM events WHERE op = $1 AND principal = $2`,
		string(OpMessageSend), s.names.stored("bob")).Scan(&after); err != nil {
		t.Fatalf("message.send event: %v", err)
	}
	if strings.Contains(after, "migration") {
		t.Errorf("message.send's after state %s holds the text", after)
	}
	var state struct {
		To         string `json:"to"`
		Recipients int    `json:"recipients"`
		Bytes      int    `json:"bytes"`
	}
	if err := json.Unmarshal([]byte(after), &state); err != nil || state.To != alice2.Session || state.Recipients != 1 || state.Bytes != len(text) {
		t.Errorf("message.send's after state = %s (%v), want to, recipients and bytes", after, err)
	}
}

// What Send refuses, and that a refusal writes nothing.
func TestSendRefuses(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSN(t), Options{Limits: Limits{MessageBytes: 40}})
	ctx := t.Context()
	register(t, s, alice, bob)
	for _, tc := range []struct {
		name, to, text string
		want           error
		says           string
	}{
		{"an empty text", alice.Session, "", ErrInvalid, "message must be 1-40 bytes"},
		{"only spaces", alice.Session, "   ", ErrInvalid, "message holds only whitespace"},
		{"only newlines", alice.Session, "\n\n", ErrInvalid, "message holds only whitespace"},
		{"a text over message_bytes", alice.Session, strings.Repeat("x", 41), ErrInvalid, "message must be 1-40 bytes"},
		{"a control character", alice.Session, "hi\x1b[2J", ErrInvalid, "UTF-8 without control"},
		{"a secret", alice.Session, "key AKIA" + "FAKEFAKEFAKEFAKE", ErrInvalid, "looks like it holds a secret"},
		{"no target", "", "hi", ErrInvalid, "to must be"},
		{"a session nobody has", "sess-nobody", "hi", ErrNotFound, "no session sess-nobody"},
		{"the sender's own session", bob.Session, "hi", ErrInvalid, "your own session"},
		{"an unknown role", "@humans", "hi", ErrInvalid, "@admins"},
		{"a role nobody holds", "@harness:codex", "hi", ErrNotFound, "names no live session"},
	} {
		_, err := s.Send(ctx, bob, tc.to, tc.text)
		if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: Send = %v, want %v saying %q", tc.name, err, tc.want, tc.says)
		}
	}
	if got := items(t, s, alice); len(got) != 0 {
		t.Errorf("refused sends delivered %+v", got)
	}
	var n int
	if err := s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE op = $1`, string(OpMessageSend)).Scan(&n); err != nil || n != 0 {
		t.Errorf("message.send events = %d (%v), want none", n, err)
	}
}

// messages_per_hour is the sender's: past it a send is refused as busy
// and delivers nothing, another sender is not held back, and an hour
// later the sender may send again. The notices limit never drops a
// message.
func TestSendPerHour(t *testing.T) {
	t.Parallel()
	clk := &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	s := openStore(t, newDSN(t), Options{Now: clk.now, Limits: Limits{MessagesPerHour: 12, Notices: 2}})
	ctx := t.Context()
	register(t, s, alice, bob, carol)
	for i := range 12 {
		if _, err := s.Send(ctx, bob, alice.Session, "hi"); err != nil {
			t.Fatalf("send %d: %v", i+1, err)
		}
		clk.add(time.Minute)
	}
	if got := items(t, s, alice); len(got) != 12 {
		t.Errorf("alice has %d items, want 12: notices_per_minute must not drop a message", len(got))
	}
	if _, err := s.Send(ctx, bob, alice.Session, "one more"); !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "12 messages an hour") {
		t.Errorf("13th send = %v, want ErrBusy naming the cap", err)
	}
	if got := items(t, s, alice); len(got) != 12 {
		t.Errorf("a refused send delivered: alice has %d items", len(got))
	}
	if _, err := s.Send(ctx, carol, alice.Session, "hi"); err != nil {
		t.Errorf("carol's send = %v, want her own allowance", err)
	}
	clk.add(48*time.Minute - time.Microsecond) // the first send is 1µs short of an hour old
	if _, err := s.Send(ctx, bob, alice.Session, "still"); !errors.Is(err, ErrBusy) {
		t.Errorf("send 1µs inside the hour = %v, want ErrBusy", err)
	}
	clk.add(time.Microsecond) // the first send is an hour old, and out of the window
	if _, err := s.Send(ctx, bob, alice.Session, "again"); err != nil {
		t.Errorf("send an hour later = %v, want it delivered", err)
	}
}

// The per-hour count reads only the principal's sends of the last hour,
// by an index on (op, principal, at), not all its sends ever.
func TestSendCountHasItsIndex(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	var def string
	if err := s.r.QueryRowContext(t.Context(), `SELECT indexdef FROM pg_indexes
  WHERE schemaname = current_schema() AND indexname = 'events_op_principal_at'`).Scan(&def); err != nil {
		t.Fatalf("index events_op_principal_at: %v", err)
	}
	if !strings.Contains(def, "(op, principal, at)") {
		t.Errorf("events_op_principal_at = %s, want it on (op, principal, at)", def)
	}
}

// A message's runs of whitespace, newlines and tabs among them, are
// stored as single spaces, and its ends trimmed; nothing else changes.
func TestSendCollapsesWhitespace(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	register(t, s, alice, bob)
	if _, err := s.Send(ctx, bob, alice.Session, "  first line\n\n\tsecond   line \n"); err != nil {
		t.Fatal(err)
	}
	page, err := s.Inbox(ctx, alice, false, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].Body != "first line second line" {
		t.Errorf("Inbox = %+v, %v; want the body %q", page.Items, err, "first line second line")
	}
}

// Each refusal is a *MessageError whose Reason names the cause, so the
// server picks the fix without reading the message.
func TestSendRefusalReasons(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSN(t), Options{Limits: Limits{MessageBytes: 40, MessagesPerHour: 1, MessageRecipients: 1}})
	ctx := t.Context()
	shared := Actor{Principal: "carol", Session: "sess-shared", Machine: "m"}
	register(t, s, alice, bob, shared, Actor{Principal: "dana", Session: shared.Session, Machine: "m"})
	for _, tc := range []struct {
		name, to, text string
		want           MessageReason
	}{
		{"empty", alice.Session, "", MessageText},
		{"whitespace", alice.Session, " ", MessageText},
		{"too long", alice.Session, strings.Repeat("x", 41), MessageTooLong},
		{"a secret", alice.Session, "AKIA" + "FAKEFAKEFAKEFAKE", MessageSecret},
		{"an unknown role", "@humans", "hi", MessageTarget},
		{"an issue nobody made", "issue:tst-nope", "hi", MessageNoIssue},
		{"bad target", "", "hi", MessageTarget},
		{"own session", bob.Session, "hi", MessageOwnSession},
		{"nobody", "sess-gone", "hi", MessageNoSession},
		{"too many", shared.Session, "hi", MessageRecipients},
	} {
		_, err := s.Send(ctx, bob, tc.to, tc.text)
		me, ok := errors.AsType[*MessageError](err)
		if !ok || me.Reason != tc.want {
			t.Errorf("%s: Send = %v, want a *MessageError with reason %s", tc.name, err, tc.want)
		}
	}
	if _, err := s.Send(ctx, bob, alice.Session, "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(ctx, bob, alice.Session, "two"); !isReason(err, MessageBusy) || !errors.Is(err, ErrBusy) {
		t.Errorf("past the hour's cap = %v, want reason busy, wrapping ErrBusy", err)
	}
}

func isReason(err error, r MessageReason) bool {
	me, ok := errors.AsType[*MessageError](err)
	return ok && me.Reason == r
}

// A target that expands to more sessions than message_recipients is
// refused whole: nothing is delivered rather than some.
func TestSendRecipientsCap(t *testing.T) {
	t.Parallel()
	s := openStore(t, newDSN(t), Options{Limits: Limits{MessageRecipients: 2}})
	ctx := t.Context()
	shared := "sess-shared"
	register(t, s, Actor{Principal: "alice", Session: shared, Machine: "m"}, Actor{Principal: "carol", Session: shared, Machine: "m"}, bob)
	sent, err := s.Send(ctx, bob, shared, "hi both")
	if err != nil || sent.Recipients != 2 {
		t.Fatalf("Send to two = %+v, %v; want two recipients", sent, err)
	}
	register(t, s, Actor{Principal: "dana", Session: shared, Machine: "m"})
	if _, err := s.Send(ctx, bob, shared, "hi all"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "more than 2 sessions") {
		t.Errorf("Send to three = %v, want ErrInvalid naming the count", err)
	}
	if got := items(t, s, Actor{Principal: "dana", Session: shared, Machine: "m"}); len(got) != 0 {
		t.Errorf("a refused send reached dana: %+v", got)
	}
}

// A message is acked per session like any item, and pushed to the
// session's watch.
func TestSendIsPushedAndAcked(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	register(t, s, alice, bob)
	w := s.Watch("alice", alice.Session)
	defer w.Close()
	if _, err := s.Send(ctx, bob, alice.Session, "pushed"); err != nil {
		t.Fatal(err)
	}
	got, _, _ := w.Take()
	if len(got) != 1 || got[0].Kind != InboxMessage || got[0].Body != "pushed" {
		t.Errorf("pushed = %+v, want the message", got)
	}
	if n, err := s.AckInbox(ctx, alice, []int64{got[0].ID}, false); err != nil || n != 1 {
		t.Errorf("AckInbox = %d, %v; want 1", n, err)
	}
}
