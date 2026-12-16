package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// Limits bound what one request, or one principal, can make the store
// hold (S-4, S-6, S-7). Without them a single create with 20,000 labels
// would hold the one writer for 17 s, and a principal could grow the
// registry and another's inbox without end. Zero fields take
// [DefaultLimits]. A request past a limit is refused with ErrInvalid,
// except UsagePerDay and MessagesPerHour, refused with ErrBusy, and Sessions, InboxUnread,
// AcksPerItem and Notices, which drop rows or notices as their fields
// say.
type Limits struct {
	// Labels caps the labels on one issue, and so in one create.
	Labels int `yaml:"labels_per_issue"`
	// AcceptanceItems caps the items an issue's acceptance text may hold,
	// and the item numbers one accept or finish may name.
	AcceptanceItems int `yaml:"acceptance_items_per_issue"`
	// Deps caps the edges out of one issue.
	Deps int `yaml:"deps_per_issue"`
	// Sessions caps one principal's rows in the agents registry; a new
	// session past it drops the least recently seen.
	Sessions int `yaml:"sessions_per_principal"`
	// InboxUnread caps one principal's items that no session has acked;
	// past it the oldest of those are marked read for every session, so
	// they stay under `inbox --all` until purged. A session's own ack
	// does not count toward it and does not hide the item from the others.
	// Items another session still has unread are kept until inbox_keep
	// after the first read, not under this count.
	InboxUnread int `yaml:"unread_per_principal"`
	// AcksPerItem caps the sessions that ack one inbox item each for
	// itself. Sessions are the client's to name, so this, not Sessions,
	// bounds the ack rows. The ack that reaches it marks the item read
	// for every session, as of its first ack, and deletes its ack rows;
	// nothing is refused.
	AcksPerItem int `yaml:"acks_per_item"`
	// Notices caps the mentions, assignments and handoffs one principal
	// can send another in a minute; the rest are not delivered. Lost
	// claims, locks granted or lost, and sign-ins are not counted.
	Notices int `yaml:"notices_per_minute"`
	// UsageRecords caps the records one AddUsage call may send.
	UsageRecords int `yaml:"records_per_usage_call"`
	// UsagePerDay caps the usage records one principal may add in 24
	// hours, counted by when the server stored them. Per principal, not
	// per session: sessions are the client's to name, so a cap per
	// session would bound nothing.
	UsagePerDay int `yaml:"usage_per_day"`
	// Paths caps the paths one issue keeps, declared and from commits;
	// declared paths past it are refused, and commit paths past it, less
	// the declared ones, drop the least recently recorded. It also bounds
	// the commit paths one request records.
	Paths int `yaml:"paths_per_issue"`
	// MemoryBody caps a memory's body, in bytes; at most 65,535.
	MemoryBody int `yaml:"memory_body_bytes"`
	// MemoryTags caps the distinct tags on one memory.
	MemoryTags int `yaml:"tags_per_memory"`
	// MemoryTagLength caps one tag, in bytes; at most 255.
	MemoryTagLength int `yaml:"memory_tag_bytes"`
	// Memories caps the memories one principal has created in one scope;
	// replacing one of them is no new memory.
	Memories int `yaml:"memories_per_scope"`
	// MemoryKeyLength caps a memory's key, in bytes; at most 255.
	MemoryKeyLength int `yaml:"memory_key_bytes"`
	// Prices caps the rows of the prices table: a model's rates from one
	// effective time are one row, and replacing them is no new row; at
	// most 10,000.
	Prices int `yaml:"prices_per_project"`
	// HoursPerDay caps one principal's hours entries on one day.
	HoursPerDay int `yaml:"hours_per_day"`
	// HoursNote caps an hours entry's note, in bytes; at most 65,535.
	HoursNote int `yaml:"hours_note_bytes"`
	// Plans caps the rows of the plans table: a plan's terms from one
	// month are one row, and replacing them is no new row; at most
	// 10,000.
	Plans int `yaml:"plans_per_project"`
	// PlanPrincipals caps the principals one plan row names; at most
	// 1,000.
	PlanPrincipals int `yaml:"principals_per_plan"`
	// ConflictsPerIssue caps the open conflicts on one issue, and
	// ConflictsPerPrincipal those one principal's replayed updates
	// parked (design §18.7); an update that would park past either is
	// refused, and nothing of it applies.
	ConflictsPerIssue     int `yaml:"conflicts_per_issue"`
	ConflictsPerPrincipal int `yaml:"conflicts_per_principal"`
	// GateApprovers caps the principals one gate names (design §20.9),
	// and the admins a gate that names none tells it waits for them; at
	// most 100.
	GateApprovers int `yaml:"approvers_per_gate"`
	// OpenGates caps the open gates in a project; an add past it is
	// refused as busy until one is passed or waived.
	OpenGates int `yaml:"open_gates_per_project"`
	// GateChecks caps the ci gates whose subject is one issue, which is
	// the checks it has, one gate each (design §20.3); at most 100.
	GateChecks int `yaml:"checks_per_issue"`
	// GateEvidence caps a CI report's evidence, its commit, link and
	// reason together, in bytes; at most 4,096.
	GateEvidence int `yaml:"gate_evidence_bytes"`
	// Locks caps the locks in use in a project, each a name someone
	// holds or waits for (design §20.9); an acquire of another is refused
	// as busy. At most 10,000.
	Locks int `yaml:"locks_per_project"`
	// LockCapacity caps the capacity a lock may be given; at most 1,000.
	LockCapacity int `yaml:"holders_per_lock"`
	// LockWaiters caps the places in one lock's queue, and LockWaits the
	// places one principal has in all of a project's queues; a place past
	// either is refused as busy. Each at most 1,000. A principal's holds
	// need no cap of their own: they are bounded by locks_per_project
	// times holders_per_lock.
	LockWaiters int `yaml:"waiters_per_lock"`
	LockWaits   int `yaml:"lock_waits_per_principal"`
	// WorkflowBytes caps the project's workflow document, in bytes as the
	// store keeps it; at most 65,536. Every create reads it.
	WorkflowBytes int `yaml:"workflow_bytes"`
	// WorkflowItems, WorkflowChecks and WorkflowCloseout cap one
	// profile's acceptance items, required checks and close-out lines
	// (design §21.10). Items and close-out lines are each at most 100;
	// checks at most checks_per_issue, since each is a ci gate on the
	// issue.
	WorkflowItems    int `yaml:"workflow_items_per_type"`
	WorkflowChecks   int `yaml:"workflow_checks_per_type"`
	WorkflowCloseout int `yaml:"workflow_closeout_per_type"`
	// BriefBytes caps a brief's text, in bytes (design §22.2); at most
	// 65,000, a comment's column less the record's line.
	BriefBytes int `yaml:"brief_bytes"`
	// MessageBytes caps a message's text, in bytes; at most 4,000, which
	// an inbox item's body holds (VARCHAR(4096), migration 0007).
	MessageBytes int `yaml:"message_bytes"`
	// MessagesPerHour caps the messages one principal may send in an
	// hour, counted by its message.send events, whatever each reached;
	// past it a send is refused as busy. Per principal, as usage_per_day
	// is: sessions are the client's to name.
	MessagesPerHour int `yaml:"messages_per_hour"`
	// MessageRecipients caps the sessions one message may reach; a target
	// that expands to more is refused whole. At most 1,000.
	MessageRecipients int `yaml:"recipients_per_message"`
	// Subscriptions caps the topics one session may subscribe to
	// (docs/design/messages.md, slice E); past it a subscribe is refused
	// whole. At most 1,000.
	Subscriptions int `yaml:"subscriptions_per_session"`
	// ForcedStartLevels caps the levels whose holds a forced start
	// records in its event: the issue and each ancestor with unclosed
	// blockers or a deferral, the nearest first. Past it the event counts
	// the rest in levels_not_recorded; the start is never refused for it.
	ForcedStartLevels int `yaml:"levels_per_forced_start"`
}

