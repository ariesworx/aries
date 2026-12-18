package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ariesworx/aries/internal/agenttel"
	"github.com/ariesworx/aries/internal/brief"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/credential"
	"github.com/ariesworx/aries/internal/dispatch"
	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/forge/github"
	"github.com/ariesworx/aries/internal/gitx"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/modellabels"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/proto"
)

const dispatchUsage = "dispatch run [--dry-run] [--once] [--capacity N] [--cap TOKENS] [--max-budget-usd USD] [--models M[,M]] [--labels L[,L]] [--clear]" +
	" | dispatch status | dispatch stop [--now] | dispatch slot [--hook --principal P [--tag T] [--window D] [--capacity N]] | dispatch key set|remove" +
	" | dispatch brief ID [--harness claude-code-desktop|claude-code] [--note TEXT] [--session S] [--worktree DIR] [--record --model M [--effort E] [--text TEXT|- [--template brief@N]]]"

// cmdDispatch is the client-side dispatcher (docs/design/dispatcher.md,
// decision 96): internal and experimental, removed when Bearings' B0
// takes over its loop, which lives in internal/dispatch. Here is only its
// wiring to the process. CLI only (rule 12).
func cmdDispatch(ctx context.Context, r *runner, args []string) error {
	args = r.leading(args)
	if len(args) == 0 {
		return usagef(dispatchUsage, "dispatch needs run, status, stop, slot, key or brief")
	}
	switch args[0] {
	case "run":
		return dispatchRun(ctx, r, args[1:])
	case "status":
		return dispatchStatus(r, args[1:])
	case "stop":
		return dispatchStop(r, args[1:])
	case "key":
		return dispatchKey(ctx, r, args[1:])
	case "brief":
		return dispatchBrief(ctx, r, args[1:])
	case "slot":
		return dispatchSlot(ctx, r, args[1:])
	}
	return usagef(dispatchUsage, "unknown dispatch action %q", args[0])
}

// dispatchPaths are the dispatcher's files for the project of the
// repository r runs in.
func (r *runner) dispatchPaths() (dispatch.Paths, error) {
	cfg, err := client.LoadConfig(r.dir)
	if err != nil {
		return dispatch.Paths{}, err
	}
	data, err := offline.DataDir(r.env.GOOS, r.env.Getenv, r.env.UserHomeDir)
	if err != nil {
		return dispatch.Paths{}, err
	}
	return dispatch.PathsFor(data, cfg.Project), nil
}

// refuseOffUnix refuses the loop on Windows (rule 14): runs are process
// groups, stopped by signal.
func (r *runner) refuseOffUnix() error {
	if r.env.GOOS == "windows" {
		return proto.Errf(proto.CodeInvalid, "run aries dispatch on macOS or Linux",
			"aries dispatch runs only on macOS and Linux: it starts runs as process groups and stops them by signal, which Windows has not")
	}
	return nil
}

