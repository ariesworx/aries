package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Event kinds: every [Op] the store records, grouped by the context that
// writes it (docs/design/domain-review.md §2), with what each says of its
// target and states. The inbox kinds are in inbox.go. A kind is added
// here and nowhere else (TestKindsAreCollected), and a recorded kind's
// value is never changed or removed: the log is kept for good, and cost,
// digest, conflicts, landing and the outcome record read it by name.

// Work tracking: issues and what hangs on them.
const (
	OpIssueCreate Op = "issue.create"
	OpIssueUpdate Op = "issue.update"
	OpIssueClose  Op = "issue.close"
	OpIssueReopen Op = "issue.reopen"
	OpDepAdd      Op = "dep.add"
	OpDepRemove   Op = "dep.remove"
	OpLabelAdd    Op = "label.add"
	OpLabelRemove Op = "label.remove"
	OpCommentAdd  Op = "comment.add"
	// OpIssueImport records an issue written by an importer, created or
	// overwritten with the source's own timestamps and author.
	OpIssueImport Op = "issue.import"
)

// OpIssuePaths records paths added to an issue, or its declared paths
// changed. The after state names the source, up to maxEventPaths of the
// paths added and removed, their counts when there were more, and how
// many old commit paths the cap dropped.
const OpIssuePaths Op = "issue.paths"

// OpAdminOverride records an admin changing an issue another principal
// holds. Its after state names the holder, the claim's epoch and the
// operation.
const OpAdminOverride Op = "admin.override"

// Event operations for claims. Renewals are not recorded: an agent renews
// every minute, and the log would be mostly renewals. Every other change
// of holder is: claim.take names the claim it replaced, if any;
// claim.expire is the reaper ending a lapsed claim; claim.release is any
// other end, by a releasing handoff, a close or finish, or an import, and
// precedes the change that caused it; or by the holder losing access to
// the project (EndClaims), when its after state gives the reason.
// claim.expire and claim.release name the claim they end in their before
// state.
const (
	OpClaimTake    Op = "claim.take"
	OpClaimExpire  Op = "claim.expire"
	OpClaimRelease Op = "claim.release"
	OpClaimAway    Op = "claim.away"
)

// OpMessageSend records a message sent (Send). Its target is the id of
// the first inbox item it made, and its after state names the target as
// the sender wrote it (to), how many sessions it reached (recipients),
// its length in bytes (bytes) and, only when some were, how many of a
// topic's subscribed sessions it skipped past recipients_per_message
// (skipped); never its text: the items hold that, and are pruned as
// items are.
const OpMessageSend Op = "message.send"

// OpBriefBind records a brief joined to the claim a start took. Its
// after state names the comment, the claim's principal, session and
// epoch.
const OpBriefBind Op = "brief.bind"

// Acceptance event operations.
const (
	OpAcceptTick   Op = "acceptance.tick"
	OpAcceptUntick Op = "acceptance.untick"
	OpAcceptWaive  Op = "acceptance.waive"
)

// The gate events.
const (
	OpGateAdd   Op = "gate.add"
	OpGatePass  Op = "gate.pass"
	OpGateWaive Op = "gate.waive"
	OpGateRearm Op = "gate.rearm"
	OpGateFail  Op = "gate.fail"
)

// OpWorkflowSet records a change of the workflow: its after state is the
// rev and the document, its before state the same before the change, or
// NULL for the first.
const OpWorkflowSet Op = "workflow.set"

// Coordination: locks. lock.acquire is a grant made at once, to the
// acquirer; lock.wait a place in the queue; lock.grant a grant to the
// first waiter, in whoever's write freed the slot; lock.release a hold
// ended by its holder, or with a reason in its after state by lost
// access; lock.expire a hold whose lease ran out; lock.leave a place
// given up, or with a reason in its after state ended by its lease or
// lost access. Renewals are not events.
const (
	OpLockAcquire Op = "lock.acquire"
	OpLockWait    Op = "lock.wait"
	OpLockGrant   Op = "lock.grant"
	OpLockRelease Op = "lock.release"
	OpLockExpire  Op = "lock.expire"
	OpLockLeave   Op = "lock.leave"
)