// DefaultLimits are the limits a zero field takes.
var DefaultLimits = Limits{Labels: 50, AcceptanceItems: 200, Deps: 200, Sessions: 256, InboxUnread: 1000, AcksPerItem: 64, Notices: 10,
	UsageRecords: 500, UsagePerDay: 50000, Paths: proto.MaxPaths,
	MemoryBody: 4096, MemoryTags: 20, MemoryTagLength: 64, Memories: 1000, MemoryKeyLength: 128,
	Prices: 1000, HoursPerDay: 50, HoursNote: 500, Plans: 1000, PlanPrincipals: 100,
	ConflictsPerIssue: 20, ConflictsPerPrincipal: 100, GateApprovers: 10, OpenGates: 1000,
	GateChecks: 20, GateEvidence: 1024, Locks: 200, LockCapacity: 64, LockWaiters: 100, LockWaits: 20,
	WorkflowBytes: 16384, WorkflowItems: 20, WorkflowChecks: 5, WorkflowCloseout: 20,
	BriefBytes: 32768, MessageBytes: 4000, MessagesPerHour: 120, MessageRecipients: 50,
	Subscriptions: 20, ForcedStartLevels: 32}

// maxLocks and maxLockQueue bound the lock limits: a list of locks reads
// every lock in use, with its holds and its queue.
const (
	maxLocks     = 10000
	maxLockQueue = 1000
)

