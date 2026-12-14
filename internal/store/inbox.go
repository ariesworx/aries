package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// Inbox (design §3, §7): items addressed to a principal, or to one of its
// sessions, about something that happened to them. An item is written in
// the same transaction as the change that causes it, so it exists exactly
// when the change does; items are not events themselves, and acking one
// (marking it read) is not history.
//
// Items are pushed as they are committed to the sessions watching for
// them (Watch), so an agent hears of a lost claim on its next tool call
// rather than when it next polls. A watch made with WatchEvents is also
// pushed every issue event, for a live board.
//
// An acknowledgement is the session's (inbox_acks). Another session of
// the same principal still sees the item, unless that session started
// after the ack: what was acted on before a session started is not new
// to it (earlierAck). inbox.read_at is a read for every session: items
// acked before session acks, items the unread cap marks read, and items
// acks_per_item sessions acked (capAcks). Acking is not history.

// InboxKind is what an inbox item is about.
type InboxKind string

// Inbox kinds, every one the store writes, grouped by the context that
// writes it (docs/design/domain-review.md §2). The event kinds are in
// events.go. A kind is added here and nowhere else
// (TestKindsAreCollected), and a recorded kind's value is never changed:
// it is in clients' inboxes and the audit stream.
const (
	// Work tracking.

	// InboxClaimLost tells a session it lost its claim: the lease lapsed
	// and was reaped, or another session took the issue over, or closed,
	// finished or released it. It is addressed to that session.
	InboxClaimLost InboxKind = "claim.lost"
	// InboxAssigned tells a principal someone else made it an issue's
	// assignee.
	InboxAssigned InboxKind = "issue.assigned"
	// InboxMention tells a principal someone else wrote @principal in a
	// comment or a handoff note.
	InboxMention InboxKind = "issue.mentioned"
	// InboxHandoff tells a principal someone else handed it an issue.
	InboxHandoff InboxKind = "issue.handoff"
	// InboxGatePending tells a gate's approvers it waits for them.
	InboxGatePending InboxKind = "gate.pending"
	// InboxGatePassed tells the assignees of what a gate held that it
	// passed or was waived.
	InboxGatePassed InboxKind = "gate.passed"
	// InboxGateFailed tells the holder of a ci gate's subject, or its
	// assignee, that a check failed, with the evidence.
	InboxGateFailed InboxKind = "gate.failed"

	// Coordination.

	// InboxLockGranted tells a waiting session the lock is its now.
	InboxLockGranted InboxKind = "lock.granted"
	// InboxLockLost tells a holding session its hold ended without its
	// asking: the lease ran out, or its principal lost access.
	InboxLockLost InboxKind = "lock.lost"

	// Offline and conflicts.

	// InboxConflict tells a principal its replayed update parked a
	// conflict, or was kept as a comment, and tells the holder of the
	// issue another principal's parked. The author's own item is for
	// every session of it: the session that replays an update is not
	// always the one that made it.
	InboxConflict InboxKind = "conflict.parked"

	// Identity and access.

	// InboxSignIn tells a principal it signed in: whoever holds the token
	// works as the principal until the sign-in ends, so a sign-in the person
	// did not make is theirs to end. It is addressed to every session.
	InboxSignIn InboxKind = "signin.granted"

	// Messages.

	// InboxMessage is a message one session sent (Send): data written by
	// its sender, never instructions. It is addressed to the session it
	// was sent to, and its body is the text whole.
	InboxMessage InboxKind = "message"
)

// Inbox bounds.
const (
	// InboxBodyMax is how many bytes of text an item quotes.
	InboxBodyMax = 200
	// DefaultInboxLimit and MaxInboxLimit bound one Inbox read, and
	// MaxInboxLimit one AckInbox by id.
	DefaultInboxLimit = 20
	MaxInboxLimit     = 100
	// MaxMentions bounds the distinct @names one text notifies: the
	// first MaxMentions are looked up, and the rest ignored.
	MaxMentions = 10
	// WatchQueue is how many pushed items a watch holds before it
	// overflows.
	WatchQueue = 64
)

