package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/ariesworx/aries/internal/pqtls"
	"github.com/ariesworx/aries/internal/telemetry"
)

// RunEnv is what Run takes from its process.
type RunEnv struct {
	// Version is the relay's build version.
	Version string
	// Getenv reads the process's environment: the OTEL_* variables, a
	// workload's platform variables and ARIES_TRANSPORT. Nil reads none.
	Getenv func(string) string
	// Machine names this machine to the server.
	Machine string
	// Logger is the relay's log. Nil discards.
	Logger *slog.Logger
	// Stdout is where the stdout adapter writes.
	Stdout io.Writer
	// Listener and ReceiverListener, if set, are served in place of ones
	// opened at listen: and receiver.listen.
	Listener, ReceiverListener net.Listener
}

// stopWait bounds the last export, and the receiver's last POSTs, at the
// end.
const stopWait = 5 * time.Second

// Run carries cfg's projects' logs, and the receiver's POSTs, to the
// adapter until ctx ends.
func Run(ctx context.Context, cfg *Config, env RunEnv) (err error) {
	log := env.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	adapter, err := newAdapter(cfg, env)
	if err != nil {
		return err
	}
	defer func() {
		stop, done := context.WithTimeout(context.WithoutCancel(ctx), stopWait)
		defer done()
		err = errors.Join(err, adapter.Close(stop))
	}()
	serve := env.Listener != nil || cfg.Listen != Off
	tel, err := telemetry.NewRelay(ctx, telemetry.RelayConfig{Version: env.Version, Getenv: env.Getenv, Logger: log, Pull: serve,
		Projects: cfg.Limits.Projects})
	if err != nil {
		return err
	}
	defer func() {
		stop, done := context.WithTimeout(context.WithoutCancel(ctx), stopWait)
		defer done()
		err = errors.Join(err, tel.Shutdown(stop))
	}()
	rl, err := New(cfg, Env{Version: env.Version, Getenv: env.Getenv, Machine: env.Machine, Adapter: adapter, Metrics: tel, Logger: log})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	l := env.Listener
	if l == nil && cfg.Listen != Off {
		if l, err = telemetry.Listen(ctx, cfg.Listen); err != nil {
			return fmt.Errorf("relay: %w", err)
		}
	}
	served := make(chan error, 2)
	running := 0
	if l != nil {
		running++
		go func() {
			err := tel.Serve(ctx, l, telemetry.ServeOptions{Ready: rl.Ready, Logger: log})
			cancel() // the listener failed: stop, rather than relay unwatched
			served <- err
		}()
	}
	rcv, err := receiverServer(ctx, cfg, env, NewReceiver(cfg, adapter, tel, log))
	if err != nil {
		cancel()
		for range running {
			<-served
		}
		return err
	}
	if rcv != nil {
		running++
		go func() { served <- rcv.serve(ctx, cancel) }()
	}
	listen, receiving := Off, Off
	if l != nil {
		listen = l.Addr().String()
	}
	if rcv != nil {
		receiving = rcv.l.Addr().String()
	}
	log.Info("relay: started", "event", EventStart, "projects", len(cfg.Projects), "poll_interval", cfg.PollInterval.String(),
		"adapter", cfg.Adapter, "listen", listen, "receiver", receiving, "sign_in", signInKind(cfg))
	rl.Run(ctx)
	cancel()
	var errs []error
	for range running {
		errs = append(errs, <-served)
	}
	log.Info("relay: stopped", "event", EventStop)
	return errors.Join(errs...)
}

// newAdapter makes cfg's adapter.
func newAdapter(cfg *Config, env RunEnv) (Adapter, error) {
	switch cfg.Adapter {
	case AdapterStdout:
		if env.Stdout == nil {
			return nil, errors.New("relay: the stdout adapter has no output")
		}
		return NewStdout(env.Stdout), nil
	case AdapterNATS:
		return NewNATS(cfg.NATS, env.Version, cfg.Limits.PublishTimeout)
	}
	return nil, fmt.Errorf("relay: adapter %q is not built in", cfg.Adapter)
}

// signInKind says how the relay signs in, for the log: key or a
// workload's kind, never the key's path or a token.
func signInKind(cfg *Config) string {
	if cfg.Workload != nil {
		return "workload " + cfg.Workload.Kind
	}
	return "key"
}

