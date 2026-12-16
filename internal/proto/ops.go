package proto

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// Operations. Each names its argument and result types.
const (
	OpCreate   = "create"    // CreateArgs → CreateResult
	OpShow     = "show"      // ShowArgs → ShowResult
	OpList     = "list"      // ListArgs → ListResult
	OpReady    = "ready"     // LimitArgs → ListResult
	OpBlocked  = "blocked"   // LimitArgs → BlockedResult
	OpUpdate   = "update"    // UpdateArgs → WriteResult
	OpClose    = "close"     // CloseArgs → CloseResult
	OpReopen   = "reopen"    // ReopenArgs → WriteResult
	OpDepAdd   = "dep.add"   // DepArgs → Empty
	OpDepRm    = "dep.rm"    // DepArgs → Empty
	OpLabelAdd = "label.add" // LabelArgs → Empty
	OpLabelRm  = "label.rm"  // LabelArgs → Empty
	OpComment  = "comment"   // CommentArgs → CommentResult
	OpComments = "comments"  // PageArgs → CommentsResult
	OpHistory  = "history"   // PageArgs → HistoryResult
	OpStart    = "start"     // StartArgs → StartResult
	OpFinish   = "finish"    // FinishArgs → FinishResult
	OpHandoff  = "handoff"   // HandoffArgs → WriteResult
	OpDigest   = "digest"    // DigestArgs → DigestResult
	OpRenew    = "renew"     // RenewArgs → ClaimsResult
	OpWho      = "who"       // WhoArgs → WhoResult
	OpAccept   = "accept"    // AcceptArgs → AcceptResult
	OpUsage    = "usage"     // UsageArgs → UsageResult
	OpClaims   = "claims"    // LimitArgs → ClaimsResult
)

// WhoArgs selects the agents seen within Since, a duration such as 5m,
// 2h or 1d (empty takes 5m, at most 7d), at most Limit of them (0 takes
// the server's default, 100; at most 500).
type WhoArgs struct {
	Since string `json:"since,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// Agent is one session in the registry and the issues it holds.
type Agent struct {
	Principal string    `json:"principal"`
	Session   string    `json:"session"`
	Machine   string    `json:"machine"`
	Harness   string    `json:"harness,omitempty"`
	Started   time.Time `json:"started"`
	LastSeen  time.Time `json:"last_seen"`
	Claims    []string  `json:"claims,omitempty"`
}

// WhoResult lists agents, most recently seen first, as of the server's
// Now. More counts the agents seen but left out by the limit.
type WhoResult struct {
	Now    time.Time `json:"now"`
	Agents []Agent   `json:"agents"`
	More   int       `json:"more,omitempty"`
}

// Issue is the full form of an issue, returned by show.
type Issue struct {
	ID          string     `json:"id"`
	Parent      string     `json:"parent,omitempty"`
	Title       string     `json:"title"`
	Body        string     `json:"body,omitempty"`
	Design      string     `json:"design,omitempty"`
	Acceptance  string     `json:"acceptance,omitempty"`
	Notes       string     `json:"notes,omitempty"`
	Status      string     `json:"status"`
	Priority    int        `json:"priority"`
	Type        string     `json:"type"`
	Assignee    string     `json:"assignee,omitempty"`
	Owner       string     `json:"owner,omitempty"`
	Due         *time.Time `json:"due,omitempty"`
	DeferUntil  *time.Time `json:"defer_until,omitempty"`
	CloseReason string     `json:"close_reason,omitempty"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	Rev         int64      `json:"rev"`
	Labels      []string   `json:"labels,omitempty"`
	// Account is the issue's own account, empty when it inherits one;
	// ShowResult.Usage has the one that applies.
	Account string `json:"account,omitempty"`
	// Truncated is set when compact show cut a long text field.
	Truncated bool `json:"truncated,omitempty"`
}

// Summary is the compact form lists return (design §9).
type Summary struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Priority int    `json:"priority"`
	// Type and Parent, in list, are the issue's type and its parent's id,
	// empty when it has none; `aries list` nests its rows by them. Ready
	// and blocked leave them out.
	Type   string `json:"type,omitempty"`
	Parent string `json:"parent,omitempty"`
	// OpenChildren and TotalChildren, in list, count the issue's unclosed
	// children and all of them, templates aside, closed ones included
	// though a default list leaves them out: a parent waits on its open
	// ones. Ready and blocked leave them out.
	OpenChildren  int `json:"open_children,omitempty"`
	TotalChildren int `json:"total_children,omitempty"`
	// Overlaps, in ready, are the issues other sessions hold whose paths
	// overlap this one's; ready lists such issues after the rest.
	Overlaps []string `json:"overlaps,omitempty"`
	// HandedOff, in ready, is when the issue's last handoff, of state
	// done, was made: its work is done and waits to land. Ready lists
	// such issues after the rest, and start with no id skips them.
	HandedOff *time.Time `json:"handed_off,omitempty"`
	// Due and DeferUntil are the issue's dates, in list and ready.
	Due        *time.Time `json:"due,omitempty"`
	DeferUntil *time.Time `json:"defer_until,omitempty"`
}

