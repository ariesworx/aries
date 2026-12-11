package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ariesworx/aries/internal/secretscan"
)

// Messages (docs/design/messages.md): text one session sends to another
// session, delivered as inbox items. A message is an item addressed to
// each session its target names, acked by that session as any item is,
// pushed to its watch, capped by unread_per_principal and kept for
// inbox_keep; nothing else holds it. A target is a session id or the
// role @coordinators (slice D); the other roles and the topics are
// refused until slice C.

// Sent is what Send reports: the first inbox item it made, and how many
// sessions the message reached.
type Sent struct {
	ID         int64
	Recipients int
}

// MessageReason is why Send refused a message.
type MessageReason string

// Why a message is refused. Each but MessageNoSession,
// MessageNoCoordinator and MessageBusy wraps ErrInvalid; those wrap
// ErrNotFound, ErrNotFound and ErrBusy.
const (
	// MessageText: the text is empty, only whitespace, or holds control
	// or bidirectional characters.
	MessageText MessageReason = "text"
	// MessageTooLong: the text is over Limits.MessageBytes.
	MessageTooLong MessageReason = "too_long"
	// MessageSecret: the text looks like it holds a credential (Kind).
	MessageSecret MessageReason = "secret"
	// MessageTarget: the target is empty, unsafe, too long, or a role or
	// topic, which slice C resolves.
	MessageTarget MessageReason = "target"
	// MessageOwnSession: the target names the sender's own session alone.
	MessageOwnSession MessageReason = "own_session"
	// MessageNoSession: no session of that id has connected.
	MessageNoSession MessageReason = "no_session"
	// MessageNoCoordinator: the project has no coordinator, or none of
	// their sessions is live.
	MessageNoCoordinator MessageReason = "no_coordinator"
	// MessageRecipients: the target names more than
	// Limits.MessageRecipients sessions.
	MessageRecipients MessageReason = "recipients"
	// MessageBusy: the sender's principal sent Limits.MessagesPerHour in
	// the last hour.
	MessageBusy MessageReason = "busy"
)

// MessageError refuses a message, with the reason the server picks its
// fix by. Its text names the cause and never repeats the message's.
type MessageError struct {
	Reason MessageReason
	// Kind is what a secret looks like, for MessageSecret.
	Kind secretscan.Kind
	msg  string
}

func (e *MessageError) Error() string { return fmt.Sprintf("%v: %s", e.Unwrap(), e.msg) }

// Unwrap makes errors.Is hold for ErrInvalid, ErrNotFound or ErrBusy, as
// the reason says.
func (e *MessageError) Unwrap() error {
	switch e.Reason {
	case MessageNoSession, MessageNoCoordinator:
		return ErrNotFound
	case MessageBusy:
		return ErrBusy
	}
	return ErrInvalid
}

func refuse(r MessageReason, format string, args ...any) *MessageError {
	return &MessageError{Reason: r, msg: fmt.Sprintf(format, args...)}
}

// maxTarget bounds a target as the sender writes it: a session id is at
// most a name's length.
const maxTarget = maxName

