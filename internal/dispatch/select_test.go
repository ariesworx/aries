package dispatch

import (
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/modellabels"
	"github.com/ariesworx/aries/internal/proto"
)

// Each rule of the memory `dispatch` that picking applies (design §4),
// in the order Judge applies them: the first that fits is the one named.
func TestJudge(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	issue := func(typ string, labels ...string) proto.ShowResult {
		return proto.ShowResult{Issue: proto.Issue{ID: "ar-a1", Title: "Fix the login redirect", Type: typ, Status: "open", Labels: labels}}
	}
	with := func(sr proto.ShowResult, f func(*proto.ShowResult)) proto.ShowResult {
		f(&sr)
		return sr
	}
	// handed gives the issue a last handoff of state, on branch, made now
	// an hour ago; the issue was last changed that long after the handoff.
	handed := func(sr proto.ShowResult, state, branch string, changed time.Duration) proto.ShowResult {
		at := now.Add(-time.Hour)
		sr.Handoff = &proto.Handoff{Comment: proto.Comment{CreatedAt: at}, HandoffFields: proto.HandoffFields{State: state, Branch: branch}}
		sr.Issue.UpdatedAt = at.Add(changed)
		return sr
	}
	tests := []struct {
		name    string
		sr      proto.ShowResult
		running bool
		pr      *PR // the PR of the handoff's branch, as the dispatcher read it
		action  Action
		rule    string
		model   string
	}{
		{name: "opus", sr: issue("feature", "model:opus"), action: ActStart, model: "opus"},
		{name: "sonnet among other labels", sr: issue("bug", "ui", "model:sonnet"), action: ActStart, model: "sonnet"},
		{name: "haiku", sr: issue("task", "model:haiku"), action: ActStart, model: "haiku"},
		{name: "no model label waits for a person", sr: issue("bug", "ui"), action: ActSkip, rule: RuleNoModel},
		{name: "an unknown model label is refused", sr: issue("bug", "model:other"), action: ActSkip, rule: RuleUnknownModel},
		{name: "an unknown model label beside a known one is refused", sr: issue("bug", "model:opus", "model:other"), action: ActSkip, rule: RuleUnknownModel},
		{name: "a bare model: is unknown", sr: issue("bug", "model:"), action: ActSkip, rule: RuleUnknownModel},
		{name: "two model labels are a person's to settle", sr: issue("bug", "model:opus", "model:haiku"), action: ActSkip, rule: RuleModels},
		{name: "the same model twice is one", sr: issue("bug", "model:opus", "model:opus"), action: ActStart, model: "opus"},
		{name: "human", sr: issue("bug", "model:opus", "human"), action: ActSkip, rule: RuleHuman},
		{name: "epic", sr: issue("epic", "model:opus"), action: ActSkip, rule: RuleEpic},
		{name: "waiting on the maintainer", sr: issue("task", "model:opus", "waiting:maintainer"), action: ActSkip, rule: RuleWaiting},
		{name: "handed off done waits on a person or landing",
			sr: with(issue("feature", "model:opus"), func(sr *proto.ShowResult) {
				sr.Handoff = &proto.Handoff{HandoffFields: proto.HandoffFields{State: "done"}}
			}), action: ActSkip, rule: RuleHandedOff},
		{name: "handed off partial with nothing waiting is work to continue",
			sr: handed(issue("feature", "model:opus"), "partial", "fix/a", time.Hour), action: ActStart, model: "opus"},
		{name: "partial with an open PR waits on its review",
			sr: handed(issue("feature", "model:opus"), "partial", "fix/a", time.Hour), pr: &PR{Number: 7, State: "open"},
			action: ActSkip, rule: RuleAwaitingReview},
		{name: "partial whose PR merged is released",
			sr: handed(issue("feature", "model:opus"), "partial", "fix/a", time.Hour), pr: &PR{Number: 7, State: "merged"},
			action: ActStart, model: "opus"},
		{name: "partial whose PR's state the forge did not say waits: it may still be open",
			sr: handed(issue("feature", "model:opus"), "partial", "fix/a", time.Hour), pr: &PR{Number: 7, State: ""},
			action: ActSkip, rule: RulePRState},
		{name: "partial whose PR closed is released",
			sr: handed(issue("feature", "model:opus"), "partial", "fix/a", time.Hour), pr: &PR{Number: 7, State: "closed"},
			action: ActStart, model: "opus"},
		{name: "partial waiting on answers carries the label",
			sr: handed(issue("feature", "model:opus", "waiting:maintainer"), "partial", "", time.Hour), action: ActSkip, rule: RuleWaiting},
		{name: "partial released by removing the label",
			sr: handed(issue("feature", "model:opus"), "partial", "", time.Hour), action: ActStart, model: "opus"},
		{name: "blocked waits until the issue changes",
			sr: handed(issue("feature", "model:opus"), "blocked", "fix/a", 0), action: ActSkip, rule: RuleBlocked},
		{name: "blocked with an open PR waits on its review",
			sr: handed(issue("feature", "model:opus"), "blocked", "fix/a", 0), pr: &PR{Number: 7, State: "open"},
			action: ActSkip, rule: RuleAwaitingReview},
		{name: "blocked released by a later change to the issue",
			sr: handed(issue("feature", "model:opus"), "blocked", "fix/a", time.Minute), action: ActStart, model: "opus"},
		{name: "release signing in the body",
			sr:     with(issue("task", "model:opus"), func(sr *proto.ShowResult) { sr.Issue.Body = "Rotate the key in internal/release/keys.go" }),
			action: ActSkip, rule: RuleSigning},
		{name: "release workflow in the title",
			sr:     with(issue("task", "model:opus"), func(sr *proto.ShowResult) { sr.Issue.Title = "Pin an action in the Release workflow" }),
			action: ActSkip, rule: RuleSigning},
		{name: "release signing in the notes",
			sr:     with(issue("task", "model:opus"), func(sr *proto.ShowResult) { sr.Issue.Notes = "touches .github/workflows/release.yml" }),
			action: ActSkip, rule: RuleSigning},
		{name: "release signing in prose",
			sr:     with(issue("task", "model:opus"), func(sr *proto.ShowResult) { sr.Issue.Body = "Document the Release Signing steps" }),
			action: ActSkip, rule: RuleSigning},
		{name: "the release key file by its path",
			sr:     with(issue("task", "model:opus"), func(sr *proto.ShowResult) { sr.Issue.Body = "Rotate internal/release/keys.go" }),
			action: ActSkip, rule: RuleSigning},
		{name: "a server key file is not signing",
			sr:     with(issue("bug", "model:opus"), func(sr *proto.ShowResult) { sr.Issue.Body = "internal/server/keys.go bridgePrincipal drops from=" }),
			action: ActStart, model: "opus"},
		{name: "an unrelated issue is started",
			sr:     with(issue("bug", "model:sonnet"), func(sr *proto.ShowResult) { sr.Issue.Body = "The login redirect drops the return path" }),
			action: ActStart, model: "sonnet"},
		{name: "a live claim",
			sr: with(issue("task", "model:opus"), func(sr *proto.ShowResult) {
				sr.Claim = &proto.Claim{By: "bob", Session: "s1", ExpiresAt: now.Add(time.Minute)}
			}), action: ActSkip, rule: RuleClaimed},
		{name: "a lapsed claim holds nothing",
			sr: with(issue("task", "model:opus"), func(sr *proto.ShowResult) {
				sr.Claim = &proto.Claim{By: "bob", Session: "s1", ExpiresAt: now.Add(-time.Minute)}
			}), action: ActStart, model: "opus"},
		{name: "closed", sr: with(issue("task", "model:opus"), func(sr *proto.ShowResult) { sr.Issue.Status = "closed" }),
			action: ActSkip, rule: RuleNotOpen},
		{name: "one of its runs works it", sr: issue("task", "model:opus"), running: true, action: ActSkip, rule: RuleRunning},
		// Precedence: the first rule that fits is named.
		{name: "running before human", sr: issue("task", "human"), running: true, action: ActSkip, rule: RuleRunning},
		{name: "epic before no model", sr: issue("epic"), action: ActSkip, rule: RuleEpic},
		{name: "human before waiting", sr: issue("task", "waiting:maintainer", "human"), action: ActSkip, rule: RuleHuman},
		{name: "signing before no model",
			sr:     with(issue("task"), func(sr *proto.ShowResult) { sr.Issue.Body = "see internal/release" }),
			action: ActSkip, rule: RuleSigning},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := Judge(tc.sr, modellabels.Default(), func(string) bool { return tc.running }, tc.pr, now)
			if d.Action != tc.action || d.Rule != tc.rule || d.Model != tc.model {
				t.Fatalf("Judge = %+v; want action %s rule %q model %q", d, tc.action, tc.rule, tc.model)
			}
			if d.Issue != "ar-a1" {
				t.Errorf("Judge names %q, not the issue", d.Issue)
			}
			if d.Action == ActSkip && d.Why == "" {
				t.Errorf("a skip by %s says no why", d.Rule)
			}
		})
	}
}

