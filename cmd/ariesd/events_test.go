package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/eventbus"
	"github.com/ariesworx/aries/internal/eventbus/cesink"
	"github.com/ariesworx/aries/internal/proto"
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

// ariesd serve starts with a sink configured, publishes what its
// requests and writes did, and at its stop drains what is queued, after
// the server has stopped: with a flush interval longer than the test,
// nothing reaches the target until the daemon stops, and then all of it
// does.
func TestRunDaemonDrainsTheSinkAtTheStop(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var types []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch []struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &batch); err != nil {
			t.Errorf("the sink posted %q: %v", b, err)
		}
		mu.Lock()
		for _, e := range batch {
			types = append(types, e.Type)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(tg.Close)
	got := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(types)
	}

	s := newSite(t, "")
	rewrite(t, s, "project: "+adopted+"\nadmins: [dana]\nevents:\n  url: "+tg.URL+"/in\n  flush_interval: 1m\n")
	d := runSite(t, s, nil)
	waitFor(t, "the daemon to listen", func() bool {
		c, err := net.Dial("unix", d.sock)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	if r := askOnce(t, d.sock, "alice", proto.OpCreate, proto.CreateArgs{Title: "a"}); r.Err != nil {
		t.Fatalf("create: %v", r.Err)
	}
	if n := len(got()); n != 0 {
		t.Fatalf("the target took %d events before the stop, want none within the flush interval", n)
	}
	if err := d.stop(); err != nil {
		t.Fatalf("runDaemon = %v", err)
	}
	all := got()
	for _, want := range []string{"aries.v1.request.completed", "aries.v1.log.event"} {
		if !slices.Contains(all, want) {
			t.Errorf("the target took %v at the stop, want a %s among them", all, want)
		}
	}
}

// askOnce connects to the daemon on sock as principal, sends one request
// and returns its answer.
func askOnce(t *testing.T, sock, principal, op string, args any) *proto.Frame {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	req, err := proto.Request(1, op, args)
	if err != nil {
		t.Fatal(err)
	}
	enc, dec := proto.NewEncoder(c), proto.NewDecoder(c)
	for _, f := range []*proto.Frame{
		{T: proto.FrameBridge, Principal: principal},
		{T: proto.FrameHello, Proto: proto.Proto, Project: adopted, Session: "s-" + principal, Machine: "laptop", Harness: "claude-code"},
		req,
	} {
		if err := enc.Encode(f); err != nil {
			t.Fatal(err)
		}
	}
	for {
		f, err := dec.Decode()
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		if f.T == proto.FrameWelcome && f.Err != nil {
			t.Fatalf("handshake as %s: %v", principal, f.Err)
		}
		if f.T == proto.FrameRes && f.ID == 1 {
			return f
		}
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
		Rate: 100}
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
