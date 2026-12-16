package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// Dates on an issue (design §20.3): defer_until, not before, and due_at,
// due by. Ready leaves an issue out until its defer_until, on itself or
// an ancestor. Neither date ends, expires or reassigns anything when it
// passes; Dates and Digest notice them when read, from the store's time
// (rule 19), with no timer.

// DefaultDueSoon is how far ahead an issue's due date makes it due soon,
// when the reader gives no window: the server's due_soon setting.
const DefaultDueSoon = 24 * time.Hour

// MaxDueSoon bounds the due-soon window.
const MaxDueSoon = 366 * 24 * time.Hour

// DatesFilter selects what Dates reads: issues whose defer_until passed
// since Since (zero means a day back from now), and those due within
// DueSoon of now (zero means DefaultDueSoon).
type DatesFilter struct {
	Since   time.Time
	DueSoon time.Duration
}

// Dates is what dates say at Now. Each section is a capped list and the
// count of what it matched; an item's At is its date, and By its
// assignee.
type Dates struct {
	Since, Now time.Time
	// Ready lists the issues ready now whose defer_until passed after
	// Since: those that became ready because their date came. Earliest
	// date first.
	Ready DigestSection
	// DueSoon lists unclosed issues due after now and within the window,
	// soonest first.
	DueSoon DigestSection
	// Overdue lists unclosed issues due at or before now, longest
	// overdue first.
	Overdue DigestSection
	// Landing lists the issues awaiting landing (design §21.5): open or
	// in progress, handed off (their last handoff of state done, with no
	// reopen since), and a check their workflow requires not passed. At
	// is the handoff's time, By the assignee (the handoff's author when
	// none, as for a released issue; a By filter matches the same), and
	// Note the checks as a refusal names them. Longest waiting first.
	Landing DigestSection
	// Stale lists the checks issues awaiting landing have waited for
	// more than proto.StaleReportAfter with no report of them since, in
	// name order.
	Stale []StaleCheck
	// Capped reports that a section matched more rows than are read, so
	// its total is a lower bound.
	Capped bool
}

