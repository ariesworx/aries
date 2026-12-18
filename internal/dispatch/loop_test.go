package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/agenttel"
	"github.com/ariesworx/aries/internal/brief"
	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/modellabels"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/version"
)

// A dry run judges every ready issue and says what it would start, skip
// (with the rule) and queue, and claims, makes, launches, posts and saves
// nothing.
func TestDryRunStartsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	w.tracker.add("ar-2", "bug", "model:sonnet", "human")
	w.tracker.add("ar-3", "epic", "model:opus")
	w.tracker.add("ar-4", "task")
	w.tracker.add("ar-5", "task", "model:haiku")
	w.tracker.add("ar-6", "task", "model:opus")
	w.slots.held = 2 // two of four slots are others'
	cfg := DefaultConfig()
	cfg.DryRun = true
	d, l := w.dispatcher(cfg)
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	if got := w.calls.all(); len(got) != 0 {
		t.Errorf("a dry run asked the stand-ins %q", got)
	}
	if len(l.sessions()) != 0 || w.saved.Load() != 0 || len(d.State.Runs) != 0 {
		t.Errorf("a dry run launched %d, saved %d times, recorded %d runs", len(l.sessions()), w.saved.Load(), len(d.State.Runs))
	}
	out := w.out.String()
	for _, want := range []string{
		"wake start",
		"would start ar-1 (model opus)",
		"skip ar-2 [human]: ",
		"skip ar-3 [epic]: ",
		"skip ar-4 [no-model]: ",
		"would start ar-5 (model haiku)",
		"queue ar-6 (model opus) [slots]: ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run's output lacks %q:\n%s", want, out)
		}
	}
	// The log is a record of what happened, and a dry run makes nothing
	// happen: it writes no line, not even a marked one.
	if w.log.String() != "" {
		t.Errorf("a dry run wrote to the log:\n%s", w.log.String())
	}
}

// A filter reaches the issues past the first twenty of ready, and the
// dry run says how many ready issues it judged.
func TestDryRunJudgesEveryReadyIssue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		total   int
		matchAt int // 1-based place of the one Haiku issue, 0 for none
		limit   int // 0 takes the default
		want    []string
		not     []string
	}{
		{name: "match on the first page", total: 25, matchAt: 3,
			want: []string{"would start ar-3 (model haiku)", "judged 25 ready issues"}},
		{name: "match on the second page", total: 25, matchAt: 23,
			want: []string{"would start ar-23 (model haiku)", "judged 25 ready issues"}},
		{name: "no match", total: 25,
			want: []string{"judged 25 ready issues"}, not: []string{"would start"}},
		{name: "no ready issue", total: 0, want: []string{"judged 0 ready issues"}},
		{name: "past the limit one wake reads", total: 25, matchAt: 23, limit: 20,
			want: []string{"judged 20 ready issues (the most a wake reads)"}, not: []string{"would start"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			for i := 1; i <= tc.total; i++ {
				label := "model:sonnet"
				if i == tc.matchAt {
					label = "model:haiku"
				}
				w.tracker.add(fmt.Sprintf("ar-%d", i), "task", label)
			}
			cfg := DefaultConfig()
			cfg.DryRun = true
			cfg.Filter = Filter{Models: []string{"haiku"}}
			if tc.limit > 0 {
				cfg.ReadyLimit = tc.limit
			}
			d, _ := w.dispatcher(cfg)
			if err := d.Wake(t.Context(), WakeStart); err != nil {
				t.Fatal(err)
			}
			out := w.out.String()
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("the output lacks %q:\n%s", want, out)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(out, not) {
					t.Errorf("the output has %q:\n%s", not, out)
				}
			}
		})
	}
}

// A dry run says what holds it, and judges nothing it could not start.
func TestDryRunSaysWhatHolds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	w.tracker.opus = DefaultConfig().OpusCap + 5
	cfg := DefaultConfig()
	cfg.DryRun = true
	d, _ := w.dispatcher(cfg)
	if err := d.Wake(t.Context(), WakeTimer); err != nil {
		t.Fatal(err)
	}
	out := w.out.String()
	if !strings.Contains(out, "hold [budget]: ") || strings.Contains(out, "would start") {
		t.Errorf("past the cap, the dry run printed:\n%s", out)
	}
}

// A run's environment carries the Postgres the dispatcher found first on
// PATH, and ARIES_REQUIRE_POSTGRES=1, so a test that needs Postgres fails
// instead of skipping (aries-xphid6sx).
func TestRunEnvCarriesPostgres(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	d.FindPostgres = func() string { return "/opt/pg/bin" }
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	sp := l.spec(l.sessions()[0])
	for _, want := range []string{"PATH=/opt/pg/bin" + string(os.PathListSeparator) + "/usr/bin", "ARIES_REQUIRE_POSTGRES=1"} {
		if !slices.Contains(sp.Env, want) {
			t.Errorf("the run's environment lacks %s:\n%s", want, strings.Join(sp.Env, "\n"))
		}
	}
	if strings.Contains(sp.Brief, NoPostgresNote) {
		t.Errorf("the brief carries the no-Postgres note though Postgres was found")
	}
}

// A run is launched under its principal's run-slot lock, at the
// configured capacity, and a dispatcher given none panics before it
// claims anything.
func TestRunTakesItsPrincipalsLock(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	cfg := DefaultConfig()
	cfg.Capacity = 3
	d, l := w.dispatcher(cfg)
	d.RunsLock = "dispatch/runs/bob"
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	if got := l.sessions(); len(got) != 1 {
		t.Fatalf("launched %d runs; want 1", len(got))
	}
	if sp := l.spec(l.sessions()[0]); sp.Lock != "dispatch/runs/bob" || sp.Capacity != 3 {
		t.Errorf("the run's lock = %q at %d; want dispatch/runs/bob at 3", sp.Lock, sp.Capacity)
	}

	w2 := newWorld(t)
	w2.tracker.add("ar-1", "feature", "model:opus")
	d2, l2 := w2.dispatcher(DefaultConfig())
	d2.RunsLock = ""
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Wake with no run-slot lock did not panic")
			}
		}()
		_ = d2.Wake(t.Context(), WakeStart)
	}()
	if got := l2.sessions(); len(got) != 0 {
		t.Errorf("a dispatcher with no run-slot lock launched %d runs", len(got))
	}
	if calls := w2.calls.all(); len(calls) != 0 {
		t.Errorf("a dispatcher with no run-slot lock claimed or made something: %v", calls)
	}
}

