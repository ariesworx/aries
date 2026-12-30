package server

import (
	"cmp"
	"context"
	"iter"
	"slices"
	"sync"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/ariesworx/aries/internal/eventbus/cesink"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
)

// What the daemon exports to its event sink (docs/design/event-export.md
// §3.4): request.completed where each request is answered, whether or
// not telemetry is on; usage.recorded and log.event once a write has
// committed, from its store's observer, never from inside the write,
// which may run again (rule 8).
//
// An event carries what a span may carry (rule 2): ids, codes, fixed
// values and small numbers. An op, a harness and a target's kind are
// each held to a fixed list, else other; a person is as telemetry:
// principals: sets it, and absent rather than a name when no stand-in
// can be made. Publishing never waits: the sink drops and counts what it
// cannot take (eventbus.Publisher).

// Exporter publishes the daemon's activity to its event sink. A nil
// *Exporter publishes nothing, and is what a daemon without events.url
// has: none of its methods then does any work.
type Exporter struct {
	pub eventbus.Publisher
	tel *telemetry.Telemetry
	// takeRequests, takeUsage and takeLog say whether the sink takes
	// each kind (events.kinds): an event of a kind it does not take is
	// not built.
	takeRequests, takeUsage, takeLog bool
}

// NewExporter returns the exporter that publishes to pub, saying who as
// tel's telemetry: principals: does, or nil when pub is unset or
// eventbus.NopPublisher, so that a daemon without a sink builds no
// event. tel may be nil: events then say nothing about who. A sink that
// says which kinds it takes (cesink's events.kinds) is given only those.
func NewExporter(pub eventbus.Publisher, tel *telemetry.Telemetry) *Exporter {
	pub = eventbus.Of(pub)
	if _, ok := pub.(eventbus.NopPublisher); ok {
		return nil
	}
	takes := func(string) bool { return true }
	if t, ok := pub.(interface{ Takes(kind string) bool }); ok {
		takes = t.Takes
	}
	x := &Exporter{pub: pub, tel: tel, takeRequests: takes(eventbus.KindRequestCompleted),
		takeUsage: takes(eventbus.KindUsageRecorded), takeLog: takes(eventbus.KindLogEvent)}
	return x
}

// wantsRequests, wantsUsage and wantsLog say whether x publishes each
// kind; a nil x publishes none.
func (x *Exporter) wantsRequests() bool { return x != nil && x.takeRequests }
func (x *Exporter) wantsUsage() bool    { return x != nil && x.takeUsage }
func (x *Exporter) wantsLog() bool      { return x != nil && x.takeLog }

// StoreHooks are what a project store's observer reports to
// ([StoreObserver], [ProjectOpener]): the daemon's telemetry, and its
// event sink. Either may be nil.
type StoreHooks struct {
	Telemetry *telemetry.Telemetry
	Events    *Exporter
}

// status is the sink for the status report, or nil when the server has
// none or its sink reports nothing of itself.
func (x *Exporter) status() *proto.EventsStatus {
	if x == nil {
		return nil
	}
	sink, ok := x.pub.(interface{ Status() cesink.Status })
	if !ok {
		return nil
	}
	st := sink.Status()
	return &proto.EventsStatus{Host: st.Host, Queued: st.Queued, Sent: st.Sent, Dropped: st.Dropped}
}

// Harnesses are the values the harness of an event may take: the agents
// of `aries setup` (internal/agentsetup), whose names a client's hello
// and its usage records carry. Any other is telemetry.Other. A test
// holds the list to agentsetup's.
var Harnesses = []string{"claude-code", "claude-desktop", "codex", "cursor", "gemini", "jetbrains", "junie", "vscode"}

// harnessOf is the harness an event says for h: one of Harnesses,
// telemetry.Other for any other word, and empty for none.
func harnessOf(h string) string {
	switch {
	case h == "":
		return ""
	case slices.Contains(Harnesses, h):
		return h
	}
	return telemetry.Other
}

// knownOps is every op the server answers, the values an event's op may
// take.
var knownOps = sync.OnceValue(func() map[string]bool {
	m := map[string]bool{}
	for _, op := range Ops() {
		m[op] = true
	}
	return m
})

// opOf is the op a request event says for op: op itself when the server
// answers it, else telemetry.Other.
func opOf(op string) string {
	if knownOps()[op] {
		return op
	}
	return telemetry.Other
}

// who is what an event says of a principal and a session.
func (x *Exporter) who(principal, session string) (string, string) {
	return x.tel.Who(principal, session)
}