// The labels come from the project's table: a label it adds is picked,
// and one of the built-in table that it leaves out is unknown.
func TestJudgeReadsTheTable(t *testing.T) {
	t.Parallel()
	tb, err := modellabels.Parse([]byte("version: 1\nlabels:\n  small: {harness: claude-code, model: example-small-1}\n  big: {harness: claude-code, model: example-big-2}\n"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	judge := func(labels ...string) Decision {
		sr := proto.ShowResult{Issue: proto.Issue{ID: "ar-a1", Title: "t", Type: "task", Status: "open", Labels: labels}}
		return Judge(sr, tb, func(string) bool { return false }, nil, now)
	}
	if d := judge("model:big"); d.Action != ActStart || d.Model != "big" {
		t.Errorf("model:big = %+v", d)
	}
	if d := judge("model:opus"); d.Rule != RuleUnknownModel || !strings.Contains(d.Why, modellabels.File) {
		t.Errorf("model:opus, not in the table = %+v", d)
	}
	if d := judge("model:small", "model:big"); d.Rule != RuleModels {
		t.Errorf("two known labels = %+v", d)
	}
	// A nil table is the built-in one.
	sr := proto.ShowResult{Issue: proto.Issue{ID: "ar-a1", Title: "t", Type: "task", Status: "open", Labels: []string{"model:opus"}}}
	if d := Judge(sr, nil, func(string) bool { return false }, nil, now); d.Action != ActStart || d.Model != "opus" {
		t.Errorf("a nil table = %+v", d)
	}
}

// Every rule says why in words of its own, never the issue's text.
func TestRulesSayWhy(t *testing.T) {
	t.Parallel()
	for _, rule := range []string{RuleRunning, RuleNotOpen, RuleEpic, RuleHuman, RuleWaiting, RuleHandedOff, RuleAwaitingReview, RuleBlocked,
		RuleSigning, RuleClaimed, RuleModels, RuleNoModel, RuleUnknownModel, RuleFailedBefore, RuleUnreadable, RuleHeld, RuleSlots, RuleLaunch} {
		if why[rule] == "" {
			t.Errorf("rule %s has no why", rule)
		}
	}
}
