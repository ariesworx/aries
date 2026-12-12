package cli

import (
	"context"
	"fmt"
	"strings"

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
	var out proto.SendResult
	if err := r.call(ctx, proto.OpSend, proto.SendArgs{To: pos[0], Text: text}, &out); err != nil {
		return err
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
	return nil
}