func dispatchRun(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("dispatch run")
	cfg := dispatch.DefaultConfig()
	fs.BoolVar(&cfg.DryRun, "dry-run", false, "say what it would start, skip and queue, and why; start nothing")
	once := fs.Bool("once", false, "wake once, then exit; runs started keep running")
	fs.IntVar(&cfg.Capacity, "capacity", cfg.Capacity, "the capacity of your principal's run-slot lock, "+dispatch.RunsLockPattern+": runs at once of all your dispatchers and sessions, not the project's")
	fs.Int64Var(&cfg.OpusCap, "cap", cfg.OpusCap, "a UTC day's output tokens of Opus and the labels marked capped in "+modellabels.File+", together, past which it starts nothing")
	budget := fs.String("max-budget-usd", "", "each run's --max-budget-usd")
	models := fs.String("models", "", "start only issues whose model label is one of these names, from "+modellabels.File+" (built in: haiku,sonnet,opus)")
	labels := fs.String("labels", "", "start only issues carrying all of these labels")
	clearStop := fs.Bool("clear", false, "clear the stop CI failures or an auth failure left, and the hold on issues its runs failed on")
	pos, err := parse(fs, args, dispatchUsage)
	if err != nil {
		return err
	}
	switch {
	case len(pos) > 0:
		return usagef(dispatchUsage, "dispatch run takes no arguments")
	case r.json:
		return usagef(dispatchUsage, "dispatch run prints a line for each decision; --json is for dispatch status")
	case cfg.Capacity < 1 || cfg.Capacity > 16:
		return usagef(dispatchUsage, "--capacity must be 1 to 16")
	case cfg.OpusCap < 1:
		return usagef(dispatchUsage, "--cap must be at least 1")
	}
	filterUsage := func(err error) error {
		var pe *proto.Error
		if errors.As(err, &pe) {
			return usagef(dispatchUsage, "%s; fix: %s", pe.Message, pe.Fix)
		}
		return err
	}
	if cfg.Filter, err = dispatch.ParseFilter(*models, *labels); err != nil {
		return filterUsage(err)
	}
	if err := r.refuseOffUnix(); err != nil {
		return err
	}
	if err := agenttel.CheckEndpoint(envValue(r.env.Environ(), "ARIES_AGENT_OTLP_ENDPOINT")); err != nil {
		return proto.Errf(proto.CodeInvalid, "give the collector's URL without credentials; to authenticate, name a command in Claude Code's otelHeadersHelper setting",
			"dispatch run: ARIES_AGENT_OTLP_ENDPOINT: "+err.Error())
	}
	paths, err := r.dispatchPaths()
	if err != nil {
		return err
	}
	top, err := dispatch.RepoTop(ctx, r.dir)
	if err != nil {
		return proto.Errf(proto.CodeInvalid, "run it in a git checkout of the project", "dispatch run: "+err.Error())
	}
	tmpl, err := brief.Load(top)
	if err != nil {
		return err
	}
	if err := checkPolicy(top); err != nil {
		return err
	}
	// The dispatcher reads its runs' PRs and the sweep's from the forge,
	// which GitHub alone answers for so far (docs/design/forge.md).
	// The setting's kind is read first, so that a kind the dispatcher
	// does not run on is refused as that, before its command is looked
	// for.
	kind, err := briefForge(top)
	if err != nil {
		return err
	}
	if kind != string(forge.GitHub) && kind != string(forge.None) {
		return proto.Errf(proto.CodeInvalid, "run the dispatcher on a GitHub project; start sessions on this one by hand",
			"dispatch run works with GitHub alone, and forge.kind is "+kind)
	}
	f, err := r.openForge(ctx, top, nil)
	if err != nil {
		return err
	}
	host, _ := f.(*github.GitHub)
	if host == nil {
		return proto.Errf(proto.CodeInvalid, "install gh and sign it in (`gh auth status`), and leave .aries.yaml's forge.kind github or unset",
			"dispatch run reads its runs' pull requests from the forge, and has none: gh is not on PATH, or forge.kind is none; the dispatcher works with GitHub alone")
	}
	var changes dispatch.Changes = host
	if r.env.DispatchForge != nil {
		changes = r.env.DispatchForge(top)
	}
	env := r.env.Environ()
	// The default branch, and the model labels at its commit, as origin's
	// server names them now: never a local ref, which a run can move.
	// Each wake pins the commit again for the runs it starts.
	git := &dispatch.ExecGit{Top: top, Remote: "origin", Getenv: func(k string) string { return envValue(env, k) }}
	pin, err := git.Pin(ctx)
	if err != nil {
		return originRefusal("dispatch run", "", err)
	}
	git.Base = pin.Branch
	table, err := loadModelLabels(ctx, git, pin)
	if err != nil {
		return err
	}
	if err := cfg.Filter.Known(table); err != nil {
		return filterUsage(err)
	}
	if table.Source == modellabels.SourceBuiltIn {
		r.notef("model labels: the built-in %s (no %s at %s)", "model:"+strings.Join(table.Names(), ", model:"), modellabels.File, esc(pinAt(pin)))
	}
	aries, err := r.env.Executable()
	if err != nil {
		return err
	}
	key := ""
	if !cfg.DryRun {
		if key, err = r.dispatchKey(ctx); err != nil {
			return err
		}
	}
	tracker := &dispatch.Exec{Aries: aries, Dir: top, Environ: env, Session: "dispatch-" + randomHex(4), Capped: table.CappedIDs()}
	principal, lock, err := runsLockOf(ctx, tracker)
	if err != nil {
		return err
	}
	r.notef("runs take slots of %s, %s's own, %d at once", lock, esc(principal), cfg.Capacity)
	state, err := dispatch.LoadState(paths.State)
	if err != nil {
		return err
	}
	save := func(s *dispatch.State) error { return s.Write(paths.State) }
	if !cfg.DryRun {
		if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
			return err
		}
		unlock, err := dispatch.LockInstance(paths.Lock)
		if err != nil {
			return err
		}
		defer unlock()
		_ = os.Remove(paths.Stop) // a stop asked of a dispatcher before this one
		if *clearStop {
			state.Clear()
		}
		state.PID, state.Since, state.DryRun = os.Getpid(), r.env.Now().UTC(), false
		state.RunsLock, state.Capacity = lock, cfg.Capacity
		if err := save(state); err != nil {
			return err
		}
		defer func() {
			state.PID, state.RunsLock, state.Capacity = 0, "", 0
			_ = save(state)
			_ = os.Remove(paths.Stop)
		}()
	}
	// A dry run opens no log file: it writes nothing, not even an empty file.
	logf := io.Discard
	if !cfg.DryRun {
		f, err := openLog(paths)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		logf = f
	}
	d := &dispatch.Dispatcher{
		Cfg:          cfg,
		RunsLock:     lock,
		Tracker:      tracker,
		Launcher:     &dispatch.Claude{Aries: aries, MaxBudgetUSD: *budget},
		Git:          git,
		Forge:        dispatch.ForgeOf{F: changes},
		Out:          r.env.Stdout,
		Log:          logf,
		Now:          r.env.Now,
		NewSession:   newUUID,
		Worktrees:    filepath.Join(top, ".aries-dispatch", "worktrees"),
		RunLogs:      paths.Runs,
		Key:          key,
		Environ:      env,
		AgentOTLP:    envValue(env, "ARIES_AGENT_OTLP_ENDPOINT"),
		FindPostgres: func() string { return dispatch.FindPostgres(env) },
		State:        state,
		Save:         save,
		StopRequest:  func() string { return dispatch.ReadStop(paths.Stop) },
		Template:     tmpl,
		Models:       table,
		Upstream:     "origin/" + pin.Branch,
	}
	if cfg.DryRun {
		r.notef("dry run: it starts, claims and writes nothing")
	}
	if *once {
		if !cfg.DryRun {
			d.Adopt(ctx)
		}
		return d.Wake(ctx, dispatch.WakeStart)
	}
	return d.Loop(ctx)
}

