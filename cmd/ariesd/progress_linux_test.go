package main

import (
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/sdnotify"
)

// The start's progress tells systemd the start needs longer, once in 10
// seconds however many goroutines tick, and nothing once the daemon is
// ready (review of #491): a store opened later, on a connection's
// goroutine, is past the start.
func TestStartProgress(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(t.TempDir(), "notify")
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	note := sdnotify.New(func(k string) string {
		if k == sdnotify.EnvSocket {
			return sock
		}
		return ""
	}, 1)
	p := &startProgress{note: note, log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				p.tick()
			}
		})
	}
	wg.Wait()
	p.started()
	p.tick()

	var got []string
	buf := make([]byte, 256)
	for {
		if err := conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		n, err := conn.Read(buf)
		if err != nil {
			break
		}
		got = append(got, string(buf[:n]))
	}
	if len(got) != 1 || !strings.HasPrefix(got[0], "EXTEND_TIMEOUT_USEC=") {
		t.Errorf("systemd was told %q, want one EXTEND_TIMEOUT_USEC before the daemon was ready, and nothing after", got)
	}
}
