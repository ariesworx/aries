package proto

import "time"

// The project's event log, read by seq (docs/design/event-export.md
// §4.1; protocol 15).
const (
	OpEvents = "events" // EventsArgs → EventsResult
)

// EventsArgs reads the events of the connection's project after the seq
// After, oldest first, at most Limit of them: 0 takes 100, and more than
// 1,000 takes 1,000.
type EventsArgs struct {
	After int64 `json:"after"`
	Limit int   `json:"limit,omitempty"`
}

// EventsResult is one page of the log. Epoch is the log's epoch, which a
// restore renews (`ariesd control new-epoch`); Head is the log's last seq,
// so a reader knows how far behind it is. An event is named for good by
// the project, Epoch and its Seq: PROJECT:EPOCH:SEQ.
type EventsResult struct {
	Events []LogEvent `json:"events"`
	Epoch  string     `json:"epoch"`
	Head   int64      `json:"head"`
}

// LogEvent is one event of the log as it is exported: the sink's
// log.event payload, and its time (event-export.md §3.4). It carries ids,
// codes and fixed values, never an event's states or text. Op is the
// store's op; TargetKind is from a fixed list, else other; Issue is the
// issue's id, only when the target is an issue. Principal and Session
// are as the server's telemetry: principals: sets them, and absent
// rather than a name when no stand-in can be made.
//
// An event the caller may not see whole is a stub: Seq and Op alone, so
// that the seqs stay gapless without saying what was there.
type LogEvent struct {
	Seq        int64      `json:"seq"`
	Epoch      string     `json:"epoch,omitempty"`
	At         *time.Time `json:"at,omitempty"`
	Op         string     `json:"op"`
	TargetKind string     `json:"target_kind,omitempty"`
	Issue      string     `json:"issue,omitempty"`
	Principal  string     `json:"principal,omitempty"`
	Session    string     `json:"session,omitempty"`
}
