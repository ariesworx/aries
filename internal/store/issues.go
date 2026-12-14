package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// issueCols are the columns scanIssue reads, in its order, from issues
// aliased i.
const issueCols = `i.id, i.parent_id, i.title, i.body, i.design, i.acceptance, i.notes,
  i.status, i.priority, i.type, i.assignee, i.owner, i.due_at, i.defer_until,
  i.ephemeral, i.expires_at, i.pinned, i.template, i.metadata, i.close_reason,
  i.created_by, i.created_at, i.updated_at, i.closed_at, i.rev, i.account`

// scanner is a *sql.Row or *sql.Rows.
type scanner interface{ Scan(dest ...any) error }

// scanIssue scans issueCols, then extra, into an Issue. NULL becomes the
// zero value; Labels are left for attachLabels.
func scanIssue(sc scanner, extra ...any) (Issue, error) {
	var (
		is                               Issue
		parent, assignee, owner, reason  sql.NullString
		account                          sql.NullString
		due, deferUntil, expires, closed sql.NullTime
		meta                             []byte
	)
	dest := []any{&is.ID, &parent, &is.Title, &is.Body, &is.Design, &is.Acceptance, &is.Notes,
		&is.Status, &is.Priority, &is.Type, &assignee, &owner, &due, &deferUntil,
		&is.Ephemeral, &expires, &is.Pinned, &is.Template, &meta, &reason,
		&is.CreatedBy, &is.CreatedAt, &is.UpdatedAt, &closed, &is.Rev, &account}
	if err := sc.Scan(append(dest, extra...)...); err != nil {
		return Issue{}, err
	}
	is.ParentID = IssueID(parent.String)
	is.Assignee = assignee.String
	is.Owner = owner.String
	is.CloseReason = reason.String
	is.Account = account.String
	is.DueAt = timePtr(due)
	is.DeferUntil = timePtr(deferUntil)
	is.ExpiresAt = timePtr(expires)
	is.ClosedAt = timePtr(closed)
	if len(meta) > 0 {
		is.Metadata = json.RawMessage(meta)
	}
	return is, nil
}

// timePtr maps NULL to nil and a time to UTC.
func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	u := t.Time.UTC()
	return &u
}

// orZero maps NULL to the zero time and a time to UTC.
func orZero(t sql.NullTime) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}

// nullStr maps "" to NULL.
func nullStr[T ~string](s T) any {
	if s == "" {
		return nil
	}
	return string(s)
}

// nullTime maps nil and the zero time to NULL.
func nullTime(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Truncate(time.Microsecond)
}

// nullJSON maps empty and JSON null metadata to NULL, and refuses
// invalid JSON with ErrInvalid.
func nullJSON(m json.RawMessage) (any, error) {
	if len(m) == 0 || string(m) == "null" {
		return nil, nil
	}
	if !json.Valid(m) {
		return nil, fmt.Errorf("%w: metadata is not valid JSON", ErrInvalid)
	}
	return string(m), nil
}