// envelope is an event's envelope: its subject, its time, and the trace
// and span ids ctx carries (LogIDs), when it carries any.
func envelope(ctx context.Context, subject string, at time.Time) eventbus.Envelope {
	env := eventbus.Envelope{Subject: subject, OccurredAt: at}
	if tr, sp, ok := LogIDs(ctx); ok {
		env.TraceID, env.SpanID = tr, sp
	}
	return env
}

// request publishes request.completed for one request for op on sess,
// answered with perr at end, begun at start; ctx is the request's, for
// its trace. An admin op's subject is control; any other's is the
// connection's project.
func (x *Exporter) request(ctx context.Context, sess *session, op string, perr *proto.Error, start, end time.Time) {
	if !x.wantsRequests() {
		return
	}
	subject := sess.proj.id
	if adminOp(op) {
		subject = eventbus.SubjectControl
	}
	principal, session := x.who(sess.actor.Principal, sess.actor.Session)
	x.pub.Publish(ctx, eventbus.NewRequestCompleted(envelope(ctx, subject, end), eventbus.RequestCompleted{
		Op: opOf(op), Result: resultOf(perr), DurationMS: end.Sub(start).Milliseconds(), Project: sess.proj.id,
		Principal: principal, Session: session, Harness: harnessOf(sess.harness),
	}))
}

// usage publishes usage.recorded for each harness and model of a usage
// write to project that committed, by actor; the sink dates it. The
// store names a model only when it has a price for it, and
// store.UsageOther, which is "(other)", for any other. The store groups
// by the harness the records gave; harnesses an event says alike, such
// as two that are not listed and are both other, are one event, their
// counts summed, in the order the store gave.
func (x *Exporter) usage(ctx context.Context, project string, actor store.Actor, u []store.UsageTokens) {
	if !x.wantsUsage() {
		return
	}
	type group struct{ harness, model string }
	var order []group
	sums := map[group]*eventbus.UsageRecorded{}
	for _, t := range u {
		g := group{cmp.Or(harnessOf(t.Harness), telemetry.Other), t.Model}
		s := sums[g]
		if s == nil {
			s = &eventbus.UsageRecorded{Harness: g.harness, Model: g.model}
			sums[g] = s
			order = append(order, g)
		}
		s.InputTokens += t.Input
		s.OutputTokens += t.Output
		s.CacheReadTokens += t.CacheRead
		s.CacheWriteTokens += t.CacheWrite - t.CacheWrite1h
		s.CacheWrite1hTokens += t.CacheWrite1h
		s.Records += t.Records
	}
	principal, session := x.who(actor.Principal, actor.Session)
	env := envelope(ctx, project, time.Time{})
	for _, g := range order {
		s := sums[g]
		s.Principal, s.Session = principal, session
		x.pub.Publish(ctx, eventbus.NewUsageRecorded(env, *s))
	}
}

// logged publishes log.event for each event of a write to project that
// committed, in the log's epoch. The event's states are never read: they
// hold text. Its id is PROJECT:EPOCH:SEQ, which names it for good, as
// the op events does (event-export.md §4.1); a schema with no epoch, an
// old one, gives none, and the sink makes a random id. evs is read only
// when the sink takes log events. A write's events share its actor, so
// who is worked out once for each actor in a row.
func (x *Exporter) logged(ctx context.Context, project, epoch string, evs iter.Seq[store.Event]) {
	if !x.wantsLog() {
		return
	}
	var last store.Actor
	var principal, session string
	first := true
	for e := range evs {
		if first || e.Actor.Principal != last.Principal || e.Actor.Session != last.Session {
			principal, session = x.who(e.Actor.Principal, e.Actor.Session)
			last, first = e.Actor, false
		}
		kind := targetKind(e.Op, e.Target)
		p := eventbus.LogEvent{Seq: e.Seq, Epoch: epoch, Op: string(e.Op), TargetKind: kind, Principal: principal, Session: session}
		if kind == targetIssue {
			p.Issue = e.Target
		}
		env := envelope(ctx, project, e.At)
		if epoch != "" {
			env.EventID = eventbus.LogEventID(project, epoch, e.Seq)
		}
		x.pub.Publish(ctx, eventbus.NewLogEvent(env, p))
	}
}

