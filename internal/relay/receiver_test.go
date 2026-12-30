package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/ariesworx/aries/internal/eventbus/cesink"
)

// receiverConfig is a config whose receiver listens with the credential
// in header, and caps.
func receiverConfig(t *testing.T, header, caps string) *Config {
	t.Helper()
	file := secretFile(t, header+"\n", 0o600)
	cfg, err := Parse([]byte(base+"receiver:\n  listen: 127.0.0.1:9468\n  header_file: "+file+"\n"+caps), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return cfg
}

// dropCounts counts the receiver's drops by reason.
type dropCounts struct {
	nopMetrics
	mu        sync.Mutex
	dropped   map[string]int
	published int
}

func (d *dropCounts) Dropped(reason string, n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dropped == nil {
		d.dropped = map[string]int{}
	}
	d.dropped[reason] += n
}

func (d *dropCounts) Published(_ string, n int) { d.mu.Lock(); d.published += n; d.mu.Unlock() }

// The sink's own POSTs, batched and structured, reach the adapter whole:
// what ariesd sends is what the receiver takes (event-export.md §4.2).
func TestReceiverTakesTheSinksBatches(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"batched", "structured"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			cfg := receiverConfig(t, "Bearer s3cret", "")
			a := &capture{}
			m := &dropCounts{}
			srv := httptest.NewServer(NewReceiver(cfg, a, m, nil))
			defer srv.Close()
			sink, err := cesink.Open(cesink.Config{URL: srv.URL + ReceiverPath, Mode: mode, Header: "Authorization",
				HeaderFile: secretFile(t, "Bearer s3cret\n", 0o600), Retries: 0, FlushInterval: 10 * time.Millisecond})
			if err != nil {
				t.Fatalf("cesink.Open: %v", err)
			}
			at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
			logID := eventbus.LogEventID(projectA, epoch1, 7)
			sink.Publish(t.Context(), eventbus.NewRequestCompleted(eventbus.Envelope{OccurredAt: at, Subject: projectA},
				eventbus.RequestCompleted{Op: "show", Result: "ok", DurationMS: 3}))
			sink.Publish(t.Context(), eventbus.NewUsageRecorded(eventbus.Envelope{OccurredAt: at, Subject: projectA},
				eventbus.UsageRecorded{Harness: "claude-code", Model: "(other)", Records: 1}))
			sink.Publish(t.Context(), eventbus.NewLogEvent(eventbus.Envelope{EventID: logID, OccurredAt: at, Subject: projectA},
				eventbus.LogEvent{Seq: 7, Epoch: epoch1, Op: "issue.create", TargetKind: "issue"}))
			sink.Publish(t.Context(), eventbus.NewRequestCompleted(eventbus.Envelope{OccurredAt: at, Subject: "control"},
				eventbus.RequestCompleted{Op: "admin.status", Result: "ok"}))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := sink.Close(ctx); err != nil {
				t.Fatalf("Close: %v", err)
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			var kinds []string
			for _, msg := range a.msgs {
				kinds = append(kinds, msg.Kind)
				if strings.Contains(string(msg.Event), "\n") {
					t.Errorf("an event of more than one line: %s", msg.Event)
				}
			}
			if !slices.Equal(kinds, []string{KindRequestCompleted, KindUsageRecorded, KindLogEvent, KindRequestCompleted}) {
				t.Fatalf("took kinds %q", kinds)
			}
			if a.msgs[2].ID != logID || a.msgs[2].Project != projectA || a.msgs[3].Project != "control" {
				t.Errorf("the log event %+v, the admin request %+v", a.msgs[2], a.msgs[3])
			}
			var ce map[string]any
			if err := json.Unmarshal(a.msgs[2].Event, &ce); err != nil || ce["source"] != cesink.DefaultSource || ce["time"] != "2026-12-30T12:00:00Z" {
				t.Errorf("the event as taken = %s (%v): want the sink's, unchanged", a.msgs[2].Event, err)
			}
			if m.published != 4 || len(m.dropped) != 0 {
				t.Errorf("published %d, dropped %v", m.published, m.dropped)
			}
		})
	}
}

