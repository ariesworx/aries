package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/ariesworx/aries/internal/lazyregexp"
	"github.com/ariesworx/aries/internal/safetext"
)

// Rev is an issue's revision. It starts at 1 and rises by one with every
// write to the issue's own row; labels, comments and dependencies have
// rows of their own and do not move it.
type Rev int64

// Priority is 0 (critical) to 4 (backlog).
type Priority int

// Priorities, highest first.
const (
	P0 Priority = iota
	P1
	P2
	P3
	P4
)

// Valid reports whether p is in range.
func (p Priority) Valid() bool { return p >= P0 && p <= P4 }

// Status is an issue's workflow state.
type Status string

// Statuses.
const (
	StatusOpen       Status = "open"
	StatusInProgress Status = "in_progress"
	StatusBlocked    Status = "blocked"
	StatusDeferred   Status = "deferred"
	StatusClosed     Status = "closed"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case StatusOpen, StatusInProgress, StatusBlocked, StatusDeferred, StatusClosed:
		return true
	}
	return false
}

// IssueType classifies an issue.
type IssueType string

// Issue types.
const (
	TypeBug     IssueType = "bug"
	TypeFeature IssueType = "feature"
	TypeTask    IssueType = "task"
	TypeEpic    IssueType = "epic"
	TypeChore   IssueType = "chore"
)

// Valid reports whether t is a known type.
func (t IssueType) Valid() bool {
	switch t {
	case TypeBug, TypeFeature, TypeTask, TypeEpic, TypeChore, TypeGate:
		return true
	}
	return false
}

// DepType is the kind of a dependency edge. An edge From→To reads
// "From depends on To".
type DepType string

// Dependency types.
const (
	DepBlocks            DepType = "blocks"
	DepConditionalBlocks DepType = "conditional-blocks"
	DepWaitsFor          DepType = "waits-for"
	DepRelated           DepType = "related"
	DepDiscoveredFrom    DepType = "discovered-from"
	DepDuplicates        DepType = "duplicates"
	DepSupersedes        DepType = "supersedes"
)

// Valid reports whether t is a known dependency type.
func (t DepType) Valid() bool {
	switch t {
	case DepBlocks, DepConditionalBlocks, DepWaitsFor, DepRelated,
		DepDiscoveredFrom, DepDuplicates, DepSupersedes:
		return true
	}
	return false
}

// Blocking reports whether edges of type t take part in the cycle check.
func (t DepType) Blocking() bool {
	return t == DepBlocks || t == DepConditionalBlocks || t == DepWaitsFor
}

// readyBlocking lists the types that keep an issue out of Ready while the
// target is open. waits-for gates arrive with the gate runner.
const readyBlocking = `'blocks','conditional-blocks'`

// cycleBlocking lists the types Blocking reports, for the cycle check.
const cycleBlocking = `'blocks','conditional-blocks','waits-for'`

// Op names a mutation in the event log.
type Op string

// Actor identifies who made a change: the authenticated principal, the
// client session and the machine.
//
// Kind is the principal's kind as the server resolved it from the
// control store. A client never sends it. Empty means the caller did
// not resolve one, which a human gate treats as a person: a server of
// one project has no kinds, and a store test names a person directly.
// A server of many projects sets it on every connection, from the
// principal the key authenticated, and a human gate then refuses an
// agent or a service whatever session the client sent.
type Actor struct {
	Principal string        `json:"principal"`
	Session   string        `json:"session"`
	Machine   string        `json:"machine"`
	Kind      PrincipalKind `json:"-"`
	// EnforceTake and TakeReason are this request's, set by the server
	// from the client's protocol and StartArgs.Reason. They are not who
	// the actor is: same ignores them, a stored actor does not carry
	// them, and a row read back has them zero. EnforceTake is set when
	// the client can send a reason. A take of a live claim another
	// harness holds is then refused unless TakeReason says why.
	EnforceTake bool   `json:"-"`
	TakeReason  string `json:"-"`
}

// same reports whether a and b are the same principal, session and
// machine: the holder of a claim, a lock's hold or a place in its
// queue. The machine is part of it because the sessions cli and ci are
// shared by a principal's machines. It is what the server keeps of the
// name a client gives (record_machine, exit criterion I4), so changing
// record_machine or its key makes a holder someone else; the upgrade
// that brought it rewrote the holders it found (docs/server.md). Kind is
// not part of it. The server sets it on a request, and a row read back
// does not carry it, so comparing with == would treat a person as
// someone else than the row that recorded them.
func (a Actor) same(b Actor) bool {
	return a.Principal == b.Principal && a.Session == b.Session && a.Machine == b.Machine
}

