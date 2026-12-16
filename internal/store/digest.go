package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Digest limits.
const (
	// StalledAfter is how long an in-progress issue may go without an
	// event (an edit, comment, handoff or edge) before Digest calls it
	// stalled.
	StalledAfter = 48 * time.Hour
	// MaxDigestWindow bounds how far back a digest reads.
	MaxDigestWindow = 366 * 24 * time.Hour
	// DigestItems is how many issues each digest section lists; its total
	// counts them all.
	DigestItems = 10
	// DigestCreated is how many created issues are listed, highest
	// priority first.
	DigestCreated = 5
	// digestNote is how much of a handoff note a digest quotes.
	digestNote = 200
	// digestRows bounds the rows one section reads; past it the section's
	// total is a lower bound and Digest.Capped is set.
	digestRows = 10000
)

// DigestFilter selects what Digest summarizes.
type DigestFilter struct {
	// Since starts the window. If zero, the window is Window back from the
	// server's now, and Window must be positive.
	Since  time.Time
	Window time.Duration
	// By keeps only what this principal did: the events they made, and the
	// issues assigned to them for in progress, stalled and blocked.
	By string
	// Labels keeps only issues with every one of these labels (for
	// discovered work, on either the new issue or the one it came from).
	Labels []string
	// ConflictAge is how long a conflict is open before Conflicts lists
	// it; 0 takes DefaultConflictAge.
	ConflictAge time.Duration
	// DueSoon is how far ahead a due date makes an issue due soon; 0
	// takes DefaultDueSoon.
	DueSoon time.Duration
}

// DigestItem is one issue in a digest section. What By and At mean depends
// on the section; see Digest.
type DigestItem struct {
	ID       IssueID
	Title    string
	Priority Priority
	By       string
	At       time.Time
	// Note is the start of the latest handoff note (handed off only).
	Note string
	// From is the issue the work was discovered from (discovered only).
	From IssueID
	// BlockedBy lists the unclosed blockers (blocked only).
	BlockedBy []IssueID
}

// DigestSection is a capped list and the count of everything it matched.
type DigestSection struct {
	Total int
	Items []DigestItem
}

// Digest is a deterministic summary of a time window and of the work in
// flight at its end. Event sections list each issue once, newest event
// first, with By the principal who made the event and At its time.
type Digest struct {
	// Since and Now bound the window, on the server's clock.
	Since, Now time.Time
	// Events counts the events in the window that match the filter.
	Events int
	// Closed lists issues closed in the window and still closed.
	Closed DigestSection
	// Started lists issues set in_progress in the window.
	Started DigestSection
	// InProgress lists issues in progress now; By is the assignee, and At
	// when the issue was last set in_progress. Highest priority first,
	// then longest running.
	InProgress DigestSection
	// Stalled lists issues in progress with no event for StalledAfter; At
	// is the last event. Longest idle first.
	Stalled DigestSection
	// Blocked lists unclosed issues held back by unclosed blockers now; By
	// is the assignee, and At is zero.
	Blocked DigestSection
	// HandedOff lists issues with a handoff note in the window, quoting
	// the latest.
	HandedOff DigestSection
	// Created lists issues created in the window, highest priority first.
	Created DigestSection
	// Discovered lists issues linked discovered-from in the window; From
	// is the issue each came from.
	Discovered DigestSection
	// Conflicts lists the conflicts open for longer than the filter's
	// ConflictAge, whenever they were parked (design §18.7), oldest
	// first; By is the author of the parked update, At when it was
	// parked, and Note names the field and the conflict.
	Conflicts DigestSection
	// Ready, DueSoon and Overdue are the issues whose defer_until passed
	// in the window and are ready now, those due within the filter's
	// DueSoon, and those past their due date, as [Dates] has them.
	Ready, DueSoon, Overdue DigestSection
	// Landing lists the issues awaiting landing, as [Dates] has it.
	Landing DigestSection
	// Closeout lists the epics whose last child has closed and that are
	// not closed themselves, with the close-out lines of their profiles
	// as Note, joined by "; " (design §21.7).
	Closeout DigestSection
	// Usage totals the time held and the tokens reported in the window
	// (design §12.1), filtered like the sections.
	Usage DigestUsage
	// Capped reports that a section had more rows than a digest reads,
	// so its total is a lower bound.
	Capped bool
}

