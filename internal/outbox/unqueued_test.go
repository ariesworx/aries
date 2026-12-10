package outbox

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// TestUnqueued pins which ops a caller is told are not queued, and why:
// the writes the outbox never takes. An op it queues, and one that writes nothing, have no reason.
func TestUnqueued(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		op   string
		want string // part of the reason; "" for none
	}{
		{proto.OpStart, "takes a claim"},
		{proto.OpClose, "cannot see"},
		{proto.OpReopen, "cannot see"},
		{proto.OpForget, "cannot see"},
		{proto.OpDepRm, "cannot see"},
		{proto.OpResolve, "decides between"},
		{proto.OpPropose, "decides between"},
		{proto.OpGateAdd, "holds work back"},
		{proto.OpGatePass, "person's decision"},
		{proto.OpGateWaive, "person's decision"},
		{proto.OpGateRearm, "person's decision"},
		{proto.OpGateFail, "CI job's report"},
		{proto.OpLockAcquire, "takes a lock"},
		{proto.OpLockRenew, "client's own chore"},
		{proto.OpLockRelease, "ends a lock"},
		{proto.OpLockLeave, "ends a lock"},
		{proto.OpWorkflowSet, "admin's act"},
		{proto.OpKeyAdd, "admin's act"},
		{proto.OpPriceSet, "admin's act"},
		{proto.OpTrustRemove, "admin's act"},
		{proto.OpPin, "pins or unpins"},
		{proto.OpAck, "marks inbox items read"},
		{proto.OpBrief, "no session starts without the server"},
		{proto.OpSend, "sessions at work now"},
		{proto.OpWorkflow, ""},
		{proto.OpLocks, ""},
		{proto.OpGates, ""},
		{proto.OpDates, ""},
		{proto.OpUpdate, ""},
		{proto.OpLabelAdd, ""},
		{proto.OpAccept, ""},
		{proto.OpUsage, ""},
		{proto.OpFinish, ""},
		{proto.OpHandoff, ""},
		{proto.OpList, ""},
		{proto.OpShow, ""},
		{"no.such.op", ""},
	} {
		why, ok := Unqueued(tc.op)
		if ok != (tc.want != "") || !strings.Contains(why, tc.want) {
			t.Errorf("Unqueued(%q) = %q, %v; want a reason holding %q", tc.op, why, ok, tc.want)
		}
		if ok && Queueable(tc.op) {
			t.Errorf("Unqueued(%q) and Queueable(%q) are both true", tc.op, tc.op)
		}
	}
}
