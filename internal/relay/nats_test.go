package relay

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// fakeNATS is a NATS connection that keeps what it was given, and fails
// while fail is set.
type fakeNATS struct {
	mu     sync.Mutex
	msgs   []*nats.Msg
	fail   error
	closed bool
}

func (f *fakeNATS) publish(ctx context.Context, msgs []*nats.Msg) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.msgs = append(f.msgs, msgs...)
	return ctx.Err()
}

func (f *fakeNATS) close(context.Context) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

// The adapter publishes each event, in order, to PREFIX.v1.PROJECT.KIND
// with its id as Nats-Msg-Id and the CloudEvent unchanged.
func TestNATSPublish(t *testing.T) {
	t.Parallel()
	fc := &fakeNATS{}
	n := &NATS{prefix: "aries", conn: fc}
	msgs := []Message{
		{ID: projectA + ":" + epoch1 + ":1", Project: projectA, Kind: KindLogEvent, Event: []byte(`{"id":"1"}`)},
		{ID: "r-1", Project: "control", Kind: KindRequestCompleted, Event: []byte(`{"id":"r-1"}`)},
		{ID: "u-1", Project: projectB, Kind: KindUsageRecorded, Event: []byte(`{"id":"u-1"}`)},
		// A project that is not a token is sanitized, never split.
		{ID: "x", Project: "a.b*c>", Kind: KindLogEvent, Event: []byte(`{}`)},
	}
	if err := n.Publish(t.Context(), msgs); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	want := []string{
		"aries.v1." + projectA + ".log.event",
		"aries.v1.control.request.completed",
		"aries.v1." + projectB + ".usage.recorded",
		"aries.v1.abc.log.event",
	}
	if len(fc.msgs) != len(want) {
		t.Fatalf("published %d messages, want %d", len(fc.msgs), len(want))
	}
	for i, m := range fc.msgs {
		if m.Subject != want[i] {
			t.Errorf("message %d: subject %q, want %q", i, m.Subject, want[i])
		}
		if got := m.Header.Get("Nats-Msg-Id"); got != msgs[i].ID {
			t.Errorf("message %d: Nats-Msg-Id %q, want %q", i, got, msgs[i].ID)
		}
		if got := m.Header.Get("Content-Type"); got != "application/cloudevents+json" {
			t.Errorf("message %d: Content-Type %q", i, got)
		}
		if string(m.Data) != string(msgs[i].Event) {
			t.Errorf("message %d: data %s, want %s", i, m.Data, msgs[i].Event)
		}
	}
	if err := n.Close(t.Context()); err != nil || !fc.closed {
		t.Errorf("Close = %v, closed %v", err, fc.closed)
	}
}

// A page with an event the adapter cannot name is refused whole, so the
// cursor does not move past it; a connection's failure is the page's.
func TestNATSPublishRefuses(t *testing.T) {
	t.Parallel()
	ok := Message{ID: "1", Project: projectA, Kind: KindLogEvent, Event: []byte(`{}`)}
	tests := []struct {
		name string
		msgs []Message
		fail error
		want string
	}{
		{"unknown kind", []Message{ok, {ID: "2", Project: projectA, Kind: "tool.started"}}, nil, `kind "tool.started"`},
		{"no project", []Message{{ID: "2", Project: "..", Kind: KindLogEvent}}, nil, "names no project"},
		{"connection", []Message{ok}, nats.ErrNoServers, "no servers"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fc := &fakeNATS{fail: tt.fail}
			err := (&NATS{prefix: "aries", conn: fc}).Publish(t.Context(), tt.msgs)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Publish = %v, want %q", err, tt.want)
			}
			if len(fc.msgs) != 0 {
				t.Errorf("published %d messages of a refused page", len(fc.msgs))
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (&NATS{prefix: "aries", conn: &fakeNATS{}}).Publish(ctx, []Message{ok}); !errors.Is(err, context.Canceled) {
		t.Errorf("Publish after the context ended = %v, want context.Canceled", err)
	}
}

// fakeCore is a core NATS connection whose flush the test shapes: it
// may reconnect, or be refused a publish, between the page's publishes
// and the flush's answer, as a real one can.
type fakeCore struct {
	mu         sync.Mutex
	published  int
	reconnects uint64
	connected  bool
	// onFlush runs inside the flush, before it answers.
	onFlush func(*fakeCore)
	refused *atomic.Uint64
}

func (f *fakeCore) PublishMsg(*nats.Msg) error { f.mu.Lock(); f.published++; f.mu.Unlock(); return nil }
func (f *fakeCore) FlushWithContext(context.Context) error {
	if f.onFlush != nil {
		f.onFlush(f)
	}
	return nil
}
func (f *fakeCore) Stats() nats.Statistics {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nats.Statistics{Reconnects: f.reconnects}
}
func (f *fakeCore) IsConnected() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.connected }
func (f *fakeCore) Close()            {}

// Core NATS takes a page only when no reconnect and no refusal came
// between its first publish and the flush's answer: a reconnect drops
// what the old connection had buffered while the flush's PING, sent on
// the new one, still has its PONG; a refused publish leaves the
// connection up.
func TestCorePublishLosesNothing(t *testing.T) {
	t.Parallel()
	msgs := []*nats.Msg{{Subject: "aries.v1.p.log.event"}, {Subject: "aries.v1.p.log.event"}}
	tests := []struct {
		name      string
		connected bool
		onFlush   func(*fakeCore)
		want      string
	}{
		{"taken", true, nil, ""},
		{"reconnected", true, func(f *fakeCore) { f.mu.Lock(); f.reconnects++; f.mu.Unlock() }, "reconnected"},
		{"refused", true, func(f *fakeCore) { f.refused.Add(1) }, "refused a publish"},
		{"disconnected", false, nil, "not connected"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			refused := new(atomic.Uint64)
			fc := &fakeCore{connected: tt.connected, onFlush: tt.onFlush, refused: refused}
			err := (&coreConn{nc: fc, refused: refused}).publish(t.Context(), msgs)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("publish = %v, want nil", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("publish = %v, want %q", err, tt.want)
			}
		})
	}
}

