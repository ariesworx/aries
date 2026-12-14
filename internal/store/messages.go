package store

import (
	"context"
	"database/sql"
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
// inbox_keep; nothing else holds it. A target is a session id, a role
// (@admins, @coordinators, @harness:NAME) or a topic (issue:ID,
// epic:ID), resolved to sessions when the message is sent.

// Sent is what Send reports: the first inbox item it made, how many
// sessions the message reached, and how many sessions subscribed to its
// topic it skipped past Limits.MessageRecipients.
type Sent struct {
	ID         int64
	Recipients int
	Skipped    int
}

// MessageReason is why Send refused a message.
type MessageReason string

// Why a message is refused. Each but MessageNoSession,
// MessageNoCoordinator, MessageNoIssue and MessageBusy wraps ErrInvalid;
// the first three wrap ErrNotFound, and MessageBusy ErrBusy.
const (
	// MessageText: the text is empty, only whitespace, or holds control
	// or bidirectional characters.
	MessageText MessageReason = "text"
	// MessageTooLong: the text is over Limits.MessageBytes.
	MessageTooLong MessageReason = "too_long"
	// MessageSecret: the text looks like it holds a credential (Kind).
	MessageSecret MessageReason = "secret"
	// MessageTarget: the target is empty, unsafe or too long, a role
	// that is not known, a harness or
	// issue id that cannot be one, or epic:ID of an issue that is not an
	// epic.
	MessageTarget MessageReason = "target"
	// MessageOwnSession: the target names the sender's own session alone.
	MessageOwnSession MessageReason = "own_session"
	// MessageNoSession: no session of that id has connected, or the role
	// or topic names no live session.
	MessageNoSession MessageReason = "no_session"
	// MessageNoCoordinator: the target is @coordinators, and the project
	// has no coordinator, or none of their sessions is live.
	MessageNoCoordinator MessageReason = "no_coordinator"
	// MessageNoIssue: the topic's issue does not exist.
	MessageNoIssue MessageReason = "no_issue"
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
	case MessageNoSession, MessageNoCoordinator, MessageNoIssue:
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

// Send delivers text from actor to the sessions to names, each once and
// never the actor's own session (docs/design/messages.md §3):
//
//   - a session id: every session of that id in the agents registry, of
//     whichever principal;
//   - @admins: the live sessions of the project's admins ([Store.IsAdmin]);
//   - @coordinators: the live sessions of the project's coordinators
//     (Options.Coordinators and Options.ListCoordinators, §3.1);
//   - @harness:NAME: the live sessions whose client named harness NAME;
//   - issue:ID: the session holding the issue's claim, or else its
//     assignee's live sessions, and the live sessions of every principal
//     who commented on it;
//   - epic:ID: the same over the epic and its direct children.
//
// A topic also reaches every session subscribed to one of its issues
// ([Store.Subscribe]), live or not, and its items name the topic's
// issue.
//
// A session is live when the registry saw it within AgentActiveFor,
// who's window. The text's runs of whitespace are
// collapsed to single spaces and its ends trimmed, as every item's are,
// and nothing else of it changes. A refusal is a [*MessageError], and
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
	tg, err := parseTarget(to)
	if err != nil {
		return Sent{}, err
	}
	body := strings.Join(strings.FieldsFunc(text, unicode.IsSpace), " ")
	var out Sent
	err = s.write(ctx, actor, func(w *wtx) error {
		out = Sent{}
		var sent int
		forms := w.names.forms(actor.Principal)
		if err := w.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE op = $1 AND principal IN ($2, $3) AND at > $4`,
			string(OpMessageSend), forms[0], forms[len(forms)-1], w.now.Add(-time.Hour)).Scan(&sent); err != nil {
			return fmt.Errorf("count messages: %w", err)
		}
		if sent >= w.lim.MessagesPerHour {
			return refuse(MessageBusy, "%s may send %d messages an hour", actor.Principal, w.lim.MessagesPerHour)
		}
		r, err := s.resolve(ctx, w, tg)
		if err != nil {
			return err
		}
		recipients := append(r.direct, r.subscribers...)
		var issue IssueID // a topic's message names its issue
		if tg.kind == toIssue || tg.kind == toEpic {
			issue = tg.issue
		}
		for _, r := range recipients {
			if err := w.notify(ctx, InboxItem{To: r.Principal, Session: r.Session, Kind: InboxMessage, Issue: issue, Body: body}); err != nil {
				return err
			}
			if out.ID == 0 {
				out.ID = w.inbox[len(w.inbox)-1].ID
			}
		}
		out.Recipients, out.Skipped = len(recipients), r.skipped
		after := map[string]any{"to": to, "recipients": out.Recipients, "bytes": len(text)}
		if r.skipped > 0 {
			after["skipped"] = r.skipped
		}
		return w.event(ctx, OpMessageSend, fmt.Sprintf("inbox:%d", out.ID), nil, after)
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

// targetKind is what a target names.
type targetKind int

const (
	toSession targetKind = iota
	toAdmins
	toCoordinators
	toHarness
	toIssue
	toEpic
)

// target is a message's target as parsed: its kind, the text as the
// sender wrote it, and the session id, harness name or issue id it
// carries.
type target struct {
	kind  targetKind
	text  string
	name  string
	issue IssueID
}

// The roles and topics a target may name, as a refusal lists them.
const knownTargets = "a session id, @admins, @coordinators, @harness:NAME, issue:ID or epic:ID"

// parseTarget reads to, refusing with MessageTarget one that is empty,
// too long or unsafe, a role not known, or a harness or issue id that
// cannot be one. Anything not starting with "@", "issue:" or "epic:" is
// a session id.
func parseTarget(to string) (target, error) {
	if err := checkLine("to", to, maxTarget, true); err != nil {
		return target{}, &MessageError{Reason: MessageTarget, msg: strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")}
	}
	t := target{text: to}
	switch {
	case to == "@admins":
		t.kind = toAdmins
	case strings.HasPrefix(to, "@harness:"):
		t.kind, t.name = toHarness, strings.TrimPrefix(to, "@harness:")
		if t.name == "" || !ValidHarness(t.name) {
			return target{}, refuse(MessageTarget, "%s: a harness name is 1-32 lowercase letters, digits or hyphens", to)
		}
	case to == RoleCoordinators:
		t.kind = toCoordinators
	case strings.HasPrefix(to, "@"):
		return target{}, refuse(MessageTarget, "%s is not a role; a target is %s", to, knownTargets)
	case strings.HasPrefix(to, "issue:"), strings.HasPrefix(to, "epic:"):
		kind, id, _ := strings.Cut(to, ":")
		t.kind, t.issue = toIssue, IssueID(id)
		if kind == "epic" {
			t.kind = toEpic
		}
		if t.issue.Validate() != nil {
			return target{}, refuse(MessageTarget, "%s does not name an issue id", to)
		}
	default:
		t.kind, t.name = toSession, to
	}
	return t, nil
}

// recipients are the sessions a target names: direct, those it names by
// itself, and, for a topic, subscribers, those subscribed to its issues
// and not already direct, with skipped the subscribers left out past the
// cap.
type recipients struct {
	direct, subscribers []Actor
	skipped             int
}

// resolve is the sessions t names, each once, but the actor's own: the
// direct ones in principal and session order, then a topic's
// subscribers (subscribers). None is MessageNoSession, or
// MessageNoCoordinator for @coordinators, also when the project has no
// coordinator; only the actor's own is MessageOwnSession. More direct
// sessions than Limits.MessageRecipients is MessageRecipients, refused
// whole; subscribers never count toward it. It reads at most
// Limits.MessageRecipients + 2 direct rows (rule 18): the cap, the
// actor's own session, and one more to tell that the cap is passed.
func (s *Store) resolve(ctx context.Context, w *wtx, t target) (recipients, error) {
	live := w.now.Add(-AgentActiveFor)
	var (
		q    string
		args []any
		// filter is set when the admins cannot be listed, and the live
		// sessions are read whole and kept by IsAdmin.
		filter bool
	)
	switch t.kind {
	case toSession:
		q, args = `SELECT principal, session FROM agents WHERE session = $1`, []any{t.name}
	case toAdmins:
		if admins, ok := s.listAdmins(); ok {
			q, args = `SELECT principal, session FROM agents WHERE last_seen >= $1 AND principal = ANY($2)`, []any{live, admins}
		} else {
			q, args, filter = `SELECT principal, session FROM agents WHERE last_seen >= $1`, []any{live}, true
		}
	case toCoordinators:
		who := s.coordinators()
		if len(who) == 0 {
			return recipients{}, refuse(MessageNoCoordinator, "this project has no coordinators")
		}
		q, args = `SELECT principal, session FROM agents WHERE last_seen >= $1 AND principal = ANY($2)`, []any{live, who}
	case toHarness:
		q, args = `SELECT principal, session FROM agents WHERE harness = $1 AND last_seen >= $2`, []any{t.name, live}
	case toIssue, toEpic:
		if err := topicIssue(ctx, w, t); err != nil {
			return recipients{}, err
		}
		// The topic's issues: the issue, and for an epic its direct
		// children. Each one's active claim's session, or, where none
		// holds it, its assignee's live sessions; and the live sessions
		// of everyone who commented on any of them. Their subscribers
		// are read after, by subscribers.
		q = `WITH ids AS (SELECT CAST($1 AS VARCHAR(64)) AS id UNION SELECT id FROM issues WHERE $2 AND parent_id = $1),
held AS (SELECT c.issue_id, c.principal, c.session FROM claims c JOIN ids ON c.issue_id = ids.id
  WHERE COALESCE(c.principal, '') <> '' AND c.expires_at > $3),
people AS (
  SELECT i.assignee AS principal FROM issues i JOIN ids ON i.id = ids.id
    WHERE COALESCE(i.assignee, '') <> '' AND NOT EXISTS (SELECT 1 FROM held h WHERE h.issue_id = i.id)
  UNION SELECT cm.author FROM comments cm JOIN ids ON cm.issue_id = ids.id)
SELECT principal, session FROM held
UNION SELECT a.principal, a.session FROM agents a JOIN people p ON a.principal = p.principal WHERE a.last_seen >= $4`
		args = []any{string(t.issue), t.kind == toEpic, w.now, live}
	}
	q += ` ORDER BY 1, 2`
	if !filter {
		q += fmt.Sprintf(` LIMIT %d`, w.lim.MessageRecipients+2)
	}
	rows, err := w.tx.QueryContext(ctx, q, args...)
	if err != nil {
		return recipients{}, fmt.Errorf("message recipients: %w", err)
	}
	// Each query returns distinct rows: (principal, session) is the
	// agents table's key, and a topic's is a UNION.
	var out []Actor
	own := false
	for rows.Next() {
		var a Actor
		if err := rows.Scan(&a.Principal, &a.Session); err != nil {
			_ = rows.Close()
			return recipients{}, fmt.Errorf("message recipients: %w", err)
		}
		switch {
		case filter && !s.IsAdmin(a.Principal):
		case a.Principal == w.actor.Principal && a.Session == w.actor.Session:
			own = true
		default:
			out = append(out, a)
		}
		if len(out) > w.lim.MessageRecipients {
			// Past the cap, which Send refuses: the unbounded IsAdmin
			// read stops here too.
			break
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return recipients{}, fmt.Errorf("message recipients: %w", err)
	}
	if len(out) > w.lim.MessageRecipients {
		return recipients{}, refuse(MessageRecipients, "%s names more than %d sessions, and a message may reach at most %d",
			t.text, w.lim.MessageRecipients, w.lim.MessageRecipients)
	}
	r := recipients{direct: out}
	if t.kind == toIssue || t.kind == toEpic {
		ownSub, err := subscribers(ctx, w, t, &r)
		if err != nil {
			return recipients{}, err
		}
		own = own || ownSub
	}
	switch {
	case len(r.direct)+len(r.subscribers) > 0:
		return r, nil
	case own && t.kind == toSession:
		return recipients{}, refuse(MessageOwnSession, "%s is your own session; send to another", t.text)
	case own:
		return recipients{}, refuse(MessageOwnSession, "%s names only your own session; send to another", t.text)
	case t.kind == toSession:
		return recipients{}, refuse(MessageNoSession, "no session %s has connected to this project", t.text)
	case t.kind == toCoordinators:
		return recipients{}, refuse(MessageNoCoordinator, "no session of this project's coordinators has connected within %s", AgentActiveFor)
	}
	return recipients{}, refuse(MessageNoSession, "%s names no live session", t.text)
}

// subscribers adds to r the sessions subscribed to t's issues (the
// issue, and for an epic its direct children) that are not already
// direct and not the actor's own, each once: at most
// Limits.MessageRecipients of them, the most recently seen first, with
// the rest counted in r.skipped (the count is read with the rows, in one
// query). A subscriber need not be live, so that
// one waiting quietly still hears its topic; the cap and its order keep
// stale subscribed sessions from blocking a send or taking the places
// of live ones. It reports whether the actor's own session is
// subscribed.
func subscribers(ctx context.Context, w *wtx, t target, r *recipients) (bool, error) {
	ps, ss := make([]string, 0, len(r.direct)), make([]string, 0, len(r.direct))
	for _, a := range r.direct {
		ps, ss = append(ps, a.Principal), append(ss, a.Session)
	}
	most := w.lim.MessageRecipients
	rows, err := w.tx.QueryContext(ctx, `SELECT s.principal, s.session, COUNT(*) OVER () FROM subscriptions s
  JOIN agents a ON a.principal = s.principal AND a.session = s.session
  WHERE (s.issue_id = $1 OR ($2 AND s.issue_id IN (SELECT id FROM issues WHERE parent_id = $1)))
    AND NOT EXISTS (SELECT 1 FROM unnest(CAST($3 AS TEXT[]), CAST($4 AS TEXT[])) AS d(p, s) WHERE d.p = s.principal AND d.s = s.session)
    AND NOT (s.principal = $5 AND s.session = $6)
  GROUP BY s.principal, s.session, a.last_seen
  ORDER BY a.last_seen DESC, s.principal, s.session LIMIT $7`,
		string(t.issue), t.kind == toEpic, ps, ss, w.actor.Principal, w.actor.Session, most)
	if err != nil {
		return false, fmt.Errorf("message subscribers: %w", err)
	}
	total := 0
	for rows.Next() {
		var a Actor
		if err := rows.Scan(&a.Principal, &a.Session, &total); err != nil {
			_ = rows.Close()
			return false, fmt.Errorf("message subscribers: %w", err)
		}
		r.subscribers = append(r.subscribers, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, fmt.Errorf("message subscribers: %w", err)
	}
	r.skipped = total - len(r.subscribers)
	if len(r.direct)+len(r.subscribers) > 0 {
		return false, nil
	}
	// Nobody else: say whether the actor's own session is the one.
	var own bool
	err = w.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM subscriptions WHERE principal = $3 AND session = $4
  AND (issue_id = $1 OR ($2 AND issue_id IN (SELECT id FROM issues WHERE parent_id = $1))))`,
		string(t.issue), t.kind == toEpic, w.actor.Principal, w.actor.Session).Scan(&own)
	if err != nil {
		return false, fmt.Errorf("message subscribers: %w", err)
	}
	return own, nil
}

// topicIssue refuses a topic whose issue does not exist
// (MessageNoIssue), or an epic: topic whose issue is not an epic.
func topicIssue(ctx context.Context, w *wtx, t target) error {
	var typ IssueType
	err := w.tx.QueryRowContext(ctx, `SELECT type FROM issues WHERE id = $1`, string(t.issue)).Scan(&typ)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return refuse(MessageNoIssue, "no issue %s", t.issue)
	case err != nil:
		return fmt.Errorf("message topic %s: %w", t.issue, err)
	case t.kind == toEpic && typ != TypeEpic:
		return refuse(MessageTarget, "%s is a %s, not an epic; send to issue:%s", t.issue, typ, t.issue)
	}
	return nil
}