// Dates reads what f selects in one snapshot. A Since in the future, or
// more than MaxDigestWindow back, and a window outside zero to
// MaxDueSoon, are refused with ErrInvalid.
func (s *Store) Dates(ctx context.Context, f DatesFilter) (Dates, error) {
	now := s.now()
	since := f.Since.UTC()
	if since.IsZero() {
		since = now.Add(-24 * time.Hour)
	}
	switch {
	case since.After(now):
		return Dates{}, fmt.Errorf("%w: since %s is in the future", ErrInvalid, since.Format(time.RFC3339))
	case now.Sub(since) > MaxDigestWindow:
		return Dates{}, fmt.Errorf("%w: since reaches back more than %d days", ErrInvalid, MaxDigestWindow/(24*time.Hour))
	case f.DueSoon < 0 || f.DueSoon > MaxDueSoon:
		return Dates{}, fmt.Errorf("%w: due soon must be a window of up to %d days", ErrInvalid, MaxDueSoon/(24*time.Hour))
	}
	tx, err := s.r.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Dates{}, fmt.Errorf("dates: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // read-only: nothing to keep
	q := &digestQuery{tx: tx, f: DigestFilter{Since: since, DueSoon: f.DueSoon}, now: now, names: s.names}
	d := Dates{Since: since, Now: now}
	if err := q.dates(ctx, &d); err != nil {
		return Dates{}, fmt.Errorf("dates: %w", err)
	}
	if err := q.landing(ctx, &d.Landing); err != nil {
		return Dates{}, fmt.Errorf("dates: %w", err)
	}
	if err := q.stale(ctx, &d.Stale); err != nil {
		return Dates{}, fmt.Errorf("dates: %w", err)
	}
	d.Capped = q.capped
	return d, nil
}

// dates fills in d's sections, as of q.now, for the digest's window and
// due-soon window, filtered by its By (the assignee) and Labels.
func (q *digestQuery) dates(ctx context.Context, d *Dates) error {
	soon := cmp.Or(q.f.DueSoon, DefaultDueSoon)
	const cols = `SELECT i.id, i.title, i.priority, COALESCE(i.assignee, ''), `
	// Each query's own arguments come first, numbered in its text; the
	// filters' and the limit follow.
	for _, sc := range []struct {
		name  string
		out   *DigestSection
		query string
		args  []any
		order string
	}{
		{"ready", &d.Ready, blockedCTE + cols + `i.defer_until FROM issues i
WHERE i.status = 'open' AND i.template = FALSE AND i.type <> 'gate'
  AND i.id NOT IN (SELECT id FROM blocked) AND i.id NOT IN (SELECT id FROM deferred)
  AND i.id NOT IN (SELECT id FROM waiting)
  AND i.defer_until > $2 AND i.defer_until <= $1`, []any{q.now, q.f.Since}, ` ORDER BY i.defer_until, i.id`},
		{"due soon", &d.DueSoon, cols + `i.due_at FROM issues i
WHERE i.status <> 'closed' AND i.due_at > $1 AND i.due_at <= $2`, []any{q.now, q.now.Add(soon)}, ` ORDER BY i.due_at, i.id`},
		{"overdue", &d.Overdue, cols + `i.due_at FROM issues i
WHERE i.status <> 'closed' AND i.due_at <= $1`, []any{q.now}, ` ORDER BY i.due_at, i.id`},
	} {
		p := params{args: sc.args}
		query := sc.query + q.filters(&p, "i.assignee", "i.id") + sc.order + ` LIMIT ` + p.add(digestRows+1)
		items, err := q.dated(ctx, query, p.args)
		if err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
		*sc.out = DigestSection{Total: len(items), Items: items[:min(len(items), DigestItems)]}
	}
	return nil
}

// dated runs one of dates' queries, which select an issue's id, title,
// priority, assignee and date, and reads at most digestRows rows.
func (q *digestQuery) dated(ctx context.Context, query string, args []any) ([]DigestItem, error) {
	rows, err := q.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []DigestItem
	for rows.Next() {
		var it DigestItem
		if err := rows.Scan(&it.ID, &it.Title, &it.Priority, &it.By, &it.At); err != nil {
			return nil, err
		}
		if len(out) == digestRows {
			q.capped = true
			break
		}
		it.At = it.At.UTC()
		out = append(out, it)
	}
	return out, rows.Err()
}

// landingRows bounds the issues landing reads: each costs a read of its
// events and its gates.
const landingRows = 500

// landing fills in out with the issues awaiting landing, as
// Dates.Landing says, filtered by the digest's By (the assignee) and
// Labels.
func (q *digestQuery) landing(ctx context.Context, out *DigestSection) error {
	var p params
	// A released or lapsed issue has no assignee: the handoff's author
	// stands for it, in By and in the filter.
	const who = `COALESCE(i.assignee, h.author)`
	const head = `SELECT i.id, i.title, i.priority, ` + who + `, h.at FROM issues i
JOIN ` + handedOffJoin + `
WHERE i.status IN ('open', 'in_progress')`
	query := head + q.filters(&p, who, "i.id") + ` ORDER BY h.at, i.id LIMIT ` + p.add(landingRows+1) //nolint:gosec // constant clauses; values are placeholders
	rows, err := q.tx.QueryContext(ctx, query, p.args...)
	if err != nil {
		return fmt.Errorf("awaiting landing: %w", err)
	}
	var found []DigestItem
	for rows.Next() {
		var it DigestItem
		if err := rows.Scan(&it.ID, &it.Title, &it.Priority, &it.By, &it.At); err != nil {
			_ = rows.Close()
			return fmt.Errorf("awaiting landing: %w", err)
		}
		if len(found) == landingRows {
			q.capped = true
			break
		}
		it.At = it.At.UTC()
		found = append(found, it)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("awaiting landing: %w", err)
	}
	var items []DigestItem
	for _, it := range found {
		waits, err := checkWaits(ctx, q.tx, q.names, it.ID)
		if err != nil {
			return fmt.Errorf("awaiting landing: %w", err)
		}
		if len(waits) == 0 {
			continue
		}
		it.Note = checksText(waits)
		items = append(items, it)
		for _, w := range waits {
			cw, ok := q.waiting[w.Check]
			if !ok || it.At.Before(cw.since) {
				cw.since = it.At
			}
			cw.n++
			if q.waiting == nil {
				q.waiting = map[string]checkWaiting{}
			}
			q.waiting[w.Check] = cw
		}
	}
	*out = DigestSection{Total: len(items), Items: items[:min(len(items), DigestItems)]}
	return nil
}

// StaleCheck is a required check that issues awaiting landing wait for,
// one of them for more than proto.StaleReportAfter, and that no issue of
// the project has had a report of in that time.
type StaleCheck struct {
	// Check is the check's name.
	Check string
	// Last is the time of its latest report on any issue; zero when it
	// was never reported.
	Last time.Time
	// Waiting counts the issues awaiting landing that wait for it.
	Waiting int
}

// checkWaiting is what waits for a check: how many issues awaiting
// landing, and the earliest of their handoffs.
type checkWaiting struct {
	n     int
	since time.Time
}

// stale fills in out with the checks that issues awaiting landing, as
// landing found them, have waited for more than proto.StaleReportAfter,
// and that have had no report since then, in the checks' order.
func (q *digestQuery) stale(ctx context.Context, out *[]StaleCheck) error {
	cutoff := q.now.Add(-proto.StaleReportAfter)
	var long []string // the checks an issue has waited for past the cutoff
	for _, check := range slices.Sorted(maps.Keys(q.waiting)) {
		if q.waiting[check].since.Before(cutoff) {
			long = append(long, check)
		}
	}
	if len(long) == 0 {
		return nil
	}
	// One scan of the ci gates for all of them; it runs only once an
	// issue has waited past the cutoff, so it needs no index of its own.
	args := make([]any, len(long))
	for i, c := range long {
		args[i] = c
	}
	const head = `SELECT g.check_name, MAX((g.report->>'at')::timestamptz) FROM gates g
WHERE g.kind = 'ci' AND g.report IS NOT NULL AND g.check_name IN (`
	query := head + placeholders(1, len(long)) + `) GROUP BY g.check_name` //nolint:gosec // placeholders only; values are arguments
	rows, err := q.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("stale checks: %w", err)
	}
	last := map[string]time.Time{}
	for rows.Next() {
		var check string
		var at time.Time
		if err := rows.Scan(&check, &at); err != nil {
			_ = rows.Close()
			return fmt.Errorf("stale checks: %w", err)
		}
		last[check] = at.UTC()
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("stale checks: %w", err)
	}
	for _, check := range long {
		if at, ok := last[check]; ok && !at.Before(cutoff) {
			continue
		}
		*out = append(*out, StaleCheck{Check: check, Last: last[check], Waiting: q.waiting[check].n})
	}
	return nil
}