// loadModelLabels reads the model labels as the default branch has them,
// at pin, the commit origin's server named, by its hash, as the merge
// rule is read: what a run may start is what was merged, never an edit
// in the checkout or a local ref a run moved. No file there is the
// built-in table.
func loadModelLabels(ctx context.Context, git *dispatch.ExecGit, pin dispatch.Pin) (*modellabels.Table, error) {
	rev := pinAt(pin)
	b, present, err := git.ReadFile(ctx, pin.Commit, modellabels.File)
	if err != nil {
		return nil, proto.Errf(proto.CodeInvalid, "run it again; if it fails again, check the checkout with `git fsck`",
			"dispatch run: read "+modellabels.File+" at "+rev+": "+err.Error())
	}
	table, err := modellabels.Read(b, present)
	if malformed, ok := errors.AsType[*modellabels.MalformedError](err); ok {
		return nil, proto.Errf(proto.CodeInvalid, "correct it by pull request: docs/design/dispatcher.md §4 (As built: model labels) has its form",
			"dispatch run: "+malformed.Error()+" (at "+rev+")")
	}
	if err != nil {
		return nil, proto.Errf(proto.CodeInvalid, "make it at most 64 KiB by pull request, or remove it for the built-in labels",
			"dispatch run: "+err.Error()+" (at "+rev+")")
	}
	return table, nil
}

