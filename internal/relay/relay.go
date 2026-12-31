package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/proto"
)

// errEvery is how often a project's failure that goes on is logged
// again.
const errEvery = 10 * time.Minute

// signInMargin is how long before its end a workload's sign-in is
// renewed.
const signInMargin = 2 * time.Minute

// Env is what a Relay takes from its process.
type Env struct {
	// Version is the relay's build version, which it tells the server.
	Version string
	// Getenv reads the process's environment: a workload's platform
	// variables, and ARIES_TRANSPORT. Nil reads none.
	Getenv func(string) string
	// Machine names this machine to the server.
	Machine string
	// Adapter is where the events go.
	Adapter Adapter
	// Metrics counts; nil counts nothing.
	Metrics Metrics
	// Logger is the relay's log. Nil discards.
	Logger *slog.Logger
	// Now is the clock a sign-in's end is read on. Nil is time.Now.
	Now func() time.Time
}

// Relay runs a log reader for each project of its config.
type Relay struct {
	cfg     *Config
	env     Env
	log     *slog.Logger
	metrics Metrics
	cursors *Cursors
	pace    *pacer

	// signMu serializes a workload's sign-in; signGen counts sign-ins,
	// so that a connection made with an older one is made again.
	signMu  sync.Mutex
	signGen int

	mu      sync.Mutex
	pending map[string]bool // projects not yet read once
	ready   chan struct{}

	// kexWarned holds the projects whose server's classical key
	// exchange was logged (warnKex), at most one entry for each of
	// cfg's projects.
	kexMu     sync.Mutex
	kexWarned map[string]bool

	// dial and signInFn are client.Dial and signIn; tests replace them.
	dial     func(ctx context.Context, project string, onPush func(proto.Push)) (conn, error)
	signInFn func(ctx context.Context) (int, error)
}

// conn is what the relay uses of a *client.Conn.
type conn interface {
	Call(ctx context.Context, op string, args, result any) error
	Err() error
	Close() error
}

