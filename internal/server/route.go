package server

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// Route runs one operation for actor. args is the raw JSON of the op's
// *Args type; unknown fields are refused, since every field of every
// protocol version in range is known here. It returns the op's *Result,
// or a refusal: invalid for an unknown op or bad arguments, else the
// store's error as mapErr words it. Route is safe for concurrent use.
// It applies no write rate limit, and refuses watch, which needs a
// connection to push to, and the ops that manage access (proto's
// admin.go), which need a server of many projects.
//
// Route is for a server of one project (Config.Store). A server of
// many (Config.Control) knows a request's project only from its
// connection, and refuses here with unavailable.
func (s *Server) Route(ctx context.Context, actor store.Actor, op string, args json.RawMessage) (any, *proto.Error) {
	if s.single == nil {
		return nil, proto.Errf(proto.CodeUnavailable, "send the request on a connection, which names its project",
			"this server holds many projects, and the request names none")
	}
	if adminOp(op) {
		return nil, oneProject(op)
	}
	return s.single.route(ctx, actor, op, args)
}

// route runs one operation for actor in pr, as Route describes.
func (pr *served) route(ctx context.Context, actor store.Actor, op string, args json.RawMessage) (any, *proto.Error) {
	h, ok := handlers[op]
	if !ok {
		return nil, proto.Errf(proto.CodeInvalid, proto.FixUpgrade+" aries to match the server, or check the operation name",
			fmt.Sprintf("unknown operation %q", op))
	}
	return h(ctx, pr, actor, args)
}

// handler runs one op, as Route does, for actor a in project pr.
type handler func(ctx context.Context, pr *served, a store.Actor, args json.RawMessage) (any, *proto.Error)

// handlers maps each op to its handler.
var handlers = map[string]handler{
	proto.OpCreate:      typed(create),
	proto.OpShow:        typed(show),
	proto.OpList:        typed(list),
	proto.OpReady:       typed(ready),
	proto.OpBlocked:     typed(blocked),
	proto.OpUpdate:      typed(update),
	proto.OpClose:       typed(closeIssue),
	proto.OpReopen:      typed(reopen),
	proto.OpDepAdd:      typed(depAdd),
	proto.OpDepRm:       typed(depRm),
	proto.OpLabelAdd:    typed(labelAdd),
	proto.OpLabelRm:     typed(labelRm),
	proto.OpComment:     typed(comment),
	proto.OpComments:    typed(comments),
	proto.OpHistory:     typed(history),
	proto.OpStart:       typed(start),
	proto.OpFinish:      typed(finish),
	proto.OpHandoff:     typed(handoff),
	proto.OpDigest:      typed(digest),
	proto.OpRenew:       typed(renew),
	proto.OpWho:         typed(who),
	proto.OpInbox:       typed(inbox),
	proto.OpAck:         typed(ack),
	proto.OpWatch:       typed(watchOp),
	proto.OpSend:        typed(send),
	proto.OpSubscribe:   typed(subscribe),
	proto.OpEvents:      typed(eventsOp),
	proto.OpAccept:      typed(accept),
	proto.OpUsage:       typed(usage),
	proto.OpClaims:      typed(claims),
	proto.OpRemember:    typed(remember),
	proto.OpRecall:      typed(recall),
	proto.OpForget:      typed(forget),
	proto.OpPin:         typed(pin),
	proto.OpPriceSet:    typed(priceSet),
	proto.OpPrices:      typed(prices),
	proto.OpCost:        typed(cost),
	proto.OpHoursLog:    typed(hoursLog),
	proto.OpHoursDelete: typed(hoursDelete),
	proto.OpHours:       typed(hours),
	proto.OpPlanSet:     typed(planSet),
	proto.OpPlans:       typed(plans),
	proto.OpConflicts:   typed(conflicts),
	proto.OpPropose:     typed(propose),
	proto.OpResolve:     typed(resolve),
	proto.OpGateAdd:     typed(gateAdd),
	proto.OpGatePass:    typed(gatePass),
	proto.OpGateWaive:   typed(gateWaive),
	proto.OpGateRearm:   typed(gateRearm),
	proto.OpGateFail:    typed(gateFail),
	proto.OpLockAcquire: typed(lockAcquire),
	proto.OpLockRenew:   typed(lockRenew),
	proto.OpLockRelease: typed(lockRelease),
	proto.OpLockLeave:   typed(lockLeave),
	proto.OpLocks:       typed(locks),
	proto.OpGates:       typed(gates),
	proto.OpDates:       typed(dates),
	proto.OpWorkflowSet: typed(workflowSet),
	proto.OpWorkflow:    typed(workflow),
	proto.OpBrief:       typed(brief),
	proto.OpOrg:         typed(orgRead),
}

// typed decodes args strictly into A and calls fn.
func typed[A any](fn func(ctx context.Context, pr *served, a store.Actor, args A) (any, *proto.Error)) handler {
	return func(ctx context.Context, pr *served, a store.Actor, raw json.RawMessage) (any, *proto.Error) {
		args, perr := decodeArgs[A](raw)
		if perr != nil {
			return nil, perr
		}
		return fn(ctx, pr, a, args)
	}
}