// With no Postgres the run still starts, with a note in its brief and
// ARIES_REQUIRE_POSTGRES=1 and its PATH unchanged, and the dispatcher says
// so.
func TestRunWithoutPostgresStartsWithANote(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	d.FindPostgres = func() string { return "" }
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	sessions := l.sessions()
	if len(sessions) != 1 {
		t.Fatalf("launched %d runs; want 1", len(sessions))
	}
	sp := l.spec(sessions[0])
	if !strings.Contains(sp.Brief, NoPostgresNote) {
		t.Errorf("the brief lacks the note:\n%s", sp.Brief)
	}
	for _, want := range []string{"PATH=/usr/bin", "ARIES_REQUIRE_POSTGRES=1"} {
		if !slices.Contains(sp.Env, want) {
			t.Errorf("the run's environment lacks %s", want)
		}
	}
	if !strings.Contains(w.out.String(), "no Postgres found for ar-1") {
		t.Errorf("the dispatcher did not say so:\n%s", w.out.String())
	}
}

// FindPostgres looks where scripts/install-postgres.sh puts it.
func TestFindPostgres(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := []string{"HOME=" + home, "ARIES_POSTGRES_PACKAGED=" + filepath.Join(home, "none")}
	if got := FindPostgres(env); got != "" {
		t.Fatalf("found %q in an empty home", got)
	}
	bin := filepath.Join(home, ".cache", "aries", "postgres-"+version.Postgres, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"postgres", "initdb"} {
		if err := os.WriteFile(filepath.Join(bin, p), []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // a stand-in program must be executable
			t.Fatal(err)
		}
	}
	if got := FindPostgres(env); got != bin {
		t.Errorf("FindPostgres = %q; want %q", got, bin)
	}
}

// A run is started with the model id the project's table gives its
// label, not the built-in table's (design §4, As built: model labels),
// and that table is the one at the commit the wake pinned, which the
// run's worktree is made from: not the one read at start (ar-h4nr66as).
func TestStartUsesTheTablesModel(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:big")
	d, l := w.dispatcher(DefaultConfig())
	tb, err := modellabels.Parse([]byte("version: 1\nlabels:\n  big: {harness: claude-code, model: example-stale-1}\n"))
	if err != nil {
		t.Fatal(err)
	}
	d.Models = tb
	w.git.head = strings.Repeat("ab", 20)
	w.git.models = []byte("version: 1\nlabels:\n  big: {harness: claude-code, model: example-big-2}\n")
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	ss := l.sessions()
	if len(ss) != 1 {
		t.Fatalf("launched %d runs; want 1: %q\n%s", len(ss), w.calls.all(), w.out.String())
	}
	if sp := l.spec(ss[0]); sp.Model != "example-big-2" {
		t.Errorf("spec model = %q; want the pinned table's id", sp.Model)
	}
	if got := w.git.addedAt[filepath.Join(d.Worktrees, "ar-1")]; got != w.git.head {
		t.Errorf("the worktree was made from %q; want the pin %s", got, w.git.head)
	}
	if w.git.pins != 1 {
		t.Errorf("the wake read %d pins; want one, for the sweep and every start", w.git.pins)
	}
}

// A wake whose pin cannot be read from origin's server, or whose pinned
// model labels cannot be used, starts no run and claims nothing: no
// local ref stands in (ar-h4nr66as).
func TestNoPinNoStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(g *fakeGit)
		want string
	}{
		{"origin away", func(g *fakeGit) {
			g.failPin = errors.New("origin could not be reached (\"git ls-remote: Connection refused\")")
		}, "origin could not be reached"},
		{"labels malformed", func(g *fakeGit) { g.models = []byte("version: 1\nlables: {}\n") }, modellabels.File + " at main@"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.tracker.add("ar-1", "feature", "model:opus")
			d, l := w.dispatcher(DefaultConfig())
			tc.set(w.git)
			if err := d.Wake(t.Context(), WakeStart); err != nil {
				t.Fatal(err)
			}
			if n := len(l.sessions()); n != 0 {
				t.Errorf("launched %d runs; want none", n)
			}
			for _, c := range w.calls.all() {
				if strings.HasPrefix(c, "start ") || strings.HasPrefix(c, "worktree ") {
					t.Errorf("called %q with no pin", c)
				}
			}
			if d.State.Hold != HoldOrigin || !strings.Contains(d.State.HoldWhy, tc.want) {
				t.Errorf("hold = %q: %q; want %s naming %q", d.State.Hold, d.State.HoldWhy, HoldOrigin, tc.want)
			}
		})
	}
}

// The dispatcher claims an issue under the run's session before it makes
// the worktree, launches the run in it and posts the brief (design §4,
// §7). The run gets the session and the key in its environment, and the
// brief on stdin, not in its environment or argv.
func TestStartClaimsBeforeLaunch(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	sessions := l.sessions()
	if len(sessions) != 1 {
		t.Fatalf("launched %d runs; want 1: %q", len(sessions), w.calls.all())
	}
	s := sessions[0]
	start, add, launch, posted := w.calls.index("start ar-1 "+s+" 10m0s"), w.calls.index("worktree add "), w.calls.index("launch ar-1 "+s), w.calls.index("brief ar-1 "+s)
	if start < 0 || add < start || launch < add || posted < launch {
		t.Fatalf("want start, worktree, launch, brief in order; got %q", w.calls.all())
	}
	sp := l.spec(s)
	if sp.Model != "claude-opus-5-5" || sp.Dir != "/repo/.aries-dispatch/worktrees/ar-1" || sp.Branch != "feature/ar-1-title" {
		t.Errorf("spec = %+v", sp)
	}
	env := strings.Join(sp.Env, "\n")
	for _, want := range []string{"ARIES_SESSION=" + s, "ANTHROPIC_API_KEY=sk-test-not-a-key", "PATH=/usr/bin",
		"GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly"} {
		if !slices.Contains(sp.Env, want) {
			t.Errorf("the run's environment lacks %s:\n%s", want, env)
		}
	}
	for _, gone := range []string{"ARIES_SESSION=outer", "outer-key", "CLAUDE_CODE_SESSION_ID", "CLAUDECODE"} {
		if strings.Contains(env, gone) {
			t.Errorf("the run's environment keeps %s:\n%s", gone, env)
		}
	}
	if strings.Contains(env, "Body of") || !strings.Contains(sp.Brief, "Body of ar-1") {
		t.Errorf("the brief is not on stdin alone")
	}
	comment := w.tracker.comments["ar-1"][0]
	first, rest, _ := strings.Cut(comment, "\n")
	if first != "brief: harness=claude-code model=claude-opus-5-5 effort=default session="+s+" template="+d.Template.Name() || strings.TrimPrefix(rest, "\n") != sp.Brief {
		t.Errorf("the brief: comment is\n%s\nfor the brief\n%s", comment, sp.Brief)
	}
	// The comment parses as aries outcome reads it, with every field
	// filled (aries-pk72yzeh), and the log's hash is the record's.
	rec, text, ok := brief.ParseComment(comment)
	if !ok || rec != (brief.Record{Harness: "claude-code", Model: "claude-opus-5-5", Effort: "default", Session: s, Template: d.Template.Name()}) {
		t.Errorf("the comment parses to %+v", rec)
	}
	var logged struct {
		Event string `json:"event"`
		Brief string `json:"brief_sha256"`
	}
	for l := range strings.SplitSeq(w.log.String(), "\n") {
		if json.Unmarshal([]byte(l), &logged) == nil && logged.Event == "start" {
			break
		}
	}
	if logged.Brief == "" || logged.Brief != brief.Hash(text) {
		t.Errorf("the log's brief hash %q is not the record's %q", logged.Brief, brief.Hash(text))
	}
	if strings.Contains(comment, "sk-test") {
		t.Error("the brief: comment holds the key")
	}
	if len(d.State.Runs) != 1 || d.State.Runs[0].Session != s || d.State.Runs[0].PID == 0 || w.saved.Load() == 0 {
		t.Errorf("state = %+v, saved %d", d.State.Runs, w.saved.Load())
	}
}