// New makes the relay of cfg, opening its cursors.
func New(cfg *Config, env Env) (*Relay, error) {
	if env.Getenv == nil {
		env.Getenv = func(string) string { return "" }
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.Adapter == nil {
		return nil, errors.New("relay: no adapter")
	}
	m := env.Metrics
	if m == nil {
		m = nopMetrics{}
	}
	log := env.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	cursors, err := OpenCursors(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	pending := map[string]bool{}
	for _, p := range cfg.Projects {
		pending[p] = true
	}
	rl := &Relay{cfg: cfg, env: env, log: log, metrics: m, cursors: cursors, pending: pending, ready: make(chan struct{})}
	rl.dial, rl.signInFn = rl.dialClient, rl.signIn
	return rl, nil
}

// Cursors are the relay's cursors.
func (rl *Relay) Cursors() *Cursors { return rl.cursors }

// Ready is "" once every project's log was read once to its head, or
// refused for a head behind its cursor, and otherwise what /readyz says.
func (rl *Relay) Ready(context.Context) string {
	select {
	case <-rl.ready:
		return ""
	default:
		return "a project's log has not been read yet"
	}
}

func (rl *Relay) readOnce(project string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if !rl.pending[project] {
		return
	}
	delete(rl.pending, project)
	if len(rl.pending) == 0 {
		close(rl.ready)
	}
}

// Run reads every project's log until ctx ends: at once, then whenever
// the project's watch rings and every poll_interval.
func (rl *Relay) Run(ctx context.Context) {
	rl.pace = newPacer(rl.cfg.Limits.PagesPerSecond)
	defer rl.pace.stop()
	var wg sync.WaitGroup
	for _, p := range rl.cfg.Projects {
		wg.Go(func() { rl.runProject(ctx, p) })
	}
	wg.Wait()
}

// runProject is one project's reader, with its connection and doorbell.
func (rl *Relay) runProject(ctx context.Context, project string) {
	src := &connSource{rl: rl, project: project, bell: make(chan struct{}, 1)}
	defer src.close()
	r := NewReader(ReaderConfig{Project: project, Source: rl.cfg.Source, Page: rl.cfg.Limits.Page, PublishTimeout: rl.cfg.Limits.PublishTimeout,
		Src: src, Adapter: rl.env.Adapter, Cursors: rl.cursors, Metrics: rl.metrics, Logger: rl.log, Pace: rl.pace.wait, Now: rl.env.Now})
	var failing time.Time
	for {
		err := src.ready(ctx)
		if err == nil {
			err = r.CatchUp(ctx)
		}
		if err == nil || errors.Is(err, ErrCursorAhead) {
			rl.readOnce(project)
		}
		if ctx.Err() != nil {
			return
		}
		failing = rl.report(project, err, failing)
		if src.conn != nil && src.conn.Err() != nil {
			src.close()
		}
		timer := time.NewTimer(rl.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-src.bell:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// report counts and logs err, a round's outcome, sampled by errEvery
// from failing, when the project's failure was last logged; it returns
// the new failing.
func (rl *Relay) report(project string, err error, failing time.Time) time.Time {
	if err == nil || errors.Is(err, ErrCursorAhead) {
		// The reader says itself that it refuses to move.
		if err == nil && !failing.IsZero() {
			rl.log.Info("relay: a project's log is read again", "event", EventReadRecovered, "project", project)
		}
		return time.Time{}
	}
	event, op, code := EventReadFailed, OpEvents, codeOf(err)
	if pe, ok := errors.AsType[*publishError](err); ok {
		event = EventPublishFailed
		err = pe
	} else {
		if re, ok := errors.AsType[*readError](err); ok {
			op = re.op
		}
		rl.metrics.ReadError(project, op, code)
	}
	now := rl.env.Now()
	if !failing.IsZero() && now.Sub(failing) < errEvery {
		return failing
	}
	rl.log.Warn("relay: a project's log could not be delivered; it is read again from its cursor", "event", event,
		"project", project, "op", op, "code", code, "err", err.Error())
	return now
}

// codeOf is err's protocol code, or other.
func codeOf(err error) string {
	if pe, ok := errors.AsType[*proto.Error](err); ok {
		return string(pe.Code)
	}
	return "other"
}

// connSource is a project's log read over its connection: made when it
// is missing, lost or older than the sign-in, and watched, so that an
// issue's events ring the bell.
type connSource struct {
	rl      *Relay
	project string
	bell    chan struct{}
	conn    conn
	gen     int
}

// ready makes the connection if it is missing.
func (s *connSource) ready(ctx context.Context) error {
	gen, err := s.rl.signInFn(ctx)
	if err != nil {
		return &readError{op: OpConnect, err: err}
	}
	if s.conn != nil && s.conn.Err() == nil && s.gen == gen {
		return nil
	}
	s.close()
	conn, err := s.rl.dial(ctx, s.project, s.ring)
	if err != nil {
		return &readError{op: OpConnect, err: err}
	}
	s.conn, s.gen = conn, gen
	wctx, cancel := context.WithTimeout(ctx, s.rl.cfg.Limits.RequestTimeout)
	defer cancel()
	var wr proto.WatchResult
	if err := conn.Call(wctx, proto.OpWatch, proto.WatchArgs{Events: true}, &wr); err != nil {
		// The poll still reads it; the doorbell only shortens the wait.
		s.rl.metrics.ReadError(s.project, OpWatch, codeOf(err))
		s.rl.log.Warn("relay: a project's watch failed; its log is read every poll_interval", "event", EventReadFailed,
			"project", s.project, "op", OpWatch, "code", codeOf(err), "err", err.Error())
	}
	return nil
}

// warnKex logs, once a process for project, the client's warning of a
// connection to its server that negotiated no post-quantum key exchange,
// or a profile that cannot apply over SSH (docs/design/pqc.md §5.3):
// a fixed message, and its transport, exchange and profile as fields,
// never its text, which names the server's host.
func (rl *Relay) warnKex(project string, w client.Warning) {
	rl.kexMu.Lock()
	defer rl.kexMu.Unlock()
	if rl.kexWarned[project] {
		return
	}
	if rl.kexWarned == nil {
		rl.kexWarned = map[string]bool{}
	}
	rl.kexWarned[project] = true
	if w.Profile != "" {
		rl.log.Warn("relay: a project's crypto profile cannot apply over SSH, whose key exchange is not ML-KEM-1024; fix: connect over HTTPS",
			"event", EventKeyExchangeClassical, "project", project, "transport", w.Transport, "key_exchange", w.KeyExchange, "profile", w.Profile)
		return
	}
	rl.log.Warn("relay: a project's server negotiated no post-quantum key exchange, which a release by 31 March 2027 refuses; fix: have the server's operator offer X25519MLKEM768 over HTTPS, or OpenSSH 9.9 or later over SSH",
		"event", EventKeyExchangeClassical, "project", project, "transport", w.Transport, "key_exchange", w.KeyExchange)
}

// dialClient connects to project's server as the relay's principal.
func (rl *Relay) dialClient(ctx context.Context, project string, onPush func(proto.Push)) (conn, error) {
	cc, err := rl.cfg.Client(project)
	if err != nil {
		return nil, err
	}
	opts := client.Options{Version: rl.env.Version, Machine: rl.env.Machine, Getenv: rl.getenv, UserHomeDir: noHome,
		Timeout: rl.cfg.Limits.RequestTimeout, Now: rl.env.Now, OnPush: onPush, Warn: func(w client.Warning) { rl.warnKex(project, w) }}
	if rl.cfg.Workload != nil {
		opts.DataDir = rl.cfg.DataDir
	}
	c, err := client.Dial(ctx, cc, opts)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// ring is the doorbell: any push says that something was committed.
func (s *connSource) ring(proto.Push) {
	select {
	case s.bell <- struct{}{}:
	default:
	}
}

// Events reads a page of the log.
func (s *connSource) Events(ctx context.Context, after int64, limit int) (proto.EventsResult, error) {
	var res proto.EventsResult
	if s.conn == nil {
		return res, errors.New("not connected")
	}
	ctx, cancel := context.WithTimeout(ctx, s.rl.cfg.Limits.RequestTimeout)
	defer cancel()
	err := s.conn.Call(ctx, proto.OpEvents, proto.EventsArgs{After: after, Limit: limit}, &res)
	return res, err
}

func (s *connSource) close() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// getenv is the environment the client reads: the configured key as its
// key file, and no ambient private key or ssh-agent, so that the relay
// offers its own key and nothing else, as Sextant does.
func (rl *Relay) getenv(k string) string {
	switch k {
	case client.EnvKeyFile:
		return rl.cfg.KeyFile()
	case client.EnvPrivateKey, "SSH_AUTH_SOCK":
		return ""
	}
	return rl.env.Getenv(k)
}

// noHome is the home directory the relay has none of: it never offers
// the default identities of a home's .ssh.
func noHome() (string, error) {
	return "", errors.New("aries-relay offers only the key its config names")
}

// signIn renews a workload's sign-in when it is missing or about to end,
// and returns the sign-in's generation; with a key it does nothing.
func (rl *Relay) signIn(ctx context.Context) (int, error) {
	if rl.cfg.Workload == nil {
		return 0, nil
	}
	rl.signMu.Lock()
	defer rl.signMu.Unlock()
	cc, err := rl.cfg.Client(rl.cfg.Projects[0])
	if err != nil {
		return 0, err
	}
	if s, err := client.LoadSignIn(rl.cfg.DataDir, cc.Server.URL); err == nil && s != nil && s.Live(rl.env.Now().Add(signInMargin)) {
		return rl.signGen, nil
	}
	ctx, cancel := context.WithTimeout(ctx, rl.cfg.Limits.RequestTimeout)
	defer cancel()
	info, err := client.FetchServerInfo(ctx, cc)
	if err != nil {
		return 0, err
	}
	s, err := client.WorkloadLogin(ctx, cc, info, rl.cfg.Workload.Kind, rl.cfg.Workload.Provider, rl.env.Machine, client.WorkloadEnv{Getenv: rl.env.Getenv})
	if err != nil {
		return 0, err
	}
	if err := client.SaveSignIn(rl.cfg.DataDir, s); err != nil {
		return 0, fmt.Errorf("relay: keep the sign-in: %w", err)
	}
	// The connections signed in with the last one end with it.
	rl.signGen++
	return rl.signGen, nil
}

// pacer spaces the reads of every project: at most perSecond pages.
type pacer struct {
	t *time.Ticker
}

func newPacer(perSecond int) *pacer {
	return &pacer{t: time.NewTicker(time.Second / time.Duration(max(perSecond, 1)))}
}

// wait waits for the next read's turn.
func (p *pacer) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.t.C:
		return nil
	}
}

func (p *pacer) stop() { p.t.Stop() }
