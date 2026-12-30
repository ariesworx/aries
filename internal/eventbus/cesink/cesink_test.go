package cesink

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
)

// fakeMetrics counts what the sink records.
type fakeMetrics struct {
	mu      sync.Mutex
	sent    map[string]int
	dropped map[string]int // "class/reason"
	posts   map[string]int
}

func newMetrics() *fakeMetrics {
	return &fakeMetrics{sent: map[string]int{}, dropped: map[string]int{}, posts: map[string]int{}}
}

func (m *fakeMetrics) Sent(class string, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent[class] += n
}

func (m *fakeMetrics) Dropped(class, reason string, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropped[class+"/"+reason] += n
}

func (m *fakeMetrics) Posted(result string, _ time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.posts[result]++
}

func (m *fakeMetrics) get(table map[string]int, k string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return table[k]
}

func (m *fakeMetrics) droppedBy(reason string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, v := range m.dropped {
		if strings.HasSuffix(k, "/"+reason) {
			n += v
		}
	}
	return n
}

// target is a test server that records each POST's body and headers.
type target struct {
	srv    *httptest.Server
	mu     sync.Mutex
	posts  []post
	answer func(n int, w http.ResponseWriter, r *http.Request)
}

type post struct {
	header http.Header
	body   []byte
}

func newTarget(t *testing.T, answer func(n int, w http.ResponseWriter, r *http.Request)) *target {
	t.Helper()
	tg := &target{answer: answer}
	tg.srv = httptest.NewServer(http.HandlerFunc(tg.serve))
	t.Cleanup(tg.srv.Close)
	return tg
}

