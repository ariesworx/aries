// Package relay is aries-relay (docs/design/event-export.md §4, slice
// E4): a binary of its own, cmd/aries-relay, that carries Aries's events
// to a bus. `aries` and `ariesd` link none of it: internal/depcheck's
// link sets hold each binary's modules apart, and its `relay` scope
// admits a bus's client to the relay alone.
//
// It has two routes in, each with one job:
//
//   - The log reader, durable (§4.1). For each project of its config it
//     signs in, by a key of its own or as a service principal's workload
//     sign-in, as Sextant does, and reads the project's event log by seq
//     with the op `events`, a page at a time. It hands each page to the
//     adapter and moves its cursor, kept in its data directory, only
//     once the adapter took the page, so that a restart, a lost
//     connection or a bus that was down resumes from the last seq
//     delivered: at least once. A `watch` with events rings it at once
//     for an issue's events, and it reads every poll_interval whatever
//     rings. With the log's epoch unchanged and the head behind its
//     cursor, it refuses to move, alerts and waits for an operator; with
//     a new epoch (a restore), it logs it, alerts, and delivers the new
//     log from its first seq.
//   - The receiver, best effort (§4.2): the sink's CloudEvents POSTs
//     (internal/eventbus/cesink), batched or structured, checked against
//     a header credential kept in a 0600 file, handed to the adapter
//     whole and answered 2xx only once the adapter took them, so that
//     the sink's retry and drop counters describe the whole path.
//
// An Adapter is where events go. E4 has one, stdout, which writes each
// event as a line of JSON, for tests and for a pipe; a bus's adapter
// (NATS, slice E5) implements the same interface.
//
// What a peer can make it hold is bounded (config.go's limits): the
// projects, a page's events, pages a second against the server, the
// receiver's body, events per POST, events a second and events in flight.
package relay