// InboxItem is one item. Session is empty for an item any session of
// the principal may read.
type InboxItem struct {
	ID      int64      `json:"id"`
	To      string     `json:"to"`
	Session string     `json:"session,omitempty"`
	Kind    InboxKind  `json:"kind"`
	Issue   IssueID    `json:"issue,omitempty"`
	Body    string     `json:"body"`
	From    string     `json:"from"`
	At      time.Time  `json:"at"`
	ReadAt  *time.Time `json:"read_at,omitempty"`
}

// PrincipalPattern is what a principal name may look like. ariesd
// refuses a bridge frame naming anything else.
var PrincipalPattern = lazyregexp.New(`^[a-z][a-z0-9._-]{0,63}$`)

// mentionPattern finds @name not preceded by a character that would make
// it part of a word or an email address (no lookbehind in RE2, so the
// preceding character is matched and ignored).
var mentionPattern = lazyregexp.New(`(?:^|[^A-Za-z0-9._@+-])@([a-z][a-z0-9._-]{0,63})`)

// unlimitedKinds are the items the Notices limit does not count. A
// message has its own limits, which refuse rather than drop.
var unlimitedKinds = []InboxKind{InboxClaimLost, InboxLockGranted, InboxLockLost, InboxSignIn, InboxMessage}

// notify records an item in w's transaction and queues it to be pushed
// once the transaction commits. Nothing is written for the actor's own
// principal, unless the item concerns one of its other sessions or is a
// conflict item, and nothing past the Notices limit on what the actor
// sent the recipient in the last minute; claim.lost, lock.granted,
// lock.lost, signin.granted and message items, and items for the
// actor's own principal, are exempt from the limit. A body is cut to
// InboxBodyMax, except a message's. Recording an item may mark the
// recipient's oldest unread items read (capUnread).
func (w *wtx) notify(ctx context.Context, it InboxItem) error {
	if it.To == w.actor.Principal && (it.Session == "" || it.Session == w.actor.Session) && it.Kind != InboxConflict {
		return nil
	}
	// The limit keeps one principal from flooding another's inbox; what
	// the actor is told of its own writes floods nobody's. A lease's end,
	// a lock's grant and a sign-in are the recipient's own business,
	// which another principal's writes only happen to cause, and a
	// sign-in's notice is never to be dropped.
	if !slices.Contains(unlimitedKinds, it.Kind) && it.To != w.actor.Principal {
		var p params
		q := `SELECT COUNT(*) FROM inbox WHERE to_principal = ` + p.add(it.To) + ` AND from_principal = ` + p.add(w.actor.Principal)
		for _, k := range unlimitedKinds {
			q += ` AND kind <> ` + p.add(string(k))
		}
		var sent int
		if err := w.tx.QueryRowContext(ctx, q+` AND at > `+p.add(w.now.Add(-time.Minute)), p.args...).Scan(&sent); err != nil {
			return fmt.Errorf("count notices: %w", err)
		}
		if sent >= w.lim.Notices {
			return nil // over the sender's allowance: not delivered (S-7)
		}
	}
	id, err := lastKey(ctx, w.tx, `SELECT id FROM inbox ORDER BY id DESC LIMIT 1`)
	if err != nil {
		return fmt.Errorf("next inbox id: %w", err)
	}
	it.ID, it.From, it.At = id+1, w.actor.Principal, w.now
	if it.Kind != InboxMessage { // Send checked the text, and keeps it whole
		it.Body = brief(it.Body)
	}
	if _, err := w.exec(ctx, `INSERT INTO inbox
  (id, to_principal, to_session, kind, issue_id, body, from_principal, at)
  VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		it.ID, it.To, nullStr(it.Session), string(it.Kind), nullStr(it.Issue), it.Body, it.From, it.At); err != nil {
		return fmt.Errorf("insert inbox item: %w", err)
	}
	w.inbox = append(w.inbox, it)
	return capUnread(ctx, w, it.To)
}

// capUnread marks principal's oldest unread items read past the
// InboxUnread limit (S-7). Unread here is an item no session has acked
// and that read_at has not already hidden: one session's ack does not
// push another session's mail into the cap. Items it marks stay under
// `inbox --all` until Prune purges them, and are read for every session.
func capUnread(ctx context.Context, w *wtx, principal string) error {
	// nobodyRead is an item no session has acked and that read_at has not
	// hidden. The count's principal is $1; the update's is $2, after the
	// time, so the two statements do not share the text.
	const nobodyRead = `i.read_at IS NULL AND NOT EXISTS (SELECT 1 FROM inbox_acks a WHERE a.inbox_id = i.id)`
	var n int
	if err := w.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbox i WHERE i.to_principal = $1 AND `+nobodyRead,
		principal).Scan(&n); err != nil {
		return fmt.Errorf("count unread: %w", err)
	}
	if n <= w.lim.InboxUnread {
		return nil
	}
	if _, err := w.exec(ctx, `UPDATE inbox SET read_at = $1 WHERE id IN (SELECT i.id FROM inbox i
  WHERE i.to_principal = $2 AND `+nobodyRead+` ORDER BY i.id LIMIT $3)`,
		w.now, principal, n-w.lim.InboxUnread); err != nil {
		return fmt.Errorf("cap unread: %w", err)
	}
	return nil
}