// The error handler counts the server's refusals of a publish, and
// nothing else.
func TestCountRefused(t *testing.T) {
	t.Parallel()
	refused := new(atomic.Uint64)
	h := countRefused(refused)
	h(nil, nil, fmt.Errorf("%w: Permissions Violation for Publish to aries.v1.x", nats.ErrPermissionViolation))
	h(nil, nil, nats.ErrSlowConsumer)
	if got := refused.Load(); got != 1 {
		t.Errorf("counted %d refusals, want 1", got)
	}
}

// fakeAck is a PubAckFuture resolved by the test.
type fakeAck struct {
	ok  chan *jetstream.PubAck
	err chan error
}

func newFakeAck() *fakeAck {
	return &fakeAck{ok: make(chan *jetstream.PubAck, 1), err: make(chan error, 1)}
}
func (f *fakeAck) Ok() <-chan *jetstream.PubAck { return f.ok }
func (f *fakeAck) Err() <-chan error            { return f.err }

// awaitAcks succeeds only once every message has its PubAck, a
// duplicate's included, and fails on any error, on an acknowledgment
// that names no stream, and when its time runs out.
func TestAwaitAcks(t *testing.T) {
	t.Parallel()
	acked := func(a *jetstream.PubAck) *fakeAck { f := newFakeAck(); f.ok <- a; return f }
	failed := func(err error) *fakeAck { f := newFakeAck(); f.err <- err; return f }
	stored := &jetstream.PubAck{Stream: "ARIES", Sequence: 1}
	dup := &jetstream.PubAck{Stream: "ARIES", Sequence: 1, Duplicate: true}
	tests := []struct {
		name string
		acks []pubAck
		want string
	}{
		{"all stored", []pubAck{acked(stored), acked(dup)}, ""},
		{"none", nil, ""},
		{"an error", []pubAck{acked(stored), failed(jetstream.ErrNoStreamResponse)}, "message 2 of 2"},
		{"no stream", []pubAck{acked(&jetstream.PubAck{})}, "names no stream"},
		{"waits", []pubAck{acked(stored), newFakeAck()}, "1 of 2 messages acknowledged"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			err := awaitAcks(ctx, tt.acks)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("awaitAcks = %v, want nil", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("awaitAcks = %v, want %q", err, tt.want)
			}
		})
	}
}

// The options carry each auth method and the TLS files, and never a
// buffer to lose publishes in while reconnecting.
func TestNATSOptions(t *testing.T) {
	t.Parallel()
	read := func(cfg *NATSConfig) nats.Options {
		t.Helper()
		opts, err := natsOptions(cfg, "test", new(atomic.Uint64))
		if err != nil {
			t.Fatalf("natsOptions: %v", err)
		}
		o := nats.GetDefaultOptions()
		for _, f := range opts {
			if err := f(&o); err != nil {
				t.Fatalf("option: %v", err)
			}
		}
		return o
	}
	o := read(&NATSConfig{URL: "nats://nats.example.com:4222", user: "relay", password: "s3cret"})
	if o.User != "relay" || o.Password != "s3cret" || o.ReconnectBufSize != -1 || o.MaxReconnect != -1 || !o.RetryOnFailedConnect || o.Name != "aries-relay/test" {
		t.Errorf("options %+v: want the user, no reconnect buffer, endless reconnects", o)
	}
	if o := read(&NATSConfig{token: "t0ken"}); o.Token != "t0ken" {
		t.Errorf("token %q, want t0ken", o.Token)
	}
	if o := read(&NATSConfig{CredsFile: secretFile(t, "creds\n", 0o600)}); o.UserJWT == nil || o.SignatureCB == nil {
		t.Errorf("creds_file: no JWT or signature callback")
	}
	if _, err := natsOptions(&NATSConfig{NKeyFile: secretFile(t, "not a seed\n", 0o600)}, "test", new(atomic.Uint64)); err == nil || !strings.Contains(err.Error(), "fix: ") {
		t.Errorf("an nkey_file with no seed = %v, want a refusal with a fix", err)
	}
}
