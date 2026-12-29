// Package eventbus is the transport-neutral port for exporting Aries
// activity (docs/design/event-export.md). Callers depend on
// [Publisher]; when no sink is configured they use [NopPublisher],
// which starts no goroutine and allocates nothing on Publish.
//
// An [Event] carries what a span may carry and nothing more (design
// §16.4, rule 2): ids, codes, fixed values and small numbers, never an
// issue's, a comment's, a memory's or a message's text, a tool's
// arguments, an error's message, a key, a token, a lock's name, a
// memory's key or a path. Its payload is the CloudEvents data of the
// sink in internal/eventbus/cesink, which encodes it.
//
// This package imports the standard library alone. A bus client
// belongs in aries-relay, never here (event-export.md §4).
package eventbus

import "context"

// Publisher delivers events to a sink. Publish never returns an error
// and never blocks: a sink drops and counts what it cannot send rather
// than make the caller wait. Close drains and releases resources.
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
