package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/logs"
)

type countingReloader struct{ n atomic.Int64 }

func (r *countingReloader) ReloadLogin(context.Context) (int, int) {
	r.n.Add(1)
	return 1, 0
}

// TestReloadOnSignal: each SIGHUP the daemon gets rereads the login
// providers' files, with a daemon.reload line, until the daemon stops.
func TestReloadOnSignal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		hups int
	}{
		{"none", 0},
		{"one", 1},
		{"three", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Read only once the goroutine that writes it has ended.
			var buf bytes.Buffer
			log := slog.New(slog.NewTextHandler(&buf, nil))
			hup := make(chan os.Signal)
			r := &countingReloader{}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				reloadOnSignal(ctx, hup, r, log)
			}()
			for range tc.hups {
				hup <- syscall.SIGHUP // unbuffered: taken once the last reload is done
			}
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("reloadOnSignal did not return when its context ended")
			}
			if got := r.n.Load(); got != int64(tc.hups) {
				t.Errorf("ReloadLogin called %d times, want %d", got, tc.hups)
			}
			if got := strings.Count(buf.String(), "event="+string(logs.DaemonReload)); got != tc.hups {
				t.Errorf("%d %s lines, want %d:\n%s", got, logs.DaemonReload, tc.hups, buf.String())
			}
		})
	}
}
