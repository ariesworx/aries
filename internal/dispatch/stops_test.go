package dispatch

import (
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/modellabels"
	"github.com/ariesworx/aries/internal/proto"
)

// The day's cap counts Opus, as before, and the model ids of the labels
// the table marks capped (a snapshot's suffix included); a label not
// marked, and a model no label names, are not counted.
func TestCappedOutput(t *testing.T) {
	t.Parallel()
	out := func(n int64) *int64 { return &n }
	r := proto.CostResult{Groups: []proto.CostGroup{
		{Key: "claude-opus-5-5", Output: out(1000)},
		{Key: "claude-opus-4-1", Output: out(20)},
		{Key: "example-fable-5-2", Output: out(300)},
		{Key: "example-fable-5-2-20261201", Output: out(4)},
		{Key: "example-fable-5-2[1m]", Output: out(2)},
		{Key: "example-fable-5-20", Output: out(50000)},
		{Key: "example-small-1", Output: out(60000)},
		{Key: "example-mid-1-20261201", Output: out(65000)},
		{Key: "example-other-1", Output: out(70000)},
		{Key: "example-none-1", Output: nil},
	}}
	if got := opusOutput(r, nil); got != 1020 {
		t.Errorf("no table: %d; want Opus alone, 1020", got)
	}
	tb, err := modellabels.Parse([]byte("version: 1\nlabels:\n" +
		"  opus: {harness: claude-code, model: claude-opus-5-5, capped: true}\n" +
		"  fable: {harness: claude-code, model: example-fable-5-2, capped: true}\n" +
		"  small: {harness: claude-code, model: example-small-1}\n" +
		"  mid: {harness: claude-code, model: example-mid-1, capped: false}\n" +
		"  none: {harness: claude-code, model: example-none-1, capped: true}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := opusOutput(r, tb.CappedIDs()); got != 1326 {
		t.Errorf("with the table: %d; want Opus and the capped fable alone, 1326", got)
	}
	// The built-in table caps Opus alone, as before the labels.
	if got := opusOutput(r, modellabels.Default().CappedIDs()); got != 1020 {
		t.Errorf("the built-in table: %d; want 1020", got)
	}
}

// Before every start (design §6, §12): a stop asked for, a run that failed
// for auth, two CI failures in a row, the day's Opus output past the cap,
// the pause lock, and no free slot each hold starting, in that order.
func TestHold(t *testing.T) {
	t.Parallel()
	cfg := DefaultConfig()
	tests := []struct {
		name  string
		state State
		in    Inputs
		rule  string
		// whyHas, when set, is what the why must name.
		whyHas string
	}{
		{name: "nothing holds it", in: Inputs{Free: 4}, rule: ""},
		{name: "one slot is enough", in: Inputs{Free: 1, OpusOutput: cfg.OpusCap - 1}, rule: ""},
		{name: "no slot", in: Inputs{Free: 0}, rule: HoldSlots},
		{name: "budget at the cap", in: Inputs{Free: 4, OpusOutput: cfg.OpusCap}, rule: HoldBudget},
		{name: "budget past the cap", in: Inputs{Free: 4, OpusOutput: cfg.OpusCap + 1}, rule: HoldBudget},
		{name: "paused", in: Inputs{Free: 4, Paused: true}, rule: HoldPause},
		{name: "one CI failure is not a stop", state: State{Failures: 1}, in: Inputs{Free: 4}, rule: ""},
		{name: "two CI failures", state: State{Failures: 2}, in: Inputs{Free: 4}, rule: HoldFailures},
		{name: "auth", state: State{Stopped: HoldAuth}, in: Inputs{Free: 4}, rule: HoldAuth},
		{name: "stop asked", in: Inputs{Free: 4, Stop: StopDrain}, rule: HoldStop},
		{name: "stop now asked", in: Inputs{Free: 4, Stop: StopNow}, rule: HoldStop},
		// Precedence: the most lasting reason is named.
		{name: "stop before budget", in: Inputs{Stop: StopDrain, OpusOutput: cfg.OpusCap}, rule: HoldStop},
		{name: "auth before failures", state: State{Stopped: HoldAuth, Failures: 3}, in: Inputs{Free: 4}, rule: HoldAuth},
		{name: "failures before budget", state: State{Failures: 2}, in: Inputs{Free: 4, OpusOutput: cfg.OpusCap}, rule: HoldFailures},
		{name: "budget before pause", in: Inputs{Free: 4, OpusOutput: cfg.OpusCap, Paused: true}, rule: HoldBudget},
		{name: "pause before slots", in: Inputs{Paused: true}, rule: HoldPause},
		{name: "forge down", in: Inputs{Free: 4, Forge: "HTTP 503"}, rule: HoldForge},
		{name: "forge refused gh", in: Inputs{Free: 4, Forge: "HTTP 401", ForgeAuth: true}, rule: HoldForge, whyHas: "gh auth status"},
		{name: "budget before forge", in: Inputs{Free: 4, OpusOutput: cfg.OpusCap, Forge: "HTTP 503"}, rule: HoldBudget},
		{name: "forge before pause", in: Inputs{Paused: true, Forge: "HTTP 503"}, rule: HoldForge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rule, why := Hold(cfg, &tc.state, tc.in)
			if rule != tc.rule {
				t.Fatalf("Hold = %q (%s); want %q", rule, why, tc.rule)
			}
			if rule != "" && why == "" {
				t.Errorf("hold %s says no why", rule)
			}
			if !strings.Contains(why, tc.whyHas) {
				t.Errorf("hold %s says %q; want it to name %q", rule, why, tc.whyHas)
			}
		})
	}
}