// validate refuses an actor whose principal, session or machine is
// empty, longer than maxName or not one line of safe text.
func (a Actor) validate() error {
	for _, f := range []struct{ name, v string }{
		{"principal", a.Principal}, {"session", a.Session}, {"machine", a.Machine},
	} {
		if err := checkLine("actor "+f.name, f.v, maxName, true); err != nil {
			return err
		}
	}
	return nil
}

// Issue is one tracked item, as the store reads it back: times in UTC to
// the microsecond, and Labels sorted.
type Issue struct {
	ID          IssueID         `json:"id"`
	ParentID    IssueID         `json:"parent_id,omitempty"`
	Title       string          `json:"title"`
	Body        string          `json:"body,omitempty"`
	Design      string          `json:"design,omitempty"`
	Acceptance  string          `json:"acceptance,omitempty"`
	Notes       string          `json:"notes,omitempty"`
	Status      Status          `json:"status"`
	Priority    Priority        `json:"priority"`
	Type        IssueType       `json:"type"`
	Assignee    string          `json:"assignee,omitempty"`
	Owner       string          `json:"owner,omitempty"`
	DueAt       *time.Time      `json:"due_at,omitempty"`
	DeferUntil  *time.Time      `json:"defer_until,omitempty"`
	ExpiresAt   *time.Time      `json:"expires_at,omitempty"`
	Ephemeral   bool            `json:"ephemeral,omitempty"`
	Pinned      bool            `json:"pinned,omitempty"`
	Template    bool            `json:"template,omitempty"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	CloseReason string          `json:"close_reason,omitempty"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	ClosedAt    *time.Time      `json:"closed_at,omitempty"`
	Rev         Rev             `json:"rev"`
	Labels      []string        `json:"labels,omitempty"`
	// Account is the issue's own account, empty when it inherits one
	// ([Store.ResolveAccount]).
	Account string `json:"account,omitempty"`
}

// NewIssue is the input to CreateIssue. Zero values take defaults: a
// generated ID, status open, priority P2, type task.
type NewIssue struct {
	// ID is optional; clients that create offline supply their own.
	ID IssueID
	// IdempotencyKey makes a retried create return the first result.
	IdempotencyKey string
	ParentID       IssueID
	Title          string
	Body           string
	Design         string
	Acceptance     string
	Notes          string
	Status         Status
	Priority       *Priority
	Type           IssueType
	Assignee       string
	Owner          string
	DueAt          *time.Time
	DeferUntil     *time.Time
	ExpiresAt      *time.Time
	Ephemeral      bool
	Pinned         bool
	Template       bool
	Metadata       json.RawMessage
	Labels         []string
	// Account is empty to inherit the parent's, or the project default.
	Account string
	// Paths are the issue's declared paths: files, or directory prefixes
	// ending in "/" (proto.CheckPath), at most the paths_per_issue limit.
	Paths []string
}

// IssuePatch lists the fields UpdateIssue changes; nil leaves a field alone.
// An empty string clears Assignee, Owner, ParentID and Account; a zero time clears a
// timestamp; Metadata "null" clears it. Status cannot be set to or from
// closed here: use CloseIssue and ReopenIssue.
type IssuePatch struct {
	ParentID   *IssueID
	Title      *string
	Body       *string
	Design     *string
	Acceptance *string
	Notes      *string
	Status     *Status
	Priority   *Priority
	Type       *IssueType
	Assignee   *string
	Owner      *string
	DueAt      *time.Time
	DeferUntil *time.Time
	ExpiresAt  *time.Time
	Ephemeral  *bool
	Pinned     *bool
	Template   *bool
	Metadata   json.RawMessage
	Account    *string
	// Paths replaces the declared paths; an empty slice clears them. They
	// have their own rows, like labels, so changing them keeps Rev.
	Paths *[]string
	// IdempotencyKey, when set, makes a repeat of the update return the
	// first one's result (idem.go). It changes no field.
	IdempotencyKey string
}

