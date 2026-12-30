package relay

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ReceiverPath is where the receiver takes the sink's POSTs.
const ReceiverPath = "/v1/events"

// The media types the sink sends (event-export.md §3.1).
const (
	mediaBatch      = "application/cloudevents-batch+json"
	mediaStructured = "application/cloudevents+json"
)

// maxID is the longest CloudEvents id taken: the sink's ids are 32 hex
// digits or PROJECT:EPOCH:SEQ, well within it.
const maxID = 256

// refusedEvery is how often the receiver logs its refusals, at most.
const refusedEvery = time.Minute

// Receiver takes the sink's CloudEvents and hands them to an adapter
// whole, answering 2xx only once the adapter took them (event-export.md
// §4.2). It adds nothing to what an event holds; it checks each event's
// envelope, so that only the sink's three types reach the adapter.
type Receiver struct {
	header, want   string
	batchEvents    int
	batchBytes     int
	buffer         int
	publishTimeout time.Duration
	adapter        Adapter
	metrics        Metrics
	log            *slog.Logger
	rate           *bucket

	mu       sync.Mutex
	inflight int
	logged   time.Time
	now      func() time.Time
	// posts holds a slot for each POST whose body is read or published:
	// as many as buffer holds whole batches, so that what POSTs in
	// flight hold is bounded before any body is read.
	posts chan struct{}
}

// NewReceiver makes the receiver of cfg's receiver: settings, which
// Parse checked and whose header file it read.
func NewReceiver(cfg *Config, adapter Adapter, metrics Metrics, log *slog.Logger) *Receiver {
	if metrics == nil {
		metrics = nopMetrics{}
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	r := cfg.Receiver
	return &Receiver{header: r.Header, want: cfg.header, batchEvents: r.BatchEvents, batchBytes: r.BatchBytes, buffer: r.Buffer,
		publishTimeout: cfg.Limits.PublishTimeout, adapter: adapter, metrics: metrics, log: log,
		rate: newBucket(r.Rate, r.BatchEvents, time.Now), now: time.Now, posts: make(chan struct{}, postSlots(r.Buffer, r.BatchEvents))}
}

// postSlots is how many POSTs may be in flight at once: the whole
// batches buffer holds, at least one.
func postSlots(buffer, batch int) int {
	return max(1, (buffer+batch-1)/batch)
}

// envelope is what the receiver reads of an event.
type envelope struct {
	SpecVersion string          `json:"specversion"`
	ID          string          `json:"id"`
	Source      string          `json:"source"`
	Type        string          `json:"type"`
	Subject     string          `json:"subject"`
	Data        json.RawMessage `json:"data"`
}

// ServeHTTP takes one POST of the sink's.
func (rc *Receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != ReceiverPath {
		http.NotFound(w, req)
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		rc.refuse(w, http.StatusMethodNotAllowed, DropInvalid, 1, "method")
		return
	}
	if got := req.Header.Get(rc.header); subtle.ConstantTimeCompare([]byte(got), []byte(rc.want)) != 1 {
		// The body is not read: a sender without the credential is told
		// nothing of what would have been taken.
		rc.refuse(w, http.StatusUnauthorized, DropRefused, 1, "credential")
		return
	}
	media, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || (media != mediaBatch && media != mediaStructured) {
		rc.refuse(w, http.StatusUnsupportedMediaType, DropInvalid, 1, "content_type")
		return
	}
	select {
	case rc.posts <- struct{}{}:
		defer func() { <-rc.posts }()
	default:
		w.Header().Set("Retry-After", "1")
		rc.refuse(w, http.StatusServiceUnavailable, DropFull, 1, "posts")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, int64(rc.batchBytes)))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			rc.refuse(w, http.StatusRequestEntityTooLarge, DropRefused, 1, "batch_bytes")
			return
		}
		rc.refuse(w, http.StatusBadRequest, DropInvalid, 1, "body")
		return
	}
	var raws []json.RawMessage
	if media == mediaBatch {
		err = json.Unmarshal(body, &raws)
	} else {
		raws = []json.RawMessage{body}
	}
	if err != nil {
		rc.refuse(w, http.StatusBadRequest, DropInvalid, 1, "json")
		return
	}
	n := len(raws)
	if n > rc.batchEvents {
		rc.refuse(w, http.StatusRequestEntityTooLarge, DropRefused, n, "batch_events")
		return
	}
	msgs := make([]Message, 0, n)
	for _, raw := range raws {
		m, ok := message(raw)
		if !ok {
			rc.refuse(w, http.StatusBadRequest, DropInvalid, n, "event")
			return
		}
		msgs = append(msgs, m)
	}
	if n == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !rc.reserve(n) {
		w.Header().Set("Retry-After", "1")
		rc.refuse(w, http.StatusServiceUnavailable, DropFull, n, "buffer")
		return
	}
	defer rc.release(n)
	if wait, ok := rc.rate.take(n); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(wait))
		rc.refuse(w, http.StatusTooManyRequests, DropRate, n, "rate")
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), rc.publishTimeout)
	defer cancel()
	if err := rc.adapter.Publish(ctx, msgs); err != nil {
		rc.metrics.PublishError(RouteReceiver)
		w.Header().Set("Retry-After", "1")
		rc.refuse(w, http.StatusServiceUnavailable, DropError, n, "adapter")
		return
	}
	rc.metrics.Published(RouteReceiver, n)
	w.WriteHeader(http.StatusNoContent)
}