// A CI failure on a PR its runs opened counts; a green one resets the
// count; a second failure in a row trips the stop once.
func TestRecordCI(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		results  []bool
		failures int
		tripped  []bool
	}{
		{name: "one failure", results: []bool{false}, failures: 1, tripped: []bool{false}},
		{name: "two in a row", results: []bool{false, false}, failures: 2, tripped: []bool{false, true}},
		{name: "a green between resets", results: []bool{false, true, false}, failures: 1, tripped: []bool{false, false, false}},
		{name: "a third reports no second trip", results: []bool{false, false, false}, failures: 3, tripped: []bool{false, true, false}},
		{name: "greens", results: []bool{true, true}, failures: 0, tripped: []bool{false, false}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var s State
			for i, pass := range tc.results {
				if got := RecordCI(DefaultConfig(), &s, pass); got != tc.tripped[i] {
					t.Errorf("result %d (pass %v): tripped %v; want %v", i, pass, got, tc.tripped[i])
				}
			}
			if s.Failures != tc.failures {
				t.Errorf("failures = %d; want %d", s.Failures, tc.failures)
			}
		})
	}
}

// Two runs on one branch share its PR: a lost run and its replacement both
// read the failing checks of the same commit, and that is one failure. A
// failure on a new commit of the PR is another.
func TestReconcileCountsPRsNotRuns(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		heads    []string
		failures int
	}{
		{name: "two runs, one PR and commit", heads: []string{"abc", "abc"}, failures: 1},
		{name: "a new commit fails again", heads: []string{"abc", "def"}, failures: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			d, _ := w.dispatcher(DefaultConfig())
			d.State = &State{}
			for _, head := range tc.heads {
				// Each run ends, then is read with the PR as it stood then.
				d.State.Runs = append(d.State.Runs, &Run{Issue: "ar-1", Session: "s1", Branch: "fix/ar-1",
					Started: w.now, Ended: w.now, Outcome: OutcomeFailed, Worktree: "/elsewhere"})
				w.forge.set("fix/ar-1", PR{Number: 7, URL: "https://example.com/pr/7", State: "OPEN", Checks: ChecksFail, Head: head})
				d.reconcile(t.Context())
				if last := d.State.Runs[len(d.State.Runs)-1]; last.CI != ChecksFail {
					t.Fatalf("CI %q; want %q", last.CI, ChecksFail)
				}
			}
			if d.State.Failures != tc.failures {
				t.Errorf("failures = %d; want %d", d.State.Failures, tc.failures)
			}
		})
	}
}

// Clear clears the stops that wait on a person, and lets an issue a run
// failed on be started again; a live run is left as it is.
func TestClear(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "task", "model:opus")
	d, _ := w.dispatcher(DefaultConfig())
	d.State = &State{Failures: 2, Stopped: HoldAuth, Runs: []*Run{
		{Issue: "ar-1", Session: "s1", Started: w.now, Ended: w.now, Outcome: OutcomeFailed, Worktree: "/elsewhere"},
		{Issue: "ar-9", Session: "s9", Started: w.now},
	}}
	if dec := d.judge(t.Context(), "ar-1", w.now); dec.Rule != RuleFailedBefore {
		t.Fatalf("before the clear: %+v", dec)
	}
	d.State.Clear()
	if d.State.Failures != 0 || d.State.Stopped != "" || d.State.Runs[1].Cleared {
		t.Errorf("after the clear: %+v, live run %+v", d.State, d.State.Runs[1])
	}
	if dec := d.judge(t.Context(), "ar-1", w.now); dec.Action != ActStart {
		t.Errorf("after the clear: %+v", dec)
	}
}

// How a run ended decides what it counts toward (design §6): an auth
// failure stops at once; a run that failed for its own reasons, or was
// refused before the harness started, is not a CI failure.
func TestRecordExit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		outcome  string
		stopped  string
		failures int
	}{
		{outcome: OutcomeOK},
		{outcome: OutcomeFailed},
		{outcome: OutcomeRefused},
		{outcome: OutcomeTimeout},
		{outcome: OutcomeStopped},
		{outcome: OutcomeAuth, stopped: HoldAuth},
	}
	for _, tc := range tests {
		t.Run(tc.outcome, func(t *testing.T) {
			t.Parallel()
			s := State{Failures: 1}
			RecordExit(&s, tc.outcome)
			if s.Stopped != tc.stopped || s.Failures != 1 {
				t.Errorf("after %s: stopped %q, failures %d; want %q and 1", tc.outcome, s.Stopped, s.Failures, tc.stopped)
			}
		})
	}
}

// The dispatcher reads the PR on a partial handoff's branch through gh: an
// open one holds the issue, and once it merges the issue is startable.
func TestJudgeReadsHandoffPR(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "task", "model:opus")
	w.tracker.set("ar-1", func(sr *proto.ShowResult) {
		sr.Handoff = &proto.Handoff{HandoffFields: proto.HandoffFields{State: "partial", Branch: "fix/ar-1"}}
	})
	w.forge.set("fix/ar-1", PR{Number: 7, State: "OPEN"})
	d, _ := w.dispatcher(DefaultConfig())
	if dec := d.judge(t.Context(), "ar-1", w.now); dec.Rule != RuleAwaitingReview {
		t.Fatalf("open PR: %+v", dec)
	}
	w.forge.set("fix/ar-1", PR{Number: 7, State: "MERGED"})
	if dec := d.judge(t.Context(), "ar-1", w.now); dec.Action != ActStart {
		t.Errorf("merged PR: %+v", dec)
	}
}
