package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Subscriptions (docs/design/messages.md, slice E): a session subscribes
// to topics, issue:ID and epic:ID, and a message sent to a topic reaches
// its subscribers as well as the sessions the topic names by itself
// (resolve). A subscription is to an issue, however it was written:
// issue:ID and epic:ID of one epic are one subscription. It is the
// session's, capped by Limits.Subscriptions, and ends with the session's
// row in the agents registry, which the prune and sessions_per_principal
// delete, cascading to it. Subscribing is bookkeeping, not history, and
// records no event.

// SubscribeReason is why Subscribe refused.
type SubscribeReason string

// Why a subscription is refused. SubscribeNoIssue wraps ErrNotFound, and
// the rest ErrInvalid.
const (
	// SubscribeTopic: a topic is not issue:ID or epic:ID, names no valid
	// issue id, or is epic:ID of an issue that is not an epic.
	SubscribeTopic SubscribeReason = "topic"
	// SubscribeNoIssue: the topic's issue does not exist.
	SubscribeNoIssue SubscribeReason = "no_issue"
	// SubscribeTooMany: the session would hold more than
	// Limits.Subscriptions.
	SubscribeTooMany SubscribeReason = "too_many"
	// SubscribeNoSession: the session is not in the agents registry,
	// which a connection's hello puts it in.
	SubscribeNoSession SubscribeReason = "no_session"
)

// SubscribeError refuses a subscription, with the reason the server picks
// its fix by.
type SubscribeError struct {
	Reason SubscribeReason
	msg    string
}

func (e *SubscribeError) Error() string { return fmt.Sprintf("%v: %s", e.Unwrap(), e.msg) }

// Unwrap makes errors.Is hold for ErrNotFound or ErrInvalid, as the
// reason says.
func (e *SubscribeError) Unwrap() error {
	if e.Reason == SubscribeNoIssue {
		return ErrNotFound
	}
	return ErrInvalid
}

func refuseSub(r SubscribeReason, format string, args ...any) *SubscribeError {
	return &SubscribeError{Reason: r, msg: fmt.Sprintf(format, args...)}
}

