package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ariesworx/aries/internal/proto"
)

// Errors returned by the store, always wrapped with context. Test with
// [errors.Is].
//
// ariesd's error mapping (internal/server/errors.go) chooses the next
// step by error, or by a typed error such as [*StateError], never by
// message. It shows the messages, trimmed, and its tests pin what it
// shows.
var (
	// ErrNotFound means the issue, or another target, does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict means the row changed since the caller's revision, or
	// a concurrent write kept winning until retries ran out.
	ErrConflict = errors.New("conflict")
	// ErrExists means an issue with that ID already exists.
	ErrExists = errors.New("already exists")
	// ErrCycle means the change would make a cycle of blocking edges or
	// parent links.
	ErrCycle = errors.New("dependency cycle")
	// ErrInvalid means the input failed validation, or the change does
	// not fit the issue's state, such as a status change on a closed
	// issue.
	ErrInvalid = errors.New("invalid input")
	// ErrNothingReady means StartIssue was asked for the top ready issue
	// and none is ready. It wraps ErrNotFound.
	ErrNothingReady = wrapError("nothing is ready to start: ", ErrNotFound, "")
	// ErrSchemaTooNew means a newer ariesd migrated the database.
	ErrSchemaTooNew = errors.New("database schema is newer than this binary")
	// ErrSchemaOld means this binary has migrations the database lacks,
	// and was asked not to apply them (Options.NoMigrate).
	ErrSchemaOld = errors.New("database schema is older than this binary")
	// ErrForbidden means the actor may not make this change: another
	// principal holds the issue, or the change is for admins.
	ErrForbidden = errors.New("forbidden")
	// ErrBusy means the actor reached a cap on how much it may add in a
	// time window, such as its usage records a day; it may retry later.
	ErrBusy = errors.New("busy")
	// ErrCommitUnknown means a write's COMMIT was sent and its answer
	// never came back: the connection broke, or the write's context
	// ended, while Postgres had it. The write may have been applied. It
	// is no refusal, and a caller must not report it as one.
	ErrCommitUnknown = errors.New("commit outcome unknown")

	// errRetry marks a failure that rerunning the write resolves.
	errRetry = errors.New("retry")
)

// wrapError returns an error that says before, err's text and after,
// and wraps err: what fmt.Errorf(before+"%w"+after, err) returns, made
// without fmt, for an error in a package variable. A package-level
// fmt.Errorf runs as ariesd initializes, and fmt takes its printer from
// a sync.Pool, which allocates or not depending on which processor the
// goroutine runs on and when the collector last ran, so what the
// package allocated varied from run to run (cmd/ariesd's
// TestInitAllocations).
func wrapError(before string, err error, after string) error {
	return &wrappedError{before: before, err: err, after: after}
}

type wrappedError struct {
	before, after string
	err           error
}

func (e *wrappedError) Error() string { return e.before + e.err.Error() + e.after }
func (e *wrappedError) Unwrap() error { return e.err }

// The SQLSTATEs the store acts on.
const (
	codeSerialization = "40001" // serialization_failure
	codeDeadlock      = "40P01" // deadlock_detected
	codeUnique        = "23505" // unique_violation
	codePrivilege     = "42501" // insufficient_privilege
)

// sqlState returns the SQLSTATE of the Postgres error err wraps, or "".
func sqlState(err error) string {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pe.Code
	}
	return ""
}

// retryable reports whether rerunning the write may succeed: err is
// errRetry, or Postgres's sign that a concurrent transaction won.
//
// That is a serialization failure, a deadlock, or a unique violation:
// two writers inserted one key, such as an issue's first claim row or
// the event log's next seq, and the second fails once the first commits.
// The rerun reads the row the winner wrote. Where a duplicate key means
// something to the caller (an issue id, an idempotency key, a memory's
// key), the write has checked for it in its transaction and refused
// with its own error, so the duplicate only reaches here when the row
// was written between that check and the insert; the rerun's check then
// finds it and refuses as it should.
func retryable(err error) bool {
	if errors.Is(err, errRetry) {
		return true
	}
	switch sqlState(err) {
	case codeSerialization, codeDeadlock, codeUnique:
		return true
	}
	return false
}

