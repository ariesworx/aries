package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/relay"
	"github.com/ariesworx/aries/internal/store"
)

// syncBuffer is a buffer two goroutines may share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// relayRun is one run of aries-relay's log reader against the world's
// daemon, its events written by the stdout adapter to out and its log to
// log, until stop.
type relayRun struct {
	out, log syncBuffer
	cancel   context.CancelFunc
	done     chan struct{}
}

func startRelay(t *testing.T, u *user, cfgText string) *relayRun {
	t.Helper()
	cfg, err := relay.Parse([]byte(cfgText), u.repo)
	if err != nil {
		t.Fatalf("relay.Parse: %v", err)
	}
	r := &relayRun{done: make(chan struct{})}
	rl, err := relay.New(cfg, relay.Env{Version: "v0.2.0", Getenv: u.getenv, Machine: "relay-test",
		Adapter: relay.NewStdout(&r.out), Logger: slog.New(slog.NewJSONHandler(&r.log, nil))})
	if err != nil {
		t.Fatalf("relay.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() {
		defer close(r.done)
		rl.Run(ctx)
	}()
	t.Cleanup(r.stop)
	return r
}

func (r *relayRun) stop() {
	r.cancel()
	<-r.done
}

// delivered are the ids of the events the run delivered, in order.
func (r *relayRun) delivered(t *testing.T) []string {
	t.Helper()
	var ids []string
	for line := range strings.Lines(r.out.String()) {
		var ce struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &ce); err != nil || ce.Type != "aries.v1.log.event" {
			t.Fatalf("the stdout adapter wrote %q (%v), want a log.event CloudEvent", line, err)
		}
		ids = append(ids, ce.ID)
	}
	return ids
}

// logIDs are the log's ids from seq from to to.
func logIDs(epoch string, from, to int64) []string {
	var out []string
	for seq := from; seq <= to; seq++ {
		out = append(out, project+":"+epoch+":"+itoa64(seq))
	}
	return out
}

func itoa64(n int64) string { b, _ := json.Marshal(n); return string(b) }

// aries-relay against a real daemon (event-export.md §4.1, slice E4):
// signed in by key as a member, it delivers the project's log to the
// stdout adapter from its first seq; after a restart it resumes from its
// cursor; with the head behind its cursor under the same epoch it
// refuses to move and says so; and after the epoch is renewed, as a
// restore's `ariesd control new-epoch` does, it delivers the new log
// from its first seq under new ids.
func TestRelayDeliversTheLog(t *testing.T) {
	t.Parallel()
	w := newWorld(t, daemonOpts{})
	alice, rl := w.newUser("alice", ""), w.newUser("relay", "")
	for range 3 {
		alice.ok("create", "an issue")
	}
	head := func() proto.EventsResult { return decode[proto.EventsResult](t, alice.ok("events", "--json")) }
	page := head()
	data := filepath.Join(t.TempDir(), "relay")
	cfgText := rl.sextantServer() + "key: id_ed25519\ndata_dir: " + data + "\nprojects: [" + project + "]\npoll_interval: 5s\nlimits:\n  page: 2\n"

	first := startRelay(t, rl, cfgText)
	waitFor(t, "the log to its head", func() bool { return len(first.delivered(t)) >= int(page.Head) })
	first.stop()
	if got, want := first.delivered(t), logIDs(page.Epoch, 1, page.Head); !slices.Equal(got, want) {
		t.Fatalf("the first run delivered %q, want %q", got, want)
	}

	// A restart resumes from the cursor: only what came since.
	alice.ok("create", "another issue")
	next := head()
	second := startRelay(t, rl, cfgText)
	waitFor(t, "the new events", func() bool { return len(second.delivered(t)) >= int(next.Head-page.Head) })
	// And an issue's event rings the watch's doorbell while it runs.
	alice.ok("create", "a third issue")
	last := head()
	waitFor(t, "the rung event", func() bool { return len(second.delivered(t)) >= int(last.Head-page.Head) })
	second.stop()
	if got, want := second.delivered(t), logIDs(page.Epoch, page.Head+1, last.Head); !slices.Equal(got, want) {
		t.Fatalf("after a restart delivered %q, want %q", got, want)
	}

	// The head behind the cursor, under the same epoch: it refuses.
	cursors, err := relay.OpenCursors(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := cursors.Save(project, relay.Cursor{Epoch: last.Epoch, Seq: last.Head + 100}); err != nil {
		t.Fatal(err)
	}
	third := startRelay(t, rl, cfgText)
	waitFor(t, "the refusal", func() bool { return strings.Contains(third.log.String(), relay.EventCursorAhead) })
	third.stop()
	if got := third.delivered(t); len(got) != 0 {
		t.Errorf("with the head behind the cursor delivered %q", got)
	}
	if cur, _ := cursors.Load(project); cur.Seq != last.Head+100 {
		t.Errorf("the cursor moved to %+v", cur)
	}

	// A new epoch, as `ariesd control new-epoch` writes after a restore.
	w.stop()
	st, err := store.Open(t.Context(), w.dsn, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.NewLogEpoch(t.Context(), store.Actor{Principal: store.OperatorPrincipal, Session: "control-new-epoch-test", Machine: "relay-test"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	w.start()
	renewed := head()
	if renewed.Epoch == last.Epoch {
		t.Fatalf("the epoch is still %s", renewed.Epoch)
	}
	fourth := startRelay(t, rl, cfgText)
	waitFor(t, "the new log", func() bool { return len(fourth.delivered(t)) >= int(renewed.Head) })
	fourth.stop()
	if got, want := fourth.delivered(t), logIDs(renewed.Epoch, 1, renewed.Head); !slices.Equal(got[:len(want)], want) {
		t.Errorf("after a new epoch delivered %q, want %q", got, want)
	}
	if !strings.Contains(fourth.log.String(), relay.EventEpochNew) {
		t.Errorf("no %s in the log:\n%s", relay.EventEpochNew, fourth.log.String())
	}
}
