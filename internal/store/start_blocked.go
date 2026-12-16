package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Starting a blocked issue. ready and StartIssue with no id leave out an
// issue held back by an unclosed blocks or conditional-blocks target, or
// by a deferral, on itself or an ancestor (blockedCTE). StartIssue with
// an id refuses such an issue too, with a [*BlockedError], so that work
// named by id is not built on a blocker's change that may fail or never
// merge. waits-for does not hold, as it does not hold in ready; nor do a
// parent's open children, which ready waits on but which do not hold
// back the parent's own start. An issue already in progress is left
// alone. A person at their own terminal overrides the refusal with
// [Store.ForceStartIssue]; a gate holds whatever is forced.

// MaxNamedBlockers bounds the blockers a [*BlockedError] names.
const MaxNamedBlockers = 5

// BlockedError refuses to start issue ID, which ready leaves out for an
// open blocker or a deferral. It wraps ErrInvalid.
type BlockedError struct {
	ID IssueID
	// Blockers are the unclosed blocks and conditional-blocks targets of
	// ID, or of Via, its nearest ancestor that has any, in id order, at
	// most MaxNamedBlockers; More counts the rest.
	Blockers []IssueID
	More     int
	Via      IssueID
	// held maps ID and each unclosed ancestor that has unclosed blockers
	// to all of them, in id order, and deferred lists ID and each
	// ancestor deferred, nearest first: what a forced start records it
	// overrode, every level and not only the nearest. levels lists the
	// levels in either, nearest first.
	held     map[IssueID][]IssueID
	deferred []IssueID
	levels   []IssueID
	// Deferred is set when ID, or DeferredVia, its nearest deferred
	// ancestor, is deferred: by status, or until Until, which is zero
	// for a deferral by status.
	Deferred    bool
	DeferredVia IssueID
	Until       time.Time
}

// Error names the blockers and the deferral, on one line.
func (e *BlockedError) Error() string {
	return fmt.Sprintf("%v: issue %s %s", ErrInvalid, e.ID, e.Holds())
}