// isDuplicate reports whether err is a unique violation.
func isDuplicate(err error) bool { return sqlState(err) == codeUnique }

// HeldError refuses a start of an issue held under a live claim: by
// another principal, or (Own) by another session of the actor's own
// principal, which a start may take over only when asked to. It wraps
// ErrConflict.
type HeldError struct {
	ID IssueID
	By string
	// Own is set when By is the actor's principal; Session is the
	// session holding it then.
	Own     bool
	Session string
}

func (e *HeldError) Error() string {
	if e.Own {
		return fmt.Sprintf("issue %s is held by your session %s", e.ID, e.Session)
	}
	return fmt.Sprintf("issue %s is in progress by %s", e.ID, e.By)
}

// Unwrap makes errors.Is(err, ErrConflict) hold.
func (e *HeldError) Unwrap() error { return ErrConflict }

// CourtesyError refuses a take of an issue a live session of the actor's
// own principal holds under another harness. Harness is the holder's.
// It wraps ErrConflict. A reason on the request allows the take.
type CourtesyError struct {
	ID      IssueID
	Holder  Actor
	Harness string
}

func (e *CourtesyError) Error() string {
	return fmt.Sprintf("issue %s is held by your live session %s (harness %s)", e.ID, e.Holder.Session, e.Harness)
}

// Unwrap makes errors.Is(err, ErrConflict) hold.
func (e *CourtesyError) Unwrap() error { return ErrConflict }

// LostClaimError refuses a change from the session that lost its claim
// to a live session of another harness. Taker holds it now; Harness is
// the taker's. It wraps ErrConflict. A comment is not refused.
type LostClaimError struct {
	ID      IssueID
	Taker   Actor
	Harness string
}

func (e *LostClaimError) Error() string {
	return fmt.Sprintf("your claim on %s was taken by %s, harness %s, session %s", e.ID, e.Taker.Principal, e.Harness, e.Taker.Session)
}

// Unwrap makes errors.Is(err, ErrConflict) hold.
func (e *LostClaimError) Unwrap() error { return ErrConflict }

// ParentWaitError refuses a blocking edge from an issue to one under it
// (Child, a child of Parent's or a descendant). A parent already waits on
// its unclosed children, and is not ready while one is open; the edge
// would also hold Child behind its own parent, so neither would ever be
// ready. It wraps ErrCycle.
type ParentWaitError struct {
	Parent, Child IssueID
}

func (e *ParentWaitError) Error() string {
	return fmt.Sprintf("%s is under %s, which waits on it already: %v", e.Child, e.Parent, ErrCycle)
}

// Unwrap makes errors.Is(err, ErrCycle) hold.
func (e *ParentWaitError) Unwrap() error { return ErrCycle }

// ChildrenError refuses a close or finish of ID while children of it
// are open (closeWaits): Open names the first maxNamedChildren of them,
// in id order, and More counts the rest. An admin's force does not
// override it: the children are closed first, and the last one's close
// runs the closing pass on ID. It wraps ErrInvalid.
type ChildrenError struct {
	ID   IssueID
	Open []IssueID
	More int
}

func (e *ChildrenError) Error() string {
	return fmt.Sprintf("issue %s waits on its open children: %s", e.ID, childrenText(e.Open, e.More))
}

// Unwrap makes errors.Is(err, ErrInvalid) hold.
func (e *ChildrenError) Unwrap() error { return ErrInvalid }

// childrenText joins ids, and "and N more" for more, as a refusal and the
// closing pass's message name a parent's open children.
func childrenText(ids []IssueID, more int) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	out := strings.Join(s, ", ")
	if more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	return out
}

// IdemError refuses an idempotency key the principal already used for a
// different request, or used longer ago than the store's window
// (Expired), or whose stored result the prune cleared once it was past
// the window then in force (Expired and Cleared): the request it was
// used for was applied then, at Used, and its result is no longer given
// for it. It wraps ErrConflict.
type IdemError struct {
	Key     string
	Expired bool
	// Cleared is an expired key's whose result was cleared, which may be
	// within Window if the window was made longer since.
	Cleared bool
	// Used and Window are an expired key's: when its request was
	// applied, and the window in force now.
	Used   time.Time
	Window time.Duration
}

