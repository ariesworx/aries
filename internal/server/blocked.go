package server

import (
	"context"
	"fmt"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// forceProto is the first protocol whose clients can send start's force.
const forceProto = 13

// courtesyProto is the first protocol whose start is refused when it
// would take a live claim another harness holds, unless the request
// gives a reason (StartArgs.Reason). Protocol 13's force does not cover
// that take: force starts an issue a blocker or a deferral holds back,
// and only from the session cli. Reason joins protocol 13, which has
// not shipped. A protocol 12 client never sends it and is not refused
// the take, so a released client keeps the take it has.
const courtesyProto = 13

// clientProtoKey is the context key of the protocol the request's client
// speaks.
type clientProtoKey struct{}

// withClientProto returns ctx carrying p, the protocol the connection's
// client said hello in.
func withClientProto(ctx context.Context, p int) context.Context {
	return context.WithValue(ctx, clientProtoKey{}, p)
}

// clientProto is the protocol the request's client speaks, or
// proto.Proto when ctx does not say, as for Server.Route, whose
// caller is this build.
func clientProto(ctx context.Context) int {
	if p, ok := ctx.Value(clientProtoKey{}).(int); ok && p > 0 {
		return p
	}
	return proto.Proto
}

// blockedErr refuses the start of an issue an open blocker or a deferral
// holds back, naming them. Its fix offers a person `aries start --force`,
// or, to a client too old to send force, the upgrade that brings it
// (p is the client's protocol).
func blockedErr(e *store.BlockedError, p int) *proto.Error {
	waits := ""
	if len(e.Blockers) > 0 {
		waits = fmt.Sprintf("; %s waits for %s to close", e.ID, e.BlockerText())
		if e.Via != "" {
			waits = fmt.Sprintf("; %s waits for its ancestor %s's blockers, %s, to close", e.ID, e.Via, e.BlockerText())
		}
	}
	if e.Deferred {
		of := e.ID
		if e.DeferredVia != "" {
			of = e.DeferredVia
		}
		if waits == "" {
			waits = fmt.Sprintf("; %s is deferred", of)
		} else {
			waits += fmt.Sprintf(", and %s is deferred", of)
		}
	}
	force := fmt.Sprintf("a person who must start it anyway runs `aries start %s --force` at their own terminal", e.ID)
	if p < forceProto {
		force = fmt.Sprintf("a person who must start it anyway upgrades aries (`aries upgrade`) and runs `aries start %s --force` at their own terminal", e.ID)
	}
	return proto.Errf(proto.CodeInvalid,
		fmt.Sprintf("%s (`aries ready`)%s; %s", proto.FixBlocked, waits, force),
		fmt.Sprintf("%s %s", e.ID, e.Holds()))
}

// forceErr refuses a forced start that is not from a person's own
// terminal: a principal whose kind is not a person, or a session other
// than cli. It refuses whatever holds the issue, so it names force, not
// a blocked issue.
func forceErr(e *store.ForceError) *proto.Error {
	fix := fmt.Sprintf("%s anyway with `aries start %s --force` at their own terminal, outside an agent session; `aries ready` lists the work nothing holds", proto.FixForce, e.ID)
	if e.NotPerson() {
		return proto.Errf(proto.CodeForbidden, fix+kindsFix(e.Kind, e.Actor),
			fmt.Sprintf("start --force is a person's; %s is %s", e.Actor, gateKindPhrase(e.Kind)))
	}
	return proto.Errf(proto.CodeForbidden, fix,
		fmt.Sprintf("start --force is made from a person's own terminal (the session %s), and this request came from the session %q", proto.CLISession, e.Session))
}