// Dep is a dependency edge: From depends on To.
type Dep struct {
	From      string    `json:"from"`
	To        string    `json:"to"`
	Type      string    `json:"type"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// Comment is one comment on an issue.
type Comment struct {
	ID      string `json:"id"`
	Author  string `json:"author"`
	Session string `json:"session,omitempty"`
	// Kind is empty for a plain comment, "handoff" for a handoff note,
	// "brief" for a brief recorded by the brief op.
	Kind      string    `json:"kind,omitempty"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// Event is one entry of an issue's history. Issue is set only in a
// pushed event (EvEvent), which carries no Before or After.
//
// Kind, in history alone, is the principal's kind as the server keeps
// it when read (KindPerson, KindService or KindAgent), not as it was
// when the event was made; empty where the server keeps none: a server
// of one project without kinds:, or a principal neither the control
// store nor kinds: names. Unlike Session, the client cannot set it.
type Event struct {
	Seq       int64           `json:"seq"`
	At        time.Time       `json:"at"`
	Principal string          `json:"principal"`
	Kind      string          `json:"kind,omitempty"`
	Session   string          `json:"session,omitempty"`
	Machine   string          `json:"machine,omitempty"`
	Op        string          `json:"op"`
	Issue     string          `json:"issue,omitempty"`
	Before    json.RawMessage `json:"before,omitempty"`
	After     json.RawMessage `json:"after,omitempty"`
}

// CreateArgs creates an issue. Zero values take the server's defaults.
// Idem, an idempotency key, makes a retry return the first result.
type CreateArgs struct {
	ID         string   `json:"id,omitempty"`
	Idem       string   `json:"idem,omitempty"`
	Parent     string   `json:"parent,omitempty"`
	Title      string   `json:"title"`
	Body       string   `json:"body,omitempty"`
	Design     string   `json:"design,omitempty"`
	Acceptance string   `json:"acceptance,omitempty"`
	Notes      string   `json:"notes,omitempty"`
	Status     string   `json:"status,omitempty"`
	Priority   *int     `json:"priority,omitempty"`
	Type       string   `json:"type,omitempty"`
	Assignee   string   `json:"assignee,omitempty"`
	Owner      string   `json:"owner,omitempty"`
	Labels     []string `json:"labels,omitempty"`
	// Account is a code name for the issue's time and tokens; empty
	// inherits the parent's, then the server's default.
	Account string `json:"account,omitempty"`
	// Paths are the files the work is expected to touch, each a path or a
	// directory prefix ending in "/" ([CheckPath]); at most MaxPaths.
	Paths []string `json:"paths,omitempty"`
	// DeferUntil keeps the issue out of ready until then, and Due is when
	// it is due: each a date (2006-01-02) or a time (RFC 3339), as
	// ParseDate reads them.
	DeferUntil string `json:"defer_until,omitempty"`
	Due        string `json:"due,omitempty"`
}

// WriteResult is what every issue write returns (design §9).
type WriteResult struct {
	ID  string `json:"id"`
	Rev int64  `json:"rev"`
}

// CreateResult is create's WriteResult and up to three similar closed
// issues, best first.
type CreateResult struct {
	WriteResult
	Similar []Summary `json:"similar,omitempty"`
	// Held names the open gates that hold the new issue out of ready, on
	// it or an ancestor: it waits for a person to pass them.
	Held []string `json:"held,omitempty"`
	// Items is how many acceptance items the project's workflow added
	// (design §21.4).
	Items int `json:"items,omitempty"`
}

// ShowArgs reads one issue. Without Full, long text fields are cut.
type ShowArgs struct {
	ID   string `json:"id"`
	Full bool   `json:"full,omitempty"`
}

// ShowResult is an issue and its edges in both directions.
type ShowResult struct {
	Issue Issue `json:"issue"`
	Deps  []Dep `json:"deps,omitempty"`
	// Claim is the issue's active claim, if any.
	Claim *Claim `json:"claim,omitempty"`
	// Handoff is the issue's latest handoff note and its fields, if any.
	Handoff *Handoff `json:"handoff,omitempty"`
	// Items are the acceptance criteria and their state.
	Items []AcceptanceItem `json:"items,omitempty"`
	// Similar are up to three similar closed issues, best first.
	Similar []Summary `json:"similar,omitempty"`
	// DepsMore counts the edges left out of Deps, which holds at most
	// MaxShowDeps.
	DepsMore int `json:"deps_more,omitempty"`
	// Usage is the time and tokens attributed to the issue and the account
	// they report against.
	Usage *IssueUsage `json:"usage,omitempty"`
	// Files are the issue's likely files and the issues others hold that
	// overlap them.
	Files *Files `json:"files,omitempty"`
	// Conflicts are the issue's open conflicts, at most MaxShowConflicts,
	// their sides cut as long text is without Full.
	Conflicts []Conflict `json:"conflicts,omitempty"`
	// Gate is the issue's gate, when it is one; Gates are the open gates
	// that hold it, directly or through a parent or a blocker.
	Gate  *Gate  `json:"gate,omitempty"`
	Gates []Gate `json:"gates,omitempty"`
	// Checks are the ci gates whose subject the issue is, open or
	// closed, by check: a closed issue whose landed check is open is
	// closed and not landed (slice G1).
	Checks []Gate `json:"checks,omitempty"`
	// Brief is the issue's latest brief that was not replaced (design
	// §22.3), its text only with Full.
	Brief *Brief `json:"brief,omitempty"`
	// Lapse says that the issue's last claim lapsed and no handoff
	// followed, on an issue not closed.
	Lapse *Lapse `json:"lapse,omitempty"`
}

// MaxLapsePaths is the most paths a Lapse names.
const MaxLapsePaths = 3

// Lapse is an issue's last claim that ended when its lease ran out,
// with no handoff made since it was taken: its work may be pushed and
// unfinished. By and Session held it, under Epoch, until At, when the
// lease ran out. Paths are the files the issue's commits touched, most
// recently recorded first, at most MaxLapsePaths; PathsMore counts the
// rest. A result field, which older clients ignore.
type Lapse struct {
	By        string    `json:"by"`
	Session   string    `json:"session"`
	Epoch     int64     `json:"epoch"`
	At        time.Time `json:"at"`
	Paths     []string  `json:"paths,omitempty"`
	PathsMore int       `json:"paths_more,omitempty"`
}

// Tokens are token counts. A count left out is unknown, which is not 0.
// CacheWrite1h is the part of CacheWrite written with a one-hour
// lifetime.
type Tokens struct {
	Input        *int64 `json:"input,omitempty"`
	Output       *int64 `json:"output,omitempty"`
	CacheWrite   *int64 `json:"cache_write,omitempty"`
	CacheWrite1h *int64 `json:"cache_write_1h,omitempty"`
	CacheRead    *int64 `json:"cache_read,omitempty"`
}

// ModelTokens are one model's tokens. A count is left out when no record
// reported it.
type ModelTokens struct {
	Model string `json:"model"`
	Tokens
}

// MaxUsageModels is the most models show and digest list; the rest are
// summed into one entry named OtherModels, which no model can be named,
// since model names hold no parentheses.
const (
	MaxUsageModels = 20
	OtherModels    = "(other)"
)

// IssueUsage is what is attributed to one issue: HeldSeconds under
// claims, and tokens by model. Split says part of the tokens came from
// records shared by time with other issues, or with time nothing was
// held. Account is the account that applies: the issue's own, the
// nearest ancestor's (AccountFrom names it), or the server's default.
// Capped says more records matched than the server reads, so the tokens
// are a lower bound. CostUSD is the tokens' list-price equivalent, an
// exact decimal of US dollars, left out when there are no tokens;
// Unpriced says some tokens had no price at their time.
// LoggedSeconds is the time people logged on the issue by hand, and
// Logged the same by principal, most first, at most MaxUsageModels with
// the rest summed as OtherModels.
type IssueUsage struct {
	Account       string        `json:"account"`
	AccountFrom   string        `json:"account_from,omitempty"`
	HeldSeconds   int64         `json:"held_seconds"`
	Split         bool          `json:"split,omitempty"`
	Models        []ModelTokens `json:"models,omitempty"`
	Capped        bool          `json:"capped,omitempty"`
	CostUSD       string        `json:"cost_usd,omitempty"`
	Unpriced      bool          `json:"unpriced,omitempty"`
	LoggedSeconds int64         `json:"logged_seconds,omitempty"`
	Logged        []PersonHours `json:"logged,omitempty"`
}

// UsageRecord is what a harness reported for one request, or for a turn
// or session ("granularity": request, turn or session). RequestID is the
// harness's id for it: the server keeps one record per session and id,
// so sending it again changes nothing. At is the time the source gives;
// SpanStart starts a turn's or session's span, at most 7 days before At.
type UsageRecord struct {
	Harness     string     `json:"harness"`
	RequestID   string     `json:"request_id"`
	Model       string     `json:"model"`
	At          time.Time  `json:"at"`
	Granularity string     `json:"granularity"`
	SpanStart   *time.Time `json:"span_start,omitempty"`
	Tokens
}

// UsageRequestID and UsageModel are the shapes the server accepts for a
// usage record's request id and model. A request id is a harness's
// request or message id, or several joined; a model is a name as
// providers spell it, with the prefixes and suffixes gateways add. Both
// are printable ASCII, so they admit no control or bidi character. One
// record out of shape refuses its whole batch, so clients check theirs.
var (
	UsageRequestID = lazyregexp.New(`^[A-Za-z0-9][A-Za-z0-9_.:/+=@-]{0,254}$`)
	UsageModel     = lazyregexp.New(`^[A-Za-z0-9][A-Za-z0-9_.:/+@-]{0,127}$`)
)

// UsageArgs reports usage records for the caller's session; the
// principal, session and machine come from the connection. Idem, an
// idempotency key, makes a repeat from any session of the principal
// return the first result.
type UsageArgs struct {
	Records []UsageRecord `json:"records"`
	Idem    string        `json:"idem,omitempty"`
}

// UsageResult counts the records stored and those already stored.
type UsageResult struct {
	Added      int `json:"added"`
	Duplicates int `json:"duplicates"`
}

// MaxShowDeps is the most edges show returns; MaxBlockers the most
// blockers blocked lists for one issue.
const (
	MaxShowDeps = 200
	MaxBlockers = 50
)

// AcceptanceItem is one acceptance criterion. State is empty while open,
// "ticked" or "waived" (with Reason). By and At say who set it and when;
// an item ticked in the acceptance text itself has neither.
type AcceptanceItem struct {
	N      int        `json:"n"`
	Text   string     `json:"text"`
	State  string     `json:"state,omitempty"`
	Reason string     `json:"reason,omitempty"`
	By     string     `json:"by,omitempty"`
	At     *time.Time `json:"at,omitempty"`
}

// AcceptArgs ticks, unticks and waives an issue's acceptance items by
// number; Waive maps a number to the reason it is waived. Idem, an
// idempotency key, makes a repeat return the first result.
type AcceptArgs struct {
	ID     string         `json:"id"`
	Tick   []int          `json:"tick,omitempty"`
	Untick []int          `json:"untick,omitempty"`
	Waive  map[int]string `json:"waive,omitempty"`
	Idem   string         `json:"idem,omitempty"`
}

// AcceptResult lists the items and the numbers of those still open.
type AcceptResult struct {
	ID    string           `json:"id"`
	Items []AcceptanceItem `json:"items"`
	Open  []int            `json:"open,omitempty"`
}

// ListArgs filters issues. Empty fields match everything; all Labels must
// be present.
type ListArgs struct {
	Status   []string `json:"status,omitempty"`
	Type     []string `json:"type,omitempty"`
	Priority []int    `json:"priority,omitempty"`
	Assignee string   `json:"assignee,omitempty"`
	Parent   string   `json:"parent,omitempty"`
	Labels   []string `json:"labels,omitempty"`
	Limit    int      `json:"limit,omitempty"`
	Cursor   string   `json:"cursor,omitempty"`
}

// ListResult is one page of issues. Next is empty on the last page.
type ListResult struct {
	Issues []Summary `json:"issues"`
	Next   string    `json:"next,omitempty"`
}

// LimitArgs bounds ready and blocked.
type LimitArgs struct {
	Limit int `json:"limit,omitempty"`
}

// BlockedIssue is an issue held back by unclosed blockers, its own or an
// ancestor's (Via), or waiting on its own unclosed children (Children),
// or both.
type BlockedIssue struct {
	Summary
	BlockedBy []string `json:"blocked_by"`
	Via       string   `json:"via,omitempty"`
	// More counts the blockers left out of BlockedBy, which holds at most
	// MaxBlockers.
	More int `json:"more,omitempty"`
	// Children counts the issue's unclosed children, which a parent waits
	// on before it is ready.
	Children int `json:"children,omitempty"`
}

// BlockedResult lists blocked issues. Gates are the open gates among
// their blockers, with who may pass each.
type BlockedResult struct {
	Issues []BlockedIssue `json:"issues"`
	Gates  []Gate         `json:"gates,omitempty"`
}

// UpdateArgs changes the fields that are set. Rev is the revision the
// caller read; a stale one is a conflict. An empty string clears Assignee,
// Owner and Parent. Idem, an idempotency key, makes a repeat return the
// first result, whatever the issue's rev has become.
type UpdateArgs struct {
	ID         string  `json:"id"`
	Rev        int64   `json:"rev"`
	Title      *string `json:"title,omitempty"`
	Body       *string `json:"body,omitempty"`
	Design     *string `json:"design,omitempty"`
	Acceptance *string `json:"acceptance,omitempty"`
	Notes      *string `json:"notes,omitempty"`
	Status     *string `json:"status,omitempty"`
	Priority   *int    `json:"priority,omitempty"`
	Type       *string `json:"type,omitempty"`
	Assignee   *string `json:"assignee,omitempty"`
	Owner      *string `json:"owner,omitempty"`
	Parent     *string `json:"parent,omitempty"`
	// Account sets the issue's account; empty clears it, to inherit.
	Account *string `json:"account,omitempty"`
	// Paths replaces the issue's declared paths; empty clears them.
	Paths *[]string `json:"paths,omitempty"`
	// DeferUntil and Due set the issue's dates, as CreateArgs's; empty
	// clears one.
	DeferUntil *string `json:"defer_until,omitempty"`
	Due        *string `json:"due,omitempty"`
	Idem       string  `json:"idem,omitempty"`
	// Park, which a replayed update sends, asks the server
	// to compare each field with the issue's state at Rev, rather than
	// refuse a stale Rev: a field someone changed since is parked as a
	// conflict, and the rest apply (design §18.7). The result is an
	// UpdateResult.
	Park bool `json:"park,omitempty"`
}

// UpdateResult is update's WriteResult and, for a replayed update
// (UpdateArgs.Park), the fields it parked, the fields the server kept
// (Dropped: status, assignee and paths changed since), and the comment
// it was kept as when the issue was closed since.
type UpdateResult struct {
	WriteResult
	Parked  []ParkedField `json:"parked,omitempty"`
	Dropped []string      `json:"dropped,omitempty"`
	Comment string        `json:"comment,omitempty"`
	// Held names the open gates that hold the issue out of ready after an
	// update that set its parent; other updates leave it out.
	Held []string `json:"held,omitempty"`
}

// ParkedField is a field a replayed update parked, and its conflict.
type ParkedField struct {
	Field    string `json:"field"`
	Conflict int64  `json:"conflict"`
}

// CloseArgs closes an issue. Rev 0 skips the revision check: close wins
// over concurrent edits (design §8). Force closes despite acceptance
// items neither ticked nor waived, and records them in the event.
type CloseArgs struct {
	ID     string `json:"id"`
	Rev    int64  `json:"rev,omitempty"`
	Reason string `json:"reason,omitempty"`
	Force  bool   `json:"force,omitempty"`
}

// ReopenArgs reopens a closed issue. Rev 0 skips the revision check.
type ReopenArgs struct {
	ID  string `json:"id"`
	Rev int64  `json:"rev,omitempty"`
}

// DepArgs names an edge: From depends on To. Type defaults to "blocks".
// Idem, an idempotency key, makes a repeat of dep.add or dep.rm return
// the first result and write nothing more.
type DepArgs struct {
	From string `json:"from"`
	To   string `json:"to"`
	Type string `json:"type,omitempty"`
	Idem string `json:"idem,omitempty"`
}

// LabelArgs names one label on one issue. Idem, an idempotency key,
// makes a repeat return the first result.
type LabelArgs struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Idem  string `json:"idem,omitempty"`
}

