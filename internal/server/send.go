package server

import (
	"context"
	"strings"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// send delivers a message to the sessions its target names
// (docs/design/messages.md). The text reaches no log or span: the
// request's span carries the op and its outcome alone.
func send(ctx context.Context, pr *served, a store.Actor, in proto.SendArgs) (any, *proto.Error) {
	sent, err := pr.store.Send(ctx, a, in.To, in.Text)
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpSend, "", 0, err)
	}
	return proto.SendResult{ID: sent.ID, Recipients: sent.Recipients, Skipped: sent.Skipped}, nil
}

// subscribe changes the session's subscriptions, or with no topics
// reads them (docs/design/messages.md, slice E).
func subscribe(ctx context.Context, pr *served, a store.Actor, in proto.SubscribeArgs) (any, *proto.Error) {
	var (
		topics []string
		err    error
	)
	if len(in.Topics) == 0 {
		topics, err = pr.store.Subscriptions(ctx, a)
	} else {
		topics, err = pr.store.Subscribe(ctx, a, in.Topics, in.Drop)
	}
	if err != nil {
		return nil, pr.mapErr(ctx, proto.OpSubscribe, "", 0, err)
	}
	return proto.SubscribeResult{Topics: topics}, nil
}

// subscribeErr is a refused subscription on the wire, with the fix for
// its reason.
func subscribeErr(se *store.SubscribeError) *proto.Error {
	msg := strings.TrimPrefix(se.Error(), se.Unwrap().Error()+": ")
	code, fix := proto.CodeInvalid, proto.FixSubscribe+", such as issue:ID or epic:ID, and subscribe again"
	switch se.Reason {
	case store.SubscribeNoIssue:
		code, fix = proto.CodeNotFound, proto.FixSubscribe+" whose issue exists (`aries show ID`), and subscribe again"
	case store.SubscribeTooMany:
		fix = proto.FixUnsubscribe + " no longer wanted first (`aries subscribe` lists them), or ask the server admin to raise subscriptions_per_session under limits: in ariesd's config"
	case store.SubscribeNoSession:
		fix = proto.FixReconnect + ", which registers this session again (it was dropped after a long quiet spell, and its subscriptions with it), and subscribe again"
	}
	return proto.Errf(code, fix, msg)
}

// sendErr is a refused message on the wire, with the fix for its
// reason. The store's message names the cause and never quotes the text.
func sendErr(me *store.MessageError) *proto.Error {
	msg := strings.TrimPrefix(me.Error(), me.Unwrap().Error()+": ")
	code, fix := proto.CodeInvalid, "correct the text and send it again"
	switch me.Reason {
	case store.MessageText:
	case store.MessageTooLong:
		fix = proto.FixShorten + " and send it again, or ask the server admin to raise message_bytes under limits: in ariesd's config"
	case store.MessageSecret:
		fix = proto.FixMessageSecret + " and send it again; share a secret another way"
	case store.MessageTarget:
		fix = proto.FixSendTo + ", @admins, @coordinators, @harness:NAME, issue:ID or epic:ID; `aries who` lists the sessions at work"
	case store.MessageOwnSession:
		fix = proto.FixSendOther + "; `aries who` lists the sessions at work"
	case store.MessageNoSession:
		code, fix = proto.CodeNotFound, proto.FixCheckTarget+" with `aries who`, which lists the sessions at work; a role or topic reaches only sessions seen in its window"
	case store.MessageNoCoordinator:
		code, fix = proto.CodeNotFound, proto.FixSendTo+" instead (`aries who` lists the sessions at work); a project admin grants the role with `aries admin coordinator grant NAME`"
	case store.MessageNoIssue:
		code, fix = proto.CodeNotFound, "check the issue id with `aries show ID`, then send again"
	case store.MessageRecipients:
		fix = proto.FixSendFewer + ", or ask the server admin to raise recipients_per_message under limits: in ariesd's config"
	case store.MessageBusy:
		code, fix = proto.CodeBusy, proto.FixSendLater+": the cap counts the last hour; the server admin can raise messages_per_hour under limits: in ariesd's config"
	}
	return proto.Errf(code, fix, msg)
}