// runsLockOf asks the server, through aries whoami, which principal t
// acts as, and names that principal's run-slot lock.
func runsLockOf(ctx context.Context, t *dispatch.Exec) (principal, lock string, err error) {
	if principal, err = t.Principal(ctx); err != nil {
		return "", "", err
	}
	if lock, err = dispatch.RunsLock(principal); err != nil {
		return "", "", err
	}
	return principal, lock, nil
}

// dispatchSlot prints the caller's run-slot lock, which a session started
// by hand (a Desktop session, a cloud worker) takes a slot of, with no
// dispatcher running: read only, it takes nothing.
func dispatchSlot(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("dispatch slot")
	var hook bool
	h := dispatch.SlotHook{Tag: dispatch.DefaultWorkerTag, Window: dispatch.DefaultStartWindow, Capacity: dispatch.DefaultConfig().Capacity}
	fs.BoolVar(&hook, "hook", false, "run as Claude Code's PreToolUse hook on "+dispatch.CreateSessionTool+
		": refuse a worker's start past the workers' run-slot cap or while "+dispatch.PauseLock+" is held; never fails")
	fs.StringVar(&h.Principal, "principal", "", "with --hook: the workers' `principal`, whose run-slot lock is counted")
	fs.StringVar(&h.Tag, "tag", h.Tag, "with --hook: the session tag that marks a worker's start")
	fs.DurationVar(&h.Window, "window", h.Window, "with --hook: how long a start counts as a slot about to be taken")
	fs.IntVar(&h.Capacity, "capacity", h.Capacity, "with --hook: the cap while no one holds the lock, which otherwise has its own")
	pos, err := parse(fs, args, dispatchUsage)
	if err == nil && len(pos) > 0 {
		err = usagef(dispatchUsage, "dispatch slot takes no arguments")
	}
	// As a hook it never exits 2, which Claude Code takes as a refusal of
	// every session start: a worker's start is refused, naming the error,
	// and any other call passes (SlotHook.Invalid).
	if hook || (err != nil && slices.ContainsFunc(args, isHookFlag)) {
		h.Invalid = err
		r.slotHook(ctx, h)
		return nil
	}
	if err != nil {
		return err
	}
	if set(fs, "principal") || set(fs, "tag") || set(fs, "window") || set(fs, "capacity") {
		return usagef(dispatchUsage, "--principal, --tag, --window and --capacity go with --hook")
	}
	aries, err := r.env.Executable()
	if err != nil {
		return err
	}
	// whoami in the caller's own session: ARIES_SESSION kept as it is,
	// and without it the harness's, as this process would take.
	env := r.env.Environ()
	principal, lock, err := runsLockOf(ctx, &dispatch.Exec{Aries: aries, Dir: r.dir, Environ: env,
		Session: envValue(env, "ARIES_SESSION")})
	if err != nil {
		return err
	}
	capacity := dispatch.DefaultConfig().Capacity
	if r.json {
		r.emit(struct {
			Principal string `json:"principal"`
			Lock      string `json:"lock"`
			Capacity  int    `json:"capacity"`
		}{principal, lock, capacity})
		return nil
	}
	_, _ = fmt.Fprintln(r.env.Stdout, lock)
	r.notef("%s's run-slot lock; a session started by hand takes a slot with `aries lock acquire %s --capacity %d --for 4h` and releases it at its handoff",
		esc(principal), lock, capacity)
	return nil
}

// isHookFlag says whether a is dispatch slot's --hook, in any form the
// flag package takes, and not --hook=false.
func isHookFlag(a string) bool {
	name, value, valued := strings.Cut(strings.TrimLeft(a, "-"), "=")
	if !strings.HasPrefix(a, "-") || name != "hook" {
		return false
	}
	on, err := strconv.ParseBool(value)
	return !valued || err != nil || on
}