// Dep is a dependency edge: From depends on To.
type Dep struct {
	From      IssueID   `json:"from"`
	To        IssueID   `json:"to"`
	Type      DepType   `json:"type"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	// Metadata is the edge's JSON metadata, such as a waits-for gate.
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// CommentKind distinguishes notes with a role from plain comments.
type CommentKind string

// Comment kinds.
const (
	// CommentPlain is an ordinary comment.
	CommentPlain CommentKind = ""
	// CommentHandoff is a handoff note: what the next person to work on
	// the issue needs to know. [Store.LastHandoff] returns the latest.
	CommentHandoff CommentKind = "handoff"
	// CommentBrief is a brief, recorded by [Store.RecordBrief] alone, with
	// its fields in briefs (design §22). A plain comment never has it.
	CommentBrief CommentKind = "brief"
)

// Comment is an append-only note on an issue.
type Comment struct {
	ID        string      `json:"id"`
	Issue     IssueID     `json:"issue"`
	Author    string      `json:"author"`
	Session   string      `json:"session"`
	Kind      CommentKind `json:"kind,omitempty"`
	Body      string      `json:"body"`
	CreatedAt time.Time   `json:"created_at"`
}

// Event is one entry in the gapless operation log. Before and After
// record what changed, as JSON (for an issue update, the changed fields'
// old and new values), and are absent when null; a long string in them is
// shortened (see [EventTextMax]). IdemKey is the idempotency key of the
// operation the event ends, if it had one.
type Event struct {
	Seq     int64           `json:"seq"`
	At      time.Time       `json:"at"`
	Actor   Actor           `json:"actor"`
	Op      Op              `json:"op"`
	Target  string          `json:"target"`
	Before  json.RawMessage `json:"before,omitempty"`
	After   json.RawMessage `json:"after,omitempty"`
	IdemKey string          `json:"idem_key,omitempty"`
}

// Filter selects issues for List. Empty fields match everything; Labels
// must all be present.
type Filter struct {
	Statuses   []Status
	Types      []IssueType
	Priorities []Priority
	Assignee   string
	ParentID   IssueID
	Labels     []string
	// Limit defaults to 50 and is capped at 500.
	Limit  int
	Cursor Cursor
}

// IssuePage is one page of List results. Next is empty on the last page.
type IssuePage struct {
	Issues []Issue
	Next   Cursor
}

// Summary is what a list of issues shows of each. The reads that return
// summaries ([Store.ListSummaries], [Store.Ready], [Store.Blocked]) read
// only these columns, and none of an issue's long texts.
type Summary struct {
	ID       IssueID
	Title    string
	Status   Status
	Priority Priority
	// Type and ParentID, the parent's id or empty, are set by
	// ListSummaries alone; Ready and Blocked leave them out.
	Type     IssueType
	ParentID IssueID
	// OpenChildren and Children count the issue's unclosed children and
	// all of them, templates aside, whether or not they are on the page:
	// a parent waits on its open ones. Set by ListSummaries alone.
	OpenChildren, Children int
	// DueAt and DeferUntil are the issue's dates in UTC, zero when not
	// set; Blocked leaves them out. They are values, so that two
	// summaries compare with ==.
	DueAt, DeferUntil time.Time
}

// SummaryPage is one page of ListSummaries results. Next is empty on the
// last page.
type SummaryPage struct {
	Issues []Summary
	Next   Cursor
}

// BlockedIssue is an unclosed issue held back by unclosed blockers, its
// own or an ancestor's (Via).
type BlockedIssue struct {
	Summary
	BlockedBy []IssueID
	// Via is the ancestor whose blockers apply; empty when they are direct.
	Via IssueID
	// Children counts the issue's own unclosed children, which it waits
	// on whether or not anything blocks it.
	Children int
}

var labelPattern = lazyregexp.New(`^[^\s,\x00-\x1f]{1,64}$`)

// ValidLabel reports whether l may be stored as a label: 1-64 characters
// without spaces, commas, or control or bidirectional characters.
func ValidLabel(l string) bool { return labelPattern.MatchString(l) && safetext.ValidLine(l) }

// validLabel is ValidLabel as an error that wraps ErrInvalid.
func validLabel(l string) error {
	if !ValidLabel(l) {
		return fmt.Errorf("%w: label %q must be 1-64 characters without spaces, commas, or control or bidirectional characters", ErrInvalid, l)
	}
	return nil
}
