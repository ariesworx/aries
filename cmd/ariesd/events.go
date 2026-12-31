package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/ariesworx/aries/internal/eventbus/cesink"
	"github.com/ariesworx/aries/internal/pqtls"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/telemetry"
)

// openEvents opens the event sink s configures, its counts on tel's
// aries.events.* instruments, or eventbus.NopPublisher without a URL,
// which reads no file and starts nothing. A header or CA file that
// cannot be read fails the start, with its fix.
func openEvents(s server.EventsSettings, log *slog.Logger, tel *telemetry.Telemetry) (eventbus.Publisher, error) {
	p, err := cesink.Open(cesink.Config{
		URL: s.URL, Source: s.Source, Mode: s.Mode, Header: s.Header, HeaderFile: s.HeaderFile, CAFile: s.CAFile,
		Kinds: s.Kinds, Buffer: s.Buffer, BatchEvents: s.BatchEvents, BatchBytes: s.BatchBytes, Rate: s.Rate,
		FlushInterval: s.Flush(), Timeout: s.PostTimeout(), Retries: s.RetriesOrDefault(),
		DrainTimeout: s.Drain(), Metrics: eventsMetrics{tel}, Log: log,
		TLS: server.PeerTLS("events", s.KeyExchange, s.Profile, log), Hybrid: s.KeyExchange == pqtls.Hybrid,
	})
	if err != nil {
		return nil, err
	}
	if sink, ok := p.(*cesink.Sink); ok {
		tel.Watch(telemetry.EventsQueued, func() float64 { return float64(sink.Queued()) })
	}
	return p, nil
}

// closeEvents drains the sink for at most its drain_timeout. What is
// left is dropped and counted, and its events.dropped line says so.
func closeEvents(p eventbus.Publisher, s server.EventsSettings) {
	ctx, cancel := context.WithTimeout(context.Background(), s.Drain()+time.Second)
	defer cancel()
	_ = p.Close(ctx)
}

// eventsMetrics records the sink's counts on ariesd's instruments. A
// nil Telemetry records nothing.
type eventsMetrics struct{ tel *telemetry.Telemetry }

func (m eventsMetrics) Sent(class string, n int) {
	m.tel.Record(telemetry.EventsSent, float64(n), class)
}

func (m eventsMetrics) Dropped(class, reason string, n int) {
	m.tel.Record(telemetry.EventsDropped, float64(n), class, reason)
}

func (m eventsMetrics) Posted(result string, took time.Duration) {
	m.tel.Count(telemetry.EventsPosts, result)
	m.tel.Record(telemetry.EventsPostDuration, took.Seconds(), result)
}