// slotHook is `aries dispatch slot --hook` (dispatch.SlotHook): the
// call's JSON on stdin, the decision as JSON. It always exits 0, as a
// hook does: what it cannot do it refuses in its output. It reads the
// locks over its own connection, in the caller's session, and a server
// it cannot reach is a refusal: the locks are never answered from the
// cache.
func (r *runner) slotHook(ctx context.Context, h dispatch.SlotHook) {
	r.hook = true
	data, err := offline.DataDir(r.env.GOOS, r.env.Getenv, r.env.UserHomeDir)
	if err == nil {
		h.DataDir = data
	}
	h.Now = r.env.Now
	// Each project has its own run-slot lock, so its own starts: without
	// a project, a worker's start is refused.
	switch cfg, err := client.LoadConfig(r.dir); {
	case err == nil:
		h.Project = cfg.Project
	case !errors.Is(err, client.ErrNoConfig):
		h.ProjectErr = err // a .aries.yaml found and refused
	}
	h.Locks = func(ctx context.Context, name string) (int, int, error) {
		var out proto.LocksResult
		if err := r.call(ctx, proto.OpLocks, proto.LocksArgs{Name: name}, &out); err != nil {
			return 0, 0, err
		}
		for _, l := range out.Locks {
			if l.Name == name {
				return len(l.Holders), l.Capacity, nil
			}
		}
		return 0, 0, nil
	}
	var in []byte
	if r.env.Stdin != nil {
		in, err = io.ReadAll(io.LimitReader(r.env.Stdin, 1<<20+1))
		if err != nil || len(in) > 1<<20 {
			in = nil // decided as input that is not JSON: refused
		}
	}
	if out := h.Run(ctx, in); out != nil {
		r.emit(json.RawMessage(out))
	}
}

// checkPolicy refuses a repository whose checkout has no policy for the
// guard, or one it cannot load (docs/design/guard.md §8, decision 4).
// Each run reads its own snapshot of the default branch's, taken at its
// launch; this says at the start what would stop every run.
func checkPolicy(top string) error {
	b, err := os.ReadFile(filepath.Join(top, guard.File)) //nolint:gosec // the repository's own policy file
	if errors.Is(err, os.ErrNotExist) {
		return proto.Errf(proto.CodeInvalid, "add "+guard.File+" by pull request: docs/design/guard.md §4 has a starting one",
			"dispatch run: "+guard.File+" is missing: runs take their permissions from it, so none starts without it")
	}
	if err != nil {
		return err
	}
	if _, err := guard.Load(b); err != nil {
		return proto.Errf(proto.CodeInvalid, "correct it by pull request, and check it with aries guard --check",
			"dispatch run: "+guard.File+": "+err.Error())
	}
	return nil
}

// openLog opens the dispatcher's log for appending, 0600 in its 0700
// directory.
func openLog(paths dispatch.Paths) (*os.File, error) {
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(paths.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// envValue is the value of name in env (NAME=value strings), or "".
func envValue(env []string, name string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v
		}
	}
	return ""
}

// dispatchKey reads the API key from the credential store, and says
// which store it read.
func (r *runner) dispatchKey(ctx context.Context) (string, error) {
	store, err := r.credentials(ctx)
	if err != nil {
		return "", err
	}
	key, ok, err := store.Get(ctx, dispatch.KeyName)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", proto.Errf(proto.CodeInvalid, "keep one with `aries dispatch key set`, its key on standard input",
			"no API key is kept for aries dispatch in "+store.Name())
	}
	r.notef("the API key was read from %s", store.Name())
	return key, nil
}

// credentials opens the store the API key is kept in.
func (r *runner) credentials(ctx context.Context) (credential.Store, error) {
	if r.env.Credentials != nil {
		return r.env.Credentials(ctx)
	}
	return credential.Open(ctx, credential.Options{GOOS: r.env.GOOS, Getenv: r.env.Getenv, Home: r.env.UserHomeDir})
}