// CommentArgs adds a comment. Idem, an idempotency key, makes a retry
// return the first comment.
type CommentArgs struct {
	ID   string `json:"id"`
	Body string `json:"body"`
	Idem string `json:"idem,omitempty"`
}

// CommentResult names the new comment.
type CommentResult struct {
	ID string `json:"id"`
}

// PageArgs reads an issue's comments or history a page at a time, newest
// page first: at most Limit entries (0 takes the server's default, 100;
// at most 500, and about 1 MiB of text) from before the cursor Before,
// which is a result's Earlier; empty starts at the newest.
type PageArgs struct {
	ID     string `json:"id"`
	Limit  int    `json:"limit,omitempty"`
	Before string `json:"before,omitempty"`
}

// CommentsResult lists one page of comments, oldest first. Earlier is
// the cursor of the page before it, empty when there is none; Total
// counts all the issue's comments.
type CommentsResult struct {
	Comments []Comment `json:"comments"`
	Earlier  string    `json:"earlier,omitempty"`
	Total    int       `json:"total,omitempty"`
}

// HistoryResult lists one page of events, oldest first, as
// CommentsResult.
type HistoryResult struct {
	Events  []Event `json:"events"`
	Earlier string  `json:"earlier,omitempty"`
	Total   int     `json:"total,omitempty"`
}

