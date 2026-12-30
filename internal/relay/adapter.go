package relay

import (
	"context"
	"encoding/json"
	"io"
	"sync"
)

// The kinds of the events the relay carries: the last part of their
// CloudEvents type, aries.v1.KIND (event-export.md §3.1).
const (
	KindRequestCompleted = "request.completed"
	KindUsageRecorded    = "usage.recorded"
	KindLogEvent         = "log.event"
)

// typePrefix is the CloudEvents type's prefix, the envelope's version.
const typePrefix = "aries.v1."

// kinds are the kinds taken; any other type is refused.
var kinds = []string{KindRequestCompleted, KindUsageRecorded, KindLogEvent}

// Message is one event for an adapter: a CloudEvent in JSON, whole, and
// what an adapter needs of it without parsing it again.
type Message struct {
	// ID is the event's CloudEvents id: PROJECT:EPOCH:SEQ for a log's
	// event, which a bus may drop duplicates by.
	ID string
	// Project is the event's subject: a project's UUID, or control for an
	// admin op's request.
	Project string
	// Kind is one of the Kind values.
	Kind string
	// Event is the CloudEvent, structured mode, as JSON.
	Event json.RawMessage
}

// Adapter is where the relay's events go. Publish returns nil only once
// every message is the adapter's (a bus acknowledged them); the log
// reader moves its cursor and the receiver answers 2xx only then. It may
// be called from several goroutines at once, and is not called after
// Close.
type Adapter interface {
	Publish(ctx context.Context, msgs []Message) error
	Close(ctx context.Context) error
}

// Stdout is the adapter that writes each event as a line of JSON to a
// writer, in the order taken: for tests, and for a pipe into another
// program.
type Stdout struct {
	mu sync.Mutex
	w  io.Writer
}

// NewStdout makes the adapter writing to w.
func NewStdout(w io.Writer) *Stdout { return &Stdout{w: w} }

// Publish writes msgs, a line each, in one write.
func (s *Stdout) Publish(ctx context.Context, msgs []Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var buf []byte
	for _, m := range msgs {
		buf = append(buf, m.Event...)
		buf = append(buf, '\n')
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.w.Write(buf)
	return err
}

// Close does nothing: the writer is its owner's.
func (s *Stdout) Close(context.Context) error { return nil }