// Digest summarizes the events since f's window start and the issues in
// flight now, in one read-only snapshot. A zero Since with a Window that
// is not positive, a start in the future or more than MaxDigestWindow
// back, a By that is not one line of safe text, and a label that is not
// valid are refused with ErrInvalid.
func (s *Store) Digest(ctx context.Context, f DigestFilter) (Digest, error) {
	now := s.now()
	d := Digest{Now: now, Since: f.Since.UTC()}
	if f.Since.IsZero() {
		if f.Window <= 0 {
			return Digest{}, fmt.Errorf("%w: digest window must be positive", ErrInvalid)
		}
		d.Since = now.Add(-f.Window)
	}
	switch {
	case d.Since.After(now):
		return Digest{}, fmt.Errorf("%w: since %s is in the future", ErrInvalid, d.Since.Format(time.RFC3339))
	case now.Sub(d.Since) > MaxDigestWindow:
		return Digest{}, fmt.Errorf("%w: since reaches back more than %d days", ErrInvalid, MaxDigestWindow/(24*time.Hour))
	}
	if err := checkLine("by", f.By, maxName, false); err != nil {
		return Digest{}, err
	}
	for _, l := range f.Labels {
		if err := validLabel(l); err != nil {
			return Digest{}, err
		}
	}
	f.Labels = distinctNonEmpty(f.Labels)
	f.Since = d.Since

	tx, err := s.r.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Digest{}, fmt.Errorf("digest: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // read-only: nothing to keep
	q := &digestQuery{tx: tx, f: f, now: now, names: s.names}
	if err := q.run(ctx, &d); err != nil {
		return Digest{}, fmt.Errorf("digest: %w", err)
	}
	return d, nil
}

// digestQuery runs a digest's queries in one read-only transaction, as
// of now. capped is set once a section reads more than digestRows rows.
type digestQuery struct {
	tx *sql.Tx
	// names is how the event log keeps principals (Options.Names).
	names  nameMap
	f      DigestFilter
	now    time.Time
	capped bool
	// waiting is what landing found waiting for each check, by its name,
	// which stale reads.
	waiting map[string]checkWaiting
}

// eventPrincipal is the column of an event's principal in the digest's
// queries, which the --by filter matches by each form the log keeps.
const eventPrincipal = "e.principal"

// JSON fields of an event's after_state that digest sections test.
const (
	afterStatus = `(e.after_state->>'status')`
	afterKind   = `(e.after_state->>'kind')`
	afterType   = `(e.after_state->>'type')`
	// afterTo is a dependency's to, an issue's id. A state keeps a
	// principal's handle under to where the value is a principal's name
	// (stateKeys), so were a principal named like an issue's id, the
	// label filter below would not match that dependency.
	afterTo = `(e.after_state->>'to')`
)

// run fills in d: Events, every section and Capped.
func (q *digestQuery) run(ctx context.Context, d *Digest) error {
	if err := q.events(ctx, d); err != nil {
		return err
	}
	type section struct {
		out  *DigestSection
		op   Op
		cond string
		max  int
	}
	for _, sc := range []section{
		{&d.Closed, OpIssueClose, `AND i.status = 'closed'`, DigestItems},
		{&d.Started, OpIssueUpdate, `AND ` + afterStatus + ` = 'in_progress'`, DigestItems},
		{&d.HandedOff, OpCommentAdd, `AND ` + afterKind + ` = 'handoff'`, DigestItems},
		{&d.Created, OpIssueCreate, ``, DigestCreated},
		{&d.Discovered, OpDepAdd, `AND ` + afterType + ` = 'discovered-from'`, DigestItems},
	} {
		items, err := q.windowed(ctx, sc.op, sc.cond)
		if err != nil {
			return fmt.Errorf("%s: %w", sc.op, err)
		}
		if sc.op == OpIssueCreate {
			slices.SortStableFunc(items, func(a, b DigestItem) int { return int(a.Priority - b.Priority) })
		}
		*sc.out = DigestSection{Total: len(items), Items: items[:min(len(items), sc.max)]}
	}
	if err := q.inProgress(ctx, d); err != nil {
		return err
	}
	if err := q.blocked(ctx, d); err != nil {
		return err
	}
	if err := q.conflicts(ctx, d); err != nil {
		return err
	}
	var dt Dates
	if err := q.dates(ctx, &dt); err != nil {
		return fmt.Errorf("dates: %w", err)
	}
	d.Ready, d.DueSoon, d.Overdue = dt.Ready, dt.DueSoon, dt.Overdue
	if err := q.landing(ctx, &d.Landing); err != nil {
		return err
	}
	if err := q.closeout(ctx, &d.Closeout); err != nil {
		return err
	}
	if err := q.usage(ctx, d); err != nil {
		return err
	}
	d.Capped = q.capped
	return nil
}

// filters returns the by and label conditions, adding their arguments to
// p. by names the column holding the principal; labelOn the issue id
// columns, any of which may carry the labels, all of them on one issue.
func (q *digestQuery) filters(p *params, by string, labelOn ...string) string {
	var b strings.Builder
	switch {
	case q.f.By == "":
	case by == eventPrincipal:
		// The log keeps a principal's handle, or its name where it kept
		// one before the principal had a row (names.go).
		forms := q.names.forms(q.f.By)
		ph := make([]string, len(forms))
		for i, f := range forms {
			ph[i] = p.add(f)
		}
		b.WriteString(" AND " + by + " IN (" + strings.Join(ph, ", ") + ")")
	default:
		b.WriteString(" AND " + by + " = " + p.add(q.f.By))
	}
	if len(q.f.Labels) > 0 && len(labelOn) > 0 {
		labels := make([]string, len(q.f.Labels))
		for i, l := range q.f.Labels {
			labels[i] = p.add(l)
		}
		alts := make([]string, len(labelOn))
		for i, col := range labelOn {
			all := make([]string, len(labels))
			for j, label := range labels {
				all[j] = `EXISTS (SELECT 1 FROM labels l WHERE l.issue_id = ` + col + ` AND l.label = ` + label + `)`
			}
			alts[i] = "(" + strings.Join(all, " AND ") + ")"
		}
		b.WriteString(" AND (" + strings.Join(alts, " OR ") + ")")
	}
	return b.String()
}

// events counts the events in the window that match the filter.
func (q *digestQuery) events(ctx context.Context, d *Digest) error {
	p := params{args: []any{q.f.Since}}
	cond := q.filters(&p, eventPrincipal, "e.target")
	err := q.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM events e WHERE e.at >= $1`+cond, //nolint:gosec // constant clauses; values are placeholders
		p.args...).Scan(&d.Events)
	if err != nil {
		return fmt.Errorf("events: %w", err)
	}
	return nil
}

// windowed lists the issues with an op event in the window, once each,
// newest event first. cond is a constant condition on e and i.
func (q *digestQuery) windowed(ctx context.Context, op Op, cond string) ([]DigestItem, error) {
	labelOn := []string{"i.id"}
	if op == OpDepAdd {
		labelOn = append(labelOn, afterTo)
	}
	p := params{args: []any{q.f.Since, string(op)}}
	fcond := q.filters(&p, eventPrincipal, labelOn...)
	// Only a handoff's note and a discovered issue's source come from the
	// event's state. For the other sections it stays in the database: a
	// create's is the whole issue, its long texts and all.
	state := "NULL"
	if op == OpCommentAdd || op == OpDepAdd {
		state = "e.after_state"
	}
	head := `SELECT i.id, i.title, i.priority, e.principal, e.at, ` + state + `
FROM events e JOIN issues i ON i.id = e.target
WHERE e.at >= $1 AND e.op = $2 `
	query := head + cond + fcond + " ORDER BY e.seq DESC LIMIT " + p.add(digestRows+1) //nolint:gosec // constant clauses; values are placeholders
	rows, err := q.tx.QueryContext(ctx, query, p.args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []DigestItem
	seen := map[IssueID]bool{}
	n := 0
	for rows.Next() {
		var it DigestItem
		var after []byte
		if err := rows.Scan(&it.ID, &it.Title, &it.Priority, &it.By, &it.At, &after); err != nil {
			return nil, err
		}
		if n++; n > digestRows {
			q.capped = true
			break
		}
		if seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		it.At = it.At.UTC()
		it.By = q.names.shown(it.By)
		after = q.names.shownState(after)
		switch op {
		case OpCommentAdd:
			var c Comment
			if err := json.Unmarshal(after, &c); err != nil {
				return nil, fmt.Errorf("handoff on %s: %w", it.ID, err)
			}
			it.Note = clip(c.Body, digestNote)
		case OpDepAdd:
			var dep Dep
			if err := json.Unmarshal(after, &dep); err != nil {
				return nil, fmt.Errorf("edge from %s: %w", it.ID, err)
			}
			it.From = dep.To
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// inProgress lists the issues in progress now, when each was taken and
// when it last had an event, and from that the stalled ones.
func (q *digestQuery) inProgress(ctx context.Context, d *Digest) error {
	var p params
	fcond := q.filters(&p, "i.assignee", "i.id")
	const head = `SELECT i.id, i.title, i.priority, COALESCE(i.assignee, ''), i.updated_at,
  MAX(e.at), MAX(CASE WHEN ` + afterStatus + ` = 'in_progress' THEN e.at END)
FROM issues i LEFT JOIN events e ON e.target = i.id
WHERE i.status = 'in_progress'`
	query := head + fcond + " GROUP BY i.id, i.title, i.priority, i.assignee, i.updated_at ORDER BY i.id LIMIT " + p.add(digestRows+1) //nolint:gosec // constant clauses; values are placeholders
	rows, err := q.tx.QueryContext(ctx, query, p.args...)
	if err != nil {
		return fmt.Errorf("in progress: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var taken, idle []DigestItem
	for rows.Next() {
		var it DigestItem
		var updated time.Time
		var last, start sql.NullTime
		if err := rows.Scan(&it.ID, &it.Title, &it.Priority, &it.By, &updated, &last, &start); err != nil {
			return fmt.Errorf("in progress: %w", err)
		}
		if len(taken) == digestRows {
			q.capped = true
			break
		}
		it.At = orTime(start, updated)
		taken = append(taken, it)
		if l := orTime(last, updated); q.now.Sub(l) > StalledAfter {
			it.At = l
			idle = append(idle, it)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("in progress: %w", err)
	}
	slices.SortFunc(taken, func(a, b DigestItem) int {
		if a.Priority != b.Priority {
			return int(a.Priority - b.Priority)
		}
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(string(a.ID), string(b.ID))
	})
	slices.SortFunc(idle, func(a, b DigestItem) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(string(a.ID), string(b.ID))
	})
	d.InProgress = DigestSection{Total: len(taken), Items: taken[:min(len(taken), DigestItems)]}
	d.Stalled = DigestSection{Total: len(idle), Items: idle[:min(len(idle), DigestItems)]}
	return nil
}

// blocked lists unclosed issues held back by unclosed blockers, as
// Blocked does. Unlike Blocked, it leaves out an issue that only waits on
// its own open children: that is how a parent is while its work goes on,
// not something to look at.
func (q *digestQuery) blocked(ctx context.Context, d *Digest) error {
	p := params{args: []any{q.now}}
	fcond := q.filters(&p, "i.assignee", "i.id")
	rows, err := q.tx.QueryContext(ctx, blockedCTE+`SELECT i.id, i.title, i.priority, COALESCE(i.assignee, ''), b.via
FROM issues i JOIN blocked b ON b.id = i.id
WHERE i.status <> 'closed'`+fcond+`
ORDER BY i.priority, i.created_at, i.id, b.depth
LIMIT `+p.add(digestRows+1), p.args...) //nolint:gosec // constant clauses; values are placeholders
	if err != nil {
		return fmt.Errorf("blocked: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var items []DigestItem
	var vias []IssueID
	seen := map[IssueID]bool{}
	n := 0
	for rows.Next() {
		var it DigestItem
		var via IssueID
		if err := rows.Scan(&it.ID, &it.Title, &it.Priority, &it.By, &via); err != nil {
			return fmt.Errorf("blocked: %w", err)
		}
		if n++; n > digestRows {
			q.capped = true
			break
		}
		if seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		items = append(items, it)
		vias = append(vias, via)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("blocked: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("blocked: %w", err)
	}
	d.Blocked = DigestSection{Total: len(items), Items: items[:min(len(items), DigestItems)]}
	by, err := blockerMap(ctx, q.tx, vias[:len(d.Blocked.Items)])
	if err != nil {
		return err
	}
	for i := range d.Blocked.Items {
		d.Blocked.Items[i].BlockedBy = by[vias[i]]
	}
	return nil
}

// conflicts lists the conflicts open longer than the filter's
// ConflictAge, as Digest.Conflicts says.
func (q *digestQuery) conflicts(ctx context.Context, d *Digest) error {
	age := cmp.Or(q.f.ConflictAge, DefaultConflictAge)
	p := params{args: []any{q.now.Add(-age)}}
	fcond := q.filters(&p, "c.author", "i.id")
	const head = `SELECT i.id, i.title, i.priority, c.author, c.parked_at, c.id, c.field
FROM conflicts c JOIN issues i ON i.id = c.issue_id
WHERE c.resolved_at IS NULL AND c.parked_at <= $1`
	query := head + fcond + " ORDER BY c.parked_at, c.id LIMIT " + p.add(digestRows+1) //nolint:gosec // constant clauses; values are placeholders
	rows, err := q.tx.QueryContext(ctx, query, p.args...)
	if err != nil {
		return fmt.Errorf("conflicts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var items []DigestItem
	for rows.Next() {
		var it DigestItem
		var id int64
		var field string
		if err := rows.Scan(&it.ID, &it.Title, &it.Priority, &it.By, &it.At, &id, &field); err != nil {
			return fmt.Errorf("conflicts: %w", err)
		}
		if len(items) == digestRows {
			q.capped = true
			break
		}
		it.At = it.At.UTC()
		it.Note = fmt.Sprintf("%s (conflict %d)", field, id)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("conflicts: %w", err)
	}
	d.Conflicts = DigestSection{Total: len(items), Items: items[:min(len(items), DigestItems)]}
	return nil
}

// orTime returns t, or def when t is NULL, in UTC.
func orTime(t sql.NullTime, def time.Time) time.Time {
	if t.Valid {
		return t.Time.UTC()
	}
	return def.UTC()
}

// clip cuts s to at most n bytes on a rune boundary, adding "…".
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