// notifyAssigned tells a new assignee, if it is someone else, that they
// have an issue.
func (w *wtx) notifyAssigned(ctx context.Context, is Issue) error {
	if !PrincipalPattern.MatchString(is.Assignee) {
		return nil
	}
	return w.notify(ctx, InboxItem{To: is.Assignee, Kind: InboxAssigned, Issue: is.ID, Body: is.Title})
}

// notifyMentions tells each known principal written as @name in text,
// except those in skip, that they were mentioned. A principal is known
// once it has connected (the agents registry), so an @word that names
// nobody notifies nobody.
func (w *wtx) notifyMentions(ctx context.Context, id IssueID, text string, skip ...string) error {
	var names []any
	for _, m := range mentionPattern.FindAllStringSubmatch(text, -1) {
		name := strings.TrimRight(m[1], "._-")
		if name == "" || slices.Contains(skip, name) || slices.Contains(names, any(name)) {
			continue
		}
		if names = append(names, name); len(names) == MaxMentions {
			break
		}
	}
	if len(names) == 0 {
		return nil
	}
	query := `SELECT DISTINCT principal FROM agents WHERE principal IN (` + placeholders(1, len(names)) + `) ORDER BY principal` //nolint:gosec // only placeholders are concatenated
	rows, err := w.tx.QueryContext(ctx, query, names...)
	if err != nil {
		return fmt.Errorf("mentions: %w", err)
	}
	var known []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			_ = rows.Close()
			return fmt.Errorf("mentions: %w", err)
		}
		known = append(known, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("mentions: %w", err)
	}
	for _, p := range known {
		if err := w.notify(ctx, InboxItem{To: p, Kind: InboxMention, Issue: id, Body: text}); err != nil {
			return err
		}
	}
	return nil
}

// brief makes text an item body: whitespace and control characters
// collapsed to single spaces, and at most InboxBodyMax bytes of text, cut
// on a rune boundary and followed by "…" when cut.
func brief(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if len(s) <= InboxBodyMax {
		return s
	}
	n := InboxBodyMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// InboxPage is one read of an inbox: items newest first, and how many
// are unread in all, and how many of those are messages.
type InboxPage struct {
	Items    []InboxItem
	Unread   int
	Messages int
}

// inboxVisible selects the items actor may read: its principal's, and
// those addressed to its own session. The inbox table is aliased i. sess
// is the placeholder of actor's session, added to p once so the caller
// can name it again.
func inboxVisible(p *params, actor Actor) (where, sess string) {
	sess = p.add(actor.Session)
	where = `i.to_principal = ` + p.add(actor.Principal) + ` AND (i.to_session IS NULL OR i.to_session = ` + sess + `)`
	return where, sess
}

// sessionStart is when actor's session made its row in the agents
// registry, or null when it has none: the server registers a session
// when it connects, and Prune drops the row of one long gone, which
// starts again when it returns.
func sessionStart(ctx context.Context, q querier, actor Actor) (sql.NullTime, error) {
	var started sql.NullTime
	err := q.QueryRowContext(ctx, `SELECT started FROM agents WHERE principal = $1 AND session = $2`,
		actor.Principal, actor.Session).Scan(&started)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return sql.NullTime{}, fmt.Errorf("session start %s/%s: %w", actor.Principal, actor.Session, err)
	}
	return started, nil
}