// loadIssue reads one issue with its labels, or returns ErrNotFound.
func loadIssue(ctx context.Context, q querier, id IssueID) (Issue, error) {
	is, err := scanIssue(q.QueryRowContext(ctx, `SELECT `+issueCols+` FROM issues i WHERE i.id = $1`, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return Issue{}, fmt.Errorf("issue %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return Issue{}, fmt.Errorf("get issue %s: %w", id, err)
	}
	if err := attachLabels(ctx, q, []*Issue{&is}); err != nil {
		return Issue{}, err
	}
	return is, nil
}

// attachLabels fills Labels for each issue, sorted.
func attachLabels(ctx context.Context, q querier, issues []*Issue) error {
	if len(issues) == 0 {
		return nil
	}
	byID := make(map[IssueID]*Issue, len(issues))
	args := make([]any, len(issues))
	for i, is := range issues {
		byID[is.ID] = is
		args[i] = string(is.ID)
	}
	rows, err := q.QueryContext(ctx, `SELECT issue_id, label FROM labels WHERE issue_id IN (`+
		placeholders(1, len(args))+`) ORDER BY issue_id, label`, args...)
	if err != nil {
		return fmt.Errorf("labels: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id IssueID
		var l string
		if err := rows.Scan(&id, &l); err != nil {
			return fmt.Errorf("labels: %w", err)
		}
		if is := byID[id]; is != nil {
			is.Labels = append(is.Labels, l)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("labels: %w", err)
	}
	return nil
}

// params holds the arguments of a statement built in pieces, and numbers
// each one's placeholder as it is added, so that a piece written after
// another continues its numbering. The zero value starts at $1.
type params struct {
	args []any
}

// add appends vs and returns their placeholders, comma-separated: "$4",
// or "$4, $5, $6". It returns "" for none.
func (p *params) add(vs ...any) string {
	var b strings.Builder
	for i, v := range vs {
		if i > 0 {
			b.WriteString(", ")
		}
		p.args = append(p.args, v)
		b.WriteString("$" + strconv.Itoa(len(p.args)))
	}
	return b.String()
}

// placeholder returns the placeholder of a statement's n-th argument,
// $n: what a piece that follows n-1 arguments names its own by.
func placeholder(n int) string { return "$" + strconv.Itoa(n) }

// placeholders returns the placeholders of n arguments from the first-th
// on, comma-separated: placeholders(3, 2) is "$3, $4".
func placeholders(first, n int) string {
	var b strings.Builder
	for i := range n {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(placeholder(first + i))
	}
	return b.String()
}

// list is add for a slice of any type.
func list[T any](p *params, vs []T) string {
	var b strings.Builder
	for i, v := range vs {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(p.add(v))
	}
	return b.String()
}

// exists reports whether the issue id exists.
func exists(ctx context.Context, q querier, id IssueID) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues WHERE id = $1`, string(id)).Scan(&n); err != nil {
		return false, fmt.Errorf("lookup %s: %w", id, err)
	}
	return n > 0, nil
}

// mustExist returns ErrNotFound unless the issue id exists.
func mustExist(ctx context.Context, q querier, id IssueID) error {
	ok, err := exists(ctx, q, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("issue %s: %w", id, ErrNotFound)
	}
	return nil
}

// GetIssue returns one issue with its labels, from one snapshot, or
// ErrNotFound.
func (s *Store) GetIssue(ctx context.Context, id IssueID) (Issue, error) {
	if err := id.Validate(); err != nil {
		return Issue{}, err
	}
	tx, end, err := s.beginRead(ctx)
	if err != nil {
		return Issue{}, fmt.Errorf("get issue %s: %w", id, err)
	}
	defer end()
	return loadIssue(ctx, tx, id)
}

// normalize refuses, with ErrInvalid, a new issue whose fields are not
// valid, and fills in the defaults NewIssue documents.
func (n *NewIssue) normalize() error {
	if err := checkTitle(n.Title); err != nil {
		return err
	}
	for _, f := range []struct{ name, v string }{{"assignee", n.Assignee}, {"owner", n.Owner}} {
		if err := checkLine(f.name, f.v, maxName, false); err != nil {
			return err
		}
	}
	for _, f := range []struct{ name, v string }{{"body", n.Body}, {"design", n.Design}, {"acceptance", n.Acceptance}, {"notes", n.Notes}} {
		if err := checkText(f.name, f.v, maxText, false); err != nil {
			return err
		}
	}
	if n.Status == "" {
		n.Status = StatusOpen
	}
	if !n.Status.Valid() || n.Status == StatusClosed {
		return fmt.Errorf("%w: status %q", ErrInvalid, n.Status)
	}
	if n.Priority == nil {
		p := P2
		n.Priority = &p
	}
	if !n.Priority.Valid() {
		return fmt.Errorf("%w: priority %d", ErrInvalid, *n.Priority)
	}
	if n.Type == "" {
		n.Type = TypeTask
	}
	if !n.Type.Valid() {
		return fmt.Errorf("%w: type %q", ErrInvalid, n.Type)
	}
	if n.Type == TypeGate {
		return &GateError{ID: n.ID, Reason: GateIsGate, Op: "create"}
	}
	if err := validIdem(n.IdempotencyKey); err != nil {
		return err
	}
	for _, l := range n.Labels {
		if err := validLabel(l); err != nil {
			return err
		}
	}
	if n.ParentID != "" {
		if err := n.ParentID.Validate(); err != nil {
			return err
		}
	}
	if err := validAccount(n.Account); err != nil {
		return err
	}
	if _, err := checkPaths(n.Paths, true); err != nil {
		return err
	}
	if n.ID != "" {
		return n.ID.Validate()
	}
	return nil
}

// checkNew refuses a new issue past the store's limits: too many distinct
// labels or acceptance items.
func (s *Store) checkNew(in NewIssue) error {
	distinct := map[string]bool{}
	for _, l := range in.Labels {
		distinct[l] = true
	}
	if len(distinct) > s.opts.Limits.Labels {
		return fmt.Errorf("%w: an issue has at most %d labels, not %d", ErrInvalid, s.opts.Limits.Labels, len(distinct))
	}
	if _, err := checkDeclared(in.Paths, s.opts.Limits.Paths); err != nil {
		return err
	}
	return checkItems(in.Acceptance, s.opts.Limits.AcceptanceItems)
}

// checkTitle refuses a blank title or one that is not a single line of up
// to maxTitle bytes.
func checkTitle(t string) error {
	if strings.TrimSpace(t) == "" {
		return fmt.Errorf("%w: title must be 1-%d bytes, not blank", ErrInvalid, maxTitle)
	}
	return checkLine("title", t, maxTitle, true)
}

// CreateIssue creates an issue and returns it. With an IdempotencyKey, a
// repeat of the same create returns the issue the first one made and writes
// nothing, and the key reused for another request is refused with an
// [*IdemError]. An assignee other than the actor gets an inbox item.
// The project's workflow adds its items, as [Store.Create] says.
//
// Invalid input, or more labels, acceptance items or paths than the
// store's [Limits] allow, is refused with ErrInvalid; an ID in use with
// ErrExists; a parent that does not exist with ErrNotFound.
func (s *Store) CreateIssue(ctx context.Context, actor Actor, in NewIssue) (Issue, error) {
	c, err := s.Create(ctx, actor, in)
	return c.Issue, err
}

// Created is what a create made: the issue, and how many acceptance
// items the project's workflow added to it.
type Created struct {
	Issue
	Items int `json:"workflow_items,omitempty"`
}

// Create is [Store.CreateIssue], and says how many items the workflow
// added. In the create's write, the profile the issue's type gets from
// the project's workflow appends its acceptance items that the issue's
// own text lacks (workflow.go), and the issue.create event records the
// workflow's rev and the profile; a template takes none. Its own items
// and the workflow's together past acceptance_items_per_issue are
// refused with ErrInvalid.
func (s *Store) Create(ctx context.Context, actor Actor, in NewIssue) (Created, error) {
	if err := in.normalize(); err != nil {
		return Created{}, err
	}
	if err := s.checkNew(in); err != nil {
		return Created{}, err
	}
	meta, err := nullJSON(in.Metadata)
	if err != nil {
		return Created{}, err
	}
	declared, err := checkDeclared(in.Paths, s.opts.Limits.Paths)
	if err != nil {
		return Created{}, err
	}
	id := in.ID
	if id == "" {
		if id, err = NewID(s.opts.Prefix); err != nil {
			return Created{}, err
		}
	}
	var out Created
	err = s.write(ctx, actor, func(w *wtx) error {
		if done, err := replay(ctx, w, in.IdempotencyKey, "create", in, &out); done || err != nil {
			return err
		}
		var err error
		if out.Issue, out.Items, err = insertIssue(ctx, w, id, in, meta, true); err != nil {
			return err
		}
		if !in.Template {
			if err := s.profileGates(ctx, w, id, in.Type); err != nil {
				return err
			}
		}
		if _, err := setDeclaredPaths(ctx, w, id, declared); err != nil {
			return err
		}
		if err := w.settle(out); err != nil {
			return err
		}
		return w.notifyAssigned(ctx, out.Issue)
	})
	if err != nil {
		return Created{}, err
	}
	return out, nil
}

// insertIssue writes a normalized new issue with the given ID and records
// its create event. With defaults, unless the issue is a template, the
// project's workflow appends its type's items to the acceptance text
// first, and the event records the workflow (workflowDefaults); it
// returns how many items that added.
func insertIssue(ctx context.Context, w *wtx, id IssueID, in NewIssue, meta any, defaults bool) (Issue, int, error) {
	ok, err := exists(ctx, w.tx, id)
	if err != nil {
		return Issue{}, 0, err
	}
	if ok {
		return Issue{}, 0, fmt.Errorf("issue %s: %w", id, ErrExists)
	}
	if in.ParentID != "" {
		if err := mustExist(ctx, w.tx, in.ParentID); err != nil {
			return Issue{}, 0, fmt.Errorf("parent: %w", err)
		}
	}
	var (
		added int
		stamp *WorkflowStamp
	)
	if defaults && !in.Template {
		if in.Acceptance, added, stamp, err = w.workflowDefaults(ctx, in.Type, in.Acceptance); err != nil {
			return Issue{}, 0, err
		}
	}
	if _, err := w.exec(ctx, `INSERT INTO issues (id, parent_id, title, body, design, acceptance, notes,
  status, priority, type, assignee, owner, due_at, defer_until, ephemeral, expires_at, pinned, template,
  metadata, account, created_by, created_at, updated_at, rev)
  VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, 1)`,
		string(id), nullStr(in.ParentID), in.Title, in.Body, in.Design, in.Acceptance, in.Notes,
		string(in.Status), int(*in.Priority), string(in.Type), nullStr(in.Assignee), nullStr(in.Owner),
		nullTime(in.DueAt), nullTime(in.DeferUntil), in.Ephemeral, nullTime(in.ExpiresAt), in.Pinned, in.Template,
		meta, nullStr(in.Account), w.actor.Principal, w.now, w.now); err != nil {
		if isDuplicate(err) {
			return Issue{}, 0, fmt.Errorf("issue %s: %w", id, ErrExists)
		}
		return Issue{}, 0, fmt.Errorf("insert issue: %w", err)
	}
	for _, l := range in.Labels {
		if _, err := w.exec(ctx, `INSERT INTO labels (issue_id, label, created_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
			string(id), l, w.now); err != nil {
			return Issue{}, 0, fmt.Errorf("insert label: %w", err)
		}
	}
	if err := tickInText(ctx, w, id, in.Acceptance); err != nil {
		return Issue{}, 0, err
	}
	out, err := loadIssue(ctx, w.tx, id)
	if err != nil {
		return Issue{}, 0, err
	}
	var after any = out
	if stamp != nil {
		after = struct {
			Issue
			Workflow *WorkflowStamp `json:"workflow"`
		}{out, stamp}
	}
	return out, added, w.revEvent(ctx, OpIssueCreate, id, out.Rev, nil, after)
}

// UpdateIssue applies patch if the issue is still at rev expected, and
// returns the new state; an empty patch returns the issue unchanged. A
// new assignee other than the actor gets an inbox item. A stale rev, or a
// concurrent write that keeps winning, returns ErrConflict; an expected
// rev below 1 is refused with ErrInvalid.
//
// Holds come only from claims, so status in_progress is refused with
// [ErrStatusInProgress] (StartIssue sets it), and a change of status or
// assignee while the issue is claimed with ErrInvalid (finish, close or a
// releasing handoff ends the claim first). Such a change to an issue
// whose claim has lapsed, before the reaper ran, ends that claim, as
// claim.release, and tells its holder. An issue another principal
// holds is refused with a [*ForbiddenError] unless the actor is an admin,
// a parent that does not exist with ErrNotFound, and a parent that would
// make a cycle with ErrCycle. New acceptance text cannot tick items ("[x]"
// counts only at create), and text that drops an item still open is
// refused with an [*AcceptanceError] (Dropped): tick or waive it first,
// so the change is on the record. Paths replaces the declared paths, and
// moves the rev when that changes them, so two replaces made at one rev
// conflict rather than merge; more than the paths_per_issue limit is
// refused with ErrInvalid. With an idempotency key (patch's), a repeat
// returns the first update's result and writes nothing, whatever the
// issue's rev has become, and the key reused for another request is
// refused with an [*IdemError].
//
// A field with an open conflict is decided only by a person at their own
// terminal: anyone else's write to it is held, and kept as the
// conflict's proposal (design §18.7). UpdateIssue returns the issue
// alone; [Store.UpdateIssueParked] also names the fields held.
func (s *Store) UpdateIssue(ctx context.Context, actor Actor, id IssueID, expected Rev, patch IssuePatch) (Issue, error) {
	m, err := s.UpdateIssueParked(ctx, actor, id, expected, patch)
	return m.Issue, err
}

// UpdateIssueParked is [Store.UpdateIssue], returning with the issue the
// fields it held because each has an open conflict and the actor is not
// a person at their own terminal (holdConflicted), each with its
// conflict, whose proposal the write's value became.
func (s *Store) UpdateIssueParked(ctx context.Context, actor Actor, id IssueID, expected Rev, patch IssuePatch) (Merged, error) {
	if err := id.Validate(); err != nil {
		return Merged{}, err
	}
	if expected < 1 {
		return Merged{}, fmt.Errorf("%w: expected rev is required", ErrInvalid)
	}
	if err := validIdem(patch.IdempotencyKey); err != nil {
		return Merged{}, err
	}
	pp, err := s.preparePatch(patch)
	if err != nil {
		return Merged{}, err
	}
	var out Merged
	err = s.write(ctx, actor, func(w *wtx) error {
		out = Merged{}
		if done, err := replay(ctx, w, patch.IdempotencyKey, "update", updateRequest{id, expected, patch}, &out); done || err != nil {
			return err
		}
		before, err := loadIssue(ctx, w.tx, id)
		if err != nil {
			return err
		}
		if before.Rev != expected {
			return fmt.Errorf("issue %s at rev %d, not %d: %w", id, before.Rev, expected, ErrConflict)
		}
		if out.Issue, out.Parked, err = applyPatch(ctx, w, before, pp); err != nil {
			return err
		}
		return w.settleChanged(out)
	})
	if err != nil {
		return Merged{}, err
	}
	return out, nil
}

// updateRequest identifies an update for its idempotency key: an update
// and a merge of the same patch at the same rev are one request.
type updateRequest struct {
	ID    IssueID
	Rev   Rev
	Patch IssuePatch
}

// prepared is a patch checked against the store's limits, with the SET
// clauses and the declared paths it writes.
type prepared struct {
	patch    IssuePatch
	sets     []string
	args     []any
	declared []string
}

// preparePatch checks patch, refusing with ErrInvalid fields that are
// not valid and more acceptance items or paths than the limits allow.
func (s *Store) preparePatch(patch IssuePatch) (prepared, error) {
	sets, args, err := patch.columns()
	if err != nil {
		return prepared{}, err
	}
	if patch.Acceptance != nil {
		if err := checkItems(*patch.Acceptance, s.opts.Limits.AcceptanceItems); err != nil {
			return prepared{}, err
		}
	}
	pp := prepared{patch: patch, sets: sets, args: args}
	if patch.Paths != nil {
		if pp.declared, err = checkDeclared(*patch.Paths, s.opts.Limits.Paths); err != nil {
			return prepared{}, err
		}
	}
	return pp, nil
}

// applyPatch writes pp to before, the issue as w read it, as UpdateIssue
// describes, and returns the new state and the fields it held, each with
// an open conflict that only a person at their own terminal decides
// (holdConflicted); a patch that sets nothing returns before.
func applyPatch(ctx context.Context, w *wtx, before Issue, pp prepared) (Issue, []Parked, error) {
	id, patch := before.ID, pp.patch
	if patch.Status != nil && before.Status == StatusClosed {
		return Issue{}, nil, &StateError{ID: id, Reason: StateClosed}
	}
	if len(pp.sets) == 0 && patch.Paths == nil {
		return before, nil, nil
	}
	switch {
	case before.Type == TypeGate && (patch.Status != nil || patch.Type != nil && *patch.Type != TypeGate):
		return Issue{}, nil, isGateError(ctx, w.tx, id, "update")
	case before.Type != TypeGate && patch.Type != nil && *patch.Type == TypeGate:
		return Issue{}, nil, &GateError{ID: id, Reason: GateIsGate, Op: "update"}
	case before.Type == TypeGate && patch.ParentID != nil && *patch.ParentID != "":
		// Clearing a gate's parent stays allowed: it repairs one given a
		// parent before this was refused.
		return Issue{}, nil, &GateError{ID: id, Gate: id, Reason: GateParent, Op: "update"}
	}
	c, err := loadClaim(ctx, w.tx, id)
	if err != nil {
		return Issue{}, nil, err
	}
	if err := w.guard(ctx, c, "update"); err != nil {
		return Issue{}, nil, err
	}
	pp, held, err := holdConflicted(ctx, w, before, pp)
	if err != nil {
		return Issue{}, nil, err
	}
	patch = pp.patch
	if len(pp.sets) == 0 && patch.Paths == nil {
		return before, held, nil
	}
	var holds []IssueID
	if patch.ParentID != nil && *patch.ParentID != before.ParentID {
		if holds, err = holdingGates(ctx, w.tx, id); err != nil {
			return Issue{}, nil, err
		}
	}
	if patch.Status != nil && *patch.Status != before.Status ||
		patch.Assignee != nil && *patch.Assignee != before.Assignee {
		if c.active(w.now) {
			return Issue{}, nil, &StateError{ID: id, Reason: StateClaimed, Holder: c.Holder}
		}
		// A lapsed claim the reaper has not reached ends here, ahead
		// of the change, so the log says the hold ended at its lease.
		if err := w.ended(ctx, c, "updated"); err != nil {
			return Issue{}, nil, err
		}
		if err := endClaim(ctx, w, c); err != nil {
			return Issue{}, nil, err
		}
	}
	if patch.ParentID != nil && *patch.ParentID != "" {
		if err := mustExist(ctx, w.tx, *patch.ParentID); err != nil {
			return Issue{}, nil, fmt.Errorf("parent: %w", err)
		}
		if err := checkParent(ctx, w.tx, id, *patch.ParentID); err != nil {
			return Issue{}, nil, err
		}
	}
	if patch.Acceptance != nil {
		if err := checkDropped(ctx, w.tx, before, *patch.Acceptance); err != nil {
			return Issue{}, nil, err
		}
	}
	sets, args, extra, err := w.typeDefaults(ctx, before, pp)
	if err != nil {
		return Issue{}, nil, err
	}
	pathsChanged := false
	if patch.Paths != nil {
		if pathsChanged, err = setDeclaredPaths(ctx, w, id, pp.declared); err != nil {
			return Issue{}, nil, err
		}
	}
	out := before
	if len(sets) > 0 || pathsChanged {
		// The paths live in their own table, so a paths-only change
		// writes the issue row too: two replaces from one rev then
		// write the same cells and conflict, rather than both
		// committing and leaving their union.
		if out, err = casUpdate(ctx, w, before, sets, args); err != nil {
			return Issue{}, nil, err
		}
	}
	if err := w.checkHolds(ctx, id, holds, "move"); err != nil {
		return Issue{}, nil, err
	}
	if len(sets) > 0 {
		if err := w.issueEvent(ctx, OpIssueUpdate, before, out, extra); err != nil {
			return Issue{}, nil, err
		}
		if out.Assignee != before.Assignee {
			if err := w.notifyAssigned(ctx, out); err != nil {
				return Issue{}, nil, err
			}
		}
	}
	return out, held, nil
}

// errClaimedFields ends the text of a [StateClaimed] refusal, of a status
// or assignee change to a claimed issue.
const errClaimedFields = "status and assignee change only through finish, close or a releasing handoff"

// ErrStatusInProgress refuses update's status in_progress: only start
// sets it, with a claim. It wraps ErrInvalid.
var ErrStatusInProgress = wrapError("", ErrInvalid, ": status in_progress is set only by start, which claims the issue")

// casUpdate sets cols, columns of issues from a fixed list and never
// from input, to args, one each, on the issue at before.Rev, raises its
// rev, and returns the new state. It is the one UPDATE of issues.
func casUpdate(ctx context.Context, w *wtx, before Issue, cols []string, args []any) (Issue, error) {
	var q strings.Builder
	q.WriteString("UPDATE issues SET ")
	for i, col := range cols {
		fmt.Fprintf(&q, "%s = $%d, ", col, i+1)
	}
	n := len(cols)
	fmt.Fprintf(&q, "updated_at = $%d, rev = rev + 1 WHERE id = $%d AND rev = $%d", n+1, n+2, n+3)
	all := append(append([]any{}, args...), w.now, string(before.ID), int64(before.Rev))
	changed, err := w.exec(ctx, q.String(), all...)
	if err != nil {
		return Issue{}, fmt.Errorf("update issue %s: %w", before.ID, err)
	}
	if changed != 1 {
		return Issue{}, fmt.Errorf("issue %s changed during update: %w", before.ID, ErrConflict)
	}
	out, err := loadIssue(ctx, w.tx, before.ID)
	if err != nil {
		return Issue{}, err
	}
	if before.Status == StatusClosed || out.Status == StatusClosed {
		w.closedChanged = true
	}
	return out, nil
}

// columns validates the patch and turns it into the columns it sets, from
// a fixed list, with their values.
func (p IssuePatch) columns() ([]string, []any, error) {
	var sets []string
	var args []any
	add := func(col string, v any) {
		sets = append(sets, col)
		args = append(args, v)
	}
	if p.Title != nil {
		if err := checkTitle(*p.Title); err != nil {
			return nil, nil, err
		}
		add("title", *p.Title)
	}
	for _, f := range []struct {
		col string
		v   *string
	}{{"body", p.Body}, {"design", p.Design}, {"acceptance", p.Acceptance}, {"notes", p.Notes}} {
		if f.v != nil {
			if err := checkText(f.col, *f.v, maxText, false); err != nil {
				return nil, nil, err
			}
			add(f.col, *f.v)
		}
	}
	if p.Status != nil {
		if !p.Status.Valid() || *p.Status == StatusClosed {
			return nil, nil, fmt.Errorf("%w: status %q (close with CloseIssue)", ErrInvalid, *p.Status)
		}
		if *p.Status == StatusInProgress {
			return nil, nil, ErrStatusInProgress
		}
		add("status", string(*p.Status))
	}
	if p.Priority != nil {
		if !p.Priority.Valid() {
			return nil, nil, fmt.Errorf("%w: priority %d", ErrInvalid, *p.Priority)
		}
		add("priority", int(*p.Priority))
	}
	if p.Type != nil {
		if !p.Type.Valid() {
			return nil, nil, fmt.Errorf("%w: type %q", ErrInvalid, *p.Type)
		}
		add("type", string(*p.Type))
	}
	if p.ParentID != nil {
		if *p.ParentID != "" {
			if err := p.ParentID.Validate(); err != nil {
				return nil, nil, err
			}
		}
		add("parent_id", nullStr(*p.ParentID))
	}
	for _, f := range []struct {
		col string
		v   *string
	}{{"assignee", p.Assignee}, {"owner", p.Owner}} {
		if f.v != nil {
			if err := checkLine(f.col, *f.v, maxName, false); err != nil {
				return nil, nil, err
			}
			add(f.col, nullStr(*f.v))
		}
	}
	for _, f := range []struct {
		col string
		v   *time.Time
	}{{"due_at", p.DueAt}, {"defer_until", p.DeferUntil}, {"expires_at", p.ExpiresAt}} {
		if f.v != nil {
			add(f.col, nullTime(f.v))
		}
	}
	for _, f := range []struct {
		col string
		v   *bool
	}{{"ephemeral", p.Ephemeral}, {"pinned", p.Pinned}, {"template", p.Template}} {
		if f.v != nil {
			add(f.col, *f.v)
		}
	}
	if p.Account != nil {
		if err := validAccount(*p.Account); err != nil {
			return nil, nil, err
		}
		add("account", nullStr(*p.Account))
	}
	if p.Metadata != nil {
		m, err := nullJSON(p.Metadata)
		if err != nil {
			return nil, nil, err
		}
		add("metadata", m)
	}
	return sets, args, nil
}

// CloseIssue closes an issue, ends any claim on it and returns it; when
// the claim, live or lapsed, was another session's, that session gets a
// claim.lost inbox item. expected 0 skips the revision check: close wins
// over concurrent edits (design §8). An issue with acceptance items
// neither ticked nor waived is refused with an [*AcceptanceError], one
// another principal holds with a [*ForbiddenError] unless the actor is an
// admin, and one already closed with ErrInvalid.
func (s *Store) CloseIssue(ctx context.Context, actor Actor, id IssueID, expected Rev, reason string) (Issue, error) {
	return s.closeIssue(ctx, actor, id, expected, reason, false)
}

// ForceClose is CloseIssue that closes despite open acceptance items,
// listing them in the close event as acceptance_overridden. Only an admin
// may force; anyone else is refused with a [*ForbiddenError].
func (s *Store) ForceClose(ctx context.Context, actor Actor, id IssueID, expected Rev, reason string) (Issue, error) {
	return s.closeIssue(ctx, actor, id, expected, reason, true)
}

func (s *Store) closeIssue(ctx context.Context, actor Actor, id IssueID, expected Rev, reason string, force bool) (Issue, error) {
	if err := checkLine("reason", reason, maxReason, false); err != nil {
		return Issue{}, err
	}
	return s.setClosed(ctx, actor, id, expected, true, reason, force)
}

// ReopenIssue reopens a closed issue. expected 0 skips the revision check.
// An issue another principal holds is refused with a [*ForbiddenError]
// unless the actor is an admin, and one that is not closed with
// ErrInvalid.
func (s *Store) ReopenIssue(ctx context.Context, actor Actor, id IssueID, expected Rev) (Issue, error) {
	return s.setClosed(ctx, actor, id, expected, false, "", false)
}

// setClosed closes the issue id (closing) or reopens it, for CloseIssue,
// ForceClose and ReopenIssue.
func (s *Store) setClosed(ctx context.Context, actor Actor, id IssueID, expected Rev, closing bool, reason string, force bool) (Issue, error) {
	if err := id.Validate(); err != nil {
		return Issue{}, err
	}
	if expected < 0 {
		return Issue{}, fmt.Errorf("%w: negative rev", ErrInvalid)
	}
	var out Issue
	err := s.write(ctx, actor, func(w *wtx) error {
		before, err := loadIssue(ctx, w.tx, id)
		if err != nil {
			return err
		}
		if expected != 0 && before.Rev != expected {
			return fmt.Errorf("issue %s at rev %d, not %d: %w", id, before.Rev, expected, ErrConflict)
		}
		if before.Type == TypeGate {
			op := "reopen"
			if closing {
				op = "close"
			}
			return isGateError(ctx, w.tx, id, op)
		}
		if force && !w.admin {
			return &ForbiddenError{ID: id, Action: "close --force"}
		}
		c, err := loadClaim(ctx, w.tx, id)
		if err != nil {
			return err
		}
		op := "reopen"
		if closing {
			op = "close"
		}
		if err := w.guard(ctx, c, op); err != nil {
			return err
		}
		if closing {
			out, err = closeTx(ctx, w, before, reason, force, "")
			return err
		}
		if before.Status != StatusClosed {
			return &StateError{ID: id, Reason: StateNotClosed}
		}
		out, err = setStatus(ctx, w, before, OpIssueReopen, []any{string(StatusOpen), nil, nil}, nil)
		return err
	})
	if err != nil {
		return Issue{}, err
	}
	return out, nil
}

// closeWaitSet is what keeps an issue from closing (closeWaits).
type closeWaitSet struct {
	// Held are the open gates that hold it, in id order.
	Held []*gateRow
	// Open are the numbers of its items neither ticked nor waived.
	Open []int
	// Checks are the checks it requires that have not passed (landed.go).
	Checks []CheckWait
	// Reviews are its open review gates (review.go).
	Reviews []ReviewWait
	// Children are its open children, templates aside, the first
	// maxNamedChildren in id order; ChildrenMore counts the rest. A
	// parent waits on them as ready does (graph.go), and no force
	// overrides them.
	Children     []IssueID
	ChildrenMore int
}

// maxNamedChildren is the most open children a refusal or the closing
// pass's message names.
const maxNamedChildren = 5

// openChildren returns the first maxNamedChildren of id's open children
// that are not templates, in id order, and how many more there are.
func openChildren(ctx context.Context, q querier, id IssueID) ([]IssueID, int, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, COUNT(*) OVER () FROM issues
  WHERE parent_id = $1 AND status <> 'closed' AND template = FALSE ORDER BY id LIMIT $2`,
		string(id), maxNamedChildren)
	if err != nil {
		return nil, 0, fmt.Errorf("open children of %s: %w", id, err)
	}
	var out []IssueID
	var total int
	for rows.Next() {
		var c string
		if err := rows.Scan(&c, &total); err != nil {
			_ = rows.Close()
			return nil, 0, fmt.Errorf("open children of %s: %w", id, err)
		}
		out = append(out, IssueID(c))
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, 0, fmt.Errorf("open children of %s: %w", id, err)
	}
	return out, total - len(out), nil
}

// closeWaits returns what keeps is, read in w, from closing: the one
// rule close, finish and the closing pass share. With release, a gate
// that w's actor may release (mayRelease) does not keep it: a person's
// close releases it, while the closing pass, nobody's act in person,
// releases none.
func (w *wtx) closeWaits(ctx context.Context, is Issue, release bool) (closeWaitSet, error) {
	var out closeWaitSet
	held, err := holdingGates(ctx, w.tx, is.ID)
	if err != nil {
		return closeWaitSet{}, err
	}
	for _, id := range held {
		g, err := loadGate(ctx, w.tx, id)
		if err != nil {
			return closeWaitSet{}, err
		}
		if g == nil || release && w.mayRelease(g) {
			continue
		}
		out.Held = append(out.Held, g)
	}
	items, err := acceptanceItems(ctx, w.tx, is)
	if err != nil {
		return closeWaitSet{}, err
	}
	out.Open = openItems(items)
	if out.Checks, err = checkWaits(ctx, w.tx, w.names, is.ID); err != nil {
		return closeWaitSet{}, err
	}
	if out.Reviews, err = reviewWaits(ctx, w.tx, is.ID); err != nil {
		return closeWaitSet{}, err
	}
	if !is.Template {
		if out.Children, out.ChildrenMore, err = openChildren(ctx, w.tx, is.ID); err != nil {
			return closeWaitSet{}, err
		}
	}
	return out, nil
}

// waits reports whether anything in ws keeps its issue from closing.
func (ws closeWaitSet) waits() bool {
	return len(ws.Held) > 0 || len(ws.Open) > 0 || len(ws.Checks) > 0 || len(ws.Reviews) > 0 || len(ws.Children) > 0
}

// closeTx closes before, read in w, ends any claim on it and records the
// event. What closeWaits returns refuses it: a holding gate and open
// children always, and open items, checks and reviews unless force,
// which records them in the event. child, when set, is the child whose
// close runs this one (closeParent), recorded in the event as
// child_closed so that the child's revert reopens it (reopenParent).
// When before has a parent, the closing pass then runs on the parent.
func closeTx(ctx context.Context, w *wtx, before Issue, reason string, force bool, child IssueID) (Issue, error) {
	if before.Status == StatusClosed {
		return Issue{}, &StateError{ID: before.ID, Reason: StateAlreadyClosed}
	}
	if before.Type == TypeGate {
		return Issue{}, isGateError(ctx, w.tx, before.ID, "close")
	}
	ws, err := w.closeWaits(ctx, before, true)
	if err != nil {
		return Issue{}, err
	}
	if len(ws.Held) > 0 {
		return Issue{}, heldError(before.ID, ws.Held[0], "close")
	}
	if len(ws.Children) > 0 {
		return Issue{}, &ChildrenError{ID: before.ID, Open: ws.Children, More: ws.ChildrenMore}
	}
	var extra map[string]any
	if len(ws.Open) > 0 || len(ws.Checks) > 0 || len(ws.Reviews) > 0 {
		if !force {
			return Issue{}, &AcceptanceError{ID: before.ID, Open: ws.Open, Checks: ws.Checks, Reviews: ws.Reviews}
		}
		extra = map[string]any{}
		if len(ws.Open) > 0 {
			extra["acceptance_overridden"] = ws.Open
		}
		if len(ws.Checks) > 0 {
			names := make([]string, len(ws.Checks))
			for i, wt := range ws.Checks {
				names[i] = wt.Check
			}
			extra["checks_overridden"] = names
		}
		if len(ws.Reviews) > 0 {
			gates := make([]IssueID, len(ws.Reviews))
			for i, r := range ws.Reviews {
				gates[i] = r.Gate
			}
			extra["reviews_overridden"] = gates
		}
		// An issue folded into another says so on the record: the issues
		// its duplicates and supersedes links name.
		rows, err := w.tx.QueryContext(ctx, `SELECT to_id FROM deps WHERE from_id = $1 AND type IN ('duplicates', 'supersedes') ORDER BY to_id`,
			string(before.ID))
		if err != nil {
			return Issue{}, fmt.Errorf("folded links of %s: %w", before.ID, err)
		}
		defer func() { _ = rows.Close() }()
		var folded []string
		for rows.Next() {
			var to string
			if err := rows.Scan(&to); err != nil {
				return Issue{}, fmt.Errorf("folded links of %s: %w", before.ID, err)
			}
			folded = append(folded, to)
		}
		if err := rows.Err(); err != nil {
			return Issue{}, fmt.Errorf("folded links of %s: %w", before.ID, err)
		}
		if len(folded) > 0 {
			extra["folded_into"] = folded
		}
	}
	c, err := loadClaim(ctx, w.tx, before.ID)
	if err != nil {
		return Issue{}, err
	}
	if err := w.ended(ctx, c, "closed"); err != nil {
		return Issue{}, err
	}
	if err := endClaim(ctx, w, c); err != nil {
		return Issue{}, err
	}
	if child != "" {
		if extra == nil {
			extra = map[string]any{}
		}
		extra["child_closed"] = child
	}
	out, err := setStatus(ctx, w, before, OpIssueClose, []any{string(StatusClosed), w.now, nullStr(reason)}, extra)
	if err != nil {
		return Issue{}, err
	}
	if err := w.closeParent(ctx, out); err != nil {
		return Issue{}, err
	}
	return out, nil
}

// setStatus writes status, closed_at and close_reason and records op,
// with extra added to the event's after state.
func setStatus(ctx context.Context, w *wtx, before Issue, op Op, args []any, extra map[string]any) (Issue, error) {
	out, err := casUpdate(ctx, w, before, []string{"status", "closed_at", "close_reason"}, args)
	if err != nil {
		return Issue{}, err
	}
	if op == OpIssueClose {
		if err := w.cycled(ctx, out); err != nil {
			return Issue{}, err
		}
	}
	w.noteOutcome(op, out, extra)
	return out, w.issueEvent(ctx, op, before, out, extra)
}

// diff returns the changed fields of an issue, old and new. Bookkeeping
// fields (rev, updated_at, labels) are left out.
func diff(a, b Issue) (map[string]any, map[string]any) {
	ma, mb := fieldMap(a), fieldMap(b)
	before, after := map[string]any{}, map[string]any{}
	for k := range mb {
		if _, ok := ma[k]; !ok {
			ma[k] = nil
		}
	}
	for k, va := range ma {
		vb := mb[k]
		if !reflect.DeepEqual(va, vb) {
			before[k], after[k] = va, vb
		}
	}
	return before, after
}

// fieldMap returns an issue's JSON fields without labels, rev and
// updated_at. An Issue always encodes, since its metadata is valid JSON,
// so the error returns are not reached.
func fieldMap(is Issue) map[string]any {
	is.Labels = nil
	b, err := json.Marshal(is)
	if err != nil {
		return map[string]any{}
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		return map[string]any{}
	}
	delete(m, "rev")
	delete(m, "updated_at")
	return m
}