// Memory event ops. Each targets [MemoryTarget] of the memory's id.
const (
	OpMemoryCreate Op = "memory.create"
	OpMemoryUpdate Op = "memory.update"
	OpMemoryForget Op = "memory.forget"
	OpMemoryPin    Op = "memory.pin"
	OpMemoryUnpin  Op = "memory.unpin"
	// OpMemoryImport records a memory written by an importer.
	OpMemoryImport Op = "memory.import"
)

// Organization memory's event operations. The target of a role event is
// principal:<name>, and of an audience event audience:<project id>, so
// neither parses as an issue id.
const (
	OpOrgAdminGrant  Op = "org_admin.grant"
	OpOrgAdminRevoke Op = "org_admin.revoke"
	OpMemoryGrant    Op = "memory.grant"
	OpMemoryRevoke   Op = "memory.revoke"
)

// The role @coordinators' event operations (docs/design/messages.md
// §3.1). The target is a membership's, project/principal.
const (
	OpCoordinatorGrant  Op = "coordinator.grant"
	OpCoordinatorRevoke Op = "coordinator.revoke"
)

// Offline and conflicts: the events of a replayed update that met another
// change.
const (
	OpConflictPark    Op = "conflict.park"
	OpConflictPropose Op = "conflict.propose"
	OpConflictResolve Op = "conflict.resolve"
)

// Events of late writes. claim.lapsed's before state is the claim the
// write was made under, as it was, and its after state names the op.
// issue.kept's after state names the op, the epoch it carried, why it
// did not apply, the comment it was kept as, and its reason and note.
const (
	OpClaimLapsed Op = "claim.lapsed"
	OpIssueKept   Op = "issue.kept"
)

// Cost: usage, prices, plans and hours.

// OpUsageAdd records one AddUsage call that stored rows. Its after state
// counts what was added and what was already there, and gives the
// earliest and latest record times; the rows themselves are in
// token_usage, so the log does not grow by a row per API request.
const OpUsageAdd Op = "usage.add"

// OpPriceSet records a price added or replaced. Its after state is the
// model, the effective time and the rates; a replace's before state has
// the rates replaced.
const OpPriceSet Op = "price.set"

// OpPlanSet records a plan's terms added or replaced. Its after state is
// the name, the month (2006-01), the fee, the seats and the principals;
// a replace's before state has the terms replaced.
const OpPlanSet Op = "plan.set"

// Hours event ops, each targeting the entry's issue. A log's after state
// and a delete's before state are the entry: its id, day, seconds and
// note, and for a delete whose entry it was.
const (
	OpHoursLog    Op = "hours.log"
	OpHoursDelete Op = "hours.delete"
)

// Identity and access: the control store's events, written to its own
// log (docs/design/identity.md §3).

// Event operations on projects. Each one's target is the project's id
// and its after state the project.
const (
	OpProjectAdd      Op = "project.add"
	OpProjectActivate Op = "project.activate"
	OpProjectArchive  Op = "project.archive"
)

// Event operations on principals. Each one's target is the principal's
// name and its after state the principal. principal.set's after state
// also names the fields it set, in "fields".
const (
	OpPrincipalAdd     Op = "principal.add"
	OpPrincipalDisable Op = "principal.disable"
	OpPrincipalEnable  Op = "principal.enable"
	OpPrincipalSet     Op = "principal.set"
)

// Event operations on keys. Each one's target is the key's fingerprint;
// key.add's after state and key.remove's before state are the key.
const (
	OpKeyAdd    Op = "key.add"
	OpKeyRemove Op = "key.remove"
)

// Event operations on memberships. Each one's target is
// PROJECT/PRINCIPAL. member.set's after state is the membership, with a
// before state when it changed a role; member.remove's before state is
// the membership removed.
const (
	OpMemberSet    Op = "member.set"
	OpMemberRemove Op = "member.remove"
)

