package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/agenttel"
	"github.com/ariesworx/aries/internal/brief"
	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/modellabels"
	"github.com/ariesworx/aries/internal/proto"
)

// Dispatcher is the loop over its parts. Set every exported field but
// those marked optional; one Dispatcher serves one project from one
// goroutine.
type Dispatcher struct {
	Cfg Config
	// RunsLock is the run-slot lock of the principal it acts as
	// (RunsLock), whose capacity is Cfg.Capacity.
	RunsLock string
	Tracker  Tracker
	Launcher Launcher
	Git      Git
	// Forge is optional: without it no PR is read, so CI failures are not
	// counted and no branch is deleted.
	Forge Forge
	// Out takes a line for a person per decision; Log one JSON object per
	// decision, ids, numbers and paths only (dispatcher.md §12).
	Out, Log io.Writer
	Now      func() time.Time
	// NewSession returns a new session id for a run (a UUID, as the
	// harness's --session-id takes).
	NewSession func() string
	// Worktrees is the directory its worktrees go in, one per issue;
	// RunLogs the directory of each run's output.
	Worktrees, RunLogs string
	// Key is the API key given to each run in its environment; Environ
	// the environment runs start from.
	Key     string
	Environ []string
	// AgentOTLP, when set, is the OTLP/HTTP endpoint each run exports
	// Claude Code's metrics and events to, without content
	// (internal/agenttel).
	AgentOTLP string
	// FindPostgres is optional: it returns the directory of the Postgres
	// programs to put first on each run's PATH, or "" for none (then the
	// brief says so). Called at each launch.
	FindPostgres func() string
	// State is read and changed in place; Save writes it.
	State *State
	Save  func(*State) error
	// StopRequest returns the stop asked for: StopDrain, StopNow or "".
	StopRequest func() string
	// Upstream is the remote default branch, as REMOTE/BRANCH, that a
	// rework merges, until a wake's pin names it; optional, origin/main
	// when empty.
	Upstream string
	// Template is the project's brief template, read once at start
	// (brief.Load), so that every run of one dispatcher follows one
	// version.
	Template *brief.Template
	// Models is the project's model labels: read at start, and again
	// from each wake's pin, so that a run's model is named by the commit
	// its worktree and policy come from; nil is the built-in table.
	Models *modellabels.Table

	// pin is the commit of the remote's default branch, read from its
	// server once in a wake (pinned), that every run the wake starts is
	// made from and reads its policy and model labels from; pinErr is why
	// it could not be read, which starts no run in the wake. pinRead says
	// the wake has read it.
	pin     Pin
	pinErr  error
	pinRead bool

	procs map[string]Process
	// forgeDown is why the forge could not be reached in this wake, or
	// "": it holds starts (HoldForge) until a wake in which it answers,
	// and no further forge call is made in the wake once it is set.
	// forgeAuth is whether the forge refused gh's sign-in.
	forgeDown string
	forgeAuth bool
	// interrupts are the runs interrupted, by session.
	interrupts map[string]*interrupt
}

// interrupt is why and when a run was interrupted, and whether it has
// been terminated since.
type interrupt struct {
	outcome    string
	at         time.Time
	terminated bool
}

func (d *Dispatcher) init() {
	if d.RunsLock == "" {
		// A programming error the tests catch: the command always sets
		// it, and a dispatcher without one would claim issues and make
		// worktrees for runs it cannot launch (rule 15).
		panic("dispatch: a Dispatcher needs RunsLock, its principal's run-slot lock")
	}
	if d.procs == nil {
		d.procs = map[string]Process{}
		d.interrupts = map[string]*interrupt{}
	}
}