// parseTopic reads a topic, issue:ID or epic:ID, refusing anything else
// with SubscribeTopic.
func parseTopic(topic string) (IssueID, bool, error) {
	if err := checkLine("topic", topic, maxTarget, true); err != nil {
		return "", false, &SubscribeError{Reason: SubscribeTopic, msg: strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")}
	}
	kind, id, ok := strings.Cut(topic, ":")
	if !ok || (kind != "issue" && kind != "epic") {
		return "", false, refuseSub(SubscribeTopic, "%s is not a topic; a topic is issue:ID or epic:ID", topic)
	}
	if IssueID(id).Validate() != nil {
		return "", false, refuseSub(SubscribeTopic, "%s does not name an issue id", topic)
	}
	return IssueID(id), kind == "epic", nil
}

// Subscribe adds the topics to actor's session's subscriptions, or with
// drop removes them, and returns the session's topics after the change,
// sorted, each written epic:ID for an epic and issue:ID for any other
// issue. A topic is refused, and nothing changes, when it is not one,
// its issue does not exist, or it is epic:ID of an issue that is not an
// epic; more topics than Limits.Subscriptions, or a change that leaves
// the session more than that, is refused whole. Dropping a topic the
// session does not hold changes nothing, and a drop is never refused for
// the cap. The session must be in the agents registry, and subscribing
// touches its row there.
func (s *Store) Subscribe(ctx context.Context, actor Actor, topics []string, drop bool) ([]string, error) {
	if err := actor.validate(); err != nil {
		return nil, err
	}
	// A drop only shrinks what the session holds, so only the request's
	// own size bounds it (rule 18); an add past the cap is refused here.
	most := s.opts.Limits.Subscriptions
	switch {
	case len(topics) > maxSubscriptions:
		return nil, refuseSub(SubscribeTooMany, "one subscribe takes at most %d topics, and %d were given", maxSubscriptions, len(topics))
	case !drop && len(topics) > most:
		return nil, refuseSub(SubscribeTooMany, "a session may hold %d subscriptions, and %d topics were given", most, len(topics))
	}
	type topic struct {
		id   IssueID
		epic bool
	}
	parsed := make([]topic, 0, len(topics))
	for _, t := range topics {
		id, epic, err := parseTopic(t)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, topic{id, epic})
	}
	var out []string
	err := s.write(ctx, actor, func(w *wtx) error {
		w.quiet = true
		// Touch the session's row: a session that subscribes is at work,
		// and is not the first that sessions_per_principal or the prune
		// drops, which would end its subscriptions under it.
		n, err := w.exec(ctx, `UPDATE agents SET last_seen = $1, rev = rev + 1 WHERE principal = $2 AND session = $3`,
			w.now, actor.Principal, actor.Session)
		if err != nil {
			return fmt.Errorf("subscribe: %w", err)
		}
		if n == 0 {
			return refuseSub(SubscribeNoSession, "session %s has not connected to this project", actor.Session)
		}
		for _, t := range parsed {
			if drop {
				if _, err := w.exec(ctx, `DELETE FROM subscriptions WHERE principal = $1 AND session = $2 AND issue_id = $3`,
					actor.Principal, actor.Session, string(t.id)); err != nil {
					return fmt.Errorf("unsubscribe %s: %w", t.id, err)
				}
				continue
			}
			var typ IssueType
			err := w.tx.QueryRowContext(ctx, `SELECT type FROM issues WHERE id = $1`, string(t.id)).Scan(&typ)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return refuseSub(SubscribeNoIssue, "no issue %s", t.id)
			case err != nil:
				return fmt.Errorf("subscribe %s: %w", t.id, err)
			case t.epic && typ != TypeEpic:
				return refuseSub(SubscribeTopic, "%s is a %s, not an epic; subscribe to issue:%s", t.id, typ, t.id)
			}
			if _, err := w.exec(ctx, `INSERT INTO subscriptions (principal, session, issue_id, at) VALUES ($1, $2, $3, $4)
  ON CONFLICT DO NOTHING`, actor.Principal, actor.Session, string(t.id), w.now); err != nil {
				return fmt.Errorf("subscribe %s: %w", t.id, err)
			}
		}
		out, err = subscriptions(ctx, w.tx, actor)
		if err != nil {
			return err
		}
		// A drop only shrinks what the session holds, even past a cap
		// lowered since it subscribed.
		if !drop && len(out) > w.lim.Subscriptions {
			return refuseSub(SubscribeTooMany, "a session may hold %d subscriptions; drop one first", w.lim.Subscriptions)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Subscriptions returns actor's session's topics, as Subscribe does.
func (s *Store) Subscriptions(ctx context.Context, actor Actor) ([]string, error) {
	if err := actor.validate(); err != nil {
		return nil, err
	}
	return subscriptions(ctx, s.r, actor)
}

// subscriptions reads actor's session's topics, sorted.
func subscriptions(ctx context.Context, q querier, actor Actor) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.issue_id, i.type FROM subscriptions s JOIN issues i ON i.id = s.issue_id
  WHERE s.principal = $1 AND s.session = $2`, actor.Principal, actor.Session)
	if err != nil {
		return nil, fmt.Errorf("subscriptions: %w", err)
	}
	out := []string{}
	for rows.Next() {
		var id string
		var typ IssueType
		if err := rows.Scan(&id, &typ); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("subscriptions: %w", err)
		}
		kind := "issue:"
		if typ == TypeEpic {
			kind = "epic:"
		}
		out = append(out, kind+id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("subscriptions: %w", err)
	}
	slices.Sort(out)
	return out, nil
}

// endSubscriptions ends the subscriptions of every principal why gives a
// reason for, in EndClaims's write: a principal who lost access to the
// project hears none of its topics. Deleting them is bookkeeping
// (wtx.touch), as the cascade from the registry is; the claims EndClaims
// ends are the history.
func endSubscriptions(ctx context.Context, w *wtx, why func(principal string) string) error {
	rows, err := w.tx.QueryContext(ctx, `SELECT DISTINCT principal FROM subscriptions`)
	if err != nil {
		return fmt.Errorf("subscribed principals: %w", err)
	}
	var lost []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			_ = rows.Close()
			return fmt.Errorf("subscribed principals: %w", err)
		}
		if why(p) != "" {
			lost = append(lost, p)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("subscribed principals: %w", err)
	}
	if len(lost) == 0 {
		return nil
	}
	if err := w.touch(ctx, `DELETE FROM subscriptions WHERE principal = ANY($1)`, lost); err != nil {
		return fmt.Errorf("end subscriptions: %w", err)
	}
	return nil
}