// A second dispatcher that read the issue before the first claimed it is
// refused the claim and moves on to the next issue; no issue is launched
// twice.
func TestSecondDispatcherRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	w.tracker.add("ar-2", "feature", "model:opus")
	d1, l1 := w.dispatcher(DefaultConfig())
	if err := d1.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	w.tracker.add("ar-3", "feature", "model:opus")
	w.tracker.mu.Lock()
	w.tracker.stale = true
	w.tracker.mu.Unlock()
	// Ready and show read before the first dispatcher's starts.
	d2, l2 := w.dispatcher(DefaultConfig())
	d2.Tracker = staleReady{w.tracker, []string{"ar-1", "ar-2", "ar-3"}}
	if err := d2.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	if n := len(l1.sessions()); n != 2 {
		t.Errorf("the first dispatcher launched %d; want 2", n)
	}
	if got := l2.sessions(); len(got) != 1 || l2.spec(got[0]).Issue != "ar-3" {
		t.Errorf("the second dispatcher launched %q; want ar-3 alone", got)
	}
	for _, id := range []string{"ar-1", "ar-2", "ar-3"} {
		if n := w.calls.count("launch " + id + " "); n != 1 {
			t.Errorf("%s launched %d times", id, n)
		}
	}
	out := w.out.String()
	if !strings.Contains(out, "skip ar-1 [held]: ") || !strings.Contains(out, "skip ar-2 [held]: ") {
		t.Errorf("the second dispatcher did not say it was refused:\n%s", out)
	}
}

// staleReady is a tracker whose ready is the list given, as read before
// another dispatcher's claims.
type staleReady struct {
	*fakeTracker
	ids []string
}

func (s staleReady) Ready(context.Context, int) ([]proto.Summary, error) {
	var out []proto.Summary
	for _, id := range s.ids {
		out = append(out, proto.Summary{ID: id, Status: "open"})
	}
	return out, nil
}

// Two dispatchers waking at once, over and over, never launch one issue
// twice, never run more than the lock's capacity between them, and never
// leave a claim behind a launch the lock refused.
func TestConcurrentDispatchers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for i := range 12 {
		w.tracker.add(fmt.Sprintf("ar-%02d", i), "task", "model:sonnet")
	}
	w.tracker.mu.Lock()
	w.tracker.stale = true
	w.tracker.mu.Unlock()
	var ds []*Dispatcher
	var ls []*fakeLauncher
	for range 2 {
		d, l := w.dispatcher(DefaultConfig())
		ds, ls = append(ds, d), append(ls, l)
	}
	ctx := t.Context()
	var wg sync.WaitGroup
	for _, d := range ds {
		wg.Go(func() {
			for range 5 {
				if err := d.Wake(ctx, WakeTimer); err != nil {
					t.Error(err)
				}
				d.reapReady(ctx)
			}
		})
	}
	wg.Wait()
	for _, d := range ds {
		d.reapReady(ctx)
	}
	launched := map[string]int{}
	live := 0
	for _, l := range ls {
		for _, s := range l.sessions() {
			sp := l.spec(s)
			if p := l.proc(s); p.slots != nil && p.live() {
				launched[sp.Issue]++
				live++
				if got := w.tracker.claim(sp.Issue); got != s {
					t.Errorf("%s runs in session %s but %q holds its claim", sp.Issue, s, got)
				}
			}
		}
	}
	for id, n := range launched {
		if n > 1 {
			t.Errorf("%s runs %d times", id, n)
		}
	}
	if w.slots.max > w.slots.capacity || live != w.slots.capacity {
		t.Errorf("at most %d ran at once and %d run now; want %d at most and now", w.slots.max, live, w.slots.capacity)
	}
	w.tracker.mu.Lock()
	defer w.tracker.mu.Unlock()
	if len(w.tracker.claims) != live {
		t.Errorf("%d claims for %d live runs: %v", len(w.tracker.claims), live, w.tracker.claims)
	}
}

// A launch that fails releases the claim with a handoff saying why
// (design §4), and the next issue is tried.
func TestLaunchFailureReleases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(*world, *fakeLauncher)
		why   string
	}{
		{name: "worktree", setup: func(w *world, _ *fakeLauncher) { w.git.failAdd = errors.New("fatal: a branch named x already exists") }, why: "worktree"},
		{name: "launch", setup: func(_ *world, l *fakeLauncher) { l.fail = errors.New("exec: claude: not found") }, why: "launch"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.tracker.add("ar-1", "feature", "model:opus")
			d, l := w.dispatcher(DefaultConfig())
			tc.setup(w, l)
			if err := d.Wake(t.Context(), WakeStart); err != nil {
				t.Fatal(err)
			}
			if w.tracker.claim("ar-1") != "" {
				t.Errorf("the claim was kept: %q", w.calls.all())
			}
			h := w.calls.index("handoff ar-1 ")
			if h < 0 || !strings.Contains(w.calls.all()[h], "release=true") || !strings.Contains(w.calls.all()[h], tc.why) {
				t.Errorf("no releasing handoff saying %s: %q", tc.why, w.calls.all())
			}
			if !strings.Contains(w.out.String(), "skip ar-1 [launch]: ") {
				t.Errorf("output:\n%s", w.out.String())
			}
			if len(d.State.Runs) != 0 {
				t.Errorf("a run that never started is recorded: %+v", d.State.Runs[0])
			}
		})
	}
}