// record is one line of the log.
type record struct {
	At       time.Time `json:"at"`
	Event    string    `json:"event"`
	Source   string    `json:"source,omitempty"`
	Issue    string    `json:"issue,omitempty"`
	Session  string    `json:"session,omitempty"`
	Model    string    `json:"model,omitempty"`
	Action   string    `json:"action,omitempty"`
	Rule     string    `json:"rule,omitempty"`
	PID      int       `json:"pid,omitempty"`
	Code     int       `json:"code,omitempty"`
	Outcome  string    `json:"outcome,omitempty"`
	Path     string    `json:"path,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	PR       string    `json:"pr,omitempty"`
	Checks   string    `json:"checks,omitempty"`
	Failures int       `json:"ci_failures,omitempty"`
	Output   int64     `json:"output,omitempty"`
	Cap      int64     `json:"cap,omitempty"`
	Brief    string    `json:"brief_sha256,omitempty"`
}

// log appends one record to the log, unless it is a dry run: a dry run
// makes nothing happen, so it writes no line (docs/cli.md, dispatcher.md).
func (d *Dispatcher) log(r record) {
	if d.Cfg.DryRun {
		return
	}
	r.At = d.Now().UTC()
	b, err := json.Marshal(r)
	if err == nil {
		_, _ = fmt.Fprintf(d.Log, "%s\n", b)
	}
}

func (d *Dispatcher) say(format string, a ...any) {
	_, _ = fmt.Fprintf(d.Out, format+"\n", a...)
}

func (d *Dispatcher) save() {
	if d.Cfg.DryRun {
		return
	}
	if err := d.Save(d.State); err != nil {
		d.say("could not save the state: %v", err)
	}
}

// Wake is one pass of the loop: it reconciles its runs with Aries and
// git, cleaning up after those whose issue closed, then starts runs while
// a slot is free and nothing holds it. A dry run reads and judges, and
// says what it would do; it claims, makes, launches and writes nothing.
func (d *Dispatcher) Wake(ctx context.Context, source string) error {
	d.init()
	d.forgeDown, d.forgeAuth = "", false
	d.pin, d.pinErr, d.pinRead = Pin{}, nil, false
	d.say("wake %s", source)
	d.log(record{Event: "wake", Source: source})
	d.State.Wake, d.State.WokeAt = source, d.Now().UTC()
	d.State.Models, d.State.Labels = d.Cfg.Filter.Models, d.Cfg.Filter.Labels
	if d.Cfg.Filter.Active() {
		d.say("%s", d.Cfg.Filter)
	}
	if !d.Cfg.DryRun {
		d.reapReady(ctx)
		d.reconcile(ctx)
	}
	if d.sweepDue(source) {
		d.sweep(ctx)
	}
	d.fill(ctx)
	d.save()
	return ctx.Err()
}

// fill starts runs while it may (dispatcher.md §2, §4, §6).
func (d *Dispatcher) fill(ctx context.Context) {
	now := d.Now().UTC()
	in, rule, whyHeld := d.readHold(ctx, now)
	if rule != "" && (rule != HoldSlots || !d.Cfg.DryRun) {
		d.held(rule, whyHeld)
		return
	}
	if _, err := d.pinned(ctx); err != nil {
		d.held(HoldOrigin, "no run starts: "+errText(err))
		return
	}
	d.held("", "")
	ready, err := d.Tracker.Ready(ctx, d.Cfg.ReadyLimit)
	if err != nil {
		d.held(HoldUnreachable, "aries could not be read: "+errText(err))
		return
	}
	d.say("judged %d ready issues%s", len(ready), d.cappedNote(len(ready)))
	free := in.Free
	for _, s := range ready {
		if ctx.Err() != nil {
			return
		}
		dec := d.judge(ctx, s.ID, now)
		if dec.Rule == RuleForge {
			d.decided(dec)
			d.held(Hold(d.Cfg, d.State, Inputs{Forge: d.forgeDown, ForgeAuth: d.forgeAuth, Free: 1}))
			return
		}
		if dec.Action == ActStart && free <= 0 {
			dec = Decision{Action: ActQueue, Issue: dec.Issue, Model: dec.Model, Rule: RuleSlots, Why: why[RuleSlots]}
		}
		switch {
		case dec.Action != ActStart:
		case d.Cfg.DryRun:
			free--
		default:
			if dec = d.start(ctx, dec); dec.Action == ActStart {
				free--
			}
		}
		d.decided(dec)
	}
}

// pinned is the wake's pin, read from the remote's server the first time
// the wake needs it (Git.Pin), with the model labels at its commit, which
// replace Models: what the wake's runs start from, are guarded by and
// are modeled by is one commit no local ref chose. A pin that cannot be
// read, or labels there that cannot be used, start no run in the wake.
func (d *Dispatcher) pinned(ctx context.Context) (Pin, error) {
	if d.pinRead {
		return d.pin, d.pinErr
	}
	d.pinRead = true
	pin, err := d.Git.Pin(ctx)
	if err != nil {
		d.pinErr = fmt.Errorf("the default branch could not be read from origin's server, and no local ref stands in: %w", err)
		return Pin{}, d.pinErr
	}
	b, present, err := d.Git.ReadFile(ctx, pin.Commit, modellabels.File)
	if err != nil {
		d.pinErr = fmt.Errorf("%s could not be read at %s: %w", modellabels.File, pinName(pin), err)
		return Pin{}, d.pinErr
	}
	table, err := modellabels.Read(b, present)
	if err != nil {
		d.pinErr = fmt.Errorf("%s at %s cannot be used: %w; correct it by pull request", modellabels.File, pinName(pin), err)
		return Pin{}, d.pinErr
	}
	d.pin, d.Models = pin, table
	return pin, nil
}

// pinName names pin as BRANCH@SHORT.
func pinName(p Pin) string { return p.Branch + "@" + short(p.Commit) }

// readHold reads what holds a start: first what needs no read of aries,
// then the budget, the pause and the slots.
func (d *Dispatcher) readHold(ctx context.Context, now time.Time) (Inputs, string, string) {
	in := Inputs{Stop: d.stopRequest(), Forge: d.forgeDown, ForgeAuth: d.forgeAuth}
	rule, whyHeld := Hold(d.Cfg, d.State, Inputs{Stop: in.Stop, Forge: in.Forge, ForgeAuth: in.ForgeAuth, Free: 1})
	if rule != "" {
		return in, rule, whyHeld
	}
	in, err := d.inputs(ctx, in, now)
	if err != nil {
		return in, HoldUnreachable, "aries could not be read: " + errText(err)
	}
	rule, whyHeld = Hold(d.Cfg, d.State, in)
	return in, rule, whyHeld
}

// cappedNote says that n ready issues is all one wake reads, when it is.
func (d *Dispatcher) cappedNote(n int) string {
	if n > 0 && n >= d.Cfg.ReadyLimit {
		return " (the most a wake reads)"
	}
	return ""
}

// inputs reads the day's Opus output, the pause lock and the free slots.
func (d *Dispatcher) inputs(ctx context.Context, in Inputs, now time.Time) (Inputs, error) {
	opus, err := d.Tracker.OpusOutput(ctx, now)
	if err != nil {
		return in, err
	}
	d.State.Budget = Budget{Day: now.Format(time.DateOnly), Output: opus, Cap: d.Cfg.OpusCap, At: now}
	paused, err := d.Tracker.Paused(ctx)
	if err != nil {
		return in, err
	}
	held, err := d.Tracker.Slots(ctx, d.RunsLock)
	if err != nil {
		return in, err
	}
	in.OpusOutput, in.Paused, in.Free = opus, paused, d.Cfg.Capacity-held
	return in, nil
}

// held records what holds starting: a lasting hold is logged as a stop
// once, when it begins; any other at each wake.
func (d *Dispatcher) held(rule, whyHeld string) {
	was := d.State.Hold
	d.State.Hold, d.State.HoldWhy = rule, whyHeld
	if rule == "" {
		return
	}
	d.say("hold [%s]: %s", rule, whyHeld)
	ev := "hold"
	if lasting[rule] {
		if was == rule {
			return
		}
		ev = "stop"
	}
	d.log(record{Event: ev, Rule: rule, Output: d.State.Budget.Output, Cap: d.State.Budget.Cap, Failures: d.State.Failures})
}

// judge reads one ready issue and applies the rules to it.
func (d *Dispatcher) judge(ctx context.Context, id string, now time.Time) Decision {
	if d.failedBefore(id) {
		return Decision{Action: ActSkip, Issue: id, Rule: RuleFailedBefore, Why: why[RuleFailedBefore]}
	}
	sr, err := d.Tracker.Show(ctx, id)
	if err != nil {
		return Decision{Action: ActSkip, Issue: id, Rule: RuleUnreadable, Why: why[RuleUnreadable] + ": " + errText(err)}
	}
	var pr *PR
	if h := sr.Handoff; h != nil && h.Branch != "" && d.Forge != nil && (h.State == "partial" || h.State == "blocked") {
		if d.forgeDown != "" {
			return Decision{Action: ActSkip, Issue: id, Rule: RuleForge, Why: why[RuleForge] + ": " + d.forgeDown}
		}
		if pr, err = d.Forge.PR(ctx, h.Branch); err != nil {
			if d.forgeFailed(err) {
				return Decision{Action: ActSkip, Issue: id, Rule: RuleForge, Why: why[RuleForge] + ": " + errText(err)}
			}
			return Decision{Action: ActSkip, Issue: id, Rule: RuleUnreadable, Why: why[RuleUnreadable] + ": " + errText(err)}
		}
	}
	return d.Cfg.Filter.Apply(sr, Judge(sr, d.Models, d.running, pr, now))
}

// decided says and logs a decision.
func (d *Dispatcher) decided(dec Decision) {
	switch dec.Action {
	case ActStart:
		if d.Cfg.DryRun {
			d.say("would start %s (model %s)", dec.Issue, dec.Model)
		}
	case ActQueue:
		d.say("queue %s (model %s) [%s]: %s", dec.Issue, dec.Model, dec.Rule, dec.Why)
	default:
		d.say("skip %s [%s]: %s", dec.Issue, dec.Rule, dec.Why)
	}
	if dec.Action == ActStart && !d.Cfg.DryRun {
		return // start logged it, with the session
	}
	d.log(record{Event: "pick", Action: string(dec.Action), Issue: dec.Issue, Model: dec.Model, Rule: dec.Rule})
}

// running reports whether one of its runs works id.
func (d *Dispatcher) running(id string) bool {
	for _, r := range d.State.Runs {
		if r.Issue == id && r.Live() {
			return true
		}
	}
	return false
}

// failedBefore reports whether a run of its own on id ended in a way a
// person should look at before another starts.
func (d *Dispatcher) failedBefore(id string) bool {
	for _, r := range d.State.Runs {
		if r.Issue == id && !r.Live() && !r.Cleared {
			switch r.Outcome {
			case OutcomeOK, OutcomeRefused, OutcomeLost, OutcomeUnknown:
			default:
				return true
			}
		}
	}
	return false
}

// start claims the issue under a new session, makes its worktree,
// launches the run and posts its brief, in that order (dispatcher.md §4,
// §7). A claim another took first skips the issue; any later failure
// releases the claim with a handoff saying why.
func (d *Dispatcher) start(ctx context.Context, dec Decision) Decision {
	id, session := dec.Issue, d.NewSession()
	skip := func(rule, whyNot string) Decision {
		return Decision{Action: ActSkip, Issue: id, Model: dec.Model, Rule: rule, Why: whyNot}
	}
	if d.Template == nil {
		return skip(RuleLaunch, "no brief template was read; "+brief.File+" is needed")
	}
	pin, err := d.pinned(ctx)
	if err != nil {
		return skip(RuleLaunch, errText(err))
	}
	st, err := d.Tracker.Start(ctx, id, session, d.Cfg.Lease)
	if err != nil {
		if pe, ok := errors.AsType[*proto.Error](err); ok && pe.Code == proto.CodeConflict {
			return skip(RuleHeld, why[RuleHeld])
		}
		return skip(RuleLaunch, "the claim failed: "+errText(err))
	}
	dir := filepath.Join(d.Worktrees, id)
	found, err := d.Git.AddWorktree(ctx, dir, st.Branch, pin)
	if err != nil {
		d.release(ctx, id, session, "aries dispatch could not make the run's worktree: "+err.Error())
		return skip(RuleLaunch, "the worktree failed: "+err.Error())
	}
	if d.postgres(id) == "" {
		found = strings.TrimSpace(found + "\n" + NoPostgresNote)
	}
	text := Brief(d.Template, st, session, dir, found)
	model := d.Models.ModelID(dec.Model)
	p, err := d.launch(ctx, id, session, model, dir, st.Branch, text, false, pin)
	if err != nil {
		_ = d.Git.RemoveWorktree(ctx, dir) // made for this run alone, and empty
		d.release(ctx, id, session, "aries dispatch could not launch the run: "+err.Error())
		return skip(RuleLaunch, err.Error())
	}
	d.record(ctx, &Run{Issue: id, Session: session, Harness: HarnessClaudeCode, Model: model, Worktree: dir,
		Branch: st.Branch, PID: p.PID(), Started: d.Now().UTC()}, p, text, d.Template.Name())
	return dec
}

// postgres is the directory of the Postgres programs a run of id gets,
// or "" with a line saying it starts without.
func (d *Dispatcher) postgres(id string) string {
	pg := ""
	if d.FindPostgres != nil {
		pg = d.FindPostgres()
	}
	if pg == "" {
		d.say("no Postgres found for %s: the run starts with a note in its brief (scripts/install-postgres.sh installs one)", id)
	}
	return pg
}

// launch takes the run's snapshot of the policy at pin and launches it
// under the lock, in session, in dir on branch, with text as its brief;
// resume resumes the session instead of starting it.
func (d *Dispatcher) launch(ctx context.Context, id, session, model, dir, branch, text string, resume bool, pin Pin) (Process, error) {
	pg := ""
	if d.FindPostgres != nil {
		pg = d.FindPostgres()
	}
	snap, pol, err := d.snapshot(ctx, session, dir, pin)
	if err != nil {
		return nil, err
	}
	sp := Spec{Issue: id, Session: session, Model: model, Dir: dir, Branch: branch, Brief: text,
		Env:       append(d.runEnv(session, id, pg), guard.EnvPolicy+"="+snap),
		Telemetry: agenttel.Env(d.AgentOTLP, agenttel.PathHeadless, id), Log: filepath.Join(d.RunLogs, session+".log"),
		Lock: d.RunsLock, Capacity: d.Cfg.Capacity, Lease: d.Cfg.Lease, Policy: snap, Allowed: guard.Allowed(pol), Denied: guard.Coarse(pol),
		Resume: resume}
	p, err := d.Launcher.Launch(ctx, sp)
	if err != nil {
		return nil, fmt.Errorf("the launch failed: %w", err)
	}
	return p, nil
}

// record keeps a launched run, saves the state, records its brief on the
// issue under template, and says and logs the start.
func (d *Dispatcher) record(ctx context.Context, run *Run, p Process, text, template string) {
	d.State.Runs = append(d.State.Runs, run)
	d.procs[run.Session] = p
	d.save()
	rec := brief.Record{Harness: HarnessClaudeCode, Model: run.Model, Effort: EffortDefault, Session: run.Session, Template: template}
	if err := d.Tracker.Brief(ctx, run.Issue, rec, text); err != nil {
		d.say("could not record the brief on %s: %s", run.Issue, errText(err))
	}
	d.say("start %s (model %s, session %s, pid %d)", run.Issue, run.Model, run.Session, run.PID)
	d.log(record{Event: "start", Issue: run.Issue, Session: run.Session, Model: run.Model, PID: run.PID, Path: run.Worktree,
		Branch: run.Branch, Brief: brief.Hash(text), Action: run.Rework})
}

// getenv reads a variable of Environ, the environment runs start from:
// where the guard finds the user's git configuration.
func (d *Dispatcher) getenv(name string) string {
	for _, kv := range d.Environ {
		if k, v, _ := strings.Cut(kv, "="); k == name {
			return v
		}
	}
	return ""
}

// snapshot takes the run's snapshot of the policy, from pin, the commit
// of origin's default branch that origin's server named in this wake
// (ExecGit.Pin), read by its hash, marked headless, into the run's log
// directory, outside its worktree, and returns its path and the policy
// as the guard will read it (docs/design/guard.md §8). A branch with no
// policy file, or one the guard cannot read, starts no run (decision 4).
// The origin's url is pinned in it, as the run's worktree, dir, has it
// at launch.
func (d *Dispatcher) snapshot(ctx context.Context, session, dir string, pin Pin) (string, *guard.Policy, error) {
	b, present, err := d.Git.ReadFile(ctx, pin.Commit, guard.File)
	switch {
	case err != nil:
		return "", nil, fmt.Errorf("%s could not be read from the default branch at %s: %w", guard.File, pinName(pin), err)
	case !present:
		return "", nil, fmt.Errorf("the default branch has no %s, so no run starts; add one by pull request (docs/design/guard.md §4 has a starting one)", guard.File)
	}
	snap := guard.PinOrigin(guard.Snapshot(guard.Headless, b, true), guard.Top(dir), d.getenv)
	pol, _, err := guard.ReadSnapshot(snap)
	if err != nil {
		return "", nil, fmt.Errorf("the default branch's policy cannot be used: %w; correct it by pull request (aries guard --check)", err)
	}
	path := filepath.Join(d.RunLogs, session+".guard.yaml")
	if err := guard.WriteSnapshot(path, snap); err != nil {
		return "", nil, fmt.Errorf("the run's snapshot of %s could not be written: %w", guard.File, err)
	}
	return path, pol, nil
}

// ghTokenVars are the variables gh reads a token from, which runEnv
// leaves out of a run's environment.
var ghTokenVars = []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}

// runEnv is a run's environment: the dispatcher's, without a session or
// a key of its own or the marks of a Claude Code session around it, and
// without any ANTHROPIC_ variable, which would move the run's endpoint,
// credentials or model (ANTHROPIC_BASE_URL and ANTHROPIC_MODEL from a
// shell set up for another provider, ANTHROPIC_DEFAULT_*, the cloud
// providers' settings), so that the person's shell environment does not
// move the run (ar-ffdzw3as). The CLAUDE_CODE_ ones, CLAUDE_CODE_USE_*
// and CLAUDE_CODE_SUBAGENT_MODEL among them, go the same way. Claude Code
// also takes env from its settings files, user, project and local, over
// the environment's; the run's --settings, which outranks them, pins
// those that choose the endpoint, credentials or model empty
// (pinnedEnv, ar-6ybdukuk). CLAUDE_CONFIG_DIR passes: it names which user
// settings the run reads, and those pins outrank them wherever they are.
// No OTEL_ variable passes, nor any of agenttel.Vars (ContentVars among
// them: the beta tracing ones send spans with content to an endpoint of
// the shell's), so that a run exports nothing but what agenttel.Env sets,
// and never content (ar-iy5q6555, ar-i2fxody6); the run's --settings pins
// every one of agenttel.Vars to agenttel.Env's value or empty, so that no
// settings file sets one either (ar-i2fxody6). None of gh's token
// variables passes (ghTokenVars, ar-qeuzucwc): a run could read them,
// and gh would send an enterprise one to any host its hosts.yml lists,
// which the run's user can write; a run's gh uses gh's stored sign-in,
// whose login and files the guard keeps from it.
// It has the run's session and the key, and the Go variables
// the gate sets (AGENTS.md, Commands), so that no command needs them
// written in front:
// an allow rule does not match a command that starts with an assignment.
// It also sets ARIES_REQUIRE_POSTGRES=1, so that a test needing Postgres
// fails rather than skips, and puts pgDir, when not empty, first on PATH,
// so the run needs neither install-postgres.sh nor a PATH of its own; and
// it carries the agent-metrics variables for the run's issue.
func (d *Dispatcher) runEnv(session, issue, pgDir string) []string {
	var env []string
	for _, kv := range d.Environ {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "ARIES_SESSION", k == proto.LockEpochEnv, k == "CLAUDECODE",
			strings.HasPrefix(k, "ANTHROPIC_"), strings.HasPrefix(k, "CLAUDE_CODE_"),
			strings.HasPrefix(k, "OTEL_"), slices.Contains(agenttel.Vars, k),
			slices.Contains(ghTokenVars, k):
			continue
		}
		env = append(env, kv)
	}
	env = withEnv(env, "GOTOOLCHAIN", "local")
	env = withEnv(env, "GOFLAGS", "-mod=readonly")
	env = withEnv(env, "ARIES_REQUIRE_POSTGRES", "1")
	if pgDir != "" {
		path := pgDir
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "PATH="); ok && v != "" {
				path += string(os.PathListSeparator) + v
			}
		}
		env = withEnv(env, "PATH", path)
	}
	env = append(env, "ARIES_SESSION="+session)
	env = append(env, agenttel.Env(d.AgentOTLP, agenttel.PathHeadless, issue)...)
	if d.Key != "" {
		env = append(env, "ANTHROPIC_API_KEY="+d.Key)
	}
	return env
}

// release lets id's claim go, from session, with note.
func (d *Dispatcher) release(ctx context.Context, id, session, note string) {
	if err := d.Tracker.Handoff(ctx, id, session, note, true); err != nil {
		d.say("could not release %s: %s; its claim lapses with its lease", id, errText(err))
	}
	d.log(record{Event: "release", Issue: id, Session: session})
}

// reapReady handles the runs that have ended since it last looked, and
// returns how many.
func (d *Dispatcher) reapReady(ctx context.Context) int {
	d.init()
	n := 0
	for _, r := range d.State.Runs {
		p := d.procs[r.Session]
		if p == nil || !r.Live() {
			continue
		}
		select {
		case <-p.Done():
			d.ended(ctx, r, p.Exit())
			n++
		default:
		}
	}
	if n > 0 {
		d.save()
	}
	return n
}

// ended records how a run ended. An auth failure stops the dispatcher; a
// run refused before it started has its worktree removed; a run that did
// not end well and still holds its claim has it released.
func (d *Dispatcher) ended(ctx context.Context, r *Run, e Exit) {
	outcome := e.Outcome
	if in := d.interrupts[r.Session]; in != nil {
		outcome = in.outcome
	}
	delete(d.procs, r.Session)
	delete(d.interrupts, r.Session)
	r.Ended, r.Outcome, r.Code = d.Now().UTC(), outcome, e.Code
	d.say("exit %s (session %s): %s, code %d", r.Issue, r.Session, outcome, e.Code)
	d.log(record{Event: "exit", Issue: r.Issue, Session: r.Session, PID: r.PID, Outcome: outcome, Code: e.Code})
	RecordExit(d.State, outcome)
	switch outcome {
	case OutcomeOK:
		return
	case OutcomeRefused:
		// The harness never started: the claim and the worktree are the
		// dispatcher's alone.
		if err := d.Git.RemoveWorktree(ctx, r.Worktree); err == nil {
			r.Cleaned = true
		}
		r.BranchDone = true
		d.release(ctx, r.Issue, r.Session, "The lock "+d.RunsLock+" refused the run before it started; aries dispatch released the claim and tries again later.")
		return
	}
	sr, err := d.Tracker.Show(ctx, r.Issue)
	if err == nil && sr.Claim != nil && sr.Claim.Session == r.Session {
		d.release(ctx, r.Issue, r.Session, fmt.Sprintf("The run ended (%s, exit code %d) without letting its claim go; aries dispatch released it.", outcome, e.Code))
	}
}

// reconcile reads each ended run's PR, counting its CI result once per PR
// and commit, and cleans up after the runs whose issue closed (dispatcher.md
// §6, §9).
func (d *Dispatcher) reconcile(ctx context.Context) {
	for _, r := range d.State.Runs {
		if r.Live() || (r.Cleaned && r.BranchDone) {
			continue
		}
		var pr *PR
		if r.CI == "" {
			pr = d.pr(ctx, r)
		}
		if pr != nil {
			r.PR = pr.URL
			if pr.Checks == ChecksInfra {
				d.say("%s's PR %s: checks that never ran (canceled before a step ran, a startup failure or stale); not counted, and they stay so until a person reruns them", r.Issue, pr.URL)
			}
			if pr.Checks == ChecksPass || pr.Checks == ChecksFail {
				r.CI, r.Head = pr.Checks, pr.Head
				if !d.State.Counted(r) {
					tripped := RecordCI(d.Cfg, d.State, pr.Checks == ChecksPass)
					if tripped {
						d.held(Hold(d.Cfg, d.State, Inputs{Free: 1}))
					}
				}
				d.log(record{Event: "ci", Issue: r.Issue, Session: r.Session, PR: r.PR, Checks: r.CI, Failures: d.State.Failures})
			}
		}
		d.cleanup(ctx, r, pr)
	}
	d.prune()
}

// pr reads the run's PR, or nil when it has none or it could not be read:
// it is read again at the next wake. A forge that could not be reached
// is recorded for the wake (forgeFailed), and once it is, pr asks it
// nothing more in the wake.
func (d *Dispatcher) pr(ctx context.Context, r *Run) *PR {
	if d.Forge == nil || r.Branch == "" || d.forgeDown != "" {
		return nil
	}
	pr, err := d.Forge.PR(ctx, r.Branch)
	if err != nil {
		d.forgeFailed(err)
		return nil
	}
	return pr
}

// forgeFailed reports whether err says the forge could not be reached,
// and records the first such in the wake: it holds starts, and counts
// toward neither stop.
func (d *Dispatcher) forgeFailed(err error) bool {
	u, ok := errors.AsType[*forge.Unavailable](err)
	if !ok {
		return false
	}
	if d.forgeDown == "" {
		d.forgeDown, d.forgeAuth = errText(err), u.Auth
	}
	return true
}

// cleanup removes the worktree of an ended run of its own whose issue is
// closed, without --force, and then its branch once its PR merged or its
// head is on the remote; until then the branch is left and looked at again
// at each wake (dispatcher.md §9).
func (d *Dispatcher) cleanup(ctx context.Context, r *Run, pr *PR) {
	if !d.owns(r.Worktree) {
		return
	}
	sr, err := d.Tracker.Show(ctx, r.Issue)
	if err != nil || sr.Issue.Status != "closed" {
		return
	}
	if !r.Cleaned {
		if err := d.Git.RemoveWorktree(ctx, r.Worktree); err != nil {
			if !r.Left {
				d.say("left %s's worktree %s: %v", r.Issue, r.Worktree, err)
				d.log(record{Event: "left", Issue: r.Issue, Path: r.Worktree, Branch: r.Branch})
			}
			r.Left = true
			return
		}
		r.Cleaned, r.Left = true, false
		d.say("removed %s's worktree %s", r.Issue, r.Worktree)
		d.log(record{Event: "removed", Issue: r.Issue, Session: r.Session, Path: r.Worktree})
	}
	if r.BranchDone {
		return
	}
	if r.Branch == "" {
		r.BranchDone = true
		return
	}
	if pr == nil {
		pr = d.pr(ctx, r)
	}
	safe := pr != nil && pr.State == forge.Merged
	if !safe {
		safe, _ = d.Git.OnRemote(ctx, r.Branch)
	}
	if !safe {
		return
	}
	if err := d.Git.DeleteBranch(ctx, r.Branch); err != nil {
		return
	}
	r.BranchDone = true
	d.say("deleted %s's branch %s", r.Issue, r.Branch)
	d.log(record{Event: "branch", Issue: r.Issue, Session: r.Session, Branch: r.Branch})
}

// owns reports whether path is a worktree under its own directory.
func (d *Dispatcher) owns(path string) bool {
	rel, err := filepath.Rel(d.Worktrees, path)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// enforce interrupts a run past its limit, and every run on a stop
// --now, and terminates one that has not ended within the grace.
func (d *Dispatcher) enforce(context.Context) {
	d.init()
	now, stop := d.Now(), d.stopRequest()
	for _, r := range d.State.Runs {
		p := d.procs[r.Session]
		if p == nil || !r.Live() {
			continue
		}
		in := d.interrupts[r.Session]
		switch {
		case in == nil && stop == StopNow:
			d.interrupt(r, p, OutcomeStopped, now)
		case in == nil && now.Sub(r.Started) >= d.Cfg.RunLimit:
			d.interrupt(r, p, OutcomeTimeout, now)
		case in != nil && !in.terminated && now.Sub(in.at) >= d.Cfg.StopGrace:
			in.terminated = true
			_ = p.Terminate()
			d.log(record{Event: "terminate", Issue: r.Issue, Session: r.Session, PID: r.PID})
		}
	}
}

func (d *Dispatcher) interrupt(r *Run, p Process, outcome string, now time.Time) {
	d.interrupts[r.Session] = &interrupt{outcome: outcome, at: now}
	_ = p.Interrupt()
	d.say("interrupt %s (session %s): %s", r.Issue, r.Session, outcome)
	d.log(record{Event: "interrupt", Issue: r.Issue, Session: r.Session, PID: r.PID, Outcome: outcome})
}

// Adopt takes back the runs a dispatcher before it started whose process
// still runs in their session, and marks the rest ended: their claims
// lapse by themselves (dispatcher.md §9).
func (d *Dispatcher) Adopt(ctx context.Context) {
	d.init()
	for _, r := range d.State.Runs {
		if !r.Live() {
			continue
		}
		if p, ok := d.Launcher.Adopt(r.PID, r.Session); ok {
			d.procs[r.Session] = p
			d.say("adopted %s (session %s, pid %d)", r.Issue, r.Session, r.PID)
			d.log(record{Event: "adopt", Issue: r.Issue, Session: r.Session, PID: r.PID})
			continue
		}
		r.Ended, r.Outcome = d.Now().UTC(), OutcomeLost
		d.log(record{Event: "exit", Issue: r.Issue, Session: r.Session, PID: r.PID, Outcome: OutcomeLost})
	}
	d.prune()
	d.save()
	_ = ctx
}

// keepRuns is how long a cleaned run stays in the state, to be seen in
// status and to keep its issue from starting again soon.
const keepRuns = 7 * 24 * time.Hour

// prune drops cleaned runs that ended more than keepRuns ago.
func (d *Dispatcher) prune() {
	cutoff := d.Now().Add(-keepRuns)
	kept := d.State.Runs[:0]
	for _, r := range d.State.Runs {
		if r.Cleaned && !r.Live() && r.Ended.Before(cutoff) {
			continue
		}
		kept = append(kept, r)
	}
	d.State.Runs = kept
}

// Live is how many of its runs are live.
func (d *Dispatcher) Live() int {
	n := 0
	for _, r := range d.State.Runs {
		if r.Live() {
			n++
		}
	}
	return n
}

// Done reports whether a stop was asked and no run is live: the loop
// ends.
func (d *Dispatcher) Done() bool {
	return d.stopRequest() != "" && d.Live() == 0
}

func (d *Dispatcher) stopRequest() string {
	if d.StopRequest == nil {
		return ""
	}
	return d.StopRequest()
}

// Loop runs until ctx ends or a stop asked for has been carried out. It
// adopts runs a dispatcher before it left, wakes once, then on each
// inbox item or issue event (at most every Debounce), each run's exit,
// each move of the default branch, a freed pause or slot found by
// the lock poll while it holds for one, and the fallback timer. Ended by ctx,
// it leaves its runs running: they renew their own claims and slots, and
// the next dispatcher adopts them.
func (d *Dispatcher) Loop(ctx context.Context) error {
	d.init()
	pushed := make(chan string, 1)
	go d.watch(ctx, func(source string) {
		select {
		case pushed <- source:
		default:
		}
	})
	if !d.Cfg.DryRun {
		d.Adopt(ctx)
	}
	head, _ := d.Git.RemoteHead(ctx)
	if err := d.Wake(ctx, WakeStart); err != nil {
		return d.left(err)
	}
	fallback := time.NewTimer(d.Cfg.Fallback)
	defer fallback.Stop()
	branch := time.NewTicker(d.Cfg.BranchPoll)
	defer branch.Stop()
	tick := time.NewTicker(d.Cfg.Tick)
	defer tick.Stop()
	lockPoll := time.NewTicker(d.Cfg.LockPoll)
	defer lockPoll.Stop()
	last, pending := d.Now(), ""
	wake := func(source string) error {
		pending, last = "", d.Now()
		fallback.Reset(d.Cfg.Fallback)
		return d.Wake(ctx, source)
	}
	for {
		var err error
		select {
		case <-ctx.Done():
			return d.left(nil)
		case source := <-pushed:
			if d.Now().Sub(last) < d.Cfg.Debounce {
				pending = source
				continue
			}
			err = wake(source)
		case <-fallback.C:
			err = wake(WakeTimer)
		case <-branch.C:
			h, herr := d.Git.RemoteHead(ctx)
			if herr != nil || h == head {
				continue
			}
			head = h
			d.log(record{Event: "branch"})
			err = wake(WakeBranch)
		case <-lockPoll.C:
			if d.lockFreed(ctx) {
				err = wake(WakeLock)
			}
		case <-tick.C:
			d.enforce(ctx)
			switch {
			case d.reapReady(ctx) > 0:
				err = wake(WakeExit)
			case pending != "" && d.Now().Sub(last) >= d.Cfg.Debounce:
				err = wake(pending)
			}
			if d.Done() {
				d.say("stopped: no run is live")
				d.log(record{Event: "done"})
				return nil
			}
		}
		if err != nil {
			return d.left(err)
		}
	}
}

// lockFreed reports whether a loop holding for the pause or for a slot may
// start a run now. Neither a release of dispatch/pause nor a slot freed
// by another machine's run, or by a lease that lapsed, reaches the watch
// (lock events are not pushed to it, and a lapse is no event until a
// write finds it), so the loop reads the two locks each LockPoll while it
// holds for them, and at no other time.
func (d *Dispatcher) lockFreed(ctx context.Context) bool {
	if d.State.Hold != HoldPause && d.State.Hold != HoldSlots {
		return false
	}
	paused, err := d.Tracker.Paused(ctx)
	if err != nil || paused {
		return false
	}
	held, err := d.Tracker.Slots(ctx, d.RunsLock)
	return err == nil && held < d.Cfg.Capacity
}

// left says what a loop that ends by ctx leaves running.
func (d *Dispatcher) left(err error) error {
	if errors.Is(err, context.Canceled) || err == nil {
		n := 0
		for _, r := range d.State.Runs {
			if r.Alive() {
				n++
			}
		}
		if n > 0 {
			d.say("interrupted: %d runs keep running; the next aries dispatch run adopts them", n)
		}
		d.log(record{Event: "exit-loop"})
		return nil
	}
	return err
}

// watch keeps a watch open, opening it again a while after it ends.
func (d *Dispatcher) watch(ctx context.Context, wake func(string)) {
	for ctx.Err() == nil {
		if err := d.Tracker.Watch(ctx, wake); err != nil && ctx.Err() == nil {
			d.log(record{Event: "watch-ended"})
		}
		wake(WakeResync)
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
}

// errText is an error's message, the server's own for a *proto.Error.
func errText(err error) string {
	if pe, ok := errors.AsType[*proto.Error](err); ok {
		return pe.Message
	}
	return err.Error()
}