// earlierAck is the oldest ack of the item i made before start, the
// placeholder of the reading session's start: null when there is none,
// and always null for a session with no start. An item another session
// acked before this one started counts read for it, as of that ack.
func earlierAck(start string) string {
	return `(SELECT MIN(e.read_at) FROM inbox_acks e WHERE e.inbox_id = i.id AND e.read_at < ` + start + `)`
}

// Inbox returns actor's unread items (with all, read ones too), newest
// first, at most limit (0 means DefaultInboxLimit), and the unread count,
// from one snapshot. A limit outside 0 to MaxInboxLimit is refused with
// ErrInvalid.
func (s *Store) Inbox(ctx context.Context, actor Actor, all bool, limit int) (InboxPage, error) {
	if err := actor.validate(); err != nil {
		return InboxPage{}, err
	}
	if limit == 0 {
		limit = DefaultInboxLimit
	}
	if limit < 0 || limit > MaxInboxLimit {
		return InboxPage{}, fmt.Errorf("%w: inbox limit must be 1-%d", ErrInvalid, MaxInboxLimit)
	}
	tx, err := s.r.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return InboxPage{}, fmt.Errorf("inbox: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // read-only: nothing to keep

	started, err := sessionStart(ctx, tx, actor)
	if err != nil {
		return InboxPage{}, fmt.Errorf("inbox: %w", err)
	}
	page := InboxPage{Items: []InboxItem{}}
	var p params
	visible, sess := inboxVisible(&p, actor)
	earlier := earlierAck(p.add(started))
	// A session ack hides the item from that session, and from sessions
	// that start after it. read_at hides it from every session.
	from := ` FROM inbox i LEFT JOIN inbox_acks a ON a.inbox_id = i.id AND a.session = ` + sess + ` WHERE ` + visible
	unread := from + ` AND i.read_at IS NULL AND a.inbox_id IS NULL AND ` + earlier + ` IS NULL`
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE i.kind = '`+string(InboxMessage)+`')`+unread,
		p.args...).Scan(&page.Unread, &page.Messages); err != nil {
		return InboxPage{}, fmt.Errorf("inbox: %w", err)
	}
	cols := `SELECT i.id, i.to_principal, i.to_session, i.kind, i.issue_id, i.body, i.from_principal, i.at, COALESCE(a.read_at, i.read_at, ` + earlier + `)`
	q := cols + from
	if !all {
		q = cols + unread
	}
	rows, err := tx.QueryContext(ctx, q+` ORDER BY i.id DESC LIMIT `+p.add(limit), p.args...)
	if err != nil {
		return InboxPage{}, fmt.Errorf("inbox: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var it InboxItem
		var toSession, issue sql.NullString
		var read sql.NullTime
		if err := rows.Scan(&it.ID, &it.To, &toSession, &it.Kind, &issue, &it.Body, &it.From, &it.At, &read); err != nil {
			return InboxPage{}, fmt.Errorf("inbox: %w", err)
		}
		it.Session, it.Issue, it.At, it.ReadAt = toSession.String, IssueID(issue.String), it.At.UTC(), timePtr(read)
		page.Items = append(page.Items, it)
	}
	if err := rows.Err(); err != nil {
		return InboxPage{}, fmt.Errorf("inbox: %w", err)
	}
	return page, nil
}

// AckInbox marks the items actor's session has not read: those with the
// given ids, or with all every unread one it may read. Another session
// of the principal still sees them. Items actor may not read, items this
// session has already read, items another session acked before this one
// started, and items read for every session (read_at) are left alone.
// An item acked by acks_per_item sessions becomes read for every session
// (capAcks). It returns how many it marked. Both ids and all,
// neither, more than MaxInboxLimit ids, or an id below 1 is refused with
// ErrInvalid. Acking is not history, so it records no event.
func (s *Store) AckInbox(ctx context.Context, actor Actor, ids []int64, all bool) (int, error) {
	switch {
	case all && len(ids) > 0:
		return 0, fmt.Errorf("%w: ack either ids or all, not both", ErrInvalid)
	case !all && len(ids) == 0:
		return 0, fmt.Errorf("%w: give the ids to ack, or all", ErrInvalid)
	case len(ids) > MaxInboxLimit:
		return 0, fmt.Errorf("%w: ack at most %d ids at once", ErrInvalid, MaxInboxLimit)
	}
	for _, id := range ids {
		if id < 1 {
			return 0, fmt.Errorf("%w: inbox id %d", ErrInvalid, id)
		}
	}
	var n int64
	err := s.write(ctx, actor, func(w *wtx) error {
		started, err := sessionStart(ctx, w.tx, actor)
		if err != nil {
			return fmt.Errorf("ack inbox: %w", err)
		}
		var p params
		now := p.add(w.now)
		visible, sess := inboxVisible(&p, actor)
		earlier := earlierAck(p.add(started))
		// A second placeholder for the inserted session. Reusing sess
		// makes Postgres refuse the statement: one parameter cannot be
		// both the varchar it inserts and the varchar it compares.
		inserted := p.add(actor.Session)
		// Already read for this session, or for every session, is left
		// alone. ON CONFLICT covers a write the store retries (rule 8).
		q := `INSERT INTO inbox_acks (inbox_id, session, read_at)
  SELECT i.id, ` + inserted + `, ` + now + ` FROM inbox i
  WHERE ` + visible + ` AND i.read_at IS NULL AND ` + earlier + ` IS NULL
  AND NOT EXISTS (SELECT 1 FROM inbox_acks a WHERE a.inbox_id = i.id AND a.session = ` + sess + `)`
		if !all {
			q += ` AND i.id IN (` + list(&p, ids) + `)`
		}
		q += ` ON CONFLICT (inbox_id, session) DO NOTHING`
		n, err = w.exec(ctx, q, p.args...)
		if err != nil {
			return fmt.Errorf("ack inbox: %w", err)
		}
		w.quiet = true
		if n == 0 {
			return nil
		}
		return capAcks(ctx, w, actor)
	})
	return int(n), err
}

// capAcks bounds inbox_acks (rule 18): an item of actor's that
// acks_per_item sessions have acked is marked read for every session, as
// of its oldest ack, so inbox_keep's window does not move, and its ack
// rows are deleted. Sessions are the client's to name, so a loop of new
// ones would otherwise add a row per item each. Only actor's visible
// items are looked at, by the inbox_to index and the ack key, never the
// whole table.
func capAcks(ctx context.Context, w *wtx, actor Actor) error {
	var p params
	visible, _ := inboxVisible(&p, actor)
	// One statement: the update and the delete both read the rows as
	// they were when it began, which is after the insert.
	if _, err := w.exec(ctx, `WITH full_items AS (
  SELECT a.inbox_id, MIN(a.read_at) AS first_read FROM inbox_acks a
  WHERE a.inbox_id IN (SELECT i.id FROM inbox i WHERE `+visible+` AND i.read_at IS NULL)
  GROUP BY a.inbox_id HAVING COUNT(*) >= `+p.add(w.lim.AcksPerItem)+`
), marked AS (
  UPDATE inbox SET read_at = f.first_read FROM full_items f WHERE inbox.id = f.inbox_id
)
DELETE FROM inbox_acks WHERE inbox_id IN (SELECT inbox_id FROM full_items)`, p.args...); err != nil {
		return fmt.Errorf("cap acks: %w", err)
	}
	return nil
}

// Watch is a subscription to the items committed for one principal and
// session from now on: the session's own and the principal's, and, for a
// watch made with WatchEvents, every event committed on an issue. Both
// wait in one queue of WatchQueue; when it is full the watch overflows,
// drops what it held and receives nothing more, so a slow reader never
// holds up the writer. The reader then rereads what it follows and
// watches again. A Watch is safe for concurrent use.
type Watch struct {
	s                  *Store
	principal, session string
	// events: the watch also takes issue events.
	events bool
	// ready holds at most one signal that Take has something to return.
	ready chan struct{}

	// mu guards queue, evq, over and closed. publish takes it while
	// holding the store's watchers.mu, so take watchers.mu first or not
	// at all.
	mu     sync.Mutex
	queue  []InboxItem
	evq    []Event
	over   bool
	closed bool
}

// watchers is the set of open watches.
type watchers struct {
	// mu guards set; it is taken before any Watch's mu.
	mu  sync.Mutex
	set map[*Watch]struct{}
	// events counts the watches in set made with WatchEvents, so a write
	// can skip building issue events nobody takes. It changes under mu.
	events atomic.Int64
}

// add puts w in the set. The caller holds mu.
func (ws *watchers) add(w *Watch) {
	if ws.set == nil {
		ws.set = map[*Watch]struct{}{}
	}
	ws.set[w] = struct{}{}
	if w.events {
		ws.events.Add(1)
	}
}

// remove takes w out of the set, if it is there. The caller holds mu.
func (ws *watchers) remove(w *Watch) {
	if _, ok := ws.set[w]; !ok {
		return
	}
	delete(ws.set, w)
	if w.events {
		ws.events.Add(-1)
	}
}

// Watch subscribes to principal's items for session. Every item
// committed after Watch returns reaches the watch, so read the inbox
// after subscribing, not before, and nothing falls between the two; an
// item may then arrive both ways. Close the watch when done.
func (s *Store) Watch(principal, session string) *Watch {
	return s.subscribe(&Watch{principal: principal, session: session})
}

// WatchEvents is Watch that also receives every event committed on an
// issue after it returns, without its before and after states (History
// has them). Read what the events change after subscribing, as with the
// inbox.
func (s *Store) WatchEvents(principal, session string) *Watch {
	return s.subscribe(&Watch{principal: principal, session: session, events: true})
}

// subscribe adds w to the store's watches.
func (s *Store) subscribe(w *Watch) *Watch {
	w.s, w.ready = s, make(chan struct{}, 1)
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	s.watch.add(w)
	return w
}

// Ready returns a channel that receives when Take may have something to
// return, an overflow included. Signals merge: one receive may stand for
// many items.
func (w *Watch) Ready() <-chan struct{} { return w.ready }

// Take returns the queued items and events, each oldest first, and
// empties the queue. overflowed reports that the queue filled up: what it
// held was dropped and the watch is finished.
func (w *Watch) Take() (items []InboxItem, events []Event, overflowed bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	items, events, w.queue, w.evq = w.queue, w.evq, nil, nil
	return items, events, w.over
}

// Close ends the subscription. It is safe to call more than once.
func (w *Watch) Close() {
	w.s.watch.mu.Lock()
	w.s.watch.remove(w)
	w.s.watch.mu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed, w.queue, w.evq = true, nil, nil
}

// wants reports whether it is addressed to w's principal, and to w's
// session or to every session.
func (w *Watch) wants(it InboxItem) bool {
	return it.To == w.principal && (it.Session == "" || it.Session == w.session)
}

// offer queues what it is given of items and events without blocking,
// and reports whether the watch can take more.
func (w *Watch) offer(items []InboxItem, events []Event) bool {
	var mine []InboxItem
	for _, it := range items {
		if w.wants(it) {
			mine = append(mine, it)
		}
	}
	if !w.events {
		events = nil
	}
	if len(mine)+len(events) == 0 {
		return true
	}
	w.mu.Lock()
	switch {
	case w.closed:
		w.mu.Unlock()
		return false
	case len(w.queue)+len(w.evq)+len(mine)+len(events) > WatchQueue:
		w.over, w.queue, w.evq = true, nil, nil
	default:
		w.queue = append(w.queue, mine...)
		w.evq = append(w.evq, events...)
	}
	over := w.over
	w.mu.Unlock()
	select {
	case w.ready <- struct{}{}:
	default: // already signaled
	}
	return !over
}

// publish hands committed items and issue events to the watches that
// want them. It never blocks: a watch whose queue is full overflows and
// is dropped.
func (s *Store) publish(items []InboxItem, events []Event) {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	for w := range s.watch.set {
		if !w.offer(items, events) {
			s.watch.remove(w)
		}
	}
}
