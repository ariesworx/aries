// Package natspub is the NATS adapter of [eventbus.Publisher]. The
// domain port in internal/eventbus stays standard-library only; this
// package is the one that imports the NATS client.
//
// Publish never blocks: a full buffer drops the newest event. A single
// worker drains the buffer, reconnects with the NATS client, and
// publishes with a timeout. Close drains what is queued, up to
// DrainTimeout, and stops the worker.
package natspub

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/nats-io/nats.go"
)

// Defaults match ariesd's nats: settings.
const (
	DefaultPrefix         = "aries"
	DefaultBufferSize     = 1024
	DefaultPublishTimeout = 2 * time.Second
	DefaultDrainTimeout   = 5 * time.Second
)

// Metrics records the publisher's counters. A nil Metrics is a no-op.
type Metrics interface {
	Published()
	Dropped()
	Error()
	QueueDepth(n int)
}

// Config opens a publisher. An empty URL returns [eventbus.NopPublisher]
// without dialing.
type Config struct {
	URL                 string
	SubjectPrefix       string
	JetStream           bool
	IncludeArgSummaries bool
	UsernameFile        string
	PasswordFile        string
	CredsFile           string
	NKeyFile            string
	TokenFile           string
	TLSCAFile           string
	TLSCertFile         string
	TLSKeyFile          string
	BufferSize          int
	PublishTimeout      time.Duration
	DrainTimeout        time.Duration
	Metrics             Metrics

	dial func(Config) (bus, error)
}

type bus interface {
	publish(ctx context.Context, subject string, data []byte, msgID string, js bool) error
	close()
}

// Open returns a publisher for cfg. An empty URL returns
// [eventbus.NopPublisher] and starts nothing.
func Open(cfg Config) (eventbus.Publisher, error) {
	if strings.TrimSpace(cfg.URL) == "" {
		return eventbus.NopPublisher{}, nil
	}
	if cfg.SubjectPrefix == "" {
		cfg.SubjectPrefix = DefaultPrefix
	}
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = DefaultBufferSize
	}
	if cfg.PublishTimeout <= 0 {
		cfg.PublishTimeout = DefaultPublishTimeout
	}
	if cfg.DrainTimeout <= 0 {
		cfg.DrainTimeout = DefaultDrainTimeout
	}
	dial := cfg.dial
	if dial == nil {
		dial = dialNATS
	}
	b, err := dial(cfg)
	if err != nil {
		return nil, err
	}
	p := &Publisher{
		cfg:  cfg,
		bus:  b,
		ch:   make(chan eventbus.Event, cfg.BufferSize),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	go p.loop()
	return p, nil
}

// Publisher is a non-blocking NATS [eventbus.Publisher].
type Publisher struct {
	cfg     Config
	bus     bus
	ch      chan eventbus.Event
	stop    chan struct{}
	done    chan struct{}
	mu      sync.Mutex
	closed  bool
	dropped atomic.Int64
}

// Publish enqueues evt. It never blocks: a full buffer drops evt.
func (p *Publisher) Publish(_ context.Context, evt eventbus.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		p.drop()
		return
	}
	select {
	case p.ch <- evt:
		p.metrics().QueueDepth(len(p.ch))
	default:
		p.drop()
	}
}

func (p *Publisher) drop() {
	p.dropped.Add(1)
	p.metrics().Dropped()
}

// Close drains queued events up to DrainTimeout, then stops the worker
// and the NATS connection.
func (p *Publisher) Close(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.done
		return nil
	}
	p.closed = true
	close(p.ch)
	p.mu.Unlock()

	timeout := p.cfg.DrainTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remain := time.Until(deadline); remain < timeout {
			timeout = remain
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-p.done:
		return nil
	case <-timer.C:
		close(p.stop)
		p.bus.close()
		<-p.done
		return context.DeadlineExceeded
	case <-ctx.Done():
		close(p.stop)
		p.bus.close()
		<-p.done
		return ctx.Err()
	}
}

func (p *Publisher) loop() {
	defer close(p.done)
	defer p.bus.close()
	for {
		select {
		case <-p.stop:
			return
		case evt, ok := <-p.ch:
			if !ok {
				return
			}
			p.metrics().QueueDepth(len(p.ch))
			p.deliver(evt)
		}
	}
}

func (p *Publisher) deliver(evt eventbus.Event) {
	if !p.cfg.IncludeArgSummaries {
		evt = stripArgs(evt)
	}
	subject, err := eventbus.Subject(p.cfg.SubjectPrefix, evt.ProjectID, evt.EventType)
	if err != nil {
		p.metrics().Error()
		return
	}
	data, err := evt.MarshalJSON()
	if err != nil {
		p.metrics().Error()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.cfg.PublishTimeout)
	defer cancel()
	msgID := ""
	if p.cfg.JetStream {
		msgID = evt.EventID
	}
	if err := p.bus.publish(ctx, subject, data, msgID, p.cfg.JetStream); err != nil {
		p.metrics().Error()
		return
	}
	p.metrics().Published()
}