// closeout fills in out with the epics that are open and whose children
// have all closed (design §21.7), oldest first, each with its profiles'
// close-out lines joined by "; " as Note; an epic whose profiles name no
// line is left out. It is filtered like landing.
func (q *digestQuery) closeout(ctx context.Context, out *DigestSection) error {
	var p params
	const head = `SELECT i.id, i.title, i.priority, COALESCE(i.assignee, ''), i.updated_at FROM issues i
WHERE i.type = 'epic' AND i.status <> 'closed'
  AND EXISTS (SELECT 1 FROM issues c WHERE c.parent_id = i.id)
  AND NOT EXISTS (SELECT 1 FROM issues c WHERE c.parent_id = i.id AND c.status <> 'closed')`
	query := head + q.filters(&p, "i.assignee", "i.id") + ` ORDER BY i.updated_at, i.id LIMIT ` + p.add(landingRows+1) //nolint:gosec // constant clauses; values are placeholders
	rows, err := q.tx.QueryContext(ctx, query, p.args...)
	if err != nil {
		return fmt.Errorf("epic close-out: %w", err)
	}
	var found []DigestItem
	for rows.Next() {
		var it DigestItem
		if err := rows.Scan(&it.ID, &it.Title, &it.Priority, &it.By, &it.At); err != nil {
			_ = rows.Close()
			return fmt.Errorf("epic close-out: %w", err)
		}
		if len(found) == landingRows {
			q.capped = true
			break
		}
		it.At = it.At.UTC()
		found = append(found, it)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("epic close-out: %w", err)
	}
	var items []DigestItem
	for _, it := range found {
		lines, err := closeoutLines(ctx, q.tx, q.names, it.ID)
		if err != nil {
			return fmt.Errorf("epic close-out: %w", err)
		}
		if len(lines) == 0 {
			continue
		}
		it.Note = strings.Join(lines, "; ")
		items = append(items, it)
	}
	*out = DigestSection{Total: len(items), Items: items[:min(len(items), DigestItems)]}
	return nil
}
