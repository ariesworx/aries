package eventbus

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// SchemaVersion is the version of the event envelope this package
// writes. Consumers refuse a version they do not know.
const SchemaVersion = 1

// MaxArgSummary is the longest redacted argument summary an event may
// carry, in bytes.
const MaxArgSummary = 256

// Source names the process that emitted an event.
type Source string

// Sources an event may name.
const (
	SourceAriesd    Source = "ariesd"
	SourceAriesMCP  Source = "aries-mcp"
	SourceAriesHook Source = "aries-hook"
)

// Event kinds, also used as NATS subject suffixes.
const (
	KindToolStarted   = "tool.started"
	KindToolCompleted = "tool.completed"
	KindUsageRecorded = "usage.recorded"
	KindGuardDecided  = "guard.decided"
)

// Envelope is the identity and tracing metadata every event carries.
type Envelope struct {
	EventID    string
	OccurredAt time.Time
	Source     Source
	ProjectID  string
	Principal  string
	SessionID  string
	Harness    string
	TraceID    string
	SpanID     string
}

// Event is a versioned v1 bus event. Exactly one payload pointer is set,
// matching EventType.
type Event struct {
	SchemaVersion int
	EventID       string
	EventType     string
	OccurredAt    time.Time
	Source        Source
	ProjectID     string
	Principal     string
	SessionID     string
	Harness       string
	TraceID       string
	SpanID        string

	Started   *ToolCallStarted
	Completed *ToolCallCompleted
	Usage     *UsageRecorded
	Guard     *GuardDecided
}

// ToolCallStarted is the payload of a tool.started event. Args is
// omitted unless a later slice's opt-in flag is set.
type ToolCallStarted struct {
	CallID   string      `json:"call_id"`
	ToolOrOp string      `json:"tool_or_op"`
	Kind     string      `json:"kind"`
	Args     *ArgSummary `json:"args,omitempty"`
}

// ToolCallCompleted is the payload of a tool.completed event.
type ToolCallCompleted struct {
	CallID     string      `json:"call_id"`
	ToolOrOp   string      `json:"tool_or_op"`
	Kind       string      `json:"kind"`
	ResultCode string      `json:"result_code"`
	DurationMS int64       `json:"duration_ms"`
	Cached     bool        `json:"cached"`
	Queued     bool        `json:"queued"`
	Args       *ArgSummary `json:"args,omitempty"`
}

// UsageRecorded is the payload of a usage.recorded event.
type UsageRecorded struct {
	Harness          string `json:"harness"`
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	Count            int64  `json:"count"`
}

// GuardDecided is the payload of a guard.decided event.
type GuardDecided struct {
	Harness  string `json:"harness"`
	Tool     string `json:"tool"`
	Decision string `json:"decision"`
	Rule     string `json:"rule"`
}

// ArgSummary is a bounded, redacted view of a tool call's arguments.
// Default events leave it unset. [NewArgSummary] is the only constructor
// that should fill it: it truncates, strips controls, and replaces
// credential-like text.
type ArgSummary struct {
	Summary string `json:"summary"`
}

// NewArgSummary returns a summary safe to put on an event. raw is never
// stored unbounded or with secret-looking text.
func NewArgSummary(raw string) (ArgSummary, error) {
	s := redactArgSummary(raw)
	return ArgSummary{Summary: s}, nil
}