// A launch the lock refused (another dispatcher took the slot) ends the
// run at once; its claim is released, and it counts toward no stop.
func TestLockRefusedReleases(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	w.slots.capacity = 0 // full by the time the run asks
	d.Tracker = freeSlots{w.tracker}
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	if len(l.sessions()) != 1 {
		t.Fatalf("launched %d", len(l.sessions()))
	}
	d.reapReady(t.Context())
	r := d.State.Runs[0]
	if r.Outcome != OutcomeRefused || r.Ended.IsZero() {
		t.Errorf("run = %+v", r)
	}
	if w.tracker.claim("ar-1") != "" || d.State.Failures != 0 || d.State.Stopped != "" {
		t.Errorf("claim %q, failures %d, stopped %q", w.tracker.claim("ar-1"), d.State.Failures, d.State.Stopped)
	}
}

// freeSlots reports every slot free, as a lock list read before another
// dispatcher's launch would.
type freeSlots struct{ *fakeTracker }

func (freeSlots) Slots(context.Context, string) (int, error) { return 0, nil }

// Past the day's cap the dispatcher starts nothing, says so once, and
// lets running runs end (design §6).
func TestBudgetStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	w.tracker.add("ar-2", "feature", "model:opus")
	w.tracker.opus = DefaultConfig().OpusCap
	for range 2 {
		if err := d.Wake(t.Context(), WakeTimer); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(l.sessions()); n != 1 {
		t.Errorf("launched %d past the cap; want only the first", n)
	}
	if w.calls.count("interrupt ") != 0 {
		t.Error("the budget stop interrupted a run")
	}
	if n := strings.Count(w.log.String(), `"event":"stop"`); n != 1 {
		t.Errorf("the stop was logged %d times; want once:\n%s", n, w.log.String())
	}
	if d.State.Budget.Output != DefaultConfig().OpusCap || d.State.Budget.Day != "2026-10-20" {
		t.Errorf("budget = %+v", d.State.Budget)
	}
	// A new UTC day starts again.
	w.now = w.now.Add(24 * time.Hour)
	w.tracker.opus = 0
	if err := d.Wake(t.Context(), WakeTimer); err != nil {
		t.Fatal(err)
	}
	if n := len(l.sessions()); n != 2 {
		t.Errorf("launched %d on the next day; want 2", n)
	}
}

// Two CI failures in a row on PRs its runs opened stop it; a green one
// between resets the count. Each PR's result counts once.
func TestTwoFailureStop(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		checks  []string
		stopped bool
	}{
		{name: "two in a row", checks: []string{ChecksFail, ChecksFail}, stopped: true},
		{name: "a green between", checks: []string{ChecksFail, ChecksPass, ChecksFail}, stopped: false},
		{name: "pending counts nothing", checks: []string{ChecksFail, ChecksPending}, stopped: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			for i := range tc.checks {
				w.tracker.add(fmt.Sprintf("ar-%d", i), "task", "model:opus")
			}
			d, l := w.dispatcher(DefaultConfig())
			ctx := t.Context()
			if err := d.Wake(ctx, WakeStart); err != nil {
				t.Fatal(err)
			}
			for i, c := range tc.checks {
				r := d.State.Runs[i]
				l.proc(r.Session).end(Exit{Code: 0, Outcome: OutcomeOK})
				d.reapReady(ctx)
				w.forge.set(r.Branch, PR{Number: 10 + i, URL: fmt.Sprintf("https://example.com/pr/%d", 10+i), State: "open", Checks: c})
				if err := d.Wake(ctx, WakeTimer); err != nil {
					t.Fatal(err)
				}
				// Read again: a result counts once.
				if err := d.Wake(ctx, WakeTimer); err != nil {
					t.Fatal(err)
				}
			}
			if got := d.State.Stopped == HoldFailures || d.State.Failures >= 2; got != tc.stopped {
				t.Fatalf("stopped = %v (failures %d); want %v", got, d.State.Failures, tc.stopped)
			}
			w.tracker.add("ar-next", "task", "model:opus")
			before := len(l.sessions())
			if err := d.Wake(ctx, WakeTimer); err != nil {
				t.Fatal(err)
			}
			if started := len(l.sessions()) > before; started == tc.stopped {
				t.Errorf("started more: %v; stopped %v\n%s", started, tc.stopped, w.out.String())
			}
		})
	}
}

// The first run that fails for auth stops the dispatcher at once (design
// §6): every later run would fail the same way.
func TestAuthStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	ctx := t.Context()
	if err := d.Wake(ctx, WakeStart); err != nil {
		t.Fatal(err)
	}
	r := d.State.Runs[0]
	l.proc(r.Session).end(Exit{Code: 1, Outcome: OutcomeAuth})
	d.reapReady(ctx)
	if d.State.Stopped != HoldAuth {
		t.Fatalf("stopped = %q", d.State.Stopped)
	}
	if w.tracker.claim("ar-1") != "" {
		t.Error("the claim of a run that failed for auth was kept")
	}
	w.tracker.add("ar-2", "feature", "model:opus")
	if err := d.Wake(ctx, WakeTimer); err != nil {
		t.Fatal(err)
	}
	if len(l.sessions()) != 1 || !strings.Contains(w.out.String(), "hold [auth]: ") {
		t.Errorf("after an auth failure:\n%s", w.out.String())
	}
}