// Column sizes that bound the memory limits: a body is TEXT, and a key
// and a tag VARCHAR(255).
const (
	maxMemoryBody = maxText
	maxMemoryName = 255
)

// maxGateApprovers bounds the approvers_per_gate limit: a gate's approvers
// are one JSON column, read whole with the gate.
const maxGateApprovers = 100

// maxPrices bounds the prices_per_project limit: every cost report, show and digest
// reads the whole prices table into memory.
const maxPrices = 10000

// maxMessage and maxMessageRecipients bound the message limits: a message
// is an inbox item's body, VARCHAR(4096), and one send writes an item for
// each recipient in one transaction.
const (
	maxMessage           = 4000
	maxMessageRecipients = 1000
)

// maxSubscriptions bounds the subscriptions_per_session limit: a
// subscribe reads the session's subscriptions whole.
const maxSubscriptions = 1000

// maxPlans and maxPlanPrincipals bound the plans_per_project and principals_per_plan limits: every cost
// report reads every plan and its principals into memory, so their
// product is bounded too, by maxPlanRows.
const (
	maxPlans          = 10000
	maxPlanPrincipals = 1000
	maxPlanRows       = 100000
)

// withDefaults returns l with each zero field set from DefaultLimits.
func (l Limits) withDefaults() Limits {
	for _, f := range []struct{ v, d *int }{
		{&l.Labels, &DefaultLimits.Labels}, {&l.AcceptanceItems, &DefaultLimits.AcceptanceItems},
		{&l.Deps, &DefaultLimits.Deps}, {&l.Sessions, &DefaultLimits.Sessions},
		{&l.InboxUnread, &DefaultLimits.InboxUnread}, {&l.AcksPerItem, &DefaultLimits.AcksPerItem},
		{&l.Notices, &DefaultLimits.Notices},
		{&l.UsageRecords, &DefaultLimits.UsageRecords}, {&l.UsagePerDay, &DefaultLimits.UsagePerDay},
		{&l.Paths, &DefaultLimits.Paths}, {&l.MemoryBody, &DefaultLimits.MemoryBody},
		{&l.MemoryTags, &DefaultLimits.MemoryTags}, {&l.MemoryTagLength, &DefaultLimits.MemoryTagLength},
		{&l.Memories, &DefaultLimits.Memories}, {&l.MemoryKeyLength, &DefaultLimits.MemoryKeyLength},
		{&l.Prices, &DefaultLimits.Prices}, {&l.HoursPerDay, &DefaultLimits.HoursPerDay},
		{&l.HoursNote, &DefaultLimits.HoursNote}, {&l.Plans, &DefaultLimits.Plans},
		{&l.PlanPrincipals, &DefaultLimits.PlanPrincipals},
		{&l.ConflictsPerIssue, &DefaultLimits.ConflictsPerIssue}, {&l.ConflictsPerPrincipal, &DefaultLimits.ConflictsPerPrincipal},
		{&l.GateApprovers, &DefaultLimits.GateApprovers}, {&l.OpenGates, &DefaultLimits.OpenGates},
		{&l.GateChecks, &DefaultLimits.GateChecks}, {&l.GateEvidence, &DefaultLimits.GateEvidence},
		{&l.Locks, &DefaultLimits.Locks}, {&l.LockCapacity, &DefaultLimits.LockCapacity},
		{&l.LockWaiters, &DefaultLimits.LockWaiters}, {&l.LockWaits, &DefaultLimits.LockWaits},
		{&l.WorkflowBytes, &DefaultLimits.WorkflowBytes}, {&l.WorkflowItems, &DefaultLimits.WorkflowItems},
		{&l.WorkflowChecks, &DefaultLimits.WorkflowChecks}, {&l.WorkflowCloseout, &DefaultLimits.WorkflowCloseout},
		{&l.BriefBytes, &DefaultLimits.BriefBytes},
		{&l.MessageBytes, &DefaultLimits.MessageBytes}, {&l.MessagesPerHour, &DefaultLimits.MessagesPerHour},
		{&l.MessageRecipients, &DefaultLimits.MessageRecipients}, {&l.Subscriptions, &DefaultLimits.Subscriptions},
		{&l.ForcedStartLevels, &DefaultLimits.ForcedStartLevels},
	} {
		if *f.v == 0 {
			*f.v = *f.d
		}
	}
	return l
}