// Event operations on identities. Each one's target is the principal's
// name; its state is an identity's id, provider, whether it is bound and
// when an invitation ends, never the address or the subject, which are
// personal and the log is kept for good.
const (
	OpIdentityInvite Op = "identity.invite"
	OpIdentityRemove Op = "identity.remove"
)

// Event operations of sign-ins. identity.bind's target is the
// principal, and its state the identity's, with no address or subject;
// signin.grant's and signin.end's target is the principal, and their
// state the grant's, with no token or key.
const (
	OpIdentityBind Op = "identity.bind"
	OpSignInGrant  Op = "signin.grant"
	OpSignInEnd    Op = "signin.end"
)

// Event operations of trust rules. Their target is the rule's name, and
// their states the rule's, claims and all: the claims are ids and names
// of the company's own repositories and accounts, not personal data
// (identity.md §3.6).
const (
	OpTrustAdd    Op = "trust.add"
	OpTrustSet    Op = "trust.set"
	OpTrustRemove Op = "trust.remove"
)

// Operations: the store's own bookkeeping that is history.

// OpClockStep is the event a store records when it settles a forward
// step of the clock: its before state is the store's time before, its
// after state the time after, how far each live lease was extended and
// how many were. Its target is [ClockTarget].
const OpClockStep Op = "clock.step"

// OpLogEpoch is the event `ariesd control new-epoch` records when it
// gives the log a new epoch after a restore (docs/design/event-export.md
// §4.1): its before state is the epoch replaced, its after state the new
// one. Its target is [LogTarget].
const OpLogEpoch Op = "log.epoch"

// History returns every event recorded against an issue, oldest first,
// however many there are; [Store.HistoryPage] reads them a page at a
// time.
func (s *Store) History(ctx context.Context, id IssueID) ([]Event, error) {
	if err := id.Validate(); err != nil {
		return nil, err
	}
	return s.events(ctx, `WHERE target = $1 ORDER BY seq`, string(id))
}

// Events returns up to limit events with seq greater than after, in order;
// limit 0 means 100, and it is capped at 1,000. Sequence numbers are
// gapless, so a reader can tell it missed nothing.
func (s *Store) Events(ctx context.Context, after int64, limit int) ([]Event, error) {
	return s.events(ctx, eventsAfter, after, clampLimit(limit, 100, 1000))
}

// eventsAfter selects the events after a seq, at most a limit of them.
const eventsAfter = `WHERE seq > $1 ORDER BY seq LIMIT $2`

// eventSelect reads the columns queryEvents scans; a WHERE or ORDER BY
// clause follows it. target is read as text: the control store's column
// is wider than a project's, and one query text sent to both schemas on
// a shared connection must have one result type, or Postgres refuses the
// plan it cached in the other (db.go).
const eventSelect = `SELECT seq, at, principal, session, machine, op, target::text,
  before_state, after_state, idem_key FROM events `

func (s *Store) events(ctx context.Context, where string, args ...any) ([]Event, error) {
	return queryEvents(ctx, s.r, s.names, where, args...)
}

// queryEvents reads the events that where, a constant clause with
// placeholders for args, selects, each principal as the name nm gives
// for what the log keeps.
func queryEvents(ctx context.Context, qr querier, nm nameMap, where string, args ...any) ([]Event, error) {
	q := eventSelect + where //nolint:gosec // where is a constant from the callers
	rows, err := qr.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Event
	for rows.Next() {
		var e Event
		var before, after []byte
		var idem sql.NullString
		if err := rows.Scan(&e.Seq, &e.At, &e.Actor.Principal, &e.Actor.Session, &e.Actor.Machine,
			&e.Op, &e.Target, &before, &after, &idem); err != nil {
			return nil, fmt.Errorf("events: %w", err)
		}
		if len(before) > 0 {
			e.Before = nm.shownState(before)
		}
		if len(after) > 0 {
			e.After = nm.shownState(after)
		}
		e.IdemKey = idem.String
		e.At = e.At.UTC()
		e.Actor.Principal = nm.shown(e.Actor.Principal)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("events: %w", err)
	}
	return out, nil
}