// message checks raw's envelope and returns it as the adapter takes it,
// compacted onto one line. Its keys are read exactly: encoding/json
// matches a struct's fields without regard to case and keeps the last of
// a duplicate, while the event is forwarded as it came, so a key that
// differs in case from an attribute, or one given twice, could pass the
// check and be read otherwise downstream. CloudEvents names attributes in
// lowercase letters and digits (and data_base64), so any other key, and
// any key twice, is refused.
func message(raw json.RawMessage) (Message, bool) {
	attrs, ok := topLevel(raw)
	if !ok {
		return Message{}, false
	}
	var e envelope
	for key, dst := range map[string]*string{"specversion": &e.SpecVersion, "id": &e.ID, "source": &e.Source, "type": &e.Type, "subject": &e.Subject} {
		if v, ok := attrs[key]; ok && json.Unmarshal(v, dst) != nil {
			return Message{}, false
		}
	}
	e.Data = attrs["data"]
	kind, ok := strings.CutPrefix(e.Type, typePrefix)
	switch {
	case e.SpecVersion != "1.0", !ok, !slices.Contains(kinds, kind), e.Source == "", len(e.Data) == 0 || e.Data[0] != '{':
		// The sink's data is always an object; null or any other is not
		// an event of its.
		return Message{}, false
	case e.ID == "" || len(e.ID) > maxID || !printable(e.ID):
		return Message{}, false
	case !uuidRE.MatchString(e.Subject) && (e.Subject != "control" || kind == KindLogEvent):
		// A project's UUID, or control for an admin op's request; a log's
		// event is always a project's.
		return Message{}, false
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return Message{}, false
	}
	return Message{ID: e.ID, Project: e.Subject, Kind: kind, Event: buf.Bytes()}, true
}

// topLevel reads raw's top-level object, refusing a key given twice or
// one that is not lowercase letters, digits and underscores.
func topLevel(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		key, isKey := tok.(string)
		if err != nil || !isKey || !attrName(key) {
			return nil, false
		}
		if _, dup := out[key]; dup {
			return nil, false
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, false
		}
		out[key] = v
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false // something after the object
	}
	return out, true
}

// attrName reports whether k is a CloudEvents attribute's name, as the
// JSON format writes them: lowercase letters and digits, and data_base64.
func attrName(k string) bool {
	if k == "" || len(k) > 64 {
		return false
	}
	for _, c := range []byte(k) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// printable reports whether s has no space or control character.
func printable(s string) bool {
	for _, c := range []byte(s) {
		if c <= ' ' || c == 0x7f {
			return false
		}
	}
	return true
}

// reserve takes n of the buffer for events in flight.
func (rc *Receiver) reserve(n int) bool {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.inflight+n > rc.buffer {
		return false
	}
	rc.inflight += n
	return true
}

func (rc *Receiver) release(n int) {
	rc.mu.Lock()
	rc.inflight -= n
	rc.mu.Unlock()
}

// refuse answers status, counts n events dropped for reason, and logs
// it at most once every refusedEvery, never with the body: a sender's
// words are text from outside.
func (rc *Receiver) refuse(w http.ResponseWriter, status int, reason string, n int, what string) {
	rc.metrics.Dropped(reason, n)
	w.WriteHeader(status)
	rc.mu.Lock()
	now := rc.now()
	logIt := rc.logged.IsZero() || now.Sub(rc.logged) >= refusedEvery
	if logIt {
		rc.logged = now
	}
	rc.mu.Unlock()
	if logIt {
		rc.log.Warn("relay: the receiver refused a POST", "event", EventReceiverRefused, "status", status, "reason", reason, "what", what, "events", n)
	}
}

// bucket is a token bucket of rate events a second, holding at most
// burst: a second's worth, or one whole batch when that is more, so that
// a batch within batch_events is taken in time whatever the rate.
type bucket struct {
	mu          sync.Mutex
	rate, burst float64
	tokens      float64
	last        time.Time
	now         func() time.Time
}

func newBucket(rate, batch int, now func() time.Time) *bucket {
	burst := float64(max(rate, batch))
	return &bucket{rate: float64(rate), burst: burst, tokens: burst, last: now(), now: now}
}

// take takes n tokens, or none and false with the seconds until there
// are n, at least one.
func (b *bucket) take(n int) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	b.tokens = min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	b.last = now
	if b.tokens < float64(n) {
		return max(1, int(math.Ceil((float64(n)-b.tokens)/b.rate))), false
	}
	b.tokens -= float64(n)
	return 0, true
}