// Validate refuses, with ErrInvalid, a negative limit, and a memory limit
// larger than its column holds. Zero is valid: it means the default.
func (l Limits) Validate() error {
	for _, f := range []struct {
		name string
		v    int
	}{
		{"labels_per_issue", l.Labels}, {"acceptance_items_per_issue", l.AcceptanceItems}, {"deps_per_issue", l.Deps},
		{"sessions_per_principal", l.Sessions}, {"unread_per_principal", l.InboxUnread}, {"acks_per_item", l.AcksPerItem}, {"notices_per_minute", l.Notices},
		{"records_per_usage_call", l.UsageRecords}, {"usage_per_day", l.UsagePerDay}, {"paths_per_issue", l.Paths},
		{"memory_body_bytes", l.MemoryBody}, {"tags_per_memory", l.MemoryTags}, {"memory_tag_bytes", l.MemoryTagLength},
		{"memories_per_scope", l.Memories}, {"memory_key_bytes", l.MemoryKeyLength}, {"prices_per_project", l.Prices},
		{"hours_per_day", l.HoursPerDay}, {"hours_note_bytes", l.HoursNote}, {"plans_per_project", l.Plans},
		{"principals_per_plan", l.PlanPrincipals}, {"conflicts_per_issue", l.ConflictsPerIssue},
		{"conflicts_per_principal", l.ConflictsPerPrincipal}, {"approvers_per_gate", l.GateApprovers}, {"open_gates_per_project", l.OpenGates},
		{"checks_per_issue", l.GateChecks}, {"gate_evidence_bytes", l.GateEvidence}, {"locks_per_project", l.Locks}, {"holders_per_lock", l.LockCapacity},
		{"waiters_per_lock", l.LockWaiters}, {"lock_waits_per_principal", l.LockWaits},
		{"workflow_bytes", l.WorkflowBytes}, {"workflow_items_per_type", l.WorkflowItems},
		{"workflow_checks_per_type", l.WorkflowChecks}, {"workflow_closeout_per_type", l.WorkflowCloseout},
		{"brief_bytes", l.BriefBytes},
		{"message_bytes", l.MessageBytes}, {"messages_per_hour", l.MessagesPerHour}, {"recipients_per_message", l.MessageRecipients},
		{"subscriptions_per_session", l.Subscriptions}, {"levels_per_forced_start", l.ForcedStartLevels},
	} {
		if f.v < 0 {
			return fmt.Errorf("%w: limit %s is %d; give a positive number, or leave it out for the default", ErrInvalid, f.name, f.v)
		}
	}
	for _, f := range []struct {
		name    string
		v, most int
	}{
		{"memory_body_bytes", l.MemoryBody, maxMemoryBody}, {"memory_tag_bytes", l.MemoryTagLength, maxMemoryName},
		{"memory_key_bytes", l.MemoryKeyLength, maxMemoryName}, {"prices_per_project", l.Prices, maxPrices},
		{"hours_note_bytes", l.HoursNote, maxText}, {"plans_per_project", l.Plans, maxPlans},
		{"principals_per_plan", l.PlanPrincipals, maxPlanPrincipals}, {"approvers_per_gate", l.GateApprovers, maxGateApprovers},
		{"checks_per_issue", l.GateChecks, maxGateChecks}, {"gate_evidence_bytes", l.GateEvidence, maxGateEvidence},
		{"locks_per_project", l.Locks, maxLocks}, {"holders_per_lock", l.LockCapacity, maxLockCapacity},
		{"waiters_per_lock", l.LockWaiters, maxLockQueue}, {"lock_waits_per_principal", l.LockWaits, maxLockQueue},
		{"workflow_bytes", l.WorkflowBytes, maxWorkflowBytes}, {"workflow_items_per_type", l.WorkflowItems, maxWorkflowItems},
		{"workflow_checks_per_type", l.WorkflowChecks, cmp.Or(l.GateChecks, DefaultLimits.GateChecks)},
		{"workflow_closeout_per_type", l.WorkflowCloseout, maxWorkflowCloseout},
		{"brief_bytes", l.BriefBytes, maxBrief},
		{"message_bytes", l.MessageBytes, maxMessage}, {"recipients_per_message", l.MessageRecipients, maxMessageRecipients},
		{"subscriptions_per_session", l.Subscriptions, maxSubscriptions},
	} {
		if f.v > f.most {
			return fmt.Errorf("%w: limit %s is %d; it can be at most %d", ErrInvalid, f.name, f.v, f.most)
		}
	}
	plans, per := cmp.Or(l.Plans, DefaultLimits.Plans), cmp.Or(l.PlanPrincipals, DefaultLimits.PlanPrincipals)
	if plans*per > maxPlanRows {
		return fmt.Errorf("%w: limits plans_per_project times principals_per_plan is %d × %d; it can be at most %d, so lower one to raise the other",
			ErrInvalid, plans, per, maxPlanRows)
	}
	return nil
}

