package server

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

// command names the workflow's ops by the command's current name,
// `aries workflow`; `aries admin workflow`, its older name, still works
// through 1.x but is not what a fix line tells a person to type.
func TestCommandWorkflow(t *testing.T) {
	t.Parallel()
	for op, want := range map[string]string{
		proto.OpWorkflowSet: "workflow set",
		proto.OpWorkflow:    "workflow show",
	} {
		if got := command(op); got != want {
			t.Errorf("command(%q) = %q, want %q", op, got, want)
		}
	}
}

// A change that does not fit the issue's state (store.StateError) is
// refused as invalid, with the store's message and a fix chosen by the
// reason, each pinned whole.
func TestRouteStateErrors(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	held := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "held"})
	heldRev := mustCall[proto.StartResult](t, s, alice, proto.OpStart, proto.StartArgs{ID: held.ID}).Issue.Rev
	done := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "done"})
	doneRev := mustCall[proto.WriteResult](t, s, alice, proto.OpClose, proto.CloseArgs{ID: done.ID}).Rev
	open := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "open"})
	blocked := "blocked"
	tests := []struct {
		name     string
		op       string
		args     any
		msg, fix string
	}{
		{"status change of a claimed issue", proto.OpUpdate, proto.UpdateArgs{ID: held.ID, Rev: heldRev, Status: &blocked},
			"issue " + held.ID + " is claimed by alice/s-a; status and assignee change only through finish, close or a releasing handoff",
			"finish it, or let it go with `aries handoff " + held.ID + " --release` first; only the holder or an admin can"},
		{"status change of a closed issue", proto.OpUpdate, proto.UpdateArgs{ID: done.ID, Rev: doneRev, Status: &blocked},
			"invalid input: issue " + done.ID + " is closed", "reopen it with `aries reopen " + done.ID + "`"},
		{"close of a closed issue", proto.OpClose, proto.CloseArgs{ID: done.ID},
			"invalid input: issue " + done.ID + " is already closed", "nothing to do"},
		{"reopen of an open issue", proto.OpReopen, proto.ReopenArgs{ID: open.ID},
			"invalid input: issue " + open.ID + " is not closed", "nothing to do"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, perr := call[proto.Empty](t, s, alice, tc.op, tc.args)
			if perr == nil || perr.Code != proto.CodeInvalid || perr.Message != tc.msg || perr.Fix != tc.fix {
				t.Errorf("%s = %+v\nwant code %s, message %q and fix %q", tc.op, perr, proto.CodeInvalid, tc.msg, tc.fix)
			}
		})
	}
}