// A forge that cannot be reached holds starts, counts toward neither the
// CI-failure stop nor the auth stop, and the dispatcher starts again by
// itself once it answers; checks whose runner never ran count as nothing.
func TestForgeOutage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "task", "model:opus")
	w.tracker.add("ar-2", "task", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	ctx := t.Context()
	if err := d.Wake(ctx, WakeStart); err != nil {
		t.Fatal(err)
	}
	if len(d.State.Runs) != 2 {
		t.Fatalf("started %d runs, want 2", len(d.State.Runs))
	}
	for _, r := range d.State.Runs {
		l.proc(r.Session).end(Exit{Code: 0, Outcome: OutcomeOK})
	}
	d.reapReady(ctx)
	w.forge.setDown(fmt.Errorf("gh pr view: %w", &forge.Unavailable{Op: "gh pr view", Err: errors.New("HTTP 503: Service Unavailable")}))
	w.tracker.add("ar-3", "task", "model:opus")
	d.State.Sweep.Due = true
	for range 3 {
		views, opens := w.forge.views.Load(), w.forge.opens.Load()
		if err := d.Wake(ctx, WakeTimer); err != nil {
			t.Fatal(err)
		}
		// Two ended runs' PRs, and a sweep due: the first read meets the
		// outage, and nothing more is asked of the forge in the wake.
		if v, o := w.forge.views.Load()-views, w.forge.opens.Load()-opens; v != 1 || o != 0 {
			t.Errorf("a wake with the forge down read %d PRs and listed the open ones %d times, want 1 and 0", v, o)
		}
	}
	if !d.State.Sweep.Due {
		t.Error("the sweep skipped for the outage is no longer due")
	}
	if n := len(l.sessions()); n != 2 {
		t.Errorf("started %d runs while the forge was down, want 2", n)
	}
	if !strings.Contains(w.out.String(), "hold ["+HoldForge+"]: ") || d.State.Hold != HoldForge {
		t.Errorf("hold %q; output:\n%s", d.State.Hold, w.out.String())
	}
	if d.State.Failures != 0 || d.State.Stopped != "" {
		t.Errorf("an outage counted: failures %d, stopped %q", d.State.Failures, d.State.Stopped)
	}

	// Back, with both PRs' checks never run: infra, which counts nothing.
	w.forge.setDown(nil)
	for i, r := range d.State.Runs {
		w.forge.set(r.Branch, PR{Number: 10 + i, URL: fmt.Sprintf("https://example.com/pr/%d", 10+i), State: "open", Checks: ChecksInfra})
	}
	if err := d.Wake(ctx, WakeTimer); err != nil {
		t.Fatal(err)
	}
	if d.State.Failures != 0 || d.State.Stopped != "" {
		t.Errorf("infra checks counted: failures %d, stopped %q", d.State.Failures, d.State.Stopped)
	}
	if n := len(l.sessions()); n != 3 {
		t.Errorf("started %d runs once the forge answered, want 3\n%s", n, w.out.String())
	}
	if d.State.Hold == HoldForge {
		t.Errorf("still held for the forge")
	}
}

// A run that ends without letting its claim go has it released with a
// handoff that says how it ended; one that handed off is left alone.
func TestRunEndReleasesClaim(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		exit     Exit
		handoff  bool // the run handed off itself, releasing the claim
		released bool
	}{
		{name: "failed holding the claim", exit: Exit{Code: 1, Outcome: OutcomeFailed}, released: true},
		{name: "ok holding the claim", exit: Exit{Code: 0, Outcome: OutcomeOK}, released: false},
		{name: "failed after its handoff", exit: Exit{Code: 1, Outcome: OutcomeFailed}, handoff: true, released: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.tracker.add("ar-1", "feature", "model:opus")
			d, l := w.dispatcher(DefaultConfig())
			ctx := t.Context()
			if err := d.Wake(ctx, WakeStart); err != nil {
				t.Fatal(err)
			}
			r := d.State.Runs[0]
			if tc.handoff {
				_ = w.tracker.Handoff(ctx, "ar-1", r.Session, "PR opened", true)
			}
			before := w.calls.count("handoff ")
			l.proc(r.Session).end(tc.exit)
			d.reapReady(ctx)
			got := w.calls.count("handoff ") > before
			if got != tc.released {
				t.Errorf("released = %v; want %v: %q", got, tc.released, w.calls.all())
			}
			if r.Ended.IsZero() || r.Outcome != tc.exit.Outcome || r.Code != tc.exit.Code {
				t.Errorf("run = %+v", r)
			}
		})
	}
}

// A run past its wall-clock limit is interrupted, and terminated if it
// has not ended after the grace (design §6). A stop --now does the same
// to every run at once.
func TestRunLimitAndStopNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	w.tracker.add("ar-2", "feature", "model:opus")
	cfg := DefaultConfig()
	cfg.Capacity = 1
	w.slots.capacity = 1
	d, l := w.dispatcher(cfg)
	ctx := t.Context()
	if err := d.Wake(ctx, WakeStart); err != nil {
		t.Fatal(err)
	}
	r := d.State.Runs[0]
	d.enforce(ctx)
	if w.calls.count("interrupt ") != 0 {
		t.Fatal("interrupted a run within its limit")
	}
	w.now = w.now.Add(cfg.RunLimit + time.Second)
	d.enforce(ctx)
	d.enforce(ctx)
	if w.calls.count("interrupt "+r.Session) != 1 || w.calls.count("terminate ") != 0 {
		t.Fatalf("at the limit: %q", w.calls.all())
	}
	w.now = w.now.Add(cfg.StopGrace + time.Second)
	d.enforce(ctx)
	if w.calls.count("terminate "+r.Session) != 1 {
		t.Fatalf("after the grace: %q", w.calls.all())
	}
	d.reapReady(ctx)
	if r.Outcome != OutcomeTimeout {
		t.Errorf("outcome = %q; want %q", r.Outcome, OutcomeTimeout)
	}

	// stop --now: interrupt every live run, start nothing.
	if err := d.Wake(ctx, WakeTimer); err != nil {
		t.Fatal(err)
	}
	r2 := d.State.Runs[1]
	l.proc(r2.Session).onInterrupt = &Exit{Code: 130, Outcome: OutcomeFailed}
	w.stop = StopNow
	d.enforce(ctx)
	d.reapReady(ctx)
	if w.calls.count("interrupt "+r2.Session) != 1 || r2.Outcome != OutcomeStopped {
		t.Errorf("stop --now: run %+v, calls %q", r2, w.calls.all())
	}
	if !d.Done() {
		t.Error("with a stop asked and no run live, the dispatcher is not done")
	}
}

// stop (without --now) starts nothing more and lets runs end: the
// dispatcher is done once the last has.
func TestStopDrain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	ctx := t.Context()
	if err := d.Wake(ctx, WakeStart); err != nil {
		t.Fatal(err)
	}
	w.tracker.add("ar-2", "feature", "model:opus")
	w.stop = StopDrain
	if err := d.Wake(ctx, WakeTimer); err != nil {
		t.Fatal(err)
	}
	d.enforce(ctx)
	if len(l.sessions()) != 1 || w.calls.count("interrupt ") != 0 || d.Done() {
		t.Fatalf("draining: launched %d, %q, done %v", len(l.sessions()), w.calls.all(), d.Done())
	}
	l.proc(d.State.Runs[0].Session).end(Exit{Outcome: OutcomeOK})
	d.reapReady(ctx)
	if !d.Done() {
		t.Error("drained, the dispatcher is not done")
	}
}

