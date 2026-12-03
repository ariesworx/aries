package store

import (
	"errors"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

func TestSetServerWorkflow(t *testing.T) {
	t.Parallel()
	c := openOrgStore(t, ControlOptions{})
	ctx := t.Context()
	w := proto.Workflow{Version: 1, Types: map[string]proto.WorkflowProfile{
		"default": {Checks: []string{"landed"}, Acceptance: []proto.WorkflowItem{{Text: "Tests run"}}},
	}}
	member := Actor{Principal: "erin", Session: proto.CLISession, Machine: "laptop-e"}
	if _, _, err := c.SetServerWorkflow(ctx, member, w, 0); !errors.As(err, new(*AccessError)) {
		t.Fatalf("a member setting the server workflow = %v, want refused", err)
	}
	rev, changed, err := c.SetServerWorkflow(ctx, danaAdminCLI, w, 0)
	if err != nil || rev != 1 || !changed {
		t.Fatalf("set = %d, %v, %v; want rev 1, changed", rev, changed, err)
	}
	again, changed, err := c.SetServerWorkflow(ctx, danaAdminCLI, w, 1)
	if err != nil || again != 1 || changed {
		t.Fatalf("the same document = %d, %v, %v; want unchanged", again, changed, err)
	}
	got, err := c.ServerWorkflow(ctx)
	if err != nil || got.Rev != 1 || got.Workflow == nil || got.Workflow.Types["default"].Checks[0] != "landed" {
		t.Fatalf("read = %+v, %v", got, err)
	}
	w.Types["default"] = proto.WorkflowProfile{Checks: []string{"landed", "build"}}
	if _, _, err := c.SetServerWorkflow(ctx, danaAdminCLI, w, 7); !errors.Is(err, ErrConflict) {
		t.Fatalf("a stale rev = %v, want a conflict", err)
	}
	next, changed, err := c.SetServerWorkflow(ctx, danaAdminCLI, w, 1)
	if err != nil || next != 2 || !changed {
		t.Fatalf("replace = %d, %v, %v; want rev 2", next, changed, err)
	}
	if _, _, err := c.SetServerWorkflow(ctx, Actor{Principal: "dana", Session: "s-d", Machine: "laptop-d"}, w, 0); !errors.As(err, new(*AccessError)) {
		t.Fatalf("an agent session = %v, want refused", err)
	}
}