// StartArgs takes an issue: the one named, or the top ready one. Lease is
// how long the claim lasts unless renewed, as a duration such as 15m or 8h
// (1m to 24h); empty takes the server's default, 15m. Take takes over a
// live claim another session of the caller's own principal holds; without
// it such a start is refused. A live session of another harness keeps the
// claim unless Reason says why the take may cross it. A start by id
// refuses an issue an open blocker or a deferral holds back (code invalid,
// FixBlocked); Force, which needs an id, starts it anyway, and is a
// person's at their own terminal alone (the session cli; code forbidden,
// FixForce, otherwise). aries mcp never sends Force. Force does not allow
// the cross-harness take: that is Reason. Both fields are protocol 13's.
// A protocol 12 server refuses either as an unknown field, and a protocol
// 12 client never sends them, so that client is not refused the take.
type StartArgs struct {
	ID     string `json:"id,omitempty"`
	Lease  string `json:"lease,omitempty"`
	Take   bool   `json:"take,omitempty"`
	Force  bool   `json:"force,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// StartResult is the issue taken, in full, its latest handoff note with
// its fields, the claim and the acceptance items, and the
// memories relevant to it, pinned first and then newest. Lapse is the
// claim before this one, when it lapsed and no handoff followed.
type StartResult struct {
	Issue    Issue            `json:"issue"`
	Handoff  *Handoff         `json:"handoff,omitempty"`
	Claim    *Claim           `json:"claim,omitempty"`
	Items    []AcceptanceItem `json:"items,omitempty"`
	Memories []Memory         `json:"memories,omitempty"`
	Lapse    *Lapse           `json:"lapse,omitempty"`
}

// Claim is a lease on an issue. Epoch rises each time a new holder takes
// it; finish and handoff may pass it to refuse acting on a claim since
// lost. ClaimedAt is when this holder took it.
type Claim struct {
	Issue     string    `json:"issue"`
	By        string    `json:"by"`
	Session   string    `json:"session"`
	Machine   string    `json:"machine"`
	Epoch     int64     `json:"epoch"`
	ClaimedAt time.Time `json:"claimed_at,omitzero"`
	ExpiresAt time.Time `json:"expires_at"`
}

// RenewArgs extends the caller's claims to at least now plus Lease (empty
// takes 15m; at most 24h). All renews every session's claims, not only
// this one's, for up to 7d; the server accepts it only from CLISession, a
// person's own terminal.
//
// Paths maps an issue to the paths its work touched, as the client found
// them in git, most recent first; the server records them only for the
// claims it renews, at most MaxPaths in all.
type RenewArgs struct {
	Lease string              `json:"lease,omitempty"`
	All   bool                `json:"all,omitempty"`
	Paths map[string][]string `json:"paths,omitempty"`
}

// CLISession is the session of a person's own `aries` commands, run without
// a harness session id: one per principal and machine.
const CLISession = "cli"

// CISession is the session of `aries` run by a CI job without a harness
// session id: where the environment says CI=true, as GitHub Actions and
// GitLab CI set it. The server takes a ci gate's report from it, as from
// CLISession, and a human gate's decision from CLISession alone.
const CISession = "ci"

// ClaimsResult lists claims: renew's soonest to expire first, claims'
// longest held first. claims also sets Now, the server's clock, and More,
// the claims left out by its limit (0 takes 100; at most 500).
type ClaimsResult struct {
	Claims []Claim   `json:"claims"`
	Now    time.Time `json:"now,omitzero"`
	More   int       `json:"more,omitempty"`
	// Idle is the server's mcp_idle, on a renewal (docs/design/idle-claims.md):
	// how long `aries mcp` keeps renewing the claims of a session seen at
	// no work. An older server sends none, and a client takes its default.
	Idle string `json:"idle,omitempty"`
}

// The server's mcp_idle (ClaimsResult.Idle): its default, which a client
// also takes from a server that names none, and its bounds, outside which
// the server refuses the setting and a client ignores the value.
// Fifteen minutes is past the ten a harness lets a foreground command run
// without a tool call; past a day, a stalled session holds its issues
// longer than anyone would wait for it.
const (
	DefaultMCPIdle = 30 * time.Minute
	MinMCPIdle     = 15 * time.Minute
	MaxMCPIdle     = 24 * time.Hour
)

// Discovered is work found while doing an issue, filed by finish. Zero
// values take the server's defaults.
type Discovered struct {
	Title    string `json:"title"`
	Type     string `json:"type,omitempty"`
	Priority *int   `json:"priority,omitempty"`
}

// FinishArgs closes an issue with an optional handoff note and the work
// discovered while doing it, in one transaction. The handoff's fields
// need its note; To also puts it in that principal's inbox. Ticked and
// Waived settle acceptance items first; the close is refused while any
// is left open. Idem, an idempotency key, makes a retry return the
// first result.
type FinishArgs struct {
	ID string `json:"id"`
	// Epoch, if set, must be the issue's current claim epoch.
	Epoch      int64          `json:"epoch,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	Handoff    string         `json:"handoff,omitempty"`
	Discovered []Discovered   `json:"discovered,omitempty"`
	Ticked     []int          `json:"ticked,omitempty"`
	Waived     map[int]string `json:"waived,omitempty"`
	Idem       string         `json:"idem,omitempty"`
	// Paths are the paths the issue's work touched, as the client found
	// them in git, most recent first; at most MaxPaths.
	Paths []string `json:"paths,omitempty"`
	// Park, which a finish replayed from an outbox sends,
	// asks the server to keep the finish as a comment where the issue
	// moved on since Epoch, rather than refuse it (design §18.6).
	Park bool `json:"park,omitempty"`
	HandoffFields
}