// The pause lock stops every dispatcher starting work (design §12), and
// a server it cannot reach starts nothing either.
func TestPauseAndUnreachable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(*fakeTracker)
		rule string
	}{
		{name: "pause", set: func(f *fakeTracker) { f.paused = true }, rule: HoldPause},
		{name: "unreachable", set: func(f *fakeTracker) { f.down = true }, rule: HoldUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.tracker.add("ar-1", "feature", "model:opus")
			tc.set(w.tracker)
			d, l := w.dispatcher(DefaultConfig())
			if err := d.Wake(t.Context(), WakeStart); err != nil {
				t.Fatal(err)
			}
			if len(l.sessions()) != 0 || !strings.Contains(w.out.String(), "hold ["+tc.rule+"]: ") {
				t.Errorf("launched %d:\n%s", len(l.sessions()), w.out.String())
			}
		})
	}
}

// Cleanup on close (design §9): only an ended run of its own whose issue
// is closed; the worktree without --force, the branch only when its PR
// merged; a dirty worktree is left and reported.
func TestCleanup(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		status   string
		pr       *PR
		dirty    bool
		pushed   bool
		live     bool
		removed  bool
		branch   bool
		reported string
	}{
		{name: "closed and merged", status: "closed", pr: &PR{State: "merged"}, removed: true, branch: true},
		{name: "closed, PR not merged", status: "closed", pr: &PR{State: "closed"}, removed: true},
		{name: "closed, no PR", status: "closed", removed: true},
		{name: "closed, no PR, pushed", status: "closed", pushed: true, removed: true, branch: true},
		{name: "closed, PR open, pushed", status: "closed", pr: &PR{State: "open"}, pushed: true, removed: true, branch: true},
		{name: "open", status: "in_progress", pr: &PR{State: "merged"}},
		{name: "a live run", status: "closed", pr: &PR{State: "merged"}, live: true},
		{name: "dirty", status: "closed", pr: &PR{State: "merged"}, dirty: true, reported: "left"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.tracker.add("ar-1", "feature", "model:opus")
			d, l := w.dispatcher(DefaultConfig())
			ctx := t.Context()
			if err := d.Wake(ctx, WakeStart); err != nil {
				t.Fatal(err)
			}
			r := d.State.Runs[0]
			if !tc.live {
				l.proc(r.Session).end(Exit{Outcome: OutcomeOK})
				d.reapReady(ctx)
			}
			w.tracker.set("ar-1", func(sr *proto.ShowResult) { sr.Issue.Status = tc.status })
			if tc.pr != nil {
				w.forge.set(r.Branch, *tc.pr)
			}
			w.git.dirty[r.Worktree] = tc.dirty
			w.git.pushed[r.Branch] = tc.pushed
			if err := d.Wake(ctx, WakeTimer); err != nil {
				t.Fatal(err)
			}
			removed := w.calls.count("worktree remove "+r.Worktree) > 0 && !tc.dirty
			if removed != tc.removed {
				t.Errorf("removed = %v; want %v: %q", removed, tc.removed, w.calls.all())
			}
			if got := w.calls.count("branch delete "+r.Branch) > 0; got != tc.branch {
				t.Errorf("branch deleted = %v; want %v", got, tc.branch)
			}
			if r.Cleaned != tc.removed {
				t.Errorf("cleaned = %v", r.Cleaned)
			}
			if tc.reported != "" && !strings.Contains(w.out.String(), tc.reported) {
				t.Errorf("not reported:\n%s", w.out.String())
			}
			// Once cleaned, never again.
			n := w.calls.count("worktree remove ")
			if err := d.Wake(ctx, WakeTimer); err != nil {
				t.Fatal(err)
			}
			if tc.removed && w.calls.count("worktree remove ") != n {
				t.Error("cleaned twice")
			}
		})
	}
}

// A branch whose PR was not merged when the worktree went stays pending: it
// is deleted at a later wake, once the PR shows merged, and said once.
func TestCleanupBranchPending(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	ctx := t.Context()
	if err := d.Wake(ctx, WakeStart); err != nil {
		t.Fatal(err)
	}
	r := d.State.Runs[0]
	l.proc(r.Session).end(Exit{Outcome: OutcomeOK})
	d.reapReady(ctx)
	w.tracker.set("ar-1", func(sr *proto.ShowResult) { sr.Issue.Status = "closed" })
	w.forge.set(r.Branch, PR{State: "open"})
	for range 2 {
		if err := d.Wake(ctx, WakeTimer); err != nil {
			t.Fatal(err)
		}
	}
	if !r.Cleaned || r.BranchDone || w.calls.count("branch delete "+r.Branch) != 0 {
		t.Fatalf("cleaned %v, branch done %v: %q", r.Cleaned, r.BranchDone, w.calls.all())
	}
	w.forge.set(r.Branch, PR{State: "merged"})
	for range 2 {
		if err := d.Wake(ctx, WakeTimer); err != nil {
			t.Fatal(err)
		}
	}
	if !r.BranchDone || w.calls.count("branch delete "+r.Branch) != 1 || w.calls.count("worktree remove ") != 1 {
		t.Errorf("branch done %v: %q", r.BranchDone, w.calls.all())
	}
	if n := strings.Count(w.out.String(), "deleted ar-1's branch"); n != 1 {
		t.Errorf("said %d times:\n%s", n, w.out.String())
	}
}

// Cleanup never touches a worktree outside its own directory, whatever
// the state file says.
func TestCleanupOnlyItsOwn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	w.tracker.set("ar-1", func(sr *proto.ShowResult) { sr.Issue.Status = "closed" })
	d, _ := w.dispatcher(DefaultConfig())
	d.State.Runs = []*Run{{Issue: "ar-1", Session: "s", Worktree: "/repo/.claude/worktrees/ar-1", Branch: "b",
		Started: w.now, Ended: w.now, Outcome: OutcomeOK}}
	if err := d.Wake(t.Context(), WakeTimer); err != nil {
		t.Fatal(err)
	}
	if w.calls.count("worktree remove ") != 0 {
		t.Errorf("removed a foreign worktree: %q", w.calls.all())
	}
}

