package server

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// A refusal of a gate that names the role @admins names it in words, never
// as a principal, and its fix sends a ci gate's report to a project admin
// at their own terminal (rule 11).
func TestGateErrNamesTheRole(t *testing.T) {
	t.Parallel()
	role := []string{proto.RoleAdmins}
	for _, tc := range []struct {
		name string
		err  *store.GateError
		fix  string
	}{
		{"a ci gate's report by someone else", &store.GateError{ID: "ar-g", Gate: "ar-g", Approvers: role, Check: "landed",
			Reason: store.GateNotApprover, Op: "pass", Actor: "svc", ActorKind: store.KindService},
			"a project admin to report check landed at their own terminal (`aries land` once it merges, or `aries gate pass ar-g`)"},
		{"a ci gate's report from an agent", &store.GateError{ID: "ar-g", Gate: "ar-g", Approvers: role, Check: "build",
			Reason: store.GateNotCI, Op: "pass", Actor: "bot", ActorKind: store.KindAgent},
			"a project admin to report check build at their own terminal (`aries gate pass ar-g`)"},
		{"a human gate passed by another", &store.GateError{ID: "ar-g", Gate: "ar-g", Approvers: []string{"bob", proto.RoleAdmins},
			Reason: store.GateNotApprover, Op: "pass", Actor: "carol"},
			"bob, a project admin to pass gate ar-g"},
		{"an issue held", &store.GateError{ID: "ar-x", Gate: "ar-g", Approvers: role, Reason: store.GateHeld, Op: "start"},
			"a project admin to pass gate ar-g"},
	} {
		perr := gateErr(tc.err)
		if !strings.Contains(perr.Fix, tc.fix) {
			t.Errorf("%s: fix = %q; want it to contain %q", tc.name, perr.Fix, tc.fix)
		}
		if strings.Contains(perr.Fix, proto.RoleAdmins) || strings.Contains(perr.Message, proto.RoleAdmins) {
			t.Errorf("%s: %q, fix %q; want the role in words, not %s", tc.name, perr.Message, perr.Fix, proto.RoleAdmins)
		}
	}
}
