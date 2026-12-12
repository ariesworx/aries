package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// connErr is a connection as sendFailed sees it: what its Err says.
type connErr struct{ err error }

func (c connErr) Err() error { return c.err }

// A send's failure says it may have been delivered only when the
// connection was lost with it. A server's own refusal, unavailable
// included, on a connection still open was not applied, and is to be
// sent again once the server answers; any other refusal is the server's.
func TestSendFailed(t *testing.T) {
	t.Parallel()
	lost := errors.New("connection reset")
	unavailable := proto.Errf(proto.CodeUnavailable, "retry; if it persists, check the server", "send timed out on the server")
	for _, tc := range []struct {
		name    string
		conn    connErr
		err     error
		want    string
		without string
	}{
		{"lost with its connection", connErr{lost}, unavailable, "it may have been delivered: do not send it again", "run it again"},
		{"refused unavailable on an open connection", connErr{}, unavailable, "run it again when the server answers", "may have been delivered"},
		{"refused otherwise", connErr{}, proto.Errf(proto.CodeNotFound, "check the target", "no session"), "check the target", "may have been delivered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &runner{}
			pe, ok := errors.AsType[*proto.Error](r.sendFailed(tc.conn, tc.err))
			if !ok || !strings.Contains(pe.Fix, tc.want) || strings.Contains(pe.Fix, tc.without) {
				t.Errorf("fix = %+v, want it to say %q and not %q", pe, tc.want, tc.without)
			}
		})
	}
}
