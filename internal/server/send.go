package server

import (
	"context"
	"errors"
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
	return proto.SendResult{ID: sent.ID, Recipients: sent.Recipients}, nil
}

// sendErr is send's refusal, with the fix for each cause: the store's
// message names the cause and never quotes the text.
func sendErr(err error, text string) *proto.Error {
	var secret *store.MessageSecretError
	msg := text
	for _, e := range []error{store.ErrInvalid, store.ErrNotFound, store.ErrBusy} {
		msg = strings.TrimPrefix(msg, e.Error()+": ")
	}
	switch {
	case errors.As(err, &secret):
		return proto.Errf(proto.CodeInvalid, "remove the secret from the message and send it again; share a secret another way", msg)
	case errors.Is(err, store.ErrNotFound):
		return proto.Errf(proto.CodeNotFound, "check the session id with `aries who`, which lists the sessions at work", msg)
	case errors.Is(err, store.ErrBusy):
		return proto.Errf(proto.CodeBusy,
			"send it later: the cap counts the last hour; the server admin can raise messages_per_hour under limits: in ariesd's config", msg)
	case strings.Contains(msg, "message must be 1-"):
		return proto.Errf(proto.CodeInvalid,
			"shorten the message and send it again, or ask the server admin to raise message_bytes under limits: in ariesd's config", msg)
	case strings.Contains(msg, "a message may reach at most"):
		return proto.Errf(proto.CodeInvalid,
			"send to fewer sessions, or ask the server admin to raise recipients_per_message under limits: in ariesd's config", msg)
	case strings.Contains(msg, "is a role or a topic"):
		return proto.Errf(proto.CodeInvalid, "send to a session id instead; `aries who` lists the sessions at work", msg)
	}
	return proto.Errf(proto.CodeInvalid, "correct the target or the text and send it again", msg)
}