// post sends body as the sink would, with header's value as the
// credential.
func post(t *testing.T, h http.Handler, method, path, ctype, cred, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if cred != "" {
		req.Header.Set("Authorization", cred)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func event(id, typ, subject string) string {
	return `{"specversion":"1.0","id":"` + id + `","source":"aries/ariesd","type":"` + typ + `","subject":"` + subject +
		`","time":"2026-12-30T12:00:00Z","datacontenttype":"application/json","data":{"op":"show"}}`
}

// Each refusal has its status, counts what it drops by reason, and gives
// the adapter nothing.
func TestReceiverRefuses(t *testing.T) {
	t.Parallel()
	const cred = "Bearer s3cret"
	good := event("a1", "aries.v1.request.completed", projectA)
	tests := []struct {
		name, method, path, ctype, cred, body string
		status                                int
		reason                                string
		n                                     int
	}{
		{"no credential", "POST", ReceiverPath, mediaBatch, "", "[" + good + "]", 401, DropRefused, 1},
		{"a wrong credential", "POST", ReceiverPath, mediaBatch, "Bearer s3cre", "[" + good + "]", 401, DropRefused, 1},
		{"a GET", "GET", ReceiverPath, "", cred, "", 405, DropInvalid, 1},
		{"another path", "POST", "/", mediaBatch, cred, "[" + good + "]", 404, "", 0},
		{"plain JSON", "POST", ReceiverPath, "application/json", cred, "[" + good + "]", 415, DropInvalid, 1},
		{"not JSON", "POST", ReceiverPath, mediaBatch, cred, "[{", 400, DropInvalid, 1},
		{"another type", "POST", ReceiverPath, mediaBatch, cred, "[" + good + "," + event("a2", "com.example.thing", projectA) + "]", 400, DropInvalid, 2},
		{"a log event of control", "POST", ReceiverPath, mediaBatch, cred, "[" + event("a3", "aries.v1.log.event", "control") + "]", 400, DropInvalid, 1},
		{"a subject that is no project", "POST", ReceiverPath, mediaBatch, cred, "[" + event("a4", "aries.v1.request.completed", "ar-xyz") + "]", 400, DropInvalid, 1},
		{"an id with a space", "POST", ReceiverPath, mediaBatch, cred, "[" + event("a b", "aries.v1.request.completed", projectA) + "]", 400, DropInvalid, 1},
		{"another spec version", "POST", ReceiverPath, mediaStructured, cred, strings.Replace(good, `"1.0"`, `"0.3"`, 1), 400, DropInvalid, 1},
		{"a type twice", "POST", ReceiverPath, mediaStructured, cred, strings.Replace(good, `"type":"aries.v1.request.completed"`, `"type":"com.example.evil","type":"aries.v1.request.completed"`, 1), 400, DropInvalid, 1},
		{"a type in capitals", "POST", ReceiverPath, mediaStructured, cred, strings.Replace(good, `"type":"aries.v1.request.completed"`, `"type":"com.example.evil","TYPE":"aries.v1.request.completed"`, 1), 400, DropInvalid, 1},
		{"a subject twice", "POST", ReceiverPath, mediaStructured, cred, strings.Replace(good, `"subject":"`+projectA+`"`, `"subject":"evil.>","subject":"`+projectA+`"`, 1), 400, DropInvalid, 1},
		{"a subject in another case", "POST", ReceiverPath, mediaStructured, cred, strings.Replace(good, `"subject":"`+projectA+`"`, `"subject":"evil.>","Subject":"`+projectA+`"`, 1), 400, DropInvalid, 1},
		{"data null", "POST", ReceiverPath, mediaStructured, cred, strings.Replace(good, `"data":{"op":"show"}`, `"data":null`, 1), 400, DropInvalid, 1},
		{"something after the event", "POST", ReceiverPath, mediaStructured, cred, good + "{}", 400, DropInvalid, 1},
		{"too many events", "POST", ReceiverPath, mediaBatch, cred, "[" + good + "," + good + "," + good + "]", 413, DropRefused, 3},
		{"too many bytes", "POST", ReceiverPath, mediaBatch, cred, "[" + strings.Repeat(" ", 5000) + good + "]", 413, DropRefused, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := &capture{}
			m := &dropCounts{}
			h := NewReceiver(receiverConfig(t, cred, "  batch_events: 2\n  batch_bytes: 4096\n"), a, m, nil)
			w := post(t, h, tc.method, tc.path, tc.ctype, tc.cred, tc.body)
			if w.Code != tc.status {
				t.Errorf("status %d, want %d", w.Code, tc.status)
			}
			if len(a.ids()) != 0 {
				t.Errorf("the adapter took %q", a.ids())
			}
			if tc.reason != "" && m.dropped[tc.reason] != tc.n {
				t.Errorf("dropped %v, want %d %s", m.dropped, tc.n, tc.reason)
			}
		})
	}
}

// A failing adapter is a 503, so that the sink retries and counts; the
// rate past its burst is a 429 with Retry-After; the buffer of events in
// flight is a 503 too.
func TestReceiverRateBufferAndAdapter(t *testing.T) {
	t.Parallel()
	const cred = "Bearer s3cret"
	body := "[" + event("a1", "aries.v1.request.completed", projectA) + "," + event("a2", "aries.v1.usage.recorded", projectA) + "]"

	a := &capture{fail: errors.New("the bus is down")}
	m := &dropCounts{}
	h := NewReceiver(receiverConfig(t, cred, ""), a, m, nil)
	if w := post(t, h, "POST", ReceiverPath, mediaBatch+"; charset=utf-8", cred, body); w.Code != 503 || m.dropped[DropError] != 2 {
		t.Errorf("with the adapter failing: %d, dropped %v; want 503 and two errors", w.Code, m.dropped)
	}
	a.fail = nil
	if w := post(t, h, "POST", ReceiverPath, mediaBatch+"; charset=utf-8", cred, body); w.Code != 204 || len(a.ids()) != 2 {
		t.Errorf("with the adapter back: %d, took %q; want 204 and both", w.Code, a.ids())
	}

	rated := NewReceiver(receiverConfig(t, cred, "  rate: 3\n  batch_events: 2\n"), &capture{}, m, nil)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	rated.rate = newBucket(3, 2, func() time.Time { return now })
	if w := post(t, rated, "POST", ReceiverPath, mediaBatch, cred, body); w.Code != 204 {
		t.Fatalf("the first batch: %d", w.Code)
	}
	w := post(t, rated, "POST", ReceiverPath, mediaBatch, cred, body)
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" || m.dropped[DropRate] != 2 {
		t.Errorf("past the rate: %d, Retry-After %q, dropped %v", w.Code, w.Header().Get("Retry-After"), m.dropped)
	}
	now = now.Add(time.Second)
	if w := post(t, rated, "POST", ReceiverPath, mediaBatch, cred, body); w.Code != 204 {
		t.Errorf("a second later: %d", w.Code)
	}
	// Retry-After is the seconds until the batch's tokens are there.
	slow := NewReceiver(receiverConfig(t, cred, "  rate: 1\n  batch_events: 2\n"), &capture{}, m, nil)
	slow.rate = newBucket(1, 2, func() time.Time { return now })
	_ = post(t, slow, "POST", ReceiverPath, mediaBatch, cred, body)
	if w := post(t, slow, "POST", ReceiverPath, mediaBatch, cred, body); w.Code != 429 || w.Header().Get("Retry-After") != "2" {
		t.Errorf("at one event a second: %d, Retry-After %q; want 429 and 2", w.Code, w.Header().Get("Retry-After"))
	}

	// The buffer of events in flight: two POSTs may be in flight, and the
	// second's events do not fit beside the first's.
	block := &blocking{entered: make(chan struct{}), release: make(chan struct{})}
	full := NewReceiver(receiverConfig(t, cred, "  buffer: 3\n  batch_events: 2\n  rate: 3\n"), block, m, nil)
	done := make(chan int)
	go func() { done <- post(t, full, "POST", ReceiverPath, mediaBatch, cred, body).Code }()
	<-block.entered
	// The buffer is checked before the rate, whose one token left would
	// refuse the batch with a 429, and spends none of it.
	tokens := full.rate.tokens
	if w := post(t, full, "POST", ReceiverPath, mediaBatch, cred, body); w.Code != 503 || m.dropped[DropFull] != 2 || w.Header().Get("Retry-After") != "1" {
		t.Errorf("with the buffer full: %d, dropped %v", w.Code, m.dropped)
	}
	if full.rate.tokens < tokens {
		t.Errorf("a full buffer spent the rate's tokens: %v, then %v", tokens, full.rate.tokens)
	}
	close(block.release)
	if code := <-done; code != 204 {
		t.Errorf("the batch in flight: %d", code)
	}

	// POSTs in flight are capped before a body is read: buffer holds one
	// whole batch, so a second POST is refused unread.
	block = &blocking{entered: make(chan struct{}), release: make(chan struct{})}
	one := &dropCounts{}
	single := NewReceiver(receiverConfig(t, cred, "  buffer: 2\n  batch_events: 2\n"), block, one, nil)
	go func() { done <- post(t, single, "POST", ReceiverPath, mediaBatch, cred, body).Code }()
	<-block.entered
	if w := post(t, single, "POST", ReceiverPath, mediaBatch, cred, body); w.Code != 503 || one.dropped[DropFull] != 1 {
		t.Errorf("with every POST slot taken: %d, dropped %v; want 503 and one unread", w.Code, one.dropped)
	}
	close(block.release)
	if code := <-done; code != 204 {
		t.Errorf("the POST in flight: %d", code)
	}
}