// FinishResult is the issue's revision and the discovered issues' IDs,
// in the order given. A finish sent with park says Lapsed when it
// applied after its claim's lease ran out, and Comment when it was kept
// as that comment instead, the issue left as it was.
//
// Closeout is the close-out checklist of the issue's workflow profile
// (design §21.7): lines shown, never tracked. A result field only, so a
// client that does not know it ignores it.
type FinishResult struct {
	ID       string   `json:"id"`
	Rev      int64    `json:"rev"`
	Created  []string `json:"created,omitempty"`
	Lapsed   bool     `json:"lapsed,omitempty"`
	Comment  string   `json:"comment,omitempty"`
	Closeout []string `json:"closeout,omitempty"`
}

// CloseResult is close's WriteResult, with the close-out lines of an
// epic that the close closed (design §21.7).
type CloseResult struct {
	WriteResult
	Closeout []string `json:"closeout,omitempty"`
}

// HandoffArgs records a handoff note and its fields, and with state done
// settles acceptance items. Release also lets
// the issue go, so another can start it; To also puts it in that
// principal's inbox. Idem, an idempotency key, makes a retry return the
// first result.
type HandoffArgs struct {
	ID string `json:"id"`
	// Epoch, if set, must be the issue's current claim epoch.
	Epoch   int64  `json:"epoch,omitempty"`
	Note    string `json:"note"`
	Release bool   `json:"release,omitempty"`
	Idem    string `json:"idem,omitempty"`
	// Ticked and Waived settle acceptance items in the handoff's write,
	// as FinishArgs' do, and need state done (protocol 9; a protocol 8
	// client sends neither).
	Ticked []int          `json:"ticked,omitempty"`
	Waived map[int]string `json:"waived,omitempty"`
	// Paths are as FinishArgs'.
	Paths []string `json:"paths,omitempty"`
	// Park is as FinishArgs'.
	Park bool `json:"park,omitempty"`
	HandoffFields
}

