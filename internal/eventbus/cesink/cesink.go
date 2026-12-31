// Package cesink is ariesd's one event sink (docs/design/event-export.md
// §3): CloudEvents 1.0 in JSON, batched or structured, POSTed over HTTPS
// to one URL, best effort, as telemetry is.
//
// Publish puts an event on a bounded queue and returns; a full queue
// drops the newest event and counts it, as does an event past the rate.
// One worker, the sink's only goroutine, fills a batch up to its caps or
// what came within the flush interval, and POSTs it: a 429, a 5xx or no
// answer is retried with exponential backoff and full jitter within one
// timeout for the batch, but for a certificate that does not verify,
// which drops it at once; any other 4xx, and a redirect, which is never
// followed, drops it as refused. A response's body is read through a
// limit and thrown away. Close stops taking events and sends what is
// queued until the drain timeout, then cancels the POST in flight and
// drops the rest. With no URL, [Open] returns [eventbus.NopPublisher]
// and starts nothing.
//
// It imports the standard library, the port, internal/logs and
// internal/pqtls (standard library alone) and nothing else: no bus
// client, and nothing of OpenTelemetry; ariesd hands it [Metrics].
package cesink

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/ariesworx/aries/internal/logs"
	"github.com/ariesworx/aries/internal/pqtls"
)

// maxBody is the most of a target's answer read, and thrown away.
const maxBody = 4 << 10

// logEvery is how often each of the sink's log events may be written.
const logEvery = time.Minute

// Backoff of a retry: full jitter up to backoffBase doubled for each
// attempt, capped at backoffMax and by the batch's timeout.
const (
	backoffBase = 100 * time.Millisecond
	backoffMax  = 5 * time.Second
)

// Metrics records what the sink did. ariesd records it on its
// aries.events.* instruments; a nil Metrics records nothing.
type Metrics interface {
	// Sent counts n events of class delivered with a 2xx.
	Sent(class string, n int)
	// Dropped counts n events of class dropped for reason. class is ""
	// for an event of a kind the sink does not send.
	Dropped(class, reason string, n int)
	// Posted records one POST and how it ended.
	Posted(result string, took time.Duration)
}

// Config opens a sink: event-export.md §3.3's settings, already
// checked, with defaults for what is zero.
type Config struct {
	URL    string
	Source string
	Mode   string
	// Header and HeaderFile are the credential: the header's name and
	// the 0600 file its value is read from, at Open.
	Header, HeaderFile string
	// CAFile is a PEM bundle added to the system's roots.
	CAFile string
	// TLS, when set, is applied to the sink's TLS: events: key_exchange
	// (docs/design/pqc.md §5.3).
	TLS func(*tls.Config)
	// Hybrid says TLS refuses a classical key exchange (events:
	// key_exchange: hybrid, the default): a target that offers none fails
	// at once, and its line names the setting and the opt-out.
	Hybrid bool
	// Kinds are the classes sent; nil is all of them.
	Kinds         []string
	Buffer        int
	BatchEvents   int
	BatchBytes    int
	FlushInterval time.Duration
	Rate          int
	Timeout       time.Duration
	// Retries is taken as given, 0 included: the settings give the
	// default, DefaultRetries.
	Retries      int
	DrainTimeout time.Duration

	Metrics Metrics
	Log     *slog.Logger

	// jitter returns a wait in [0, d]; tests make it fixed.
	jitter func(d time.Duration) time.Duration
	// now is the clock of the rate and the log's pacing; tests set it.
	now func() time.Time
}

// Open returns the sink cfg describes, its worker started, or
// [eventbus.NopPublisher] when cfg.URL is empty, which reads no file,
// dials nothing and starts no goroutine. It reads the header and CA
// files, and refuses what is wrong with a fix.
func Open(cfg Config) (eventbus.Publisher, error) {
	if cfg.URL == "" {
		return eventbus.NopPublisher{}, nil
	}
	p, err := open(cfg)
	if err != nil {
		return nil, err
	}
	go p.run()
	return p, nil
}

// Sink is an open sink: an [eventbus.Publisher].
type Sink struct {
	cfg     Config
	classes [numClasses]bool
	header  string
	client  *http.Client
	ctype   string

	// ctx is canceled when Close's drain ends, which cancels the POST in
	// flight; done closes when the worker has returned.
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	closed bool
	ch     chan eventbus.Event
	tokens float64
	filled time.Time

	// drops counts what was dropped since the last events.dropped line,
	// by reason; lastDrop and lastFail are when the worker last wrote
	// each line.
	drops    [numReasons]atomic.Int64
	lastDrop time.Time
	lastFail time.Time

	// sent and dropped count every event sent and dropped since Open,
	// for Status.
	sent, dropped atomic.Int64
}

