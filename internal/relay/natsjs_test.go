package relay

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// streamName is the test's stream, on every subject the adapter uses.
const streamName = "ARIES"

// newStream makes the stream the deploy guide gives: every subject under
// aries.v1., with a duplicate window.
func newStream(t *testing.T, srv *natsServer) jetstream.JetStream {
	t.Helper()
	js := jsContext(t, srv)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: streamName, Subjects: []string{"aries.v1.>"},
		Storage: jetstream.FileStorage, Duplicates: 2 * time.Minute}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}
	return js
}

// newNATSAdapter connects the adapter to srv, closed when the test ends.
func newNATSAdapter(t *testing.T, srv *natsServer, jetStream bool, timeout time.Duration) *NATS {
	t.Helper()
	cfg := &NATSConfig{URL: srv.url(), SubjectPrefix: DefaultSubjectPrefix, JetStream: jetStream}
	n, err := NewNATS(cfg, "test", timeout)
	if err != nil {
		t.Fatalf("NewNATS: %v", err)
	}
	t.Cleanup(func() {
		// t.Context is done before cleanups run.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		_ = n.Close(ctx)
	})
	return n
}

// stored is one message of the stream, as a consumer reads it.
type stored struct {
	subject, id string
	event       map[string]any
}

// readStream reads the whole stream in order with an ordered consumer.
func readStream(t *testing.T, js jetstream.JetStream) []stored {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, err := js.Stream(ctx, streamName)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := int(min(info.State.Msgs, 1<<20)) // a test's stream holds a few
	if n == 0 {
		return nil
	}
	c, err := s.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := c.Fetch(n, jetstream.FetchMaxWait(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var out []stored
	for m := range batch.Messages() {
		var ev map[string]any
		if err := json.Unmarshal(m.Data(), &ev); err != nil {
			t.Fatalf("message %s is not JSON: %v", m.Subject(), err)
		}
		out = append(out, stored{subject: m.Subject(), id: m.Headers().Get("Nats-Msg-Id"), event: ev})
	}
	if err := batch.Error(); err != nil {
		t.Fatal(err)
	}
	if len(out) != n {
		t.Fatalf("read %d messages of the stream's %d", len(out), n)
	}
	return out
}

// checkLog holds what a consumer read to the log's events 1..n of
// projectA: each once, in order, on its subject, in the v1 schema.
func checkLog(t *testing.T, got []stored, n int) {
	t.Helper()
	if len(got) != n {
		t.Fatalf("the stream holds %d messages, want %d", len(got), n)
	}
	subj := "aries.v1." + projectA + ".log.event"
	for i, m := range got {
		seq := float64(i + 1)
		ev := m.event
		data, _ := ev["data"].(map[string]any)
		switch {
		case m.subject != subj:
			t.Errorf("message %d: subject %q, want %q", i, m.subject, subj)
		case len(strings.Split(m.subject, ".")) != 5:
			t.Errorf("message %d: subject %q has not five tokens", i, m.subject)
		case ev["specversion"] != "1.0" || ev["type"] != "aries.v1.log.event" || ev["subject"] != projectA || ev["source"] != DefaultSource ||
			ev["datacontenttype"] != "application/json":
			t.Errorf("message %d: envelope %v, not v1's", i, ev)
		case ev["id"] != m.id:
			t.Errorf("message %d: Nats-Msg-Id %q, CloudEvents id %v", i, m.id, ev["id"])
		case m.id != projectA+":"+epoch1+":"+strconv.Itoa(i+1):
			t.Errorf("message %d: id %q, want seq %v of epoch %s", i, m.id, seq, epoch1)
		case data == nil || data["seq"] != seq || data["epoch"] != epoch1 || data["op"] == nil:
			t.Errorf("message %d: data %v, want seq %v, the epoch and an op", i, data, seq)
		}
	}
}

// The log's events reach a JetStream consumer once each, in order, on
// aries.v1.PROJECT.log.event, in the v1 schema with the id as
// Nats-Msg-Id; a page delivered again is dropped by its ids.
func TestNATSJetStreamConsumer(t *testing.T) {
	t.Parallel()
	srv := startNATS(t)
	js := newStream(t, srv)
	n := newNATSAdapter(t, srv, true, 5*time.Second)
	log := &fakeLog{epoch: epoch1}
	log.add(10)
	dir := dataDir(t)
	r := newTestReader(t, dir, log, n, nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := r.CatchUp(ctx); err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	checkLog(t, readStream(t, js), 10)

	// A cursor lost: the whole log again, which the stream drops.
	if err := r.cursors.Save(projectA, Cursor{Epoch: epoch1}); err != nil {
		t.Fatal(err)
	}
	if err := r.CatchUp(ctx); err != nil {
		t.Fatalf("CatchUp again: %v", err)
	}
	checkLog(t, readStream(t, js), 10)

	// The receiver's events go to their kinds' subjects.
	if err := n.Publish(ctx, []Message{
		{ID: "req-1", Project: "control", Kind: KindRequestCompleted, Event: []byte(`{"specversion":"1.0","id":"req-1"}`)},
		{ID: "use-1", Project: projectB, Kind: KindUsageRecorded, Event: []byte(`{"specversion":"1.0","id":"use-1"}`)},
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	all := readStream(t, js)
	var subjects []string
	for _, m := range all[10:] {
		subjects = append(subjects, m.subject)
	}
	if want := []string{"aries.v1.control.request.completed", "aries.v1." + projectB + ".usage.recorded"}; !slices.Equal(subjects, want) {
		t.Errorf("subjects %v, want %v", subjects, want)
	}
}

// With no stream on the subjects, JetStream acknowledges nothing, and the
// cursor does not move.
func TestNATSJetStreamNoStream(t *testing.T) {
	t.Parallel()
	srv := startNATS(t)
	n := newNATSAdapter(t, srv, true, 2*time.Second)
	log := &fakeLog{epoch: epoch1}
	log.add(3)
	r := newTestReader(t, dataDir(t), log, n, nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var pe *publishError
	if err := r.CatchUp(ctx); !errors.As(err, &pe) {
		t.Fatalf("CatchUp = %v, want the adapter's failure", err)
	}
	if cur, _ := r.cursors.Load(projectA); cur.Seq != 0 {
		t.Errorf("cursor at %d, want 0: nothing was acknowledged", cur.Seq)
	}
}

// With NATS down the relay holds its cursor, each page failing within
// the publish timeout; once NATS is back it catches up from the cursor,
// with no event lost and none stored twice.
func TestNATSOutage(t *testing.T) {
	t.Parallel()
	srv := startNATS(t)
	newStream(t, srv)
	const timeout = 2 * time.Second
	n := newNATSAdapter(t, srv, true, timeout)
	log := &fakeLog{epoch: epoch1}
	log.add(5)
	r := newTestReader(t, dataDir(t), log, n, nil, nil)
	r.publishTimeout = timeout
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	if err := r.CatchUp(ctx); err != nil {
		t.Fatalf("CatchUp: %v", err)
	}

	srv.stop()
	log.add(7)
	for range 3 {
		start := time.Now()
		var pe *publishError
		if err := r.CatchUp(ctx); !errors.As(err, &pe) {
			t.Fatalf("CatchUp with NATS down = %v, want the adapter's failure", err)
		}
		if took := time.Since(start); took > timeout+time.Second {
			t.Errorf("CatchUp with NATS down took %s, more than the publish timeout %s", took, timeout)
		}
		if cur, _ := r.cursors.Load(projectA); cur.Seq != 5 {
			t.Fatalf("cursor at %d with NATS down, want 5", cur.Seq)
		}
	}

	srv.start()
	eventually(t, time.Minute, func() error { return r.CatchUp(ctx) })
	if cur, _ := r.cursors.Load(projectA); cur.Seq != 12 {
		t.Errorf("cursor at %d once NATS is back, want 12", cur.Seq)
	}
	// The consumer's connection was cut too: a new one reads the stream.
	checkLog(t, readStream(t, jsContext(t, srv)), 12)
}

// jsContext is a JetStream context on a connection of the test's own.
func jsContext(t *testing.T, srv *natsServer) jetstream.JetStream {
	t.Helper()
	nc, err := nats.Connect(srv.url())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	return js
}

// Over core NATS a subscriber gets every event in order, and with NATS
// down a page fails rather than seeming taken.
func TestNATSCore(t *testing.T) {
	t.Parallel()
	srv := startNATS(t)
	sub, err := nats.Connect(srv.url())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Close)
	ch := make(chan *nats.Msg, 64)
	if _, err := sub.ChanSubscribe("aries.v1.*.log.event", ch); err != nil {
		t.Fatal(err)
	}
	if err := sub.Flush(); err != nil {
		t.Fatal(err)
	}
	n := newNATSAdapter(t, srv, false, 2*time.Second)
	log := &fakeLog{epoch: epoch1}
	log.add(9)
	r := newTestReader(t, dataDir(t), log, n, nil, nil)
	r.publishTimeout = 2 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := r.CatchUp(ctx); err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	for i := range 9 {
		select {
		case m := <-ch:
			if want := projectA + ":" + epoch1 + ":" + strconv.Itoa(i+1); m.Header.Get("Nats-Msg-Id") != want {
				t.Errorf("message %d: id %q, want %q", i, m.Header.Get("Nats-Msg-Id"), want)
			}
		case <-ctx.Done():
			t.Fatalf("received %d messages of 9", i)
		}
	}

	srv.stop()
	log.add(2)
	var pe *publishError
	if err := r.CatchUp(ctx); !errors.As(err, &pe) {
		t.Fatalf("CatchUp with NATS down = %v, want the adapter's failure", err)
	}
	if cur, _ := r.cursors.Load(projectA); cur.Seq != 9 {
		t.Errorf("cursor at %d with NATS down, want 9", cur.Seq)
	}
}