// Send delivers text from actor to the sessions to names. to is a
// session id: every session of that id in the agents registry but the
// actor's own, of whichever principal; or RoleCoordinators: the live
// sessions of the project's coordinators but the actor's own. The
// text's runs of whitespace are collapsed to single spaces and its ends
// trimmed, as every item's are, and nothing else of it changes. A refusal is a [*MessageError], and
// delivers nothing; its reasons are listed with [MessageReason]. The
// write records one message.send event, which holds no text.
func (s *Store) Send(ctx context.Context, actor Actor, to, text string) (Sent, error) {
	if err := actor.validate(); err != nil {
		return Sent{}, err
	}
	lim := s.opts.Limits
	if err := checkMessage(text, lim.MessageBytes); err != nil {
		return Sent{}, err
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
			return refuse(MessageBusy, "%s may send %d messages an hour", actor.Principal, w.lim.MessagesPerHour)
		}
		resolve := sessionsNamed
		if to == RoleCoordinators {
			resolve = s.coordinatorSessions
		}
		recipients, err := resolve(ctx, w, actor, to)
		if err != nil {
			return err
		}
		if len(recipients) > w.lim.MessageRecipients {
			return refuse(MessageRecipients, "%s names %d sessions, and a message may reach at most %d", to, len(recipients), w.lim.MessageRecipients)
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

// checkMessage refuses a text that is empty, over most bytes, unsafe,
// only whitespace, or that looks like a secret.
func checkMessage(text string, most int) error {
	if err := checkText("message", text, most, true); err != nil {
		if text == "" || len(text) <= most {
			return &MessageError{Reason: MessageText, msg: strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")}
		}
		return refuse(MessageTooLong, "message must be 1-%d bytes", most)
	}
	if strings.TrimFunc(text, unicode.IsSpace) == "" {
		return refuse(MessageText, "message holds only whitespace")
	}
	if found, ok := secretscan.Find(text); ok {
		e := refuse(MessageSecret, "the message looks like it holds a secret (%s)", found.Kind)
		e.Kind = found.Kind
		return e
	}
	return nil
}

// checkTarget refuses a target that is not a session id: empty, too
// long or unsafe, a role, or a topic.
func checkTarget(to string) error {
	if err := checkLine("to", to, maxTarget, true); err != nil {
		return &MessageError{Reason: MessageTarget, msg: strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")}
	}
	if to == RoleCoordinators {
		return nil
	}
	if strings.HasPrefix(to, "@") || strings.HasPrefix(to, "issue:") || strings.HasPrefix(to, "epic:") {
		return refuse(MessageTarget, "%s is a role or a topic, and a message goes to a session id for now", to)
	}
	return nil
}

// RoleCoordinators is the target that names the live sessions of the
// project's coordinators (docs/design/messages.md §3.1).
const RoleCoordinators = "@coordinators"

// coordinators is who holds the role @coordinators: Options.Coordinators
// and then Options.ListCoordinators, each once.
func (s *Store) coordinators() []string {
	out := slices.Clone(s.opts.Coordinators)
	if s.opts.ListCoordinators != nil {
		out = append(out, s.opts.ListCoordinators()...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// coordinatorSessions is the live sessions of the project's coordinators,
// but actor's own, in principal and session order: those the agents
// registry saw within who's window (AgentActiveFor). None is
// MessageNoCoordinator; only actor's own is MessageOwnSession. to is the
// target as written, for the refusal.
func (s *Store) coordinatorSessions(ctx context.Context, w *wtx, actor Actor, to string) ([]Actor, error) {
	who := s.coordinators()
	if len(who) == 0 {
		return nil, refuse(MessageNoCoordinator, "this project has no coordinators")
	}
	// Read no more than can be sent, the sender's own session and one
	// past the cap, which Send refuses whole (rule 18).
	rows, err := w.tx.QueryContext(ctx, `SELECT principal, session FROM agents
  WHERE last_seen >= $1 AND principal = ANY($2) ORDER BY principal, session LIMIT $3`,
		w.now.Add(-AgentActiveFor), who, w.lim.MessageRecipients+2)
	if err != nil {
		return nil, fmt.Errorf("message recipients: %w", err)
	}
	var out []Actor
	own := false
	for rows.Next() {
		var a Actor
		if err := rows.Scan(&a.Principal, &a.Session); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("message recipients: %w", err)
		}
		switch {
		case a.Principal == actor.Principal && a.Session == actor.Session:
			own = true
		default:
			out = append(out, a)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("message recipients: %w", err)
	}
	switch {
	case len(out) > 0:
		return out, nil
	case own:
		return nil, refuse(MessageOwnSession, "%s names only your own session; send to another", to)
	}
	return nil, refuse(MessageNoCoordinator, "no session of this project's coordinators has connected within %s", AgentActiveFor)
}

// sessionsNamed is every registered session whose id is session, but
// actor's own, in principal order. None is MessageNoSession; only
// actor's own is MessageOwnSession.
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
		return nil, refuse(MessageOwnSession, "%s is your own session; send to another", session)
	}
	return nil, refuse(MessageNoSession, "no session %s has connected to this project", session)
}
