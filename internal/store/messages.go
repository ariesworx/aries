package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/ariesworx/aries/internal/secretscan"
)

// Messages (docs/design/messages.md): text one session sends to another
// session, delivered as inbox items. A message is an item addressed to
// each session its target names, acked by that session as any item is,
// pushed to its watch, capped by unread_per_principal and kept for
// inbox_keep; nothing else holds it. A target is a session id today;
// roles and topics are refused until their recipients are decided.

// Sent is what Send reports: the first inbox item it made, and how many
// sessions the message reached.
type Sent struct {
	ID         int64
	Recipients int
}

// MessageSecretError refuses a message that looks like it holds a
// credential, naming what it looks like and never repeating the text.
// It wraps ErrInvalid.
type MessageSecretError struct {
	Kind secretscan.Kind
}

func (e *MessageSecretError) Error() string {
	return fmt.Sprintf("%v: the message looks like it holds a secret (%s)", ErrInvalid, e.Kind)
}

// Unwrap makes errors.Is(err, ErrInvalid) hold.
func (e *MessageSecretError) Unwrap() error { return ErrInvalid }

// maxTarget bounds a target as the sender writes it: a session id is at
// most a name's length.
const maxTarget = maxName

// Send delivers text from actor to the sessions to names. to is a
// session id: every session of that id in the agents registry but the
// actor's own, of whichever principal. The text's runs of whitespace are
// collapsed to single spaces, as every item's are, and nothing else of
// it changes. Send refuses, with ErrInvalid, a text that is empty,
// unsafe or over Limits.MessageBytes, one that looks like a secret
// ([*MessageSecretError]), a target that is empty, a role (@…) or a
// topic (issue:…, epic:…), a session that is the actor's own alone, and
// one that reaches more than Limits.MessageRecipients sessions; with
// ErrNotFound, a session nobody has; and with ErrBusy, a send past
// Limits.MessagesPerHour of the actor's principal. A refusal delivers
// nothing. The write records one message.send event, which holds no
// text.
func (s *Store) Send(ctx context.Context, actor Actor, to, text string) (Sent, error) {
	if err := actor.validate(); err != nil {
		return Sent{}, err
	}
	lim := s.opts.Limits
	if err := checkText("message", text, lim.MessageBytes, true); err != nil {
		return Sent{}, err
	}
	if found, ok := secretscan.Find(text); ok {
		return Sent{}, &MessageSecretError{Kind: found.Kind}
	}
	if err := checkTarget(to); err != nil {
		return Sent{}, err
	}
	body := strings.Join(strings.FieldsFunc(text, unicode.IsSpace), " ")
	var out Sent
	err := s.write(ctx, actor, func(w *wtx) error {
		out = Sent{}
		var sent int
		if err := w.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE op = $1 AND principal = $2 AND at > $3`,
			string(OpMessageSend), actor.Principal, w.now.Add(-time.Hour)).Scan(&sent); err != nil {
			return fmt.Errorf("count messages: %w", err)
		}
		if sent >= w.lim.MessagesPerHour {
			return fmt.Errorf("%w: %s may send %d messages an hour", ErrBusy, actor.Principal, w.lim.MessagesPerHour)
		}
		recipients, err := sessionsNamed(ctx, w, actor, to)
		if err != nil {
			return err
		}
		if len(recipients) > w.lim.MessageRecipients {
			return fmt.Errorf("%w: %s names %d sessions, and a message may reach at most %d", ErrInvalid, to, len(recipients), w.lim.MessageRecipients)
		}
		for _, r := range recipients {
			if err := w.notify(ctx, InboxItem{To: r.Principal, Session: r.Session, Kind: InboxMessage, Body: body}); err != nil {
				return err
			}
			if out.ID == 0 {
				out.ID = w.inbox[len(w.inbox)-1].ID
			}
		}
		out.Recipients = len(recipients)
		return w.event(ctx, OpMessageSend, fmt.Sprintf("inbox:%d", out.ID), nil, map[string]any{
			"to": to, "recipients": out.Recipients, "bytes": len(text),
		})
	})
	if err != nil {
		return Sent{}, err
	}
	return out, nil
}

// checkTarget refuses, with ErrInvalid, a target that is not a session
// id: empty, too long or unsafe, a role, or a topic.
func checkTarget(to string) error {
	if err := checkLine("to", to, maxTarget, true); err != nil {
		return err
	}
	if strings.HasPrefix(to, "@") || strings.HasPrefix(to, "issue:") || strings.HasPrefix(to, "epic:") {
		return fmt.Errorf("%w: %s is a role or a topic, and a message goes to a session id for now", ErrInvalid, to)
	}
	return nil
}

// sessionsNamed is every registered session whose id is session, but
// actor's own, in principal order. None is ErrNotFound; only actor's own
// is ErrInvalid.
func sessionsNamed(ctx context.Context, w *wtx, actor Actor, session string) ([]Actor, error) {
	rows, err := w.tx.QueryContext(ctx, `SELECT principal FROM agents WHERE session = $1 ORDER BY principal`, session)
	if err != nil {
		return nil, fmt.Errorf("message recipients: %w", err)
	}
	var out []Actor
	own := false
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("message recipients: %w", err)
		}
		if p == actor.Principal && session == actor.Session {
			own = true
			continue
		}
		out = append(out, Actor{Principal: p, Session: session})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("message recipients: %w", err)
	}
	switch {
	case len(out) > 0:
		return out, nil
	case own:
		return nil, fmt.Errorf("%w: %s is your own session; send to another", ErrInvalid, session)
	}
	return nil, fmt.Errorf("%w: no session %s has connected to this project", ErrNotFound, session)
}