// blocking is an adapter that holds each Publish until released, or
// until its context ends; returned counts the calls that returned.
type blocking struct {
	entered, release chan struct{}
	once             sync.Once
	returned         atomic.Int32
}

func (b *blocking) Publish(ctx context.Context, _ []Message) error {
	defer b.returned.Add(1)
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *blocking) Close(context.Context) error { return nil }

// The receiver serves on the listener Run is given, answers the sink,
// and stops with the relay; its refusals are logged without the body.
func TestReceiverServes(t *testing.T) {
	t.Parallel()
	cfg := receiverConfig(t, "Bearer s3cret", "")
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rcv, err := receiverServer(t.Context(), cfg, RunEnv{ReceiverListener: l}, NewReceiver(cfg, &capture{}, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- rcv.serve(ctx, cancel) }()
	req, _ := http.NewRequestWithContext(t.Context(), "POST", "http://"+l.Addr().String()+ReceiverPath,
		strings.NewReader("["+event("a1", "aries.v1.request.completed", projectA)+"]"))
	req.Header.Set("Content-Type", mediaBatch)
	req.Header.Set("Authorization", "Bearer s3cret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Errorf("POST = %s", resp.Status)
	}
	cancel()
	if err := <-served; err != nil {
		t.Errorf("serve = %v", err)
	}
}

// At the stop, a POST still inside the adapter after the drain is
// cancelled, and serve returns only once its handler has, so that Run
// never closes the adapter under a Publish.
func TestReceiverStopWaitsForHandlers(t *testing.T) {
	t.Parallel()
	cfg := receiverConfig(t, "Bearer s3cret", "")
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	block := &blocking{entered: make(chan struct{}), release: make(chan struct{})}
	rcv, err := receiverServer(t.Context(), cfg, RunEnv{ReceiverListener: l}, NewReceiver(cfg, block, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	rcv.drain = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- rcv.serve(ctx, cancel) }()
	answered := make(chan int, 1)
	go func() {
		req, _ := http.NewRequestWithContext(context.Background(), "POST", "http://"+l.Addr().String()+ReceiverPath,
			strings.NewReader("["+event("a1", "aries.v1.request.completed", projectA)+"]"))
		req.Header.Set("Content-Type", mediaBatch)
		req.Header.Set("Authorization", "Bearer s3cret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			answered <- 0 // the connection closed under it
			return
		}
		_ = resp.Body.Close()
		answered <- resp.StatusCode
	}()
	<-block.entered
	cancel()
	if err := <-served; err != nil {
		t.Errorf("serve = %v", err)
	}
	if block.returned.Load() != 1 {
		t.Errorf("serve returned with a Publish still running")
	}
	if code := <-answered; code != 0 && code != http.StatusServiceUnavailable {
		t.Errorf("the POST cancelled at the stop = %d, want 503 or a closed connection", code)
	}
}