func (e *IdemError) Error() string {
	if e.Cleared {
		return fmt.Sprintf("idempotency key %q was used at %s, and its result was cleared once it was past the window then in force: its request was applied then",
			e.Key, e.Used.UTC().Format(time.RFC3339))
	}
	if e.Expired {
		return fmt.Sprintf("idempotency key %q was used at %s, longer ago than the %s a key's result is kept: its request was applied then",
			e.Key, e.Used.UTC().Format(time.RFC3339), proto.Span(e.Window))
	}
	return fmt.Sprintf("idempotency key %q was already used for a different request", e.Key)
}

// Unwrap makes errors.Is(err, ErrConflict) hold.
func (e *IdemError) Unwrap() error { return ErrConflict }

// StaleEpochError refuses a finish or release that names a claim epoch
// other than the current one: the issue was taken again since. It wraps
// ErrConflict.
type StaleEpochError struct {
	ID      IssueID
	Epoch   int64
	Current int64
	// By is the current holder, if the issue is held.
	By Actor
}

func (e *StaleEpochError) Error() string {
	return fmt.Sprintf("claim epoch %d on %s is stale (now %d)", e.Epoch, e.ID, e.Current)
}

// Unwrap makes errors.Is(err, ErrConflict) hold.
func (e *StaleEpochError) Unwrap() error { return ErrConflict }

// ForbiddenError refuses a change the actor may not make. Either Holder,
// another principal, holds the issue under a live claim until Until, and
// only the holder or an admin may change it; or Action is for admins only
// (for example "close --force" on ID, or "prices set", which has no ID).
// It wraps ErrForbidden.
type ForbiddenError struct {
	ID     IssueID
	Holder Actor
	Until  time.Time
	Action string
}

func (e *ForbiddenError) Error() string {
	switch {
	case e.Action != "" && e.ID == "":
		return e.Action + " is for admins"
	case e.Action != "":
		return fmt.Sprintf("%s on %s is for admins", e.Action, e.ID)
	}
	return fmt.Sprintf("issue %s is held by %s/%s until %s; only the holder or an admin may change it",
		e.ID, e.Holder.Principal, e.Holder.Session, e.Until.UTC().Format(time.RFC3339))
}

// Unwrap makes errors.Is(err, ErrForbidden) hold.
func (e *ForbiddenError) Unwrap() error { return ErrForbidden }

// StateError refuses a change that does not fit the issue's state, for
// the Reason given. It wraps ErrInvalid, and its text starts with
// ErrInvalid's.
type StateError struct {
	ID     IssueID
	Reason StateReason
	// Holder holds the issue's claim, when Reason is StateClaimed.
	Holder Actor
}

// StateReason says why a [*StateError] refused a change.
type StateReason string

// The reasons a [*StateError] gives.
const (
	// StateClaimed: a status or assignee change to an issue under a live
	// claim, which changes them only through finish, close or a releasing
	// handoff.
	StateClaimed StateReason = "claimed"
	// StateClosed: a change that needs the issue open, such as a status
	// change, a start, a release or an acceptance change.
	StateClosed StateReason = "closed"
	// StateAlreadyClosed: a close or finish of a closed issue.
	StateAlreadyClosed StateReason = "already closed"
	// StateNotClosed: a reopen of an issue that is not closed.
	StateNotClosed StateReason = "not closed"
)

func (e *StateError) Error() string {
	switch e.Reason {
	case StateClaimed:
		return fmt.Sprintf("%v: issue %s is claimed by %s/%s; %s", ErrInvalid, e.ID, e.Holder.Principal, e.Holder.Session, errClaimedFields)
	case StateClosed:
		return fmt.Sprintf("%v: issue %s is closed; reopen it first", ErrInvalid, e.ID)
	case StateAlreadyClosed:
		return fmt.Sprintf("%v: issue %s is already closed", ErrInvalid, e.ID)
	}
	return fmt.Sprintf("%v: issue %s is not closed", ErrInvalid, e.ID)
}

// Unwrap makes errors.Is(err, ErrInvalid) hold.
func (e *StateError) Unwrap() error { return ErrInvalid }
