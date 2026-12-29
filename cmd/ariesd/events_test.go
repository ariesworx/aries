package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/ariesworx/aries/internal/eventbus/cesink"
	"github.com/ariesworx/aries/internal/server"
)

// Without events.url, serve's sink is NopPublisher, which reads none of
// the files and starts nothing (ar-bjikocpd's item 1).
func TestOpenEventsOff(t *testing.T) {
	t.Parallel()
	p, err := openEvents(server.EventsSettings{}, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(eventbus.NopPublisher); !ok {
		t.Fatalf("openEvents = %T, want eventbus.NopPublisher", p)
	}
	closeEvents(p, server.EventsSettings{})
}

// A header file that cannot be read fails the start, with its fix.
func TestOpenEventsRefusesAnOpenHeaderFile(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(f, []byte("k\n"), 0o644); err != nil { //nolint:gosec // G306: the mode under test, which must be refused
		t.Fatal(err)
	}
	_, err := openEvents(server.EventsSettings{URL: "https://example.com/", Header: "Authorization", HeaderFile: f},
		slog.New(slog.DiscardHandler), nil)
	if err == nil || !strings.Contains(err.Error(), "fix: chmod 600") {
		t.Fatalf("openEvents = %v, want a refusal naming chmod 600", err)
	}
}

// What is queued at the stop is sent before closeEvents returns.
func TestCloseEventsDrains(t *testing.T) {
	t.Parallel()
	var took atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		took.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	s := server.EventsSettings{URL: srv.URL, Mode: cesink.ModeStructured, Buffer: 16, BatchEvents: 1, BatchBytes: cesink.MinBatchBytes,
		Rate: 100, FlushInterval: server.Duration(cesink.DefaultFlushInterval), Timeout: server.Duration(cesink.DefaultTimeout),
		DrainTimeout: server.Duration(cesink.DefaultDrainTimeout)}
	p, err := openEvents(s, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		p.Publish(context.Background(), eventbus.NewRequestCompleted(eventbus.Envelope{}, eventbus.RequestCompleted{Op: "show", Result: "ok"}))
	}
	closeEvents(p, s)
	if took.Load() != 3 {
		t.Errorf("the target took %d events, want 3", took.Load())
	}
}