// HandoffResult is the issue's revision, with Lapsed and Comment as in
// FinishResult. Closeout is the issue's close-out lines, given for a
// handoff whose state is done.
type HandoffResult struct {
	WriteResult
	Lapsed   bool     `json:"lapsed,omitempty"`
	Comment  string   `json:"comment,omitempty"`
	Closeout []string `json:"closeout,omitempty"`
}

// DigestArgs selects a digest. Since is an RFC 3339 time, a date
// (2006-01-02, midnight UTC) or a duration back from now such as 90m, 24h
// or 7d; empty means 24h. By keeps what one principal did; Labels keeps
// issues with every one of them (protocol 15), and Label, the one label
// earlier clients send, joins them.
type DigestArgs struct {
	Since  string   `json:"since,omitempty"`
	By     string   `json:"by,omitempty"`
	Label  string   `json:"label,omitempty"`
	Labels []string `json:"labels,omitempty"`
}

// DigestItem is one issue in a digest section. By and At are who made the
// section's event and when; for in progress, the holder and when it was
// taken; for stalled, the holder and the last event; for blocked, the
// assignee and no time.
type DigestItem struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Priority  int       `json:"priority"`
	By        string    `json:"by,omitempty"`
	At        time.Time `json:"at,omitzero"`
	Note      string    `json:"note,omitempty"`
	From      string    `json:"from,omitempty"`
	BlockedBy []string  `json:"blocked_by,omitempty"`
}

