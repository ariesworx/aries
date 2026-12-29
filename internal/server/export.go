package server

import (
	"cmp"
	"context"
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
}

// NewExporter returns the exporter that publishes to pub, saying who as
// tel's telemetry: principals: does, or nil when pub is unset or
// eventbus.NopPublisher, so that a daemon without a sink builds no
// event. tel may be nil: events then say nothing about who.
func NewExporter(pub eventbus.Publisher, tel *telemetry.Telemetry) *Exporter {
	pub = eventbus.Of(pub)
	if _, ok := pub.(eventbus.NopPublisher); ok {
		return nil
	}
	return &Exporter{pub: pub, tel: tel}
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
	if x == nil {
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
// store.UsageOther, which is "(other)", for any other.
func (x *Exporter) usage(ctx context.Context, project string, actor store.Actor, u []store.UsageTokens) {
	if x == nil {
		return
	}
	principal, session := x.who(actor.Principal, actor.Session)
	env := envelope(ctx, project, time.Time{})
	for _, t := range u {
		x.pub.Publish(ctx, eventbus.NewUsageRecorded(env, eventbus.UsageRecorded{
			Harness: cmp.Or(harnessOf(t.Harness), telemetry.Other), Model: t.Model,
			InputTokens: t.Input, OutputTokens: t.Output, CacheReadTokens: t.CacheRead,
			CacheWriteTokens: t.CacheWrite - t.CacheWrite1h, CacheWrite1hTokens: t.CacheWrite1h,
			Records: t.Records, Principal: principal, Session: session,
		}))
	}
}

// logged publishes log.event for each event of a write to project that
// committed. The event's states are never read: they hold text. Its
// epoch, and with it the event's id PROJECT:EPOCH:SEQ, come with the
// log's epoch (event-export.md §4.1, slice E3); until then both are
// empty, and the sink makes a random id.
func (x *Exporter) logged(ctx context.Context, project string, evs []store.Event) {
	if x == nil {
		return
	}
	for _, e := range evs {
		principal, session := x.who(e.Actor.Principal, e.Actor.Session)
		kind := targetKind(e.Op, e.Target)
		p := eventbus.LogEvent{Seq: e.Seq, Op: string(e.Op), TargetKind: kind, Principal: principal, Session: session}
		if kind == targetIssue {
			p.Issue = e.Target
		}
		x.pub.Publish(ctx, eventbus.NewLogEvent(envelope(ctx, project, e.At), p))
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

// opTargets is the kind of target of each op whose kind the op settles.
// An op not listed has an issue's target when its target is an issue's
// id, and any other is telemetry.Other.
var opTargets = map[store.Op]string{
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

// targetKind is the kind of an event's target: the op's, when the op
// settles it; else an issue, when the target is an issue's id; else
// telemetry.Other. Nothing of a target but an issue's id is exported: a
// lock's name or a memory's key is chosen by people.
func targetKind(op store.Op, target string) string {
	if k, ok := opTargets[op]; ok {
		return k
	}
	if store.IssueID(target).Validate() == nil {
		return targetIssue
	}
	return telemetry.Other
}
