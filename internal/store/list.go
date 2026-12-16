package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Cursor is an opaque position in a paged read: [Store.List],
// [Store.CommentsPage] or [Store.HistoryPage]. Pass a cursor back only to
// the kind of read that returned it.
type Cursor string

// cursorPos is a List cursor's position: the last issue's created_at and
// ID, in List's order.
type cursorPos struct {
	At int64   `json:"t"` // created_at, Unix microseconds
	ID IssueID `json:"i"`
}

// encodeCursor makes the cursor of the page after the issue id, created
// at at.
func encodeCursor(at time.Time, id IssueID) Cursor {
	b, _ := json.Marshal(cursorPos{At: at.UnixMicro(), ID: id}) //nolint:errchkjson // plain struct
	return Cursor(base64.RawURLEncoding.EncodeToString(b))
}

// decodeCursor reads a cursor from encodeCursor, refusing a malformed one
// with ErrInvalid.
func decodeCursor(c Cursor) (cursorPos, error) {
	var p cursorPos
	b, err := base64.RawURLEncoding.DecodeString(string(c))
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err == nil {
		err = p.ID.Validate()
	}
	if err != nil {
		return cursorPos{}, fmt.Errorf("%w: cursor", ErrInvalid)
	}
	return p, nil
}

// List returns issues matching f, oldest first, one page at a time, each
// from one snapshot: pass the page's Next as f.Cursor to read the one
// after it. A status, type or label that is not valid, or a malformed
// cursor, is refused with ErrInvalid.
func (s *Store) List(ctx context.Context, f Filter) (IssuePage, error) {
	q, args, limit, err := listQuery(f, issueCols)
	if err != nil {
		return IssuePage{}, err
	}
	tx, end, err := s.beginRead(ctx)
	if err != nil {
		return IssuePage{}, fmt.Errorf("list: %w", err)
	}
	defer end()
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return IssuePage{}, fmt.Errorf("list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var page IssuePage
	for rows.Next() {
		is, err := scanIssue(rows)
		if err != nil {
			return IssuePage{}, fmt.Errorf("list: %w", err)
		}
		page.Issues = append(page.Issues, is)
	}
	if err := rows.Err(); err != nil {
		return IssuePage{}, fmt.Errorf("list: %w", err)
	}
	if len(page.Issues) > limit {
		page.Issues = page.Issues[:limit]
		last := page.Issues[limit-1]
		page.Next = encodeCursor(last.CreatedAt, last.ID)
	}
	return page, withLabels(ctx, tx, page.Issues)
}

// ListSummaries is [Store.List] for a list that shows only each issue's
// [Summary]: the same issues in the same pages, with the same cursors,
// read in one query without their long texts or their labels. Each
// issue's children are counted, unclosed and in all, templates aside,
// for the rows of the page alone: the page is picked first, and each of
// its rows then reads issues_parent's index.
func (s *Store) ListSummaries(ctx context.Context, f Filter) (SummaryPage, error) {
	q, args, limit, err := listQuery(f, `i.id, i.title, i.status, i.priority, i.type, i.parent_id, i.due_at, i.defer_until, i.created_at`)
	if err != nil {
		return SummaryPage{}, err
	}
	q = `SELECT p.*, k.open, k.total FROM (` + q + `) p CROSS JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE c.status <> 'closed') AS open, COUNT(*) AS total
  FROM issues c WHERE c.parent_id = p.id AND c.template = FALSE
) k ORDER BY p.created_at, p.id`
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return SummaryPage{}, fmt.Errorf("list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var page SummaryPage
	var lastAt time.Time // the created_at of the page's last issue
	for rows.Next() {
		var sm Summary
		var at time.Time
		var due, deferUntil sql.NullTime
		var parent sql.NullString
		if err := rows.Scan(&sm.ID, &sm.Title, &sm.Status, &sm.Priority, &sm.Type, &parent, &due, &deferUntil, &at,
			&sm.OpenChildren, &sm.Children); err != nil {
			return SummaryPage{}, fmt.Errorf("list: %w", err)
		}
		if len(page.Issues) < limit {
			lastAt = at
		}
		sm.ParentID, sm.DueAt, sm.DeferUntil = IssueID(parent.String), orZero(due), orZero(deferUntil)
		page.Issues = append(page.Issues, sm)
	}
	if err := rows.Err(); err != nil {
		return SummaryPage{}, fmt.Errorf("list: %w", err)
	}
	if len(page.Issues) > limit {
		page.Issues = page.Issues[:limit]
		page.Next = encodeCursor(lastAt, page.Issues[limit-1].ID)
	}
	return page, nil
}

// listQuery returns the query of List and ListSummaries for f, selecting
// cols, a constant list of columns of issues aliased i, with its
// arguments and the page's size. The query reads one row past the page,
// which says whether there is a next one.
func listQuery(f Filter, cols string) (string, []any, int, error) {
	limit := clampLimit(f.Limit, 50, 500)
	var where []string
	var p params
	in := func(col string, n int, val func(int) any) {
		if n == 0 {
			return
		}
		vals := make([]any, n)
		for i := range n {
			vals[i] = val(i)
		}
		where = append(where, col+" IN ("+p.add(vals...)+")")
	}
	for _, st := range f.Statuses {
		if !st.Valid() {
			return "", nil, 0, fmt.Errorf("%w: status %q", ErrInvalid, st)
		}
	}
	for _, t := range f.Types {
		if !t.Valid() {
			return "", nil, 0, fmt.Errorf("%w: type %q", ErrInvalid, t)
		}
	}
	in("i.status", len(f.Statuses), func(i int) any { return string(f.Statuses[i]) })
	in("i.type", len(f.Types), func(i int) any { return string(f.Types[i]) })
	in("i.priority", len(f.Priorities), func(i int) any { return int(f.Priorities[i]) })
	if f.Assignee != "" {
		where = append(where, "i.assignee = "+p.add(f.Assignee))
	}
	if f.ParentID != "" {
		where = append(where, "i.parent_id = "+p.add(string(f.ParentID)))
	}
	for _, l := range f.Labels {
		if err := validLabel(l); err != nil {
			return "", nil, 0, err
		}
		where = append(where, "EXISTS (SELECT 1 FROM labels l WHERE l.issue_id = i.id AND l.label = "+p.add(l)+")")
	}
	if f.Cursor != "" {
		c, err := decodeCursor(f.Cursor)
		if err != nil {
			return "", nil, 0, err
		}
		at := p.add(time.UnixMicro(c.At).UTC())
		where = append(where, "(i.created_at > "+at+" OR (i.created_at = "+at+" AND i.id > "+p.add(string(c.ID))+"))")
	}
	q := `SELECT ` + cols + ` FROM issues i`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ") //nolint:gosec // fixed clauses; values are placeholders
	}
	q += " ORDER BY i.created_at, i.id LIMIT " + p.add(limit+1)
	return q, p.args, limit, nil
}