// Limits returns the limits in force.
func (s *Store) Limits() Limits { return s.opts.Limits }

// Pruned counts what one Prune removed.
type Pruned struct {
	Agents int64
	Inbox  int64
	// Results counts the idempotency keys past their window whose
	// stored request and result were cleared (pruneResults).
	Results int64
}

// pruneBatch bounds the rows one Prune deletes from each table, so it
// never holds the writer long; the next run takes the rest.
const pruneBatch = 1000

// Prune deletes registry rows not seen within agentKeep, except each
// principal's most recent row (which keeps the principal known to
// mentions), and inbox items read more than inboxKeep ago, at most 1,000
// of each per call. Read is the earlier of the principal-wide read_at and
// the oldest session ack: the first read starts the window, and a later
// ack does not extend it. Ack rows are deleted with the item. It also
// clears the stored request and result of at most 1,000 idempotency keys
// past the store's window (pruneResults). None of it is history, so it
// records no event. A window that is not positive is
// refused with ErrInvalid. The server's reaper runs it.
func (s *Store) Prune(ctx context.Context, agentKeep, inboxKeep time.Duration) (Pruned, error) {
	if agentKeep <= 0 || inboxKeep <= 0 {
		return Pruned{}, fmt.Errorf("%w: prune windows must be positive", ErrInvalid)
	}
	var out Pruned
	err := s.write(ctx, ReaperActor, func(w *wtx) error {
		out = Pruned{}
		w.quiet = true
		rows, err := w.tx.QueryContext(ctx, `SELECT a.principal, a.session FROM agents a
  JOIN (SELECT principal, MAX(last_seen) AS latest FROM agents GROUP BY principal) m ON m.principal = a.principal
  WHERE a.last_seen < $1 AND a.last_seen < m.latest
  ORDER BY a.last_seen LIMIT $2`, w.now.Add(-agentKeep), pruneBatch)
		if err != nil {
			return fmt.Errorf("prune agents: %w", err)
		}
		var stale [][2]string
		for rows.Next() {
			var p, sess string
			if err := rows.Scan(&p, &sess); err != nil {
				_ = rows.Close()
				return fmt.Errorf("prune agents: %w", err)
			}
			stale = append(stale, [2]string{p, sess})
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return fmt.Errorf("prune agents: %w", err)
		}
		for _, k := range stale {
			n, err := w.exec(ctx, `DELETE FROM agents WHERE principal = $1 AND session = $2`, k[0], k[1])
			if err != nil {
				return fmt.Errorf("prune agents: %w", err)
			}
			out.Agents += n
		}
		// A principal-wide read, or any session's ack, before the
		// cutoff: the oldest ack is the start of the window, so a later
		// session's ack does not keep the item. An item nobody has read
		// has no time and is kept. The ack test looks up the item's rows
		// by the key rather than grouping the whole table. Deleting the
		// item cascades to inbox_acks.
		n, err := w.exec(ctx, `DELETE FROM inbox WHERE id IN (SELECT i.id FROM inbox i
  WHERE i.read_at < $1 OR EXISTS (SELECT 1 FROM inbox_acks a WHERE a.inbox_id = i.id AND a.read_at < $1)
  ORDER BY i.id LIMIT $2)`,
			w.now.Add(-inboxKeep), pruneBatch)
		if err != nil {
			return fmt.Errorf("prune inbox: %w", err)
		}
		out.Inbox = n
		out.Results, err = pruneResults(ctx, w)
		return err
	})
	return out, err
}