func dispatchKey(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("dispatch key")
	pos, err := parse(fs, args, dispatchUsage)
	if err != nil {
		return err
	}
	if len(pos) != 1 || (pos[0] != "set" && pos[0] != "remove") {
		return usagef(dispatchUsage, "dispatch key takes set or remove")
	}
	store, err := r.credentials(ctx)
	if err != nil {
		return err
	}
	if pos[0] == "remove" {
		if err := store.Remove(ctx, dispatch.KeyName); err != nil {
			return err
		}
		return r.say(map[string]string{"removed": store.Name()}, "removed the API key from %s", store.Name())
	}
	if r.env.Terminal() {
		return proto.Errf(proto.CodeInvalid, "pipe the key in, from a password manager or a file of your own: `aries dispatch key set < FILE`",
			"aries dispatch key set reads the key from standard input, so that it never shows on the screen")
	}
	b, err := io.ReadAll(io.LimitReader(r.env.Stdin, 4096))
	if err != nil {
		return err
	}
	key := strings.TrimSpace(string(b))
	if key == "" || strings.ContainsAny(key, " \t\r\n") {
		return proto.Errf(proto.CodeInvalid, "give the key alone, on one line, on standard input",
			"standard input holds no key, or more than one word")
	}
	if err := store.Set(ctx, dispatch.KeyName, key); err != nil {
		return err
	}
	return r.say(map[string]string{"kept": store.Name()}, "kept the API key in %s", store.Name())
}

// say prints doc with --json, else a line.
func (r *runner) say(doc any, format string, a ...any) error {
	if r.json {
		r.emit(doc)
		return nil
	}
	_, _ = fmt.Fprintf(r.env.Stdout, format+"\n", a...)
	return nil
}

func dispatchStop(r *runner, args []string) error {
	fs := r.newFlags("dispatch stop")
	now := fs.Bool("now", false, "also interrupt its runs (SIGINT, then SIGTERM after 30s)")
	pos, err := parse(fs, args, dispatchUsage)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef(dispatchUsage, "dispatch stop takes no arguments")
	}
	paths, err := r.dispatchPaths()
	if err != nil {
		return err
	}
	if !dispatch.Running(paths.Lock) {
		return r.say(map[string]bool{"running": false},
			"no dispatcher runs for this project on this machine; to stop every dispatcher, take the lock: `aries lock acquire %s --for 24h`", dispatch.PauseLock)
	}
	mode, does := dispatch.StopDrain, "it starts nothing more, lets its runs end, then exits"
	if *now {
		mode, does = dispatch.StopNow, "it interrupts its runs, then exits"
	}
	if err := dispatch.WriteStop(paths.Stop, mode); err != nil {
		return err
	}
	return r.say(map[string]any{"running": true, "stop": mode}, "asked the dispatcher to stop: %s", does)
}

func dispatchStatus(r *runner, args []string) error {
	fs := r.newFlags("dispatch status")
	pos, err := parse(fs, args, dispatchUsage)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef(dispatchUsage, "dispatch status takes no arguments")
	}
	paths, err := r.dispatchPaths()
	if err != nil {
		return err
	}
	s, err := dispatch.LoadState(paths.State)
	if err != nil {
		return err
	}
	running, stop := dispatch.Running(paths.Lock), dispatch.ReadStop(paths.Stop)
	if r.json {
		r.emit(struct {
			Running bool            `json:"running"`
			Stop    string          `json:"stop,omitempty"`
			State   *dispatch.State `json:"state"`
		}{running, stop, s})
		return nil
	}
	printDispatchStatus(r.env.Stdout, s, running, stop)
	return nil
}

