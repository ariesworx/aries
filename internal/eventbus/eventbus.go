// Package eventbus is the transport-neutral port for publishing Aries
// activity to an optional event bus. Callers depend on [Publisher]; when
// no bus is configured they use [NopPublisher], which starts no
// goroutine and allocates nothing on Publish.
//
// The v1 [Event] envelope is metadata-only by default. An optional
// [ArgSummary] may be attached later, behind an opt-in flag; this
// package bounds and redacts that summary so it never carries secrets,
// raw credentials, or unbounded tool arguments.
//
// This package imports the standard library alone. The NATS adapter
// lives in internal/eventbus/natspub so this port stays free of that
// client.
package eventbus

import "context"

// Publisher delivers events to a bus. Publish never returns an error:
// a later adapter drops or counts a failed send rather than blocking
// the caller. Close drains and releases resources.
type Publisher interface {
	Publish(ctx context.Context, evt Event)
	Close(ctx context.Context) error
}

// NopPublisher discards every event. The zero value is ready to use.
type NopPublisher struct{}

// Publish discards evt.
func (NopPublisher) Publish(context.Context, Event) {}

// Close is a no-op.
func (NopPublisher) Close(context.Context) error { return nil }

// Of returns p, or [NopPublisher] when p is nil or a typed nil
// [*NopPublisher]. Callers that may hold an unset publisher use Of so
// Publish and Close never panic.
func Of(p Publisher) Publisher {
	if p == nil {
		return NopPublisher{}
	}
	if n, ok := p.(*NopPublisher); ok && n == nil {
		return NopPublisher{}
	}
	return p
}
