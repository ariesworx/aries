package server

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
)

// eventView says who may see an event of a project's log whole through
// the op events (docs/design/event-export.md §4.1); everyone else sees
// it as a stub, its seq and op alone, so that seq stays gapless for a
// reader without saying what was there.
type eventView int

const (
	// viewStub: a stub for everyone. The zero value, so that an op
	// eventViews does not list fails closed.
	viewStub eventView = iota
	// viewMembers: whole for every member.
	viewMembers
	// viewMemory: by the memory's scope in the event's state: whole for
	// every member for a project memory's, for the event's own
	// principal alone for a user memory's, and a stub for any other.
	viewMemory
	// viewSender: whole for the event's own principal alone. A
	// message's after state holds its address and a count, not who
	// received it, and inbox items are pruned, so who did cannot be
	// decided later.
	viewSender
)

// eventViews lists every store.Op with its view; TestEveryStoreOpHasAView
// holds it to the store's ops. An op added to the store is a stub until
// it is listed here. It is made at its first use, not as ariesd starts:
// sshd starts an `ariesd stdio` for every connection, which never reads
// it (TestInitAllocations).
var eventViews = sync.OnceValue(func() map[store.Op]eventView {
	return map[store.Op]eventView{
		// An issue's and what hangs on it.
		store.OpIssueCreate: viewMembers, store.OpIssueUpdate: viewMembers, store.OpIssueClose: viewMembers,
		store.OpIssueReopen: viewMembers, store.OpIssueImport: viewMembers, store.OpIssuePaths: viewMembers,
		store.OpDepAdd: viewMembers, store.OpDepRemove: viewMembers,
		store.OpLabelAdd: viewMembers, store.OpLabelRemove: viewMembers,
		store.OpCommentAdd: viewMembers,
		store.OpClaimTake:  viewMembers, store.OpClaimExpire: viewMembers, store.OpClaimRelease: viewMembers,
		store.OpClaimAway: viewMembers, store.OpClaimLapsed: viewMembers, store.OpIssueKept: viewMembers,
		store.OpBriefBind:  viewMembers,
		store.OpAcceptTick: viewMembers, store.OpAcceptUntick: viewMembers, store.OpAcceptWaive: viewMembers,
		// Gates and the workflow.
		store.OpGateAdd: viewMembers, store.OpGatePass: viewMembers, store.OpGateWaive: viewMembers,
		store.OpGateRearm: viewMembers, store.OpGateFail: viewMembers,
		store.OpWorkflowSet: viewMembers,
		// The log's own epoch.
		store.OpLogEpoch: viewMembers,
		// Locks.
		store.OpLockAcquire: viewMembers, store.OpLockWait: viewMembers, store.OpLockGrant: viewMembers,
		store.OpLockRelease: viewMembers, store.OpLockExpire: viewMembers, store.OpLockLeave: viewMembers,
		// A project's memories, by scope.
		store.OpMemoryCreate: viewMemory, store.OpMemoryUpdate: viewMemory, store.OpMemoryForget: viewMemory,
		store.OpMemoryPin: viewMemory, store.OpMemoryUnpin: viewMemory, store.OpMemoryImport: viewMemory,
		// Messages.
		store.OpMessageSend: viewSender,
		// Stubs for everyone: organization memory's roles and audiences,
		// the role @coordinators, conflicts, an admin's override, the clock,
		// and cost.
		store.OpOrgAdminGrant: viewStub, store.OpOrgAdminRevoke: viewStub,
		store.OpMemoryGrant: viewStub, store.OpMemoryRevoke: viewStub,
		store.OpCoordinatorGrant: viewStub, store.OpCoordinatorRevoke: viewStub,
		store.OpConflictPark: viewStub, store.OpConflictPropose: viewStub, store.OpConflictResolve: viewStub,
		store.OpAdminOverride: viewStub, store.OpClockStep: viewStub,
		store.OpUsageAdd: viewStub, store.OpPriceSet: viewStub, store.OpPlanSet: viewStub,
		store.OpHoursLog: viewStub, store.OpHoursDelete: viewStub,
		// The control store's, which no project's log holds; listed so that
		// the list names every op.
		store.OpProjectAdd: viewStub, store.OpProjectActivate: viewStub, store.OpProjectArchive: viewStub,
		store.OpPrincipalAdd: viewStub, store.OpPrincipalDisable: viewStub, store.OpPrincipalEnable: viewStub,
		store.OpPrincipalSet: viewStub,
		store.OpKeyAdd:       viewStub, store.OpKeyRemove: viewStub,
		store.OpMemberSet: viewStub, store.OpMemberRemove: viewStub,
		store.OpIdentityInvite: viewStub, store.OpIdentityRemove: viewStub, store.OpIdentityBind: viewStub,
		store.OpSignInGrant: viewStub, store.OpSignInEnd: viewStub,
		store.OpTrustAdd: viewStub, store.OpTrustSet: viewStub, store.OpTrustRemove: viewStub,
	}
})

// eventsOp serves the op events: a page of the project's log after a seq,
// with its epoch and head, each event as an export carries it, or a stub
// where a.Principal may not see it whole.
func eventsOp(ctx context.Context, pr *served, a store.Actor, in proto.EventsArgs) (any, *proto.Error) {
	page, err := pr.store.LogPage(ctx, in.After, in.Limit)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpEvents, "", 0, err)
	}
	out := proto.EventsResult{Events: make([]proto.LogEvent, 0, len(page.Events)), Epoch: page.Epoch, Head: page.Head}
	for _, e := range page.Events {
		out.Events = append(out.Events, logEvent(e, page.Epoch, a.Principal, pr.tel))
	}
	return out, nil
}

// logEvent is e as the op events gives it to caller: the sink's log.event
// payload and the event's time, its people as tel says them; or a stub,
// its seq and op alone. Its states are never read but for a memory's
// scope: they hold text.
func logEvent(e store.Event, epoch, caller string, tel *telemetry.Telemetry) proto.LogEvent {
	if !eventVisible(e, caller) {
		return proto.LogEvent{Seq: e.Seq, Op: string(e.Op)}
	}
	at := e.At.UTC()
	out := proto.LogEvent{Seq: e.Seq, Epoch: epoch, At: &at, Op: string(e.Op), TargetKind: targetKind(e.Op, e.Target)}
	if out.TargetKind == targetIssue {
		out.Issue = e.Target
	}
	out.Principal, out.Session = tel.Who(e.Actor.Principal, e.Actor.Session)
	return out
}

// eventVisible reports whether caller, a member of the project, may see
// e whole. The names compared are as the log shows them.
func eventVisible(e store.Event, caller string) bool {
	switch eventViews()[e.Op] {
	case viewMembers:
		return true
	case viewSender:
		return caller != "" && e.Actor.Principal == caller
	case viewMemory:
		switch memoryScope(e) {
		case store.ScopeProject:
			return true
		case store.ScopeUser:
			return caller != "" && e.Actor.Principal == caller
		}
	}
	return false
}

// memoryScope is the scope a memory event's state gives, its after state
// first, or "" when neither names one (an organization memory's names
// scope_kind instead).
func memoryScope(e store.Event) store.Scope {
	for _, st := range []json.RawMessage{e.After, e.Before} {
		if len(st) == 0 {
			continue
		}
		var v struct {
			Scope store.Scope `json:"scope"`
		}
		if json.Unmarshal(st, &v) == nil && v.Scope != "" {
			return v.Scope
		}
	}
	return ""
}