// printDispatchStatus prints what the state file holds (dispatcher.md
// §12): whether it runs, what holds it, the budget, the CI failures and
// the runs.
func printDispatchStatus(w io.Writer, s *dispatch.State, running bool, stop string) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format+"\n", a...) }
	switch {
	case running && stop != "":
		p("dispatcher: running (pid %d, since %s), asked to stop (%s)", s.PID, when(s.Since), stop)
	case running:
		p("dispatcher: running (pid %d, since %s)", s.PID, when(s.Since))
	default:
		p("dispatcher: not running")
	}
	if !s.WokeAt.IsZero() {
		p("last wake: %s, %s", esc(s.Wake), when(s.WokeAt))
	}
	if running && s.RunsLock != "" {
		p("run slots: %s, %d at once (this principal's)", esc(s.RunsLock), s.Capacity)
	}
	if f := (dispatch.Filter{Models: s.Models, Labels: s.Labels}); running && f.Active() {
		p("scope: %s", esc(f.String()))
	}
	if s.Hold != "" {
		p("hold: %s: %s", esc(s.Hold), esc(s.HoldWhy))
	}
	if s.Budget.Day != "" {
		p("budget: %d of %d capped output tokens (Opus and the labels marked capped) on %s (read %s)", s.Budget.Output, s.Budget.Cap, esc(s.Budget.Day), when(s.Budget.At))
	}
	p("CI failures in a row: %d", s.Failures)
	if s.Stopped != "" {
		p("stopped: %s, until `aries dispatch run --clear`", esc(s.Stopped))
	}
	printSweep(p, s.Sweep)
	if len(s.Runs) == 0 {
		p("runs: none")
		return
	}
	live := 0
	for _, run := range s.Runs {
		if run.Alive() {
			live++
		}
	}
	p("runs: %d live, %d ended", live, len(s.Runs)-live)
	for _, run := range s.Runs {
		state := "live"
		switch {
		case run.Alive():
		case run.Live():
			// Unended, and no process: it ended while no dispatcher watched.
			state = "ended unknown"
		default:
			state = "ended " + run.Outcome
		}
		line := fmt.Sprintf("  %s  %s  %s  session %s  pid %d  started %s", esc(run.Issue), esc(run.Model), esc(state),
			esc(run.Session), run.PID, when(run.Started))
		if run.PR != "" {
			line += "  " + esc(run.PR)
		}
		if run.CI != "" {
			line += "  ci " + esc(run.CI)
		}
		switch {
		case run.Cleaned:
			line += "  cleaned"
		case run.Left:
			line += "  worktree left: " + esc(run.Worktree)
		default:
			line += "  " + esc(run.Worktree)
		}
		p("%s", line)
	}
}

// printSweep prints what the last sweep found (dispatcher.md §8): when it
// ran, the default branch's commit it read, whether one is due, and the
// broken PRs it reworked or named, latest last.
func printSweep(p func(string, ...any), sw dispatch.Sweep) {
	if sw.At.IsZero() {
		return
	}
	line := fmt.Sprintf("last sweep: %s, main %s", when(sw.At), esc(sw.Main))
	if sw.Due {
		line += ", another due at the next wake"
	}
	p("%s", line)
	const shown = 10
	rws := sw.Reworks
	if len(rws) > shown {
		rws = rws[len(rws)-shown:]
	}
	for _, rw := range rws {
		if rw.Action == dispatch.SweepHeld {
			continue // said only once it is named
		}
		l := fmt.Sprintf("  PR %d  %s  %s  %s", rw.PR, esc(rw.Issue), esc(rw.Kind), esc(rw.Action))
		if rw.Rule != "" {
			l += " [" + esc(rw.Rule) + "]"
		}
		if rw.Run != "" {
			l += "  session " + esc(rw.Run)
		}
		p("%s  at %s", l, when(rw.At))
	}
}