// On restart it adopts runs whose process still runs in their session and
// marks the rest ended (design §9); an adopted run's issue is not started
// again.
func TestAdopt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	w.tracker.add("ar-2", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	d.State.Runs = []*Run{
		{Issue: "ar-1", Session: "s1", PID: 41, Worktree: "/repo/.aries-dispatch/worktrees/ar-1", Started: w.now},
		{Issue: "ar-2", Session: "s2", PID: 42, Worktree: "/repo/.aries-dispatch/worktrees/ar-2", Started: w.now},
	}
	w.tracker.claims["ar-1"] = "s1"
	l.alive["s1"] = 41
	d.Adopt(t.Context())
	if !d.State.Runs[0].Ended.IsZero() || d.State.Runs[1].Ended.IsZero() || d.State.Runs[1].Outcome != OutcomeLost {
		t.Fatalf("runs = %+v %+v", d.State.Runs[0], d.State.Runs[1])
	}
	w.tracker.set("ar-1", func(sr *proto.ShowResult) { sr.Issue.Status = "open" })
	w.tracker.claims = map[string]string{}
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	if n := w.calls.count("launch ar-1 "); n != 0 {
		t.Errorf("started ar-1 again while its adopted run lives")
	}
	if n := w.calls.count("launch ar-2 "); n != 1 {
		t.Errorf("did not start ar-2, whose run ended: %q", w.calls.all())
	}
}

// With an agent-metrics endpoint, a run exports Claude Code's metrics to
// it, tagged with its issue and as headless; the dispatcher's own
// CLAUDE_CODE_ variables still do not pass; with none, nothing is set.
func TestRunEnvAgentTelemetry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d, _ := w.dispatcher(DefaultConfig())
	env := d.runEnv("s-1", "ar-1", "")
	if slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, "OTEL_") || strings.HasPrefix(kv, "CLAUDE_CODE_ENABLE")
	}) {
		t.Errorf("no endpoint, but telemetry is set: %q", env)
	}
	d.AgentOTLP = "http://127.0.0.1:4318"
	env = d.runEnv("s-1", "ar-1", "")
	for _, want := range []string{"CLAUDE_CODE_ENABLE_TELEMETRY=1", "OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318",
		"OTEL_RESOURCE_ATTRIBUTES=service.name=aries-agents,aries.path=headless,aries.issue=ar-1"} {
		if !slices.Contains(env, want) {
			t.Errorf("the run's environment lacks %s: %q", want, env)
		}
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "OTEL_LOG_") || strings.Contains(kv, "CLAUDE_CODE_SESSION_ID") {
			t.Errorf("the run's environment has %s", kv)
		}
	}
}

// A run goes to the provider and the model its label names, with the
// dispatcher's key (ar-ffdzw3as): no variable of the person's shell that
// moves Claude Code's endpoint, credentials or model reaches it, those of
// Claude Code's environment-variable reference among them (read 6 December
// 2026), and the dispatcher's own key is the only ANTHROPIC_ variable it has.
func TestRunEnvDropsEndpointAndModelVariables(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d, _ := w.dispatcher(DefaultConfig())
	dropped := []string{
		"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
		"ANTHROPIC_DEFAULT_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL",
		"ANTHROPIC_DEFAULT_OPUS_MODEL_NAME", "ANTHROPIC_CUSTOM_MODEL_OPTION", "ANTHROPIC_CUSTOM_HEADERS",
		"ANTHROPIC_BETAS", "ANTHROPIC_BEDROCK_BASE_URL", "ANTHROPIC_BEDROCK_MANTLE_BASE_URL",
		"ANTHROPIC_AWS_BASE_URL", "ANTHROPIC_AWS_API_KEY", "ANTHROPIC_AWS_WORKSPACE_ID",
		"ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_VERTEX_PROJECT_ID", "ANTHROPIC_GOOGLE_CLOUD_BASE_URL",
		"ANTHROPIC_FOUNDRY_BASE_URL", "ANTHROPIC_FOUNDRY_RESOURCE", "ANTHROPIC_FOUNDRY_API_KEY",
		"ANTHROPIC_FOUNDRY_AUTH_TOKEN", "ANTHROPIC_PROFILE", "ANTHROPIC_FEDERATION_RULE_ID",
		"ANTHROPIC_ORGANIZATION_ID", "ANTHROPIC_WORKSPACE_ID", "ANTHROPIC_SOME_LATER_VARIABLE",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
		"CLAUDE_CODE_SUBAGENT_MODEL", "CLAUDE_CODE_OAUTH_TOKEN",
	}
	d.Environ = []string{"PATH=/usr/bin", "HOME=/home/alice", "ANTHROPIC_API_KEY=outer-key"}
	for _, k := range dropped {
		d.Environ = append(d.Environ, k+"=from-the-shell")
	}
	env := d.runEnv("s-1", "ar-1", "")
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if slices.Contains(dropped, k) || strings.Contains(kv, "from-the-shell") || strings.Contains(kv, "outer-key") {
			t.Errorf("the run's environment keeps %s", k)
		}
		if strings.HasPrefix(k, "ANTHROPIC_") && kv != "ANTHROPIC_API_KEY="+d.Key {
			t.Errorf("the run's environment has %s, which is not the dispatcher's key", k)
		}
	}
	for _, want := range []string{"PATH=/usr/bin", "HOME=/home/alice", "ANTHROPIC_API_KEY=" + d.Key} {
		if !slices.Contains(env, want) {
			t.Errorf("the run's environment lacks %s: %q", want, env)
		}
	}
}

// A dispatched run gets none of gh's token variables from the
// dispatcher's environment (ar-qeuzucwc), so that a worker cannot read
// them; its gh uses gh's stored sign-in. gh's other settings pass.
func TestRunEnvDropsGHTokens(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	d.Environ = []string{"PATH=/usr/bin", "HOME=/home/alice", "GH_HOST=git.example.com", "GH_CONFIG_DIR=/home/alice/.config/gh"}
	for _, k := range ghTokenVars {
		d.Environ = append(d.Environ, k+"=from-the-shell")
	}
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	sessions := l.sessions()
	if len(sessions) != 1 {
		t.Fatalf("launched %d runs; want 1", len(sessions))
	}
	env := l.spec(sessions[0]).Env
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, k+"=") }) {
			t.Errorf("the run's environment has %s", k)
		}
	}
	if slices.ContainsFunc(env, func(kv string) bool { return strings.Contains(kv, "from-the-shell") }) {
		t.Errorf("the run's environment keeps a token: %q", env)
	}
	for _, want := range []string{"GH_HOST=git.example.com", "GH_CONFIG_DIR=/home/alice/.config/gh"} {
		if !slices.Contains(env, want) {
			t.Errorf("the run's environment lacks %s: %q", want, env)
		}
	}
}