// DigestTotals counts everything each section matched; the sections list
// the first few. Events counts the events in the window.
type DigestTotals struct {
	Events     int `json:"events"`
	Closed     int `json:"closed"`
	Started    int `json:"started"`
	InProgress int `json:"in_progress"`
	Stalled    int `json:"stalled"`
	Blocked    int `json:"blocked"`
	HandedOff  int `json:"handed_off"`
	Created    int `json:"created"`
	Discovered int `json:"discovered"`
	// Conflicts counts the conflicts open past the server's conflict_age.
	Conflicts int `json:"conflicts,omitempty"`
	// Ready, DueSoon and Overdue count the date sections.
	Ready   int `json:"ready,omitempty"`
	DueSoon int `json:"due_soon,omitempty"`
	Overdue int `json:"overdue,omitempty"`
	// Landing counts the issues awaiting landing.
	Landing int `json:"landing,omitempty"`
	// Closeout counts the epics whose last child has closed.
	Closeout int `json:"closeout,omitempty"`
}

// DigestResult summarizes the window from Since to Until and the work in
// flight at Until. It is built from the event log and issue state; any
// narrative is the reader's to write.
type DigestResult struct {
	Since      time.Time    `json:"since"`
	Until      time.Time    `json:"until"`
	Totals     DigestTotals `json:"totals"`
	Closed     []DigestItem `json:"closed,omitempty"`
	Started    []DigestItem `json:"started,omitempty"`
	InProgress []DigestItem `json:"in_progress,omitempty"`
	Stalled    []DigestItem `json:"stalled,omitempty"`
	Blocked    []DigestItem `json:"blocked,omitempty"`
	HandedOff  []DigestItem `json:"handed_off,omitempty"`
	Created    []DigestItem `json:"created,omitempty"`
	Discovered []DigestItem `json:"discovered,omitempty"`
	// Conflicts lists the conflicts open past the server's conflict_age,
	// oldest first: By parked it, At is when, Note names the field and
	// the conflict.
	Conflicts []DigestItem `json:"conflicts,omitempty"`
	// Ready lists the issues ready now whose defer_until passed in the
	// window; DueSoon those due within the server's due_soon; Overdue
	// those past their due date. At is the date, By the assignee.
	Ready   []DigestItem `json:"ready,omitempty"`
	DueSoon []DigestItem `json:"due_soon,omitempty"`
	Overdue []DigestItem `json:"overdue,omitempty"`
	// Landing lists the issues awaiting landing (design §21.5): in
	// progress, handed off done, a check their workflow requires not
	// passed. At is the handoff's time, By the assignee, Note the checks
	// and their last reports.
	Landing []DigestItem `json:"landing,omitempty"`
	// Closeout lists the epics whose last child has closed and that are
	// not closed themselves (design §21.7): Note holds the close-out
	// lines of their workflow profiles, joined by "; ".
	Closeout []DigestItem `json:"closeout,omitempty"`
	// Usage totals the window's time and tokens.
	Usage *DigestUsage `json:"usage,omitempty"`
	// Truncated: a total is a lower bound, or items were left out to fit
	// a budget.
	Truncated bool `json:"truncated,omitempty"`
}