// The refusals that aries mcp tells apart to name an agent's next step
// (internal/mcpserver's nextStep), each provoked here: every one has its
// code, and its proto.Fix phrase where aries mcp reads the fix for it, so a
// reworded fix fails here rather than lose the agent its advice.
func TestFixPhrases(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	held := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "held"})
	heldRev := mustCall[proto.StartResult](t, s, alice, proto.OpStart, proto.StartArgs{ID: held.ID}).Issue.Rev
	mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "ready"})
	done := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "done"})
	doneRev := mustCall[proto.WriteResult](t, s, alice, proto.OpClose, proto.CloseArgs{ID: done.ID}).Rev
	moved := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "moved"})
	title := "moved on"
	mustCall[proto.WriteResult](t, s, bob, proto.OpUpdate, proto.UpdateArgs{ID: moved.ID, Rev: moved.Rev, Title: &title})
	items := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "items", Acceptance: "- [ ] one\n- [ ] two"})
	gated := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "gated"})
	gate := mustCall[proto.Gate](t, s, alice, proto.OpGateAdd, proto.GateAddArgs{Blocks: gated.ID, Approvers: []string{"carol"}})
	blocker := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "blocker"})
	waiting := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "waiting"})
	mustCall[proto.Empty](t, s, alice, proto.OpDepAdd, proto.DepArgs{From: waiting.ID, To: blocker.ID})
	// idle has one issue, which alice holds, so nothing else is ready.
	idle := newServer(t)
	only := mustCall[proto.WriteResult](t, idle, alice, proto.OpCreate, proto.CreateArgs{Title: "only"})
	mustCall[proto.StartResult](t, idle, alice, proto.OpStart, proto.StartArgs{ID: only.ID})

	// landing's workflow requires landed: its issue waits for the check.
	landing := newServer(t)
	mustCall[proto.WorkflowSetResult](t, landing, danaCLI, proto.OpWorkflowSet, workflowArgs(testWorkflowDoc, 0))
	waits := mustCall[proto.WriteResult](t, landing, alice, proto.OpCreate, proto.CreateArgs{Title: "waits"})
	mustCall[proto.StartResult](t, landing, alice, proto.OpStart, proto.StartArgs{ID: waits.ID})

	// reviewing's workflow requires a review of a feature by carol.
	reviewing := newServer(t)
	mustCall[proto.WorkflowSetResult](t, reviewing, danaCLI, proto.OpWorkflowSet,
		workflowArgs(`{"version": 1, "types": {"feature": {"review": {"approvers": ["carol"]}}}}`, 0))
	review := mustCall[proto.WriteResult](t, reviewing, alice, proto.OpCreate, proto.CreateArgs{Title: "design", Type: "feature"})
	mustCall[proto.StartResult](t, reviewing, alice, proto.OpStart, proto.StartArgs{ID: review.ID})

	// parent has an open child.
	parent := mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "parent"})
	mustCall[proto.WriteResult](t, s, alice, proto.OpCreate, proto.CreateArgs{Title: "child", Parent: parent.ID})
	mustCall[proto.StartResult](t, s, alice, proto.OpStart, proto.StartArgs{ID: parent.ID})
	gateRev := mustCall[proto.ShowResult](t, s, alice, proto.OpShow, proto.ShowArgs{ID: gate.ID}).Issue.Rev

	alice2 := store.Actor{Principal: alice.Principal, Session: "s-a2", Machine: alice.Machine}
	blocked, inProgress, fewer := "blocked", "in_progress", "- [ ] one"
	tests := []struct {
		name   string
		s      *Server
		a      store.Actor
		op     string
		args   any
		code   proto.Code
		phrase string // the proto.Fix phrase aries mcp reads in the fix
	}{
		{"nothing ready", idle, bob, proto.OpStart, proto.StartArgs{}, proto.CodeNotFound, proto.FixSeeBlocked},
		{"held, and another is ready", s, bob, proto.OpStart, proto.StartArgs{ID: held.ID}, proto.CodeConflict, proto.FixTakeNext},
		{"held by another session of yours", s, alice2, proto.OpStart, proto.StartArgs{ID: held.ID}, proto.CodeConflict, proto.FixTakeOver},
		{"held, and nothing else is ready", idle, bob, proto.OpStart, proto.StartArgs{ID: only.ID}, proto.CodeConflict, proto.FixLeaveIt},
		{"stale rev", s, alice, proto.OpUpdate, proto.UpdateArgs{ID: moved.ID, Rev: moved.Rev, Title: &title}, proto.CodeConflict, proto.FixReread},
		{"closed", s, alice, proto.OpUpdate, proto.UpdateArgs{ID: done.ID, Rev: doneRev, Status: &blocked}, proto.CodeInvalid, proto.FixReopen},
		{"in_progress by update", s, alice, proto.OpUpdate, proto.UpdateArgs{ID: items.ID, Rev: items.Rev, Status: &inProgress},
			proto.CodeInvalid, proto.FixStart},
		{"claimed", s, alice, proto.OpUpdate, proto.UpdateArgs{ID: held.ID, Rev: heldRev, Status: &blocked}, proto.CodeInvalid, proto.FixRelease},
		{"already closed", s, alice, proto.OpClose, proto.CloseArgs{ID: done.ID}, proto.CodeInvalid, proto.FixNothing},
		{"unknown operation", s, alice, "explode", struct{}{}, proto.CodeInvalid, proto.FixUpgrade},
		{"unknown argument", s, alice, proto.OpShow, struct {
			ID     string `json:"id"`
			Colour int    `json:"colour"`
		}{done.ID, 1}, proto.CodeInvalid, proto.FixUpgrade},
		{"edit drops open items", s, alice, proto.OpUpdate, proto.UpdateArgs{ID: items.ID, Rev: items.Rev, Acceptance: &fewer},
			proto.CodeAcceptance, proto.FixEditText},
		{"held by another principal", s, bob, proto.OpUpdate, proto.UpdateArgs{ID: held.ID, Rev: heldRev, Title: &title},
			proto.CodeForbidden, proto.FixAsk},
		{"behind a gate", s, bob, proto.OpStart, proto.StartArgs{ID: gated.ID}, proto.CodeInvalid, proto.FixGate},
		{"behind an open blocker", s, bob, proto.OpStart, proto.StartArgs{ID: waiting.ID}, proto.CodeInvalid, proto.FixBlocked},
		{"forced from an agent's session", s, bob, proto.OpStart, proto.StartArgs{ID: waiting.ID, Force: true}, proto.CodeForbidden, proto.FixForce},
		{"a resolve from an agent's session", s, bob, proto.OpResolve, proto.ResolveArgs{ID: 1, Choice: proto.ChoiceMine}, proto.CodeForbidden, proto.FixResolveYourself},
		{"a gate closed", s, bob, proto.OpClose, proto.CloseArgs{ID: gate.ID}, proto.CodeInvalid, proto.FixGate},
		{"a gate passed by someone else", s, bob, proto.OpGatePass, proto.GateArgs{ID: gate.ID}, proto.CodeForbidden, proto.FixGate},
		{"an issue made a gate", s, bob, proto.OpCreate, proto.CreateArgs{Title: "x", Type: "gate"}, proto.CodeInvalid, proto.FixGateAdd},
		{"waits for a required check", landing, alice, proto.OpFinish, proto.FinishArgs{ID: waits.ID, Ticked: []int{1, 2, 3}},
			proto.CodeAcceptance, proto.FixLand},
		{"waits for a review", reviewing, alice, proto.OpFinish, proto.FinishArgs{ID: review.ID}, proto.CodeAcceptance, proto.FixReview},
		{"closed before a review", reviewing, alice, proto.OpClose, proto.CloseArgs{ID: review.ID}, proto.CodeAcceptance, proto.FixReview},
		{"closed before a required check", landing, alice, proto.OpClose, proto.CloseArgs{ID: waits.ID}, proto.CodeAcceptance, proto.FixLand},
		{"closed with a child open", s, alice, proto.OpClose, proto.CloseArgs{ID: parent.ID}, proto.CodeAcceptance, proto.FixChildren},
		{"finished with a child open", s, alice, proto.OpFinish, proto.FinishArgs{ID: parent.ID}, proto.CodeAcceptance, proto.FixChildren},
		{"a gate given a parent", s, alice, proto.OpUpdate, proto.UpdateArgs{ID: gate.ID, Rev: gateRev, Parent: &parent.ID}, proto.CodeInvalid, proto.FixGateAdd},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, perr := call[proto.Empty](t, tc.s, tc.a, tc.op, tc.args)
			if perr == nil || perr.Code != tc.code || !hasPhrase(perr.Fix, tc.phrase) {
				t.Errorf("%s = %+v, want code %s and a fix with %q where aries mcp reads it", tc.op, perr, tc.code, tc.phrase)
			}
		})
	}
}

// hasPhrase reports whether fix has phrase where aries mcp reads it:
// FixNothing as the whole fix, FixEditText at its end, and any other
// phrase at its start.
func hasPhrase(fix, phrase string) bool {
	switch phrase {
	case proto.FixNothing:
		return fix == phrase
	case proto.FixEditText:
		return strings.HasSuffix(fix, phrase)
	}
	return strings.HasPrefix(fix, phrase)
}