func (tg *target) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	tg.mu.Lock()
	tg.posts = append(tg.posts, post{header: r.Header.Clone(), body: body})
	n := len(tg.posts)
	tg.mu.Unlock()
	if tg.answer != nil {
		tg.answer(n, w, r)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (tg *target) got() []post {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	return append([]post(nil), tg.posts...)
}

// events decodes every event the target took.
func (tg *target) events(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, p := range tg.got() {
		if strings.HasPrefix(p.header.Get("Content-Type"), "application/cloudevents-batch+json") {
			var batch []map[string]any
			if err := json.Unmarshal(p.body, &batch); err != nil {
				t.Fatalf("batch %s: %v", p.body, err)
			}
			out = append(out, batch...)
			continue
		}
		var one map[string]any
		if err := json.Unmarshal(p.body, &one); err != nil {
			t.Fatalf("event %s: %v", p.body, err)
		}
		out = append(out, one)
	}
	return out
}

func openTest(t *testing.T, cfg Config) *Sink {
	t.Helper()
	if cfg.jitter == nil {
		cfg.jitter = func(time.Duration) time.Duration { return time.Millisecond }
	}
	p, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	s, ok := p.(*Sink)
	if !ok {
		t.Fatalf("Open = %T, want *Sink", p)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	return s
}

func reqEvent(op string) eventbus.Event {
	return eventbus.NewRequestCompleted(eventbus.Envelope{
		OccurredAt: time.Date(2026, 12, 29, 17, 0, 0, 5, time.UTC),
		Subject:    "0f9c2a8e-1111-4222-8333-944455556666",
		TraceID:    "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:     "00f067aa0ba902b7",
	}, eventbus.RequestCompleted{Op: op, Result: "ok", DurationMS: 2})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestOpenWithoutURL is ar-bjikocpd's item 1: no URL is NopPublisher,
// which reads no file, dials nothing and starts no goroutine.
func TestOpenWithoutURL(t *testing.T) {
	t.Parallel()
	p, err := Open(Config{Header: "Authorization", HeaderFile: "/nonexistent/never-read", CAFile: "/nonexistent/ca"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, ok := p.(eventbus.NopPublisher); !ok {
		t.Fatalf("Open = %T, want eventbus.NopPublisher", p)
	}
}

func TestBatched(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cred := filepath.Join(dir, "cred")
	if err := os.WriteFile(cred, []byte("SharedAccessKey k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tg := newTarget(t, nil)
	m := newMetrics()
	s := openTest(t, Config{URL: tg.srv.URL + "/in", Source: "aries/ariesd/one", Header: "aeg-sas-key", HeaderFile: cred,
		FlushInterval: MaxFlushInterval, Metrics: m}) // Close sends the part batch
	s.Publish(t.Context(), reqEvent("start"))
	s.Publish(t.Context(), eventbus.NewUsageRecorded(eventbus.Envelope{Subject: "p"}, eventbus.UsageRecorded{Model: "(other)", Records: 1}))
	s.Publish(t.Context(), eventbus.NewLogEvent(eventbus.Envelope{EventID: "p:e:7", Subject: "p"}, eventbus.LogEvent{Seq: 7, Op: "issue.create"}))
	if err := s.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	posts := tg.got()
	if len(posts) != 1 {
		t.Fatalf("%d POSTs, want 1 batch", len(posts))
	}
	h := posts[0].header
	if got := h.Get("Content-Type"); got != "application/cloudevents-batch+json; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := h.Get("Aeg-Sas-Key"); got != "SharedAccessKey k" {
		t.Errorf("credential header = %q, want the file's line without its newline", got)
	}
	evs := tg.events(t)
	if len(evs) != 3 {
		t.Fatalf("%d events, want 3", len(evs))
	}
	first := evs[0]
	for k, want := range map[string]any{
		"specversion": "1.0", "source": "aries/ariesd/one", "type": "aries.v1.request.completed",
		"subject": "0f9c2a8e-1111-4222-8333-944455556666", "time": "2026-12-29T17:00:00.000000005Z",
		"datacontenttype": "application/json", "traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	} {
		if first[k] != want {
			t.Errorf("%s = %v, want %v", k, first[k], want)
		}
	}
	if id, _ := first["id"].(string); len(id) != 32 {
		t.Errorf("id = %q, want 32 hex digits", id)
	}
	if data, _ := first["data"].(map[string]any); data["op"] != "start" {
		t.Errorf("data = %v", first["data"])
	}
	if evs[1]["type"] != "aries.v1.usage.recorded" || evs[2]["type"] != "aries.v1.log.event" || evs[2]["id"] != "p:e:7" {
		t.Errorf("events 2 and 3 = %v, %v", evs[1], evs[2])
	}
	if _, has := evs[1]["traceparent"]; has {
		t.Errorf("an event with no span has a traceparent: %v", evs[1])
	}
	for _, c := range Classes() {
		if m.get(m.sent, c) != 1 {
			t.Errorf("sent[%s] = %d, want 1", c, m.get(m.sent, c))
		}
	}
	if m.get(m.posts, PostOK) != 1 {
		t.Errorf("posts = %v", m.posts)
	}
}

func TestStructured(t *testing.T) {
	t.Parallel()
	tg := newTarget(t, nil)
	s := openTest(t, Config{URL: tg.srv.URL, Mode: ModeStructured})
	for range 3 {
		s.Publish(t.Context(), reqEvent("show"))
	}
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	posts := tg.got()
	if len(posts) != 3 {
		t.Fatalf("%d POSTs, want one an event", len(posts))
	}
	for _, p := range posts {
		if got := p.header.Get("Content-Type"); got != "application/cloudevents+json; charset=utf-8" {
			t.Errorf("Content-Type = %q", got)
		}
	}
	if n := len(tg.events(t)); n != 3 {
		t.Errorf("%d events, want 3", n)
	}
}

// TestBatchCaps holds a POST to batch_events and batch_bytes, and drops
// an event bigger than batch_bytes alone.
func TestBatchCaps(t *testing.T) {
	t.Parallel()
	t.Run("events", func(t *testing.T) {
		t.Parallel()
		tg := newTarget(t, nil)
		s := openTest(t, Config{URL: tg.srv.URL, BatchEvents: 2, FlushInterval: MaxFlushInterval})
		for range 5 {
			s.Publish(t.Context(), reqEvent("show"))
		}
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		var sizes []int
		for _, p := range tg.got() {
			var b []json.RawMessage
			if err := json.Unmarshal(p.body, &b); err != nil {
				t.Fatal(err)
			}
			sizes = append(sizes, len(b))
		}
		if len(sizes) != 3 || sizes[0] != 2 || sizes[1] != 2 || sizes[2] != 1 {
			t.Errorf("batch sizes = %v, want [2 2 1]", sizes)
		}
	})
	t.Run("bytes", func(t *testing.T) {
		t.Parallel()
		tg := newTarget(t, nil)
		m := newMetrics()
		s := openTest(t, Config{URL: tg.srv.URL, BatchBytes: MinBatchBytes, FlushInterval: MaxFlushInterval, Metrics: m})
		for range 40 {
			s.Publish(t.Context(), reqEvent("show"))
		}
		big := reqEvent(strings.Repeat("x", MinBatchBytes))
		s.Publish(t.Context(), big)
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, p := range tg.got() {
			if len(p.body) > MinBatchBytes {
				t.Errorf("a POST of %d bytes, past batch_bytes %d", len(p.body), MinBatchBytes)
			}
			var b []json.RawMessage
			if err := json.Unmarshal(p.body, &b); err != nil {
				t.Fatal(err)
			}
			total += len(b)
		}
		if total != 40 || len(tg.got()) < 2 {
			t.Errorf("%d events in %d POSTs, want 40 in more than one", total, len(tg.got()))
		}
		if m.get(m.dropped, ClassRequests+"/"+ReasonError) != 1 {
			t.Errorf("dropped = %v, want the oversized event as error", m.dropped)
		}
	})
}

func TestFlushInterval(t *testing.T) {
	t.Parallel()
	tg := newTarget(t, nil)
	s := openTest(t, Config{URL: tg.srv.URL, FlushInterval: 20 * time.Millisecond})
	s.Publish(t.Context(), reqEvent("show"))
	waitFor(t, "a part batch to be sent", func() bool { return len(tg.got()) == 1 })
}

func TestKindsFilter(t *testing.T) {
	t.Parallel()
	tg := newTarget(t, nil)
	m := newMetrics()
	s := openTest(t, Config{URL: tg.srv.URL, Kinds: []string{ClassUsage}, Metrics: m})
	s.Publish(t.Context(), reqEvent("show"))
	s.Publish(t.Context(), eventbus.NewUsageRecorded(eventbus.Envelope{}, eventbus.UsageRecorded{Records: 1}))
	s.Publish(t.Context(), eventbus.Event{Kind: eventbus.KindToolStarted})
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	evs := tg.events(t)
	if len(evs) != 1 || evs[0]["type"] != "aries.v1.usage.recorded" {
		t.Errorf("events = %v, want the usage event alone", evs)
	}
	if m.get(m.dropped, "/"+ReasonError) != 1 || len(m.dropped) != 1 {
		t.Errorf("dropped = %v, want only the reserved kind, as error", m.dropped)
	}
}

func TestRetries(t *testing.T) {
	t.Parallel()
	t.Run("5xx then ok", func(t *testing.T) {
		t.Parallel()
		tg := newTarget(t, func(n int, w http.ResponseWriter, _ *http.Request) {
			if n < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		})
		m := newMetrics()
		s := openTest(t, Config{URL: tg.srv.URL, Retries: DefaultRetries, Metrics: m})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(tg.got()) != 3 || m.get(m.posts, PostRetried) != 2 || m.get(m.posts, PostOK) != 1 || m.get(m.sent, ClassRequests) != 1 {
			t.Errorf("%d POSTs, posts %v, sent %v; want two retried and one ok", len(tg.got()), m.posts, m.sent)
		}
	})
	t.Run("gives up", func(t *testing.T) {
		t.Parallel()
		tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
		m := newMetrics()
		s := openTest(t, Config{URL: tg.srv.URL, Retries: 2, Metrics: m})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(tg.got()) != 3 || m.get(m.posts, PostError) != 1 || m.get(m.dropped, ClassRequests+"/"+ReasonError) != 1 {
			t.Errorf("%d POSTs, posts %v, dropped %v; want 3, the last an error, the event dropped", len(tg.got()), m.posts, m.dropped)
		}
	})
	t.Run("retries 0 is none", func(t *testing.T) {
		t.Parallel()
		tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
		m := newMetrics()
		s := openTest(t, Config{URL: tg.srv.URL, Retries: 0, Metrics: m})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(tg.got()) != 1 || m.get(m.posts, PostRetried) != 0 || m.get(m.posts, PostError) != 1 {
			t.Errorf("%d POSTs, posts %v; want one, an error, no retry", len(tg.got()), m.posts)
		}
	})
	t.Run("retry-after past the budget", func(t *testing.T) {
		t.Parallel()
		tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		m := newMetrics()
		s := openTest(t, Config{URL: tg.srv.URL, Retries: DefaultRetries, Timeout: 2 * time.Second, Metrics: m})
		start := time.Now()
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took > time.Second {
			t.Errorf("took %s; a Retry-After past the budget drops at once", took)
		}
		if len(tg.got()) != 1 || m.get(m.dropped, ClassRequests+"/"+ReasonError) != 1 {
			t.Errorf("%d POSTs, dropped %v; want one, dropped as error", len(tg.got()), m.dropped)
		}
	})
	t.Run("retry-after honored", func(t *testing.T) {
		t.Parallel()
		var first time.Time
		var gap atomic.Int64
		tg := newTarget(t, func(n int, w http.ResponseWriter, _ *http.Request) {
			if n == 1 {
				first = time.Now()
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			gap.Store(int64(time.Since(first)))
			w.WriteHeader(http.StatusOK)
		})
		s := openTest(t, Config{URL: tg.srv.URL, Retries: 1, Timeout: 5 * time.Second})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if g := time.Duration(gap.Load()); g < 900*time.Millisecond {
			t.Errorf("retried after %s, want Retry-After's second", g)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		tg := newTarget(t, func(_ int, _ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		})
		m := newMetrics()
		s := openTest(t, Config{URL: tg.srv.URL, Timeout: 100 * time.Millisecond, Metrics: m})
		s.Publish(t.Context(), reqEvent("show"))
		waitFor(t, "the batch to time out", func() bool { return m.get(m.posts, PostTimeout) == 1 })
		if len(tg.got()) != 1 || m.get(m.dropped, ClassRequests+"/"+ReasonError) != 1 {
			t.Errorf("%d POSTs, dropped %v; want one, dropped as error", len(tg.got()), m.dropped)
		}
	})
}

func TestRefused(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusRequestEntityTooLarge} {
		tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		m := newMetrics()
		s := openTest(t, Config{URL: tg.srv.URL, Metrics: m})
		s.Publish(t.Context(), reqEvent("show"))
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(tg.got()) != 1 || m.get(m.posts, PostRefused) != 1 || m.get(m.dropped, ClassRequests+"/"+ReasonRefused) != 1 {
			t.Errorf("%d: %d POSTs, posts %v, dropped %v; want one, refused", status, len(tg.got()), m.posts, m.dropped)
		}
	}
}

// TestRedirectRefused: a redirect is not followed, and its batch is
// refused.
func TestRedirectRefused(t *testing.T) {
	t.Parallel()
	other := newTarget(t, nil)
	tg := newTarget(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.srv.URL, http.StatusTemporaryRedirect)
	})
	m := newMetrics()
	s := openTest(t, Config{URL: tg.srv.URL, Metrics: m})
	s.Publish(t.Context(), reqEvent("show"))
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(other.got()) != 0 {
		t.Errorf("the redirect was followed")
	}
	if m.get(m.dropped, ClassRequests+"/"+ReasonRefused) != 1 {
		t.Errorf("dropped = %v, want refused", m.dropped)
	}
}

// TestLargeAnswer: a target's answer is read through a limit, so a
// huge one does not hold the worker.
func TestLargeAnswer(t *testing.T) {
	t.Parallel()
	tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		chunk := []byte(strings.Repeat("x", 1<<16))
		for range 1 << 10 { // 64 MiB, or until the client hangs up
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	m := newMetrics()
	s := openTest(t, Config{URL: tg.srv.URL, Metrics: m})
	s.Publish(t.Context(), reqEvent("show"))
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.get(m.sent, ClassRequests) != 1 {
		t.Errorf("sent = %v", m.sent)
	}
}

// TestBackpressure is ar-bjikocpd's item 3: with the target stuck,
// Publish never blocks, and what the queue cannot hold is dropped and
// counted.
func TestBackpressure(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	tg := newTarget(t, func(_ int, _ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	m := newMetrics()
	s := openTest(t, Config{URL: tg.srv.URL, Buffer: 8, BatchEvents: 1, Rate: MaxRate, Metrics: m})
	start := time.Now()
	const n = 2000
	for range n {
		s.Publish(t.Context(), reqEvent("show"))
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("%d publishes took %s; Publish must not wait on the target", n, took)
	}
	if full := m.droppedBy(ReasonFull); full < n-8-2 {
		t.Errorf("dropped full = %d, want at least %d", full, n-8-2)
	}
	close(release)
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := m.get(m.sent, ClassRequests) + m.droppedBy(ReasonFull) + m.droppedBy(ReasonError) + m.droppedBy(ReasonClosed); got != n {
		t.Errorf("sent and dropped add to %d, want %d", got, n)
	}
}

func TestRate(t *testing.T) {
	t.Parallel()
	tg := newTarget(t, nil)
	m := newMetrics()
	clock := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	s := openTest(t, Config{URL: tg.srv.URL, Rate: 10, now: func() time.Time { return clock }, Metrics: m})
	for range 25 {
		s.Publish(t.Context(), reqEvent("show"))
	}
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.get(m.sent, ClassRequests) != 10 || m.get(m.dropped, ClassRequests+"/"+ReasonRate) != 15 {
		t.Errorf("sent %v, dropped %v; want 10 sent, 15 past the rate", m.sent, m.dropped)
	}
}

// TestCloseDrains is ar-bjikocpd's item 4, first half: Close sends what
// is queued before it returns.
func TestCloseDrains(t *testing.T) {
	t.Parallel()
	tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		time.Sleep(5 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	})
	m := newMetrics()
	s := openTest(t, Config{URL: tg.srv.URL, BatchEvents: 3, FlushInterval: MaxFlushInterval, Metrics: m})
	for range 20 {
		s.Publish(t.Context(), reqEvent("show"))
	}
	if err := s.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n := len(tg.events(t)); n != 20 || m.get(m.sent, ClassRequests) != 20 {
		t.Errorf("target took %d, sent %v; want all 20 drained", n, m.sent)
	}
	select {
	case <-s.done:
	default:
		t.Error("the worker is still running after Close")
	}
	s.Publish(t.Context(), reqEvent("late"))
	if m.get(m.dropped, ClassRequests+"/"+ReasonClosed) != 1 {
		t.Errorf("dropped = %v, want the late event as closed", m.dropped)
	}
	if err := s.Close(t.Context()); err != nil {
		t.Errorf("second Close = %v", err)
	}
}

// TestCloseDeadline is item 4, second half: at drain_timeout Close
// cancels the POST in flight, even one with budget left, drops the
// rest as closed, and the worker has stopped when it returns.
func TestCloseDeadline(t *testing.T) {
	t.Parallel()
	canceled := make(chan struct{}, 1)
	tg := newTarget(t, func(_ int, _ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		canceled <- struct{}{}
	})
	m := newMetrics()
	s := openTest(t, Config{URL: tg.srv.URL, BatchEvents: 1, Timeout: time.Minute, DrainTimeout: 100 * time.Millisecond, Metrics: m})
	for range 5 {
		s.Publish(t.Context(), reqEvent("show"))
	}
	waitFor(t, "the first POST", func() bool { return len(tg.got()) == 1 })
	start := time.Now()
	if err := s.Close(t.Context()); err == nil {
		t.Error("Close = nil, want the drain's end reported")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("Close took %s, past drain_timeout", took)
	}
	select {
	case <-s.done:
	default:
		t.Error("the worker is still running after Close")
	}
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Error("the POST in flight was not canceled")
	}
	if got := m.get(m.dropped, ClassRequests+"/"+ReasonClosed); got != 5 {
		t.Errorf("dropped closed = %d, want 5", got)
	}
}

func TestCloseContext(t *testing.T) {
	t.Parallel()
	tg := newTarget(t, func(_ int, _ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	s := openTest(t, Config{URL: tg.srv.URL, BatchEvents: 1, DrainTimeout: MaxDrainTimeout})
	s.Publish(t.Context(), reqEvent("show"))
	waitFor(t, "the POST", func() bool { return len(tg.got()) == 1 })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := s.Close(ctx); err == nil {
		t.Error("Close = nil, want ctx's end reported")
	}
}

func TestTLSWithCAFile(t *testing.T) {
	t.Parallel()
	var took atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		took.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(ca, pemBytes, 0o644); err != nil { //nolint:gosec // G306: a CA bundle is public
		t.Fatal(err)
	}
	s := openTest(t, Config{URL: srv.URL, CAFile: ca})
	s.Publish(t.Context(), reqEvent("show"))
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if took.Load() != 1 {
		t.Errorf("target took %d POSTs, want 1", took.Load())
	}

	// Without the CA, the target's certificate is not trusted.
	m := newMetrics()
	s = openTest(t, Config{URL: srv.URL, Retries: 1, Metrics: m})
	s.Publish(t.Context(), reqEvent("show"))
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.get(m.dropped, ClassRequests+"/"+ReasonError) != 1 {
		t.Errorf("dropped = %v, want an untrusted target's batch as error", m.dropped)
	}
}

func TestOpenRefuses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open := filepath.Join(dir, "open")
	if err := os.WriteFile(open, []byte("v\n"), 0o644); err != nil { //nolint:gosec // G306: the mode under test, which must be refused
		t.Fatal(err)
	}
	good := filepath.Join(dir, "good")
	if err := os.WriteFile(good, []byte("v\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]Config{
		"http to a name":      {URL: "http://localhost:8080/"},
		"userinfo":            {URL: "https://u:p@example.com/"}, //nolint:gosec // G101: an invented credential, which must be refused
		"header without file": {URL: "https://example.com/", Header: "Authorization"},
		"file without header": {URL: "https://example.com/", HeaderFile: good},
		"Host header":         {URL: "https://example.com/", Header: "Host", HeaderFile: good},
		"open header file":    {URL: "https://example.com/", Header: "Authorization", HeaderFile: open},
		"bad mode":            {URL: "https://example.com/", Mode: "binary"},
		"buffer":              {URL: "https://example.com/", Buffer: MaxBuffer + 1},
		"batch bytes":         {URL: "https://example.com/", BatchBytes: 10},
		"retries":             {URL: "https://example.com/", Retries: -1},
		"rate":                {URL: "https://example.com/", Rate: MaxRate + 1},
		"batch events":        {URL: "https://example.com/", BatchEvents: MaxBatchEvents + 1},
		"timeout":             {URL: "https://example.com/", Timeout: MaxTimeout + 1},
		"flush":               {URL: "https://example.com/", FlushInterval: -time.Second},
		"drain":               {URL: "https://example.com/", DrainTimeout: time.Hour},
		"source":              {URL: "https://example.com/", Source: "a b"},
		"Connection header":   {URL: "https://example.com/", Header: "Connection", HeaderFile: good},
		"ca":                  {URL: "https://example.com/", CAFile: good},
	} {
		if _, err := Open(cfg); err == nil {
			t.Errorf("%s: Open = nil error", name)
		} else if !strings.Contains(err.Error(), "; fix: ") {
			t.Errorf("%s: %v names no fix", name, err)
		}
	}
}

func TestCheckURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"https://example.com/api/events", true},
		{"https://example.com:8443/", true},
		{"http://127.0.0.1:8080/in", true},
		{"http://[::1]:8080/in", true},
		{"http://127.0.0.2/", true},
		{"http://localhost:8080/", false},
		{"http://example.com/", false},
		{"http://10.0.0.1/", false},
		{"ftp://example.com/", false},
		{"https://user:pass@example.com/", false},
		{"https://user@example.com/", false},
		{"https:///path", false},
		{"example.com", false},
		{"", false},
		{"https://exa mple.com/", false},
		{"https://:443/", false},
		{"https://:/", false},
		{"http://:8080/", false},
	} {
		err := CheckURL(tc.url)
		if (err == nil) != tc.ok {
			t.Errorf("CheckURL(%q) = %v, want ok %v", tc.url, err, tc.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "fix:") {
			t.Errorf("CheckURL(%q) = %v, names no fix", tc.url, err)
		}
		if err != nil && strings.Contains(err.Error(), "pass") {
			t.Errorf("CheckURL(%q) = %v quotes the URL's userinfo", tc.url, err)
		}
	}
}

func TestCheckHeaderName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ok   bool
	}{
		{"Authorization", true},
		{"aeg-sas-key", true},
		{"X-Api-Key", true},
		{"", false},
		{"Host", false},
		{"content-type", false},
		{"Content-Length", false},
		{"Transfer-Encoding", false},
		{"X Key", false},
		{"X-Key:", false},
		{"X-Key\r\nHost", false},
		{"User-Agent", false},
		{"connection", false},
		{"Keep-Alive", false},
		{"Proxy-Connection", false},
		{"Upgrade", false},
		{"TE", false},
	} {
		if err := CheckHeaderName(tc.name); (err == nil) != tc.ok {
			t.Errorf("CheckHeaderName(%q) = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}

func TestCheckSource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		source string
		ok     bool
	}{
		{"aries/ariesd", true},
		{"aries/ariesd/one", true},
		{"urn:example:aries", true},
		{"https://example.com/aries", true},
		{"", false},
		{"aries ariesd", false},
		{"aries/\tariesd", false},
		{"aries\x00", false},
		{"%zz", false},
		{strings.Repeat("a", 257), false},
	} {
		err := CheckSource(tc.source)
		if (err == nil) != tc.ok {
			t.Errorf("CheckSource(%q) = %v, want ok %v", tc.source, err, tc.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "; fix: ") {
			t.Errorf("CheckSource(%q) = %v, names no fix", tc.source, err)
		}
	}
}

// TestPublishRacesClose: publishers on many goroutines while Close is
// called twice at once; nothing panics, Close returns on both, and every
// event published is sent or counted as dropped.
func TestPublishRacesClose(t *testing.T) {
	t.Parallel()
	tg := newTarget(t, nil)
	m := newMetrics()
	s := openTest(t, Config{URL: tg.srv.URL, Buffer: 64, BatchEvents: 7, Rate: MaxRate, FlushInterval: time.Millisecond, Metrics: m})
	const pubs, each = 8, 300
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range pubs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range each {
				s.Publish(context.Background(), reqEvent("show"))
			}
		}()
	}
	var closers sync.WaitGroup
	for range 2 {
		closers.Add(1)
		go func() {
			defer closers.Done()
			<-start
			time.Sleep(time.Millisecond)
			_ = s.Close(context.Background())
		}()
	}
	close(start)
	wg.Wait()
	closers.Wait()
	m.mu.Lock()
	total := m.sent[ClassRequests]
	for _, v := range m.dropped {
		total += v
	}
	m.mu.Unlock()
	if total != pubs*each {
		t.Errorf("sent and dropped add to %d, want %d published", total, pubs*each)
	}
	select {
	case <-s.done:
	default:
		t.Error("the worker is still running after Close")
	}
}

func TestReadHeaderFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		name, path, want string
		ok               bool
	}{
		{"line", write("a", "SharedAccessKey abc\n", 0o600), "SharedAccessKey abc", true},
		{"no newline", write("b", "abc", 0o400), "abc", true},
		{"relative", "cred", "", false},
		{"missing", filepath.Join(dir, "none"), "", false},
		{"group readable", write("c", "abc\n", 0o640), "", false},
		{"empty", write("d", "\n", 0o600), "", false},
		{"CR", write("e", "abc\r\n", 0o600), "", false},
		{"two lines", write("f", "abc\nHost: example.com\n", 0o600), "", false},
		{"control", write("g", "a\x00b\n", 0o600), "", false},
		{"tab", write("h", "a\tb\n", 0o600), "", false},
		{"too long", write("i", strings.Repeat("a", maxHeaderFile+1), 0o600), "", false},
		{"directory", dir, "", false},
	} {
		got, err := ReadHeaderFile(tc.path)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("%s: ReadHeaderFile = %q, %v; want %q, ok %v", tc.name, got, err, tc.want, tc.ok)
		}
		if err != nil && strings.Contains(err.Error(), "abc") {
			t.Errorf("%s: %v quotes the file's content", tc.name, err)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		v    string
		want time.Duration
	}{
		{"", 0},
		{"5", 5 * time.Second},
		{"0", 0},
		{"-3", 0},
		{"soon", 0},
		{now.Add(30 * time.Second).Format(http.TimeFormat), 30 * time.Second},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0},
		{"99999999999", 24 * time.Hour},
	} {
		if got := retryAfter(tc.v, now); got != tc.want {
			t.Errorf("retryAfter(%q) = %s, want %s", tc.v, got, tc.want)
		}
	}
}

func TestTraceParent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ trace, span, want string }{
		{"4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		{"", "00f067aa0ba902b7", ""},
		{"00000000000000000000000000000000", "00f067aa0ba902b7", ""},
		{"4BF92F3577B34DA6A3CE929D0E0E4736", "00f067aa0ba902b7", ""},
		{"4bf92f3577b34da6a3ce929d0e0e4736", "short", ""},
	} {
		if got := traceParent(tc.trace, tc.span); got != tc.want {
			t.Errorf("traceParent(%q, %q) = %q, want %q", tc.trace, tc.span, got, tc.want)
		}
	}
}

// Status is what `aries admin status` says of the sink: its URL's host
// and nothing else of the URL, what waits in the queue, and what was
// sent and dropped since it opened, which its log lines' counts since
// their last line do not reset.
func TestStatus(t *testing.T) {
	t.Parallel()
	refuse := atomic.Bool{}
	tg := newTarget(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		if refuse.Load() {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	s := openTest(t, Config{URL: tg.srv.URL + "/api/events?sig=secret", Mode: ModeStructured, BatchEvents: 1, FlushInterval: time.Millisecond})
	host := strings.TrimPrefix(tg.srv.URL, "http://")
	if got := s.Status(); got != (Status{Host: host}) {
		t.Errorf("Status before any event = %+v, want only the host %q", got, host)
	}
	for range 3 {
		s.Publish(t.Context(), reqEvent("show"))
	}
	waitFor(t, "three events sent", func() bool { return s.Status().Sent == 3 })
	refuse.Store(true)
	s.Publish(t.Context(), reqEvent("show"))
	waitFor(t, "the refused event dropped", func() bool { return s.Status().Dropped == 1 })
	// Close writes events.dropped once more, which resets its own counts.
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.Publish(t.Context(), reqEvent("late"))
	if got, want := s.Status(), (Status{Host: host, Sent: 3, Dropped: 2}); got != want {
		t.Errorf("Status = %+v, want %+v", got, want)
	}
}

// Takes says which kinds events.kinds sends, so that a publisher builds
// no event the sink would throw away.
func TestTakes(t *testing.T) {
	t.Parallel()
	s := openTest(t, Config{URL: "https://example.com/", Kinds: []string{ClassRequests, ClassLog}})
	for kind, want := range map[string]bool{eventbus.KindRequestCompleted: true, eventbus.KindLogEvent: true,
		eventbus.KindUsageRecorded: false, eventbus.KindToolStarted: false, "made.up": false} {
		if got := s.Takes(kind); got != want {
			t.Errorf("Takes(%q) = %t, want %t", kind, got, want)
		}
	}
}