// receiving is the receiver's HTTP server and its listener.
type receiving struct {
	srv *http.Server
	l   net.Listener
	tls bool
	// drain is how long the POSTs in flight may finish at the stop;
	// then base, every request's context, is cancelled, which ends a
	// Publish in flight, and serve waits for every handler to return,
	// so that the adapter is not used once Run closes it.
	drain      time.Duration
	cancelBase context.CancelFunc
	handlers   *tracker
}

// tracker counts the handlers running, and once closed refuses more.
type tracker struct {
	mu     sync.Mutex
	n      int
	closed bool
	idle   *sync.Cond
}

func newTracker() *tracker {
	t := &tracker{}
	t.idle = sync.NewCond(&t.mu)
	return t
}

// enter counts a handler in, or reports false once closed.
func (t *tracker) enter() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.n++
	return true
}

func (t *tracker) leave() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n--
	if t.n == 0 {
		t.idle.Broadcast()
	}
}

// closeAndWait refuses new handlers and waits for those running.
func (t *tracker) closeAndWait() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	for t.n > 0 {
		t.idle.Wait()
	}
}

// wrap counts h's calls in t; a call after the stop is answered 503.
func (t *tracker) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !t.enter() {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		defer t.leave()
		h.ServeHTTP(w, req)
	})
}

// receiverServer opens the receiver's listener, or returns nil when
// receiver.listen is off and none was given.
func receiverServer(ctx context.Context, cfg *Config, env RunEnv, h http.Handler) (*receiving, error) {
	r := cfg.Receiver
	l := env.ReceiverListener
	if l == nil && r.Listen == Off {
		return nil, nil
	}
	handlers := newTracker()
	base, cancelBase := context.WithCancel(context.WithoutCancel(ctx))
	srv := &http.Server{
		Handler:           handlers.wrap(h),
		BaseContext:       func(net.Listener) context.Context { return base },
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30*time.Second + cfg.Limits.PublishTimeout,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
	}
	useTLS := r.TLSCert != ""
	if useTLS {
		cert, err := tls.LoadX509KeyPair(r.TLSCert, r.TLSKey)
		if err != nil {
			cancelBase()
			return nil, fmt.Errorf("relay: receiver: read tls_cert and tls_key: %w; fix: give a PEM certificate and its key", err)
		}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
		kex, _ := pqtls.Parse(r.KeyExchange, "") // checked when read
		kex.Apply(srv.TLSConfig)
		if !kex.IsHybrid() && env.Logger != nil {
			env.Logger.Warn("relay: receiver.key_exchange is any, so a sink that offers no post-quantum hybrid gets a classical key exchange; hybrid and TLS 1.3 are the default, and a release by "+pqtls.Removal+" removes any; fix: remove receiver.key_exchange: any once the sink offers X25519MLKEM768 and TLS 1.3 (docs/relay.md)",
				"event", EventReceiverKeyExchangeAny)
		}
	}
	if l == nil {
		var lc net.ListenConfig
		var err error
		if l, err = lc.Listen(ctx, "tcp", r.Listen); err != nil {
			cancelBase()
			return nil, fmt.Errorf("relay: receiver: %w; fix: set receiver.listen to a free address of this machine", err)
		}
	}
	return &receiving{srv: srv, l: l, tls: useTLS, drain: stopWait, cancelBase: cancelBase, handlers: handlers}, nil
}

// serve answers on the listener until ctx ends, then lets the POSTs in
// flight finish for drain, cancels what is left, and returns once every
// handler has. A listener that fails cancels the relay.
func (r *receiving) serve(ctx context.Context, cancel context.CancelFunc) error {
	defer func() {
		r.cancelBase()
		_ = r.srv.Close()
		r.handlers.closeAndWait()
	}()
	errc := make(chan error, 1)
	go func() {
		var err error
		if r.tls {
			err = r.srv.ServeTLS(r.l, "", "")
		} else {
			err = r.srv.Serve(r.l)
		}
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errc <- err
	}()
	select {
	case err := <-errc:
		cancel()
		if err != nil {
			return fmt.Errorf("relay: receiver: %w", err)
		}
		return nil
	case <-ctx.Done():
	}
	stop, done := context.WithTimeout(context.WithoutCancel(ctx), r.drain)
	defer done()
	err := r.srv.Shutdown(stop)
	if errors.Is(err, context.DeadlineExceeded) {
		// POSTs still in flight are cancelled, answered 503 by the
		// adapter's failure, and the sink retries or drops them.
		err = nil
	}
	return errors.Join(err, <-errc)
}