// DigestUsage is a digest window's time and tokens: HeldSeconds that
// issues were held within it, the tokens reported in it by model, and the
// part of those no issue was held for (Unattributed). A label filter
// keeps only labeled issues' time and tokens.
type DigestUsage struct {
	HeldSeconds  int64         `json:"held_seconds"`
	Models       []ModelTokens `json:"models,omitempty"`
	Unattributed []ModelTokens `json:"unattributed,omitempty"`
	// Split is set when a record in the window was split by time, among
	// issues or with time none was held, so the parts are estimates.
	Split bool `json:"split,omitempty"`
	// CostUSD and Unpriced are Models' list-price equivalent, as
	// IssueUsage's.
	CostUSD  string `json:"cost_usd,omitempty"`
	Unpriced bool   `json:"unpriced,omitempty"`
	// LoggedSeconds is the time people logged by hand on the days the
	// window overlaps, filtered as the rest.
	LoggedSeconds int64 `json:"logged_seconds,omitempty"`
}

// Span formats a duration compactly for people and agents: 45m, 5h, 3d4h.
func Span(d time.Duration) string {
	d = d.Truncate(time.Minute)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	days, hours := int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour)
	if hours == 0 || days >= 10 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd%dh", days, hours)
}

// TokenCount formats a token count compactly for people and agents: 950,
// 12.3k, 1.5M, 2B, cut rather than rounded.
func TokenCount(n int64) string {
	for _, u := range []struct {
		div    int64
		suffix string
	}{{1e9, "B"}, {1e6, "M"}, {1e3, "k"}} {
		if n >= u.div {
			return strconv.FormatFloat(float64(n/(u.div/10))/10, 'f', -1, 64) + u.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

// Empty is the result of writes that have nothing to report.
type Empty struct{}