// Status is the sink as `aries admin status` shows it
// (docs/design/event-export.md §3.7): the URL's host and port alone,
// never its path or query, which may carry a credential; the events
// waiting in the queue; and the events sent and dropped since it opened.
type Status struct {
	Host          string
	Queued        int
	Sent, Dropped int64
}

// Takes reports whether the sink sends events of kind, as events.kinds
// has it, so that a publisher need not build what would be thrown away.
func (p *Sink) Takes(kind string) bool {
	c, ok := classOf(kind)
	return ok && p.classes[c]
}

// Status reports the sink now.
func (p *Sink) Status() Status {
	return Status{Host: hostOf(p.cfg.URL), Queued: p.Queued(), Sent: p.sent.Load(), Dropped: p.dropped.Load()}
}

// hostOf is the host and port of the URL u, which CheckURL has passed.
func hostOf(u string) string {
	pu, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return pu.Host
}

const (
	reasonFull = iota
	reasonRate
	reasonRefused
	reasonError
	reasonClosed
	numReasons
)

var reasonNames = [numReasons]string{ReasonFull, ReasonRate, ReasonRefused, ReasonError, ReasonClosed}

func open(cfg Config) (*Sink, error) {
	if err := CheckURL(cfg.URL); err != nil {
		return nil, err
	}
	cfg = withDefaults(cfg)
	if err := checkConfig(cfg); err != nil {
		return nil, err
	}
	p := &Sink{cfg: cfg, ch: make(chan eventbus.Event, cfg.Buffer), done: make(chan struct{}),
		tokens: float64(cfg.Rate), filled: cfg.now()}
	for _, k := range cfg.Kinds {
		for i, n := range classNames {
			if k == n {
				p.classes[i] = true
			}
		}
	}
	if (cfg.Header == "") != (cfg.HeaderFile == "") {
		return nil, fmt.Errorf("events: header and header_file go together; fix: set both, or neither")
	}
	if cfg.Header != "" {
		if err := CheckHeaderName(cfg.Header); err != nil {
			return nil, err
		}
		v, err := ReadHeaderFile(cfg.HeaderFile)
		if err != nil {
			return nil, err
		}
		p.header = v
	}
	var roots *x509.CertPool
	if cfg.CAFile != "" {
		pool, err := ReadCAFile(cfg.CAFile)
		if err != nil {
			return nil, err
		}
		roots = pool
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	if cfg.TLS != nil {
		cfg.TLS(tc)
	}
	p.client = &http.Client{
		Transport: &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			TLSClientConfig:   tc,
			ForceAttemptHTTP2: true,
			MaxIdleConns:      2,
			IdleConnTimeout:   90 * time.Second,
		},
		// A redirect is never followed: its answer comes back, and is
		// refused.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	p.ctype = contentBatch
	if cfg.Mode == ModeStructured {
		p.ctype = contentStructured
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	return p, nil
}

func withDefaults(cfg Config) Config {
	or := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	ord := func(v *time.Duration, d time.Duration) {
		if *v == 0 {
			*v = d
		}
	}
	if cfg.Source == "" {
		cfg.Source = DefaultSource
	}
	if cfg.Mode == "" {
		cfg.Mode = ModeBatched
	}
	if cfg.Kinds == nil {
		cfg.Kinds = Classes()
	}
	or(&cfg.Buffer, DefaultBuffer)
	or(&cfg.BatchEvents, DefaultBatchEvents)
	or(&cfg.BatchBytes, DefaultBatchBytes)
	or(&cfg.Rate, DefaultRate)
	ord(&cfg.FlushInterval, DefaultFlushInterval)
	ord(&cfg.Timeout, DefaultTimeout)
	ord(&cfg.DrainTimeout, DefaultDrainTimeout)
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.jitter == nil {
		cfg.jitter = func(d time.Duration) time.Duration { return rand.N(d + 1) } //nolint:gosec // a retry's jitter
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	return cfg
}

// checkConfig holds what Open is given to the bounds the settings
// enforce, so that a caller other than ariesd's settings cannot pass
// what they would refuse.
func checkConfig(cfg Config) error {
	if err := CheckSource(cfg.Source); err != nil {
		return err
	}
	if cfg.Mode != ModeBatched && cfg.Mode != ModeStructured {
		return fmt.Errorf("events: mode is not %s or %s; fix: set it to one of them, or leave it out for %s", ModeBatched, ModeStructured, ModeBatched)
	}
	for _, c := range []struct {
		key               string
		v, low, high, def int
	}{
		{"buffer", cfg.Buffer, 1, MaxBuffer, DefaultBuffer},
		{"batch_events", cfg.BatchEvents, 1, MaxBatchEvents, DefaultBatchEvents},
		{"batch_bytes", cfg.BatchBytes, MinBatchBytes, MaxBatchBytes, DefaultBatchBytes},
		{"rate", cfg.Rate, 1, MaxRate, DefaultRate},
		{"retries", cfg.Retries, 0, MaxRetries, DefaultRetries},
	} {
		if c.v < c.low || c.v > c.high {
			return fmt.Errorf("events: %s is %d; it must be from %d to %d; fix: set it within that, or leave it out for %d",
				c.key, c.v, c.low, c.high, c.def)
		}
	}
	for _, d := range []struct {
		key          string
		v, high, def time.Duration
	}{
		{"flush_interval", cfg.FlushInterval, MaxFlushInterval, DefaultFlushInterval},
		{"timeout", cfg.Timeout, MaxTimeout, DefaultTimeout},
		{"drain_timeout", cfg.DrainTimeout, MaxDrainTimeout, DefaultDrainTimeout},
	} {
		if d.v <= 0 || d.v > d.high {
			return fmt.Errorf("events: %s is %s; it must be more than zero and at most %s; fix: set it within that, or leave it out for %s",
				d.key, d.v, d.high, d.def)
		}
	}
	return nil
}

// Publish puts evt on the queue and returns at once. An event of a
// class not in events.kinds is not sent; one of a kind the sink does
// not send, one past the rate, one that finds the queue full and one
// published after Close are dropped and counted.
func (p *Sink) Publish(_ context.Context, evt eventbus.Event) {
	c, ok := classOf(evt.Kind)
	if !ok {
		p.drop("", reasonError, 1)
		return
	}
	if !p.classes[c] {
		return
	}
	if evt.OccurredAt.IsZero() {
		evt.OccurredAt = p.cfg.now()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		p.drop(classNames[c], reasonClosed, 1)
		return
	}
	if !p.take() {
		p.drop(classNames[c], reasonRate, 1)
		return
	}
	select {
	case p.ch <- evt:
	default:
		p.drop(classNames[c], reasonFull, 1)
	}
}

// take takes one token of the rate's bucket, which holds a second's
// worth; p.mu is held.
func (p *Sink) take() bool {
	now := p.cfg.now()
	if el := now.Sub(p.filled); el > 0 {
		p.tokens = min(float64(p.cfg.Rate), p.tokens+el.Seconds()*float64(p.cfg.Rate))
	}
	p.filled = now
	if p.tokens < 1 {
		return false
	}
	p.tokens--
	return true
}

// Queued is how many events wait in the queue, for the
// aries.events.queued gauge.
func (p *Sink) Queued() int { return len(p.ch) }

// Close stops taking events, and sends what is queued until the drain
// timeout or ctx's end, whichever is first. Then it cancels the POST in
// flight and drops the rest, counted as closed, and returns an error
// saying so. The worker has returned when Close does.
func (p *Sink) Close(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.done
		return nil
	}
	p.closed = true
	close(p.ch)
	p.mu.Unlock()

	t := time.NewTimer(p.cfg.DrainTimeout)
	defer t.Stop()
	var err error
	select {
	case <-p.done:
	case <-t.C:
		err = errors.New("events: drain_timeout reached; what was still queued was dropped")
	case <-ctx.Done():
		err = fmt.Errorf("events: the drain was cut short: %w; what was still queued was dropped", ctx.Err())
	}
	p.cancel()
	<-p.done
	p.client.CloseIdleConnections()
	return err
}

// batch is what the worker is filling.
type batch struct {
	events [][]byte
	size   int
	counts [numClasses]int
}

func (b *batch) reset() { *b = batch{events: b.events[:0]} }

// run is the worker.
func (p *Sink) run() {
	defer close(p.done)
	defer p.logDrops(true)
	tick := time.NewTicker(logEvery)
	defer tick.Stop()
	var (
		b     batch
		timer *time.Timer
		flush <-chan time.Time
	)
	stop := func() {
		if timer != nil {
			timer.Stop()
			timer, flush = nil, nil
		}
	}
	for {
		select {
		case evt, ok := <-p.ch:
			if !ok {
				stop()
				p.send(&b)
				return
			}
			p.add(&b, evt)
			switch {
			case len(b.events) == 0:
				stop()
			case timer == nil:
				timer = time.NewTimer(p.cfg.FlushInterval)
				flush = timer.C
			}
		case <-flush:
			timer, flush = nil, nil
			p.send(&b)
		case <-tick.C:
			p.logDrops(false)
		}
	}
}

// add encodes evt into b, first sending b when evt would take it past
// batch_bytes, and after when b is full.
func (p *Sink) add(b *batch, evt eventbus.Event) {
	c, _ := classOf(evt.Kind)
	enc, err := encode(evt, p.cfg.Source)
	// A batch is "[" and "]" around its events, with a comma between.
	if err != nil || len(enc)+2 > p.cfg.BatchBytes {
		p.drop(classNames[c], reasonError, 1)
		return
	}
	if len(b.events) > 0 && b.size+1+len(enc) > p.cfg.BatchBytes {
		p.send(b)
	}
	if len(b.events) == 0 {
		b.size = 2
	} else {
		b.size++
	}
	b.events = append(b.events, enc)
	b.size += len(enc)
	b.counts[c]++
	if p.cfg.Mode == ModeStructured || len(b.events) >= p.cfg.BatchEvents {
		p.send(b)
	}
}

// send delivers b and empties it.
func (p *Sink) send(b *batch) {
	if len(b.events) == 0 {
		return
	}
	defer b.reset()
	if p.ctx.Err() != nil {
		p.dropBatch(b, reasonClosed)
		return
	}
	var body []byte
	if p.cfg.Mode == ModeStructured {
		body = b.events[0]
	} else {
		body = make([]byte, 0, b.size)
		body = append(body, '[')
		for i, e := range b.events {
			if i > 0 {
				body = append(body, ',')
			}
			body = append(body, e...)
		}
		body = append(body, ']')
	}
	switch reason, ok := p.deliver(body); {
	case ok:
		for c, n := range b.counts {
			if n > 0 {
				p.sent.Add(int64(n))
				p.metrics().Sent(classNames[c], n)
			}
		}
	default:
		p.dropBatch(b, reason)
	}
}

func (p *Sink) dropBatch(b *batch, reason int) {
	for c, n := range b.counts {
		if n > 0 {
			p.drop(classNames[c], reason, n)
		}
	}
}

// deliver POSTs body, retrying a 429, a 5xx or no answer within one
// timeout, but for a certificate that did not verify, and returns true when it was taken, or why it was dropped.
func (p *Sink) deliver(body []byte) (int, bool) {
	ctx, cancel := context.WithTimeout(p.ctx, p.cfg.Timeout)
	defer cancel()
	for attempt := 0; ; attempt++ {
		start := time.Now()
		status, after, err := p.post(ctx, body)
		took := time.Since(start)
		switch {
		case err == nil && status >= 200 && status < 300:
			p.metrics().Posted(PostOK, took)
			return 0, true
		case err == nil && status != http.StatusTooManyRequests && status < 500:
			p.metrics().Posted(PostRefused, took)
			p.logFail(status, PostRefused, "")
			return reasonRefused, false
		case err != nil && unverified(err):
			// A certificate that did not verify will not within the
			// timeout: the batch ends at once.
			p.metrics().Posted(PostError, took)
			p.logFail(status, PostError, FailureTLS)
			return reasonError, false
		case err != nil && p.cfg.Hybrid && pqtls.Refused(err):
			// A target with no post-quantum key exchange will not have one
			// within the timeout either.
			p.metrics().Posted(PostError, took)
			p.logKexRefused()
			return reasonError, false
		}
		if p.ctx.Err() != nil {
			p.metrics().Posted(PostError, took)
			return reasonClosed, false
		}
		if ctx.Err() != nil {
			p.metrics().Posted(PostTimeout, took)
			p.logFail(status, PostTimeout, noAnswer(err))
			return reasonError, false
		}
		left := time.Until(deadline(ctx))
		wait := p.cfg.jitter(min(backoffMax, backoffBase<<min(attempt, 16)))
		if after > 0 {
			wait = after
		}
		if attempt >= p.cfg.Retries || wait >= left {
			p.metrics().Posted(PostError, took)
			p.logFail(status, PostError, noAnswer(err))
			return reasonError, false
		}
		p.metrics().Posted(PostRetried, took)
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			if p.ctx.Err() != nil {
				return reasonClosed, false
			}
			p.logFail(status, PostTimeout, noAnswer(err))
			return reasonError, false
		}
	}
}

func deadline(ctx context.Context) time.Time {
	d, _ := ctx.Deadline()
	return d
}

// post sends body once, and returns the answer's status and any
// Retry-After it gave, or an error for no answer.
func (p *Sink) post(ctx context.Context, body []byte) (int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", p.ctype)
	req.Header.Set("User-Agent", "ariesd")
	if p.cfg.Header != "" {
		req.Header.Set(p.cfg.Header, p.header)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
	_ = resp.Body.Close()
	return resp.StatusCode, retryAfter(resp.Header.Get("Retry-After"), p.cfg.now()), nil
}

// retryAfter reads a Retry-After of seconds or an HTTP date, and 0 for
// none or one that cannot be read.
func retryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if s, err := strconv.ParseInt(v, 10, 64); err == nil {
		if s <= 0 {
			return 0
		}
		return time.Duration(min(s, int64(24*time.Hour/time.Second))) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

func (p *Sink) drop(class string, reason, n int) {
	p.drops[reason].Add(int64(n))
	p.dropped.Add(int64(n))
	p.metrics().Dropped(class, reasonNames[reason], n)
}

func (p *Sink) metrics() Metrics {
	if p.cfg.Metrics == nil {
		return nopMetrics{}
	}
	return p.cfg.Metrics
}

type nopMetrics struct{}

func (nopMetrics) Sent(string, int)             {}
func (nopMetrics) Dropped(string, string, int)  {}
func (nopMetrics) Posted(string, time.Duration) {}

// logFail writes events.post_failed, at most once a minute: the status
// (0 for no answer), the result and, for no answer, why (failureOf):
// reason, which is "" for an answer. Never the target's words.
func (p *Sink) logFail(status int, result, reason string) {
	now := p.cfg.now()
	if !p.lastFail.IsZero() && now.Sub(p.lastFail) < logEvery {
		return
	}
	p.lastFail = now
	if reason == "" {
		p.cfg.Log.Warn("events: a POST to the sink's target failed", "event", logs.EventsPostFailed,
			"status", status, "result", result)
		return
	}
	p.cfg.Log.Warn("events: a POST to the sink's target failed", "event", logs.EventsPostFailed,
		"status", status, "result", result, logs.KeyReason, reason)
}

// logKexRefused writes events.post_failed, at most once a minute, for a
// target whose TLS offers no post-quantum key exchange under events:
// key_exchange: hybrid, with the fix (rule 11): the target's operator,
// or the opt-out.
func (p *Sink) logKexRefused() {
	now := p.cfg.now()
	if !p.lastFail.IsZero() && now.Sub(p.lastFail) < logEvery {
		return
	}
	p.lastFail = now
	p.cfg.Log.Warn("events: the sink's target refused the TLS handshake, probably for want of a post-quantum key exchange or TLS 1.3, which events: key_exchange requires unless it is any; fix: have the target's operator offer X25519MLKEM768 and TLS 1.3, or set events: key_exchange: any until a release by 31 March 2027 removes it (docs/server.md, Key exchange)",
		"event", logs.EventsPostFailed, "status", 0, "result", PostError, logs.KeyReason, FailureTLS, "setting", "events", "key_exchange", pqtls.Hybrid)
}

// logDrops writes events.dropped with what was dropped since its last
// line, at most once a minute but at the end.
func (p *Sink) logDrops(last bool) {
	now := p.cfg.now()
	if !last && !p.lastDrop.IsZero() && now.Sub(p.lastDrop) < logEvery {
		return
	}
	var counts [numReasons]int64
	var some bool
	for i := range p.drops {
		counts[i] = p.drops[i].Swap(0)
		some = some || counts[i] > 0
	}
	if !some {
		return
	}
	p.lastDrop = now
	p.cfg.Log.Warn("events: events were dropped", "event", logs.EventsDropped,
		"full", counts[reasonFull], "rate", counts[reasonRate], "refused", counts[reasonRefused],
		"error", counts[reasonError], "closed", counts[reasonClosed])
}