// A run exports no content (ar-iy5q6555): no variable of agenttel's
// ContentVars, and no OTEL_ variable, from the dispatcher's environment
// reaches it, so that its only telemetry settings are agenttel.Env's,
// with an agent-metrics endpoint and without one.
func TestRunEnvDropsTelemetryVariables(t *testing.T) {
	t.Parallel()
	inherited := slices.Clone(agenttel.ContentVars)
	inherited = append(inherited,
		"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_LOGS_EXPORTER", "OTEL_METRICS_EXPORTER",
		"OTEL_RESOURCE_ATTRIBUTES", "OTEL_SERVICE_NAME", "OTEL_SOME_LATER_VARIABLE",
		// Read by Claude Code without an OTEL_ prefix (ar-i2fxody6).
		"ENABLE_ENHANCED_TELEMETRY_BETA", "ANT_OTEL_EXPORTER_OTLP_ENDPOINT", "ANT_OTEL_EXPORTER_OTLP_HEADERS",
		"ANT_OTEL_LOGS_EXPORTER", "ANT_CLAUDE_CODE_METRICS_ENDPOINT", "CCR_MANAGED_OTLP_HEADERS")
	for _, tc := range []struct {
		name, endpoint string
	}{
		{"no endpoint", ""},
		{"endpoint", "http://127.0.0.1:4318"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d, _ := newWorld(t).dispatcher(DefaultConfig())
			d.AgentOTLP = tc.endpoint
			d.Environ = []string{"PATH=/usr/bin", "HOME=/home/alice"}
			for _, k := range inherited {
				d.Environ = append(d.Environ, k+"=from-the-shell")
			}
			want := agenttel.Env(tc.endpoint, agenttel.PathHeadless, "ar-1")
			env := d.runEnv("s-1", "ar-1", "")
			for _, kv := range env {
				k, _, _ := strings.Cut(kv, "=")
				if strings.Contains(kv, "from-the-shell") {
					t.Errorf("the run's environment keeps %s from the dispatcher's", k)
				}
				if slices.Contains(agenttel.ContentVars, k) {
					t.Errorf("the run's environment has %s, which exports content", k)
				}
				if slices.Contains(agenttel.Vars, k) && !slices.Contains(want, kv) {
					t.Errorf("the run's environment has %s, which is not agenttel.Env's", kv)
				}
				if strings.HasPrefix(k, "OTEL_") && !slices.Contains(want, kv) {
					t.Errorf("the run's environment has %s, which is not agenttel.Env's", kv)
				}
			}
			for _, kv := range want {
				if !slices.Contains(env, kv) {
					t.Errorf("the run's environment lacks %s: %q", kv, env)
				}
			}
		})
	}
}

// A launched run's Spec carries agenttel.Env's settings for its issue,
// which its --settings pins over any settings file's (ar-i2fxody6).
func TestLaunchCarriesTelemetry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	d.AgentOTLP = "http://127.0.0.1:4318"
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	sessions := l.sessions()
	if len(sessions) != 1 {
		t.Fatalf("launched %d runs; want 1", len(sessions))
	}
	got := l.spec(sessions[0]).Telemetry
	if want := agenttel.Env(d.AgentOTLP, agenttel.PathHeadless, "ar-1"); !slices.Equal(got, want) {
		t.Errorf("Telemetry = %q; want %q", got, want)
	}
}

// A run reads a snapshot of the remote default branch's policy, taken at
// its launch and marked headless, which its environment names; its tool
// lists are rendered from that policy, the coarse copy of its denies
// among them (docs/design/guard.md §8).
func TestRunReadsPolicySnapshot(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.tracker.add("ar-1", "feature", "model:opus")
	d, l := w.dispatcher(DefaultConfig())
	if err := d.Wake(t.Context(), WakeStart); err != nil {
		t.Fatal(err)
	}
	if len(l.sessions()) != 1 {
		t.Fatalf("no run started:\n%s", w.out.String())
	}
	sp := l.spec(l.sessions()[0])
	if sp.Policy == "" || !slices.Contains(sp.Env, guard.EnvPolicy+"="+sp.Policy) {
		t.Fatalf("the run's environment does not name its snapshot %q:\n%s", sp.Policy, strings.Join(sp.Env, "\n"))
	}
	b, err := os.ReadFile(sp.Policy)
	if err != nil {
		t.Fatal(err)
	}
	p, mode, err := guard.ReadSnapshot(b)
	if err != nil || mode != guard.Headless || p.Source != guard.File {
		t.Fatalf("snapshot: mode %v, source %q, %v", mode, p.Source, err)
	}
	if fi, err := os.Stat(sp.Policy); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("snapshot mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
	if !slices.Equal(sp.Denied, guard.Coarse(p)) || !slices.Equal(sp.Allowed, guard.Allowed(p)) {
		t.Errorf("the run's lists are not the policy's:\nallowed %q\ndenied %q", sp.Allowed, sp.Denied)
	}
}

// A remote default branch with no policy file, or one that cannot be
// read, starts no run: the claim is released saying why, and the
// worktree made for it is removed (decision 4).
func TestRunRefusedWithoutPolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(*fakeGit)
		why   string
	}{
		{"none", func(g *fakeGit) { g.noPolicy = true }, guard.File},
		{"invalid", func(g *fakeGit) { g.policy = []byte("version: 1\nalow: []\n") }, `unknown key "alow"`},
		{"unreadable", func(g *fakeGit) { g.failPolicy = errors.New("git show: bad object") }, "bad object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.tracker.add("ar-1", "feature", "model:opus")
			tc.setup(w.git)
			d, l := w.dispatcher(DefaultConfig())
			if err := d.Wake(t.Context(), WakeStart); err != nil {
				t.Fatal(err)
			}
			if len(l.sessions()) != 0 {
				t.Fatalf("a run started without a policy")
			}
			h := w.calls.index("handoff ar-1 ")
			if h < 0 || !strings.Contains(w.calls.all()[h], "release=true") || !strings.Contains(w.calls.all()[h], tc.why) {
				t.Errorf("no releasing handoff saying %s: %q", tc.why, w.calls.all())
			}
			if w.calls.index("worktree remove ") < 0 {
				t.Errorf("the worktree made for the run was kept: %q", w.calls.all())
			}
			if !strings.Contains(w.out.String(), "skip ar-1 [launch]: ") {
				t.Errorf("output:\n%s", w.out.String())
			}
		})
	}
}
