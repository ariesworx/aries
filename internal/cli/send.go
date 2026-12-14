package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/proto"
)

const sendUsage = "send TO TEXT...|-"

// cmdSend sends a message to the sessions TO names: a session id, a role
// (@admins, @harness:NAME) or a topic (issue:ID, epic:ID), which the
// server resolves when it is sent (docs/design/messages.md). Each
// session reads it in its inbox. It is never queued while the server
// cannot be reached: which sessions a target names is the server's to
// say now, so r.call, not r.send.
func cmdSend(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("send")
	pos, err := parse(fs, args, sendUsage)
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return usagef(sendUsage, "send needs a target and text (or - for standard input)")
	}
	text, err := r.text(strings.Join(pos[1:], " "))
	if err != nil {
		return err
	}
	// Not r.call: a send that never reached the server is to be sent
	// again when it answers, as r.unqueued says, but one whose connection
	// dropped after it went out may have been delivered, and has no
	// idempotency key that would make a second harmless.
	c, err := r.connect(ctx)
	if err != nil {
		return r.unqueued(proto.OpSend, err)
	}
	var out proto.SendResult
	if err := c.Call(ctx, proto.OpSend, proto.SendArgs{To: pos[0], Text: text}, &out); err != nil {
		r.missed(err)
		return r.sendFailed(c, err)
	}
	if r.json {
		r.emit(out)
		return nil
	}
	sessions := "sessions"
	if out.Recipients == 1 {
		sessions = "session"
	}
	_, _ = fmt.Fprintf(r.env.Stdout, "sent #%d to %d %s\n", out.ID, out.Recipients, sessions)
	if out.Skipped > 0 {
		_, _ = fmt.Fprintf(r.env.Stdout, "skipped %d subscribed sessions seen longest ago, past recipients_per_message\n", out.Skipped)
	}
	return nil
}

// sendFailed is err, a send's failure after it was handed to c. When c
// was lost with it, the message may have been delivered, and the fix
// says not to send it again. That includes a connection already broken
// before the call, whose send never went out: saying it may have been
// delivered errs on the safe side. A server's own refusal on a
// connection still open was not applied: one that is unavailable (the
// server's bound on the request, or its store away) says to send it
// again when the server answers, as r.unqueued does, and any other is
// returned as it is.
func (r *runner) sendFailed(c interface{ Err() error }, err error) error {
	pe, ok := errors.AsType[*proto.Error](err)
	if !ok || !client.Unreachable(err) {
		return err
	}
	if c.Err() == nil {
		return r.unqueued(proto.OpSend, err)
	}
	e := *pe
	e.Fix = "the connection dropped after the message went out, so it may have been delivered: do not send it again; " +
		"its sessions' answers come to `aries inbox`"
	return &e
}

const subscribeUsage = "subscribe [--drop] [TOPIC...]"

// cmdSubscribe adds topics, issue:ID or epic:ID, to this session's
// subscriptions, or with --drop removes them, and prints the session's
// topics after; with none it prints them (docs/design/messages.md,
// slice E). A message sent to a topic reaches its subscribers. A
// subscription is the session's, and ends with it. It is never queued
// while the server cannot be reached.
func cmdSubscribe(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("subscribe")
	drop := fs.Bool("drop", false, "remove the topics")
	pos, err := parse(fs, args, subscribeUsage)
	if err != nil {
		return err
	}
	if *drop && len(pos) == 0 {
		return usagef(subscribeUsage, "subscribe --drop needs the topics to remove")
	}
	var out proto.SubscribeResult
	if err := r.call(ctx, proto.OpSubscribe, proto.SubscribeArgs{Topics: pos, Drop: *drop}, &out); err != nil {
		return err
	}
	if r.json {
		r.emit(out)
		return nil
	}
	if len(out.Topics) == 0 {
		_, _ = fmt.Fprintln(r.env.Stdout, "no topics")
		return nil
	}
	for _, t := range out.Topics {
		_, _ = fmt.Fprintln(r.env.Stdout, esc(t))
	}
	return nil
}
