package cesink

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
)

// The content types of event-export.md §3.1.
const (
	contentBatch      = "application/cloudevents-batch+json; charset=utf-8"
	contentStructured = "application/cloudevents+json; charset=utf-8"
)

// typePrefix carries no reverse-DNS name: one would name an
// organization (rule 1).
const typePrefix = "aries.v1."

// cloudEvent is one CloudEvents 1.0 event in JSON.
type cloudEvent struct {
	SpecVersion     string `json:"specversion"`
	ID              string `json:"id"`
	Source          string `json:"source"`
	Type            string `json:"type"`
	Subject         string `json:"subject,omitempty"`
	Time            string `json:"time"`
	DataContentType string `json:"datacontenttype"`
	TraceParent     string `json:"traceparent,omitempty"`
	Data            any    `json:"data"`
}

// classOf returns the class of an event's kind, and false for a kind
// the sink does not send.
func classOf(kind string) (int, bool) {
	switch kind {
	case eventbus.KindRequestCompleted:
		return classRequests, true
	case eventbus.KindUsageRecorded:
		return classUsage, true
	case eventbus.KindLogEvent:
		return classLog, true
	}
	return 0, false
}

// The classes as indexes of a count.
const (
	classRequests = iota
	classUsage
	classLog
	numClasses
)

var classNames = [numClasses]string{ClassRequests, ClassUsage, ClassLog}

// encode writes evt as a CloudEvent with source.
func encode(evt eventbus.Event, source string) ([]byte, error) {
	data, err := evt.Data()
	if err != nil {
		return nil, err
	}
	id := evt.EventID
	if id == "" {
		id = randomID()
	}
	return json.Marshal(cloudEvent{
		SpecVersion:     "1.0",
		ID:              id,
		Source:          source,
		Type:            typePrefix + evt.Kind,
		Subject:         evt.Subject,
		Time:            evt.OccurredAt.UTC().Format(time.RFC3339Nano),
		DataContentType: "application/json",
		TraceParent:     traceParent(evt.TraceID, evt.SpanID),
		Data:            data,
	})
}

// randomID is a random 128-bit id in hex.
func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24)
	return hex.EncodeToString(b[:])
}

// traceParent is the W3C traceparent of a span, or "" unless both ids
// are valid: lowercase hex of their lengths, not all zeros. A request's
// span was recorded, so it is sampled.
func traceParent(trace, span string) string {
	if !validID(trace, 32) || !validID(span, 16) {
		return ""
	}
	return "00-" + trace + "-" + span + "-01"
}

func validID(s string, n int) bool {
	if len(s) != n {
		return false
	}
	zero := true
	for _, c := range []byte(s) {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
		if c != '0' {
			zero = false
		}
	}
	return !zero
}
