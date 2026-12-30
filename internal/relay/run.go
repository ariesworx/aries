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
	"time"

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
}

// receiverServer opens the receiver's listener, or returns nil when
// receiver.listen is off and none was given.
func receiverServer(ctx context.Context, cfg *Config, env RunEnv, h http.Handler) (*receiving, error) {
	r := cfg.Receiver
	l := env.ReceiverListener
	if l == nil && r.Listen == Off {
		return nil, nil
	}
	srv := &http.Server{
		Handler:           h,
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
			return nil, fmt.Errorf("relay: receiver: read tls_cert and tls_key: %w; fix: give a PEM certificate and its key", err)
		}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	}
	if l == nil {
		var lc net.ListenConfig
		var err error
		if l, err = lc.Listen(ctx, "tcp", r.Listen); err != nil {
			return nil, fmt.Errorf("relay: receiver: %w; fix: set receiver.listen to a free address of this machine", err)
		}
	}
	return &receiving{srv: srv, l: l, tls: useTLS}, nil
}

// serve answers on the listener until ctx ends, then lets the POSTs in
// flight finish for stopWait. A listener that fails cancels the relay.
func (r *receiving) serve(ctx context.Context, cancel context.CancelFunc) error {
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
	stop, done := context.WithTimeout(context.WithoutCancel(ctx), stopWait)
	defer done()
	err := r.srv.Shutdown(stop)
	return errors.Join(err, <-errc)
}
