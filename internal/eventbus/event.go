package eventbus

import (
	"fmt"
	"time"
)

// Event kinds: the last part of a CloudEvents type, aries.v1.KIND
// (event-export.md §3.1). A field may be added to a v1 payload; none is
// renamed, retyped or removed (§3.5).
const (
	KindRequestCompleted = "request.completed"
	KindUsageRecorded    = "usage.recorded"
	KindLogEvent         = "log.event"
)

// Kinds reserved and sent by nothing (event-export.md §3.4): a start
// event for an op, and the guard's decisions, which stay client-side
// (§5.3). A publisher drops an event of either.
const (
	KindToolStarted  = "tool.started"
	KindGuardDecided = "guard.decided"
)

// SubjectControl is the subject of an event of an admin op, which no
// project holds; any other event's subject is its project's UUID.
const SubjectControl = "control"

// Envelope is what every event carries besides its payload.
type Envelope struct {
	// EventID is the event's CloudEvents id: PROJECT:EPOCH:SEQ for a
	// log event, so a target that deduplicates sees it once. Empty, the
	// sink makes a random 128-bit id, as for a request or usage event.
	EventID string
	// OccurredAt is when it happened; for a log event the store's time
	// (rule 19). The sink writes it in UTC.
	OccurredAt time.Time
	// Subject is the project's UUID, or SubjectControl.
	Subject string
	// TraceID and SpanID are the request's span, in lowercase hex, or
	// empty. With both, the sink sends a traceparent.
	TraceID, SpanID string
}

// Event is one event to export. Exactly one payload is set, the one
// Kind names.
type Event struct {
	Envelope
	Kind string

	Request *RequestCompleted
	Usage   *UsageRecorded
	Log     *LogEvent
}

// RequestCompleted is the data of a request.completed event: one
// request for an op, answered. Op is one of proto's ops, else "other";
// Result is "ok" or the proto.Error code; Harness is from a fixed list,
// else "other". Principal and Session are as telemetry.principals sets
// them, and absent rather than a name when no stand-in can be made.
type RequestCompleted struct {
	Op         string `json:"op"`
	Result     string `json:"result"`
	DurationMS int64  `json:"duration_ms"`
	Project    string `json:"project,omitempty"`
	Principal  string `json:"principal,omitempty"`
	Session    string `json:"session,omitempty"`
	Harness    string `json:"harness,omitempty"`
	TraceID    string `json:"trace_id,omitempty"`
	SpanID     string `json:"span_id,omitempty"`
}

// UsageRecorded is the data of a usage.recorded event: one (harness,
// model) of a committed batch of usage records, summing the batch's new
// records, duplicates left out. Model is one the server's price list
// names, else "(other)".
type UsageRecorded struct {
	Harness            string `json:"harness"`
	Model              string `json:"model"`
	InputTokens        int64  `json:"input_tokens"`
	OutputTokens       int64  `json:"output_tokens"`
	CacheReadTokens    int64  `json:"cache_read_tokens"`
	CacheWriteTokens   int64  `json:"cache_write_tokens"`
	CacheWrite1hTokens int64  `json:"cache_write_1h_tokens"`
	Records            int64  `json:"records"`
	Principal          string `json:"principal,omitempty"`
	Session            string `json:"session,omitempty"`
}

// LogEvent is the data of a log.event event: one event of a project's
// log. Op is from the store's fixed set; TargetKind from the fixed list
// of event-export.md §3.4, else "other"; Issue the issue's id, only
// when the target is an issue. Never the event's before or after
// states, which hold text.
type LogEvent struct {
	Seq        int64  `json:"seq"`
	Epoch      string `json:"epoch"`
	Op         string `json:"op"`
	TargetKind string `json:"target_kind"`
	Issue      string `json:"issue,omitempty"`
	Principal  string `json:"principal,omitempty"`
	Session    string `json:"session,omitempty"`
}

// NewRequestCompleted builds a request.completed event. The payload is
// copied, and takes the envelope's trace and span ids.
func NewRequestCompleted(env Envelope, p RequestCompleted) Event {
	p.TraceID, p.SpanID = env.TraceID, env.SpanID
	return Event{Envelope: env, Kind: KindRequestCompleted, Request: &p}
}

// NewUsageRecorded builds a usage.recorded event. The payload is copied.
func NewUsageRecorded(env Envelope, p UsageRecorded) Event {
	return Event{Envelope: env, Kind: KindUsageRecorded, Usage: &p}
}

// LogEventID is the id that names an event of a project's log for good:
// PROJECT:EPOCH:SEQ (event-export.md §4.1), the CloudEvents id of its
// log.event and a relay's message id, so that a target that drops
// duplicates by id sees it once, and a restore, which renews the epoch,
// gives its next events new ids.
func LogEventID(project, epoch string, seq int64) string {
	return fmt.Sprintf("%s:%s:%d", project, epoch, seq)
}

// NewLogEvent builds a log.event event. The payload is copied.
func NewLogEvent(env Envelope, p LogEvent) Event {
	return Event{Envelope: env, Kind: KindLogEvent, Log: &p}
}

// Data returns the payload Kind names, which is the event's CloudEvents
// data, or an error when Kind is not a kind a publisher sends or its
// payload is missing.
func (e Event) Data() (any, error) {
	var (
		data any
		ok   bool
	)
	switch e.Kind {
	case KindRequestCompleted:
		data, ok = e.Request, e.Request != nil
	case KindUsageRecorded:
		data, ok = e.Usage, e.Usage != nil
	case KindLogEvent:
		data, ok = e.Log, e.Log != nil
	default:
		return nil, fmt.Errorf("event kind %q is not sent", e.Kind)
	}
	if !ok {
		return nil, fmt.Errorf("event of kind %s has no payload", e.Kind)
	}
	return data, nil
}