// Holds says what holds the issue back, for a message: "is blocked by
// tst-a, tst-b, which are open", "is deferred until …", or both.
func (e *BlockedError) Holds() string {
	var parts []string
	if len(e.Blockers) > 0 {
		p := "is blocked"
		if e.Via != "" {
			p += " through its ancestor " + string(e.Via)
		}
		p += " by " + e.BlockerText()
		if len(e.Blockers)+e.More == 1 {
			p += ", which is open"
		} else {
			p += ", which are open"
		}
		parts = append(parts, p)
	}
	if e.Deferred {
		p := "is deferred"
		if e.DeferredVia != "" {
			p += " through its ancestor " + string(e.DeferredVia)
		}
		if !e.Until.IsZero() {
			p += " until " + e.Until.UTC().Format(time.RFC3339)
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ", and ")
}

// BlockerText lists the blockers named, and how many more there are.
func (e *BlockedError) BlockerText() string {
	ids := make([]string, len(e.Blockers))
	for i, id := range e.Blockers {
		ids[i] = string(id)
	}
	s := strings.Join(ids, ", ")
	if e.More > 0 {
		s += fmt.Sprintf(" and %d more", e.More)
	}
	return s
}

// Unwrap makes errors.Is hold for ErrInvalid.
func (e *BlockedError) Unwrap() error { return ErrInvalid }

// ForceError refuses a forced start of issue ID, whatever holds it:
// force is for a person, which the server knows by the principal's kind
// (an empty kind counts as a person), at their own terminal, the session
// cli. Actor, Kind and Session name what was refused; a Kind that is a
// person's means Session was not cli. It wraps ErrForbidden.
type ForceError struct {
	ID      IssueID
	Actor   string
	Kind    PrincipalKind
	Session string
}

// NotPerson reports whether the principal's kind, not its session, was
// refused.
func (e *ForceError) NotPerson() bool { return !PersonKind(e.Kind) }

func (e *ForceError) Error() string {
	if e.NotPerson() {
		return fmt.Sprintf("%v: issue %s: a forced start is a person's; %s is %s", ErrForbidden, e.ID, e.Actor, kindPhrase(e.Kind))
	}
	return fmt.Sprintf("%v: issue %s: a forced start is made from the session cli, not from session %q", ErrForbidden, e.ID, e.Session)
}

// Unwrap makes errors.Is hold for ErrForbidden.
func (e *ForceError) Unwrap() error { return ErrForbidden }

// ForceStartIssue is [Store.StartIssue] for a person at their own
// terminal: it takes issue id even when an open blocker or a deferral
// holds it back, and records in the start's event what it overrode
// (blockers_overridden, deferrals_overridden; see overrides). A gate
// still holds it. It
// refuses an empty id with ErrInvalid, and any actor that is not a
// person in the session cli with a [*ForceError], whatever the issue.
func (s *Store) ForceStartIssue(ctx context.Context, actor Actor, id IssueID, lease time.Duration, take bool) (Issue, Claim, error) {
	if id == "" {
		return Issue{}, Claim{}, fmt.Errorf("%w: a forced start names its issue", ErrInvalid)
	}
	if err := id.Validate(); err != nil {
		return Issue{}, Claim{}, err
	}
	if lease == 0 {
		lease = DefaultLease
	}
	if err := checkLease(lease, MaxClaimLease); err != nil {
		return Issue{}, Claim{}, err
	}
	return s.start(ctx, actor, id, nil, lease, take, true)
}

// mayForce refuses w's actor a forced start of id unless it is a person
// at their own terminal.
func (w *wtx) mayForce(id IssueID) error {
	if w.humanPrincipal() && w.inPerson() {
		return nil
	}
	return &ForceError{ID: id, Actor: w.actor.Principal, Kind: w.actor.Kind, Session: w.actor.Session}
}

// startHolds returns what holds issue id back from a start at now, by
// ready's rule (blockedCTE), or nil when nothing does. A refusal names
// the unclosed blockers of id or of its nearest unclosed ancestor that
// has any, and the deferral of id or of its nearest deferred ancestor;
// a forced start records those of every level (overrides).
func startHolds(ctx context.Context, q querier, id IssueID, now time.Time) (*BlockedError, error) {
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE
anc (id, parent_id, status, defer_until, depth) AS (
  SELECT id, parent_id, status, defer_until, 0 FROM issues WHERE id = $1
  UNION ALL
  SELECT i.id, i.parent_id, i.status, i.defer_until, a.depth + 1 FROM issues i JOIN anc a ON i.id = a.parent_id
)
SELECT a.id, a.status, a.defer_until, t.id FROM anc a
LEFT JOIN deps d ON d.from_id = a.id AND d.type IN (`+readyBlocking+`) AND a.status <> 'closed'
LEFT JOIN issues t ON t.id = d.to_id AND t.status <> 'closed'
ORDER BY a.depth, t.id`, string(id))
	if err != nil {
		return nil, fmt.Errorf("blockers of %s: %w", id, err)
	}
	defer func() { _ = rows.Close() }()
	e := &BlockedError{ID: id}
	var blockersAt IssueID
	for rows.Next() {
		var (
			at         IssueID
			status     Status
			deferUntil sql.NullTime
			target     sql.NullString
		)
		if err := rows.Scan(&at, &status, &deferUntil, &target); err != nil {
			return nil, fmt.Errorf("blockers of %s: %w", id, err)
		}
		// An ancestor has a row for each of its blockers, and one when it
		// has none: its deferral is noted once.
		if (status == StatusDeferred || deferUntil.Valid && deferUntil.Time.After(now)) && !slices.Contains(e.deferred, at) {
			e.deferred = append(e.deferred, at)
			e.noteLevel(at)
			if !e.Deferred {
				e.Deferred = true
				if at != id {
					e.DeferredVia = at
				}
				if deferUntil.Valid && deferUntil.Time.After(now) {
					e.Until = deferUntil.Time.UTC()
				}
			}
		}
		if !target.Valid {
			continue
		}
		if e.held == nil {
			e.held = map[IssueID][]IssueID{}
		}
		e.held[at] = append(e.held[at], IssueID(target.String))
		e.noteLevel(at)
		if blockersAt != "" && blockersAt != at {
			continue
		}
		blockersAt = at
		if len(e.Blockers) < MaxNamedBlockers {
			e.Blockers = append(e.Blockers, IssueID(target.String))
		} else {
			e.More++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("blockers of %s: %w", id, err)
	}
	if blockersAt != id {
		e.Via = blockersAt
	}
	if len(e.Blockers) == 0 && !e.Deferred {
		return nil, nil
	}
	return e, nil
}

// overrides is what a forced start records in its event of the holds it
// overrode, or nil when nothing held the issue, at every level and not
// only the nearest a refusal names: blockers_overridden maps the issue
// and each ancestor with unclosed blockers to all of them, and
// deferrals_overridden lists the issue and each ancestor deferred,
// nearest first. Each level's blockers are bounded by deps_per_issue,
// and the levels by most, levels_per_forced_start (rule 18): the
// nearest most levels are recorded, and levels_not_recorded counts the
// rest, set only when there are any.
func (e *BlockedError) overrides(most int) map[string]any {
	if e == nil {
		return nil
	}
	held, deferred := e.held, e.deferred
	m := map[string]any{}
	if len(e.levels) > most {
		kept := e.levels[:most]
		held = map[IssueID][]IssueID{}
		for _, at := range kept {
			if bs, ok := e.held[at]; ok {
				held[at] = bs
			}
		}
		deferred = slices.DeleteFunc(slices.Clone(deferred), func(at IssueID) bool { return !slices.Contains(kept, at) })
		m["levels_not_recorded"] = len(e.levels) - most
	}
	if len(held) > 0 {
		m["blockers_overridden"] = held
	}
	if len(deferred) > 0 {
		m["deferrals_overridden"] = deferred
	}
	return m
}

// noteLevel adds at to the levels that hold the issue back, once: a
// level's rows come together, nearest level first.
func (e *BlockedError) noteLevel(at IssueID) {
	if n := len(e.levels); n == 0 || e.levels[n-1] != at {
		e.levels = append(e.levels, at)
	}
}