func stripArgs(evt eventbus.Event) eventbus.Event {
	if evt.Started != nil {
		cp := *evt.Started
		cp.Args = nil
		evt.Started = &cp
	}
	if evt.Completed != nil {
		cp := *evt.Completed
		cp.Args = nil
		evt.Completed = &cp
	}
	return evt
}

func (p *Publisher) metrics() Metrics {
	if p.cfg.Metrics == nil {
		return nopMetrics{}
	}
	return p.cfg.Metrics
}

type nopMetrics struct{}

func (nopMetrics) Published()     {}
func (nopMetrics) Dropped()       {}
func (nopMetrics) Error()         {}
func (nopMetrics) QueueDepth(int) {}

type natsBus struct {
	nc *nats.Conn
	js nats.JetStreamContext
}

func dialNATS(cfg Config) (bus, error) {
	opts, err := natsOptions(cfg)
	if err != nil {
		return nil, err
	}
	nc, err := nats.Connect(cfg.URL, opts...)
	if err != nil {
		return nil, fmt.Errorf("nats: connect: %w", err)
	}
	b := &natsBus{nc: nc}
	if cfg.JetStream {
		js, err := nc.JetStream()
		if err != nil {
			nc.Close()
			return nil, fmt.Errorf("nats: jetstream: %w", err)
		}
		b.js = js
	}
	return b, nil
}

func (b *natsBus) publish(ctx context.Context, subject string, data []byte, msgID string, js bool) error {
	if js {
		if b.js == nil {
			return fmt.Errorf("nats: jetstream is not open")
		}
		opts := []nats.PubOpt{nats.Context(ctx)}
		if msgID != "" {
			opts = append(opts, nats.MsgId(msgID))
		}
		future, err := b.js.PublishAsync(subject, data, opts...)
		if err != nil {
			return err
		}
		select {
		case <-future.Ok():
			return nil
		case err := <-future.Err():
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := b.nc.Publish(subject, data); err != nil {
		return err
	}
	return b.nc.FlushTimeout(flushWait(ctx))
}

func flushWait(ctx context.Context) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		if d := time.Until(deadline); d > 0 {
			return d
		}
		return time.Millisecond
	}
	return DefaultPublishTimeout
}

func (b *natsBus) close() {
	if b.nc != nil {
		b.nc.Close()
	}
}

func natsOptions(cfg Config) ([]nats.Option, error) {
	opts := []nats.Option{
		nats.Name("ariesd"),
		nats.MaxReconnects(-1),
		nats.RetryOnFailedConnect(true),
		nats.Timeout(cfg.PublishTimeout),
	}
	switch {
	case cfg.UsernameFile != "":
		user, err := readSecretFile(cfg.UsernameFile)
		if err != nil {
			return nil, fmt.Errorf("nats: username_file: %w", err)
		}
		pass, err := readSecretFile(cfg.PasswordFile)
		if err != nil {
			return nil, fmt.Errorf("nats: password_file: %w", err)
		}
		opts = append(opts, nats.UserInfo(user, pass))
	case cfg.CredsFile != "":
		if err := checkSecretFile(cfg.CredsFile); err != nil {
			return nil, fmt.Errorf("nats: creds_file: %w", err)
		}
		opts = append(opts, nats.UserCredentials(cfg.CredsFile))
	case cfg.NKeyFile != "":
		if err := checkSecretFile(cfg.NKeyFile); err != nil {
			return nil, fmt.Errorf("nats: nkey_file: %w", err)
		}
		opt, err := nats.NkeyOptionFromSeed(cfg.NKeyFile)
		if err != nil {
			return nil, fmt.Errorf("nats: nkey_file: %w", err)
		}
		opts = append(opts, opt)
	case cfg.TokenFile != "":
		token, err := readSecretFile(cfg.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("nats: token_file: %w", err)
		}
		opts = append(opts, nats.Token(token))
	}
	if cfg.TLSCAFile != "" || cfg.TLSCertFile != "" || cfg.TLSKeyFile != "" || strings.HasPrefix(cfg.URL, "tls://") {
		tlsCfg, err := tlsConfig(cfg)
		if err != nil {
			return nil, err
		}
		opts = append(opts, nats.Secure(tlsCfg))
	}
	return opts, nil
}

func tlsConfig(cfg Config) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.TLSCAFile != "" {
		pem, err := os.ReadFile(cfg.TLSCAFile) //nolint:gosec // operator-named CA file
		if err != nil {
			return nil, fmt.Errorf("nats: tls_ca_file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("nats: tls_ca_file: no certificate in %s", cfg.TLSCAFile)
		}
		c.RootCAs = pool
	}
	if cfg.TLSCertFile != "" {
		if err := checkSecretFile(cfg.TLSKeyFile); err != nil {
			return nil, fmt.Errorf("nats: tls_key_file: %w", err)
		}
		cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			return nil, fmt.Errorf("nats: tls cert: %w", err)
		}
		c.Certificates = []tls.Certificate{cert}
	}
	return c, nil
}

func readSecretFile(path string) (string, error) {
	if err := checkSecretFile(path); err != nil {
		return "", err
	}
	b, err := os.ReadFile(path) //nolint:gosec // operator-named secret file
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func checkSecretFile(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is mode %04o; fix: chmod 600 %s", path, fi.Mode().Perm(), path)
	}
	return nil
}
