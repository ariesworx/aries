package natspub

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
)

func TestOpenEmptyURLIsNop(t *testing.T) {
	t.Parallel()
	var dialed atomic.Bool
	before := runtime.NumGoroutine()
	p, err := Open(Config{
		URL: "",
		dial: func(Config) (bus, error) {
			dialed.Store(true)
			return nil, errDialed
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if dialed.Load() {
		t.Fatal("empty url dialed NATS")
	}
	if _, ok := p.(eventbus.NopPublisher); !ok {
		t.Fatalf("Open(\"\") = %T, want NopPublisher", p)
	}
	p.Publish(context.Background(), sampleEvent())
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := runtime.NumGoroutine(); n > before+1 {
		t.Errorf("goroutines after empty Open: %d, before %d", n, before)
	}
}

func TestPublishNeverBlocksAndDrops(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	fb := &fakeBus{block: hold}
	m := &countMetrics{}
	p, err := Open(Config{
		URL: "nats://nats.example.com:4222", BufferSize: 1,
		PublishTimeout: time.Second, DrainTimeout: time.Second,
		Metrics: m, dial: func(Config) (bus, error) { return fb, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(hold)
		_ = p.Close(context.Background())
	})

	started := time.Now()
	p.Publish(context.Background(), sampleEvent())
	p.Publish(context.Background(), sampleEvent())
	p.Publish(context.Background(), sampleEvent())
	if time.Since(started) > 200*time.Millisecond {
		t.Fatalf("Publish blocked for %s under backpressure", time.Since(started))
	}
	deadline := time.Now().Add(time.Second)
	for m.dropped.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if m.dropped.Load() == 0 {
		t.Fatal("dropped counter did not increment under backpressure")
	}
}

func TestPublishErrorIncrementsErrors(t *testing.T) {
	t.Parallel()
	fb := &fakeBus{err: errPublish}
	m := &countMetrics{}
	p, err := Open(Config{
		URL: "nats://nats.example.com:4222", BufferSize: 4,
		PublishTimeout: 50 * time.Millisecond, DrainTimeout: time.Second,
		Metrics: m, dial: func(Config) (bus, error) { return fb, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Publish(context.Background(), sampleEvent())
	deadline := time.Now().Add(time.Second)
	for m.errors.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.errors.Load() == 0 {
		t.Fatal("errors counter did not increment")
	}
}

func TestCloseDrainsQueuedEvents(t *testing.T) {
	t.Parallel()
	fb := &fakeBus{}
	m := &countMetrics{}
	p, err := Open(Config{
		URL: "nats://nats.example.com:4222", BufferSize: 8,
		PublishTimeout: time.Second, DrainTimeout: 2 * time.Second,
		Metrics: m, dial: func(Config) (bus, error) { return fb, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		p.Publish(context.Background(), sampleEvent())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fb.published(); got != 5 {
		t.Errorf("published %d events, want 5", got)
	}
	if m.published.Load() != 5 {
		t.Errorf("published metric %d, want 5", m.published.Load())
	}
}

func TestJetStreamSetsMsgID(t *testing.T) {
	t.Parallel()
	fb := &fakeBus{}
	p, err := Open(Config{
		URL: "nats://nats.example.com:4222", JetStream: true, BufferSize: 2,
		PublishTimeout: time.Second, DrainTimeout: time.Second,
		dial: func(Config) (bus, error) { return fb, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	evt := sampleEvent()
	p.Publish(context.Background(), evt)
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fb.lastID != evt.EventID {
		t.Errorf("Nats-Msg-Id = %q, want event id %q", fb.lastID, evt.EventID)
	}
	if !fb.lastJS {
		t.Error("jetstream publish used Core NATS")
	}
}

func TestArgSummariesOmittedByDefault(t *testing.T) {
	t.Parallel()
	fb := &fakeBus{}
	p, err := Open(Config{
		URL: "nats://nats.example.com:4222", BufferSize: 2,
		PublishTimeout: time.Second, DrainTimeout: time.Second,
		dial: func(Config) (bus, error) { return fb, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	sum, err := eventbus.NewArgSummary("path=main.go")
	if err != nil {
		t.Fatal(err)
	}
	evt := sampleEvent()
	evt.Started.Args = &sum
	p.Publish(context.Background(), evt)
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fb.lastPayload, `"args"`) {
		t.Errorf("default publish included args: %s", fb.lastPayload)
	}
}

func TestConcurrentPublishAndCloseRace(t *testing.T) {
	t.Parallel()
	fb := &fakeBus{}
	p, err := Open(Config{
		URL: "nats://nats.example.com:4222", BufferSize: 32,
		PublishTimeout: time.Second, DrainTimeout: time.Second,
		dial: func(Config) (bus, error) { return fb, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				p.Publish(context.Background(), sampleEvent())
			}
		}()
	}
	wg.Wait()
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func sampleEvent() eventbus.Event {
	return eventbus.NewToolStarted(eventbus.Envelope{
		EventID: "evt-1", OccurredAt: time.Unix(1, 0).UTC(),
		Source: eventbus.SourceAriesd, ProjectID: "proj", Principal: "alice", SessionID: "s1",
	}, eventbus.ToolCallStarted{CallID: "c1", ToolOrOp: "show", Kind: "mcp"})
}

type fakeBus struct {
	mu          sync.Mutex
	n           int
	lastID      string
	lastJS      bool
	lastPayload string
	block       <-chan struct{}
	err         error
}

func (f *fakeBus) publish(ctx context.Context, subject string, data []byte, msgID string, js bool) error {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	f.lastID = msgID
	f.lastJS = js
	f.lastPayload = string(data)
	_ = subject
	return nil
}

func (f *fakeBus) close() {}

func (f *fakeBus) published() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

type countMetrics struct {
	published, dropped, errors, depth atomic.Int64
}

func (m *countMetrics) Published()       { m.published.Add(1) }
func (m *countMetrics) Dropped()         { m.dropped.Add(1) }
func (m *countMetrics) Error()           { m.errors.Add(1) }
func (m *countMetrics) QueueDepth(n int) { m.depth.Store(int64(n)) }

var (
	errDialed  = errString("dialed")
	errPublish = errString("publish failed")
)

type errString string

func (e errString) Error() string { return string(e) }