// The kinds of an event's target (event-export.md §3.4).
const (
	targetIssue       = "issue"
	targetMemory      = "memory"
	targetLock        = "lock"
	targetInbox       = "inbox"
	targetUsage       = "usage"
	targetGate        = "gate"
	targetBrief       = "brief"
	targetConflict    = "conflict"
	targetHours       = "hours"
	targetPrice       = "price"
	targetPlan        = "plan"
	targetWorkflow    = "workflow"
	targetCoordinator = "coordinator"
	targetAudience    = "audience"
	targetClock       = "clock"
)

// opTargets is the kind of target of each op of a project's log. An op
// not listed, as one added later is until it is, is telemetry.Other, and
// so is an issue's op whose target is not an issue's id: the list fails
// closed. TestTargetKindsCoverEveryOp holds every store.Op to opTargets
// or otherOps.
var opTargets = map[store.Op]string{
	store.OpIssueCreate: targetIssue, store.OpIssueUpdate: targetIssue, store.OpIssueClose: targetIssue,
	store.OpIssueReopen: targetIssue, store.OpIssueImport: targetIssue, store.OpIssuePaths: targetIssue,
	store.OpIssueKept: targetIssue, store.OpAdminOverride: targetIssue,
	store.OpDepAdd: targetIssue, store.OpDepRemove: targetIssue, store.OpLabelAdd: targetIssue,
	store.OpLabelRemove: targetIssue, store.OpCommentAdd: targetIssue,
	store.OpClaimTake: targetIssue, store.OpClaimExpire: targetIssue, store.OpClaimRelease: targetIssue,
	store.OpClaimAway: targetIssue, store.OpClaimLapsed: targetIssue,
	store.OpAcceptTick: targetIssue, store.OpAcceptUntick: targetIssue, store.OpAcceptWaive: targetIssue,
	store.OpGateAdd: targetGate, store.OpGatePass: targetGate, store.OpGateWaive: targetGate,
	store.OpGateRearm: targetGate, store.OpGateFail: targetGate,
	store.OpLockAcquire: targetLock, store.OpLockWait: targetLock, store.OpLockGrant: targetLock,
	store.OpLockRelease: targetLock, store.OpLockExpire: targetLock, store.OpLockLeave: targetLock,
	store.OpMemoryCreate: targetMemory, store.OpMemoryUpdate: targetMemory, store.OpMemoryForget: targetMemory,
	store.OpMemoryPin: targetMemory, store.OpMemoryUnpin: targetMemory, store.OpMemoryImport: targetMemory,
	store.OpMemoryGrant: targetAudience, store.OpMemoryRevoke: targetAudience,
	store.OpMessageSend:  targetInbox,
	store.OpUsageAdd:     targetUsage,
	store.OpBriefBind:    targetBrief,
	store.OpConflictPark: targetConflict, store.OpConflictPropose: targetConflict, store.OpConflictResolve: targetConflict,
	store.OpHoursLog: targetHours, store.OpHoursDelete: targetHours,
	store.OpPriceSet:         targetPrice,
	store.OpPlanSet:          targetPlan,
	store.OpWorkflowSet:      targetWorkflow,
	store.OpCoordinatorGrant: targetCoordinator, store.OpCoordinatorRevoke: targetCoordinator,
	store.OpClockStep: targetClock,
}

// otherOps are the ops whose target is of no kind an event names, and so
// telemetry.Other: organization admins', whose target names a principal,
// the log's own epoch (log.epoch, whose target is the log), and the
// control store's own, which no project's log holds.
var otherOps = []store.Op{
	store.OpOrgAdminGrant, store.OpOrgAdminRevoke,
	store.OpLogEpoch,
	store.OpProjectAdd, store.OpProjectActivate, store.OpProjectArchive,
	store.OpPrincipalAdd, store.OpPrincipalDisable, store.OpPrincipalEnable, store.OpPrincipalSet,
	store.OpKeyAdd, store.OpKeyRemove, store.OpMemberSet, store.OpMemberRemove,
	store.OpIdentityInvite, store.OpIdentityRemove, store.OpIdentityBind, store.OpSignInGrant, store.OpSignInEnd,
	store.OpTrustAdd, store.OpTrustSet, store.OpTrustRemove,
}

// targetKind is the kind of an event's target, by its op (opTargets);
// an issue's op is an issue only when its target is an issue's id, and
// anything else is telemetry.Other. Nothing of a target but an issue's
// id is exported: a lock's name or a memory's key is chosen by people.
func targetKind(op store.Op, target string) string {
	k, ok := opTargets[op]
	switch {
	case !ok:
		return telemetry.Other
	case k == targetIssue && store.IssueID(target).Validate() != nil:
		return telemetry.Other
	}
	return k
}