func redactArgSummary(raw string) string {
	var b strings.Builder
	b.Grow(min(len(raw), MaxArgSummary))
	for _, r := range raw {
		if r == '\n' || r == '\t' {
			r = ' '
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= MaxArgSummary {
			break
		}
	}
	s := strings.TrimSpace(b.String())
	if len(s) > MaxArgSummary {
		s = s[:MaxArgSummary]
	}
	if looksLikeSecret(s) || looksLikeSecret(raw) {
		return "[redacted]"
	}
	return s
}

func looksLikeSecret(s string) bool {
	lower := strings.ToLower(s)
	switch {
	case strings.Contains(lower, "password="),
		strings.Contains(lower, "passwd="),
		strings.Contains(lower, "secret="),
		strings.Contains(lower, "token="),
		strings.Contains(lower, "api_key="),
		strings.Contains(lower, "authorization:"),
		strings.Contains(lower, "bearer "),
		strings.Contains(s, "BEGIN ") && strings.Contains(s, "PRIVATE KEY"),
		strings.Contains(s, "ghp_"),
		strings.Contains(s, "gho_"),
		strings.Contains(s, "github_pat_"),
		strings.Contains(lower, "-----begin"):
		return true
	}
	return false
}

func newEvent(env Envelope, eventType string) Event {
	at := env.OccurredAt
	if at.IsZero() {
		at = time.Unix(0, 0).UTC()
	} else {
		at = at.UTC()
	}
	return Event{
		SchemaVersion: SchemaVersion,
		EventID:       env.EventID,
		EventType:     eventType,
		OccurredAt:    at,
		Source:        env.Source,
		ProjectID:     env.ProjectID,
		Principal:     env.Principal,
		SessionID:     env.SessionID,
		Harness:       env.Harness,
		TraceID:       env.TraceID,
		SpanID:        env.SpanID,
	}
}

// NewToolStarted builds a tool.started event. The payload is copied.
func NewToolStarted(env Envelope, p ToolCallStarted) Event {
	e := newEvent(env, KindToolStarted)
	cp := p
	e.Started = &cp
	return e
}

// NewToolCompleted builds a tool.completed event. The payload is copied.
func NewToolCompleted(env Envelope, p ToolCallCompleted) Event {
	e := newEvent(env, KindToolCompleted)
	cp := p
	e.Completed = &cp
	return e
}

// NewUsageRecorded builds a usage.recorded event. The payload is copied.
func NewUsageRecorded(env Envelope, p UsageRecorded) Event {
	e := newEvent(env, KindUsageRecorded)
	cp := p
	e.Usage = &cp
	return e
}

// NewGuardDecided builds a guard.decided event. The payload is copied.
func NewGuardDecided(env Envelope, p GuardDecided) Event {
	e := newEvent(env, KindGuardDecided)
	cp := p
	e.Guard = &cp
	return e
}

type eventJSON struct {
	SchemaVersion int             `json:"schema_version"`
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	OccurredAt    string          `json:"occurred_at"`
	Source        Source          `json:"source"`
	ProjectID     string          `json:"project_id"`
	Principal     string          `json:"principal"`
	SessionID     string          `json:"session_id"`
	Harness       string          `json:"harness,omitempty"`
	TraceID       string          `json:"trace_id,omitempty"`
	SpanID        string          `json:"span_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

// MarshalJSON writes the v1 envelope with occurred_at in RFC3339Nano UTC.
func (e Event) MarshalJSON() ([]byte, error) {
	payload, err := e.marshalPayload()
	if err != nil {
		return nil, err
	}
	ver := e.SchemaVersion
	if ver == 0 {
		ver = SchemaVersion
	}
	return json.Marshal(eventJSON{
		SchemaVersion: ver,
		EventID:       e.EventID,
		EventType:     e.EventType,
		OccurredAt:    e.OccurredAt.UTC().Format(time.RFC3339Nano),
		Source:        e.Source,
		ProjectID:     e.ProjectID,
		Principal:     e.Principal,
		SessionID:     e.SessionID,
		Harness:       e.Harness,
		TraceID:       e.TraceID,
		SpanID:        e.SpanID,
		Payload:       payload,
	})
}

func (e Event) marshalPayload() ([]byte, error) {
	switch e.EventType {
	case KindToolStarted:
		if e.Started == nil {
			return nil, fmt.Errorf("event %s missing tool.started payload", e.EventID)
		}
		return json.Marshal(e.Started)
	case KindToolCompleted:
		if e.Completed == nil {
			return nil, fmt.Errorf("event %s missing tool.completed payload", e.EventID)
		}
		return json.Marshal(e.Completed)
	case KindUsageRecorded:
		if e.Usage == nil {
			return nil, fmt.Errorf("event %s missing usage.recorded payload", e.EventID)
		}
		return json.Marshal(e.Usage)
	case KindGuardDecided:
		if e.Guard == nil {
			return nil, fmt.Errorf("event %s missing guard.decided payload", e.EventID)
		}
		return json.Marshal(e.Guard)
	default:
		return nil, fmt.Errorf("event %s has unknown type %q", e.EventID, e.EventType)
	}
}

// UnmarshalJSON reads a v1 envelope and its typed payload.
func (e *Event) UnmarshalJSON(b []byte) error {
	var w eventJSON
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339Nano, w.OccurredAt)
	if err != nil {
		at, err = time.Parse(time.RFC3339, w.OccurredAt)
		if err != nil {
			return fmt.Errorf("occurred_at: %w", err)
		}
	}
	*e = Event{
		SchemaVersion: w.SchemaVersion,
		EventID:       w.EventID,
		EventType:     w.EventType,
		OccurredAt:    at.UTC(),
		Source:        w.Source,
		ProjectID:     w.ProjectID,
		Principal:     w.Principal,
		SessionID:     w.SessionID,
		Harness:       w.Harness,
		TraceID:       w.TraceID,
		SpanID:        w.SpanID,
	}
	switch w.EventType {
	case KindToolStarted:
		var p ToolCallStarted
		if err := json.Unmarshal(w.Payload, &p); err != nil {
			return err
		}
		e.Started = &p
	case KindToolCompleted:
		var p ToolCallCompleted
		if err := json.Unmarshal(w.Payload, &p); err != nil {
			return err
		}
		e.Completed = &p
	case KindUsageRecorded:
		var p UsageRecorded
		if err := json.Unmarshal(w.Payload, &p); err != nil {
			return err
		}
		e.Usage = &p
	case KindGuardDecided:
		var p GuardDecided
		if err := json.Unmarshal(w.Payload, &p); err != nil {
			return err
		}
		e.Guard = &p
	default:
		return fmt.Errorf("unknown event_type %q", w.EventType)
	}
	return nil
}