// newUUID returns a random (version 4) UUID, as Claude Code's
// --session-id takes.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// dispatchBrief prints the brief for an issue, rendered from the
// project's template as the dispatcher renders its runs' (dispatcher.md
// §7, As built: the brief template), for a coordinator to send to a
// session: a Desktop brief by default, with its hand-written section.
// It reads the issue and writes nothing, unless --record: then it
// records the brief on the issue (design §22), with the model, effort and
// session given, and prints only the text to send. Without --session the
// record names none, and the first session to start the issue joins it
// to its claim: a coordinator need not know the worker's session. With --text it
// records that text instead of rendering one: how the dispatcher
// records the brief it rendered for a run.
func dispatchBrief(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("dispatch brief")
	harness := fs.String("harness", brief.Desktop, "the harness the brief is for: "+brief.Desktop+" (a Desktop session) or "+brief.Headless+" (a headless run)")
	note := fs.String("note", "", "a Desktop brief's hand-written section: what this session needs that the issue and the steps do not say")
	session := fs.String("session", "", "the session the brief is for, as the record names it: a headless run's session, or a session that holds the issue; without it, a recorded brief is joined to the first session that starts the issue")
	worktree := fs.String("worktree", "", "a headless brief's worktree")
	record := fs.Bool("record", false, "record the brief on the issue, with --model, --effort and any --session, and print the text to send")
	model := fs.String("model", "", "the record's full model id, such as claude-sonnet-5-5")
	effort := fs.String("effort", "default", "the record's effort: low, medium, high, xhigh, max or default")
	given := fs.String("text", "", "with --record: the brief to record, or - for standard input, instead of one rendered here")
	template := fs.String("template", "", "with --text: the template the text was rendered from, brief@N (default: the checkout's)")
	pos, err := parse(fs, args, dispatchUsage)
	if err != nil {
		return err
	}
	switch {
	case len(pos) != 1:
		return usagef(dispatchUsage, "dispatch brief takes one issue id")
	case *harness != brief.Desktop && *harness != brief.Headless:
		return usagef(dispatchUsage, "--harness must be %s or %s", brief.Desktop, brief.Headless)
	case *note != "" && *harness != brief.Desktop:
		return usagef(dispatchUsage, "--note is for a Desktop brief; a headless brief has no hand-written section")
	case *record && *model == "":
		return usagef(dispatchUsage, "--record needs --model, which its first line names")
	case *record && *harness == brief.Headless && *session == "":
		return usagef(dispatchUsage, "--record of a headless brief needs --session: the brief names the session its run claims under")
	case *given != "" && !*record:
		return usagef(dispatchUsage, "--text is the brief to record: give --record too")
	case *template != "" && *given == "":
		return usagef(dispatchUsage, "--template names the template of a --text brief")
	case *given != "" && (*note != "" || *worktree != ""):
		return usagef(dispatchUsage, "--text records the brief as given: --note and --worktree are for one rendered here")
	}
	text, name, err := briefText(ctx, r, pos[0], *given, *template, brief.Input{Harness: *harness, Session: *session, Worktree: *worktree, Note: *note})
	if err != nil {
		return err
	}
	var rec proto.BriefResult
	if *record {
		if err := r.call(ctx, proto.OpBrief, proto.BriefArgs{ID: pos[0], Harness: *harness, Model: *model, Effort: *effort,
			Session: *session, Template: name, Text: text, Idem: proto.NewIdem("brief")}, &rec); err != nil {
			return err
		}
	}
	if r.json {
		doc := struct {
			Issue    string             `json:"issue"`
			Harness  string             `json:"harness"`
			Template string             `json:"template"`
			SHA256   string             `json:"sha256"`
			Brief    string             `json:"brief"`
			Comment  string             `json:"comment,omitempty"`
			Recorded *proto.BriefResult `json:"recorded,omitempty"`
		}{Issue: pos[0], Harness: *harness, Template: name, SHA256: brief.Hash(text), Brief: text}
		if *record {
			doc.Comment = brief.Comment(brief.Record{Harness: *harness, Model: *model, Effort: *effort, Session: *session, Template: name}, text)
			doc.Recorded = &rec
		}
		r.emit(doc)
		return nil
	}
	_, _ = io.WriteString(r.env.Stdout, text)
	return nil
}

// briefText is the brief for issue id and the template it names: given,
// read with "-" from standard input, under the template name given or
// the checkout's; or else rendered from the checkout's template for in.
func briefText(ctx context.Context, r *runner, id, given, name string, in brief.Input) (string, string, error) {
	if given != "" && name != "" {
		text, err := r.text(given)
		return text, name, err
	}
	top, err := dispatch.RepoTop(ctx, r.dir)
	if err != nil {
		return "", "", proto.Errf(proto.CodeInvalid, "run it in a git checkout of the project", "dispatch brief: "+err.Error())
	}
	tmpl, err := brief.Load(top)
	if err != nil {
		return "", "", err
	}
	if given != "" {
		text, err := r.text(given)
		return text, tmpl.Name(), err
	}
	if in.Forge, err = briefForge(top); err != nil {
		return "", "", err
	}
	var show proto.ShowResult
	if err := r.call(ctx, proto.OpShow, proto.ShowArgs{ID: id, Full: true}, &show); err != nil {
		return "", "", err
	}
	is := show.Issue
	in.Issue, in.Items, in.Handoff, in.Branch = is, show.Items, show.Handoff, gitx.Branch(is.Type, is.ID, is.Title)
	return tmpl.Render(in), tmpl.Name(), nil
}
