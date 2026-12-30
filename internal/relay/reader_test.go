package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

const epoch1, epoch2 = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"

// fakeLog is a project's log as `events` serves it.
type fakeLog struct {
	mu     sync.Mutex
	epoch  string
	events []proto.LogEvent
	limits []int
	fail   error
}

func (f *fakeLog) add(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for range n {
		seq := int64(len(f.events) + 1)
		e := proto.LogEvent{Seq: seq, Epoch: f.epoch, Op: "issue.create", TargetKind: "issue", Issue: "ar-abc", Principal: "p_1", At: &at}
		if seq%3 == 0 {
			e = proto.LogEvent{Seq: seq, Op: "message.send"} // a stub
		}
		f.events = append(f.events, e)
	}
}

func (f *fakeLog) Events(_ context.Context, after int64, limit int) (proto.EventsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limits = append(f.limits, limit)
	if f.fail != nil {
		return proto.EventsResult{}, f.fail
	}
	res := proto.EventsResult{Epoch: f.epoch, Events: []proto.LogEvent{}}
	for _, e := range f.events {
		if e.Seq > after && len(res.Events) < limit {
			res.Events = append(res.Events, e)
		}
	}
	if len(f.events) > 0 {
		res.Head = f.events[len(f.events)-1].Seq
	}
	return res, nil
}

// restore makes the log as a restore from an older dump would: its
// first n events, under epoch.
func (f *fakeLog) restore(n int, epoch string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events, f.epoch = f.events[:n], epoch
}

// capture is an adapter that keeps what it took, and fails while fail is
// set.
type capture struct {
	mu   sync.Mutex
	msgs []Message
	fail error
}

func (c *capture) Publish(_ context.Context, msgs []Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail != nil {
		return c.fail
	}
	c.msgs = append(c.msgs, msgs...)
	return nil
}

func (c *capture) Close(context.Context) error { return nil }

func (c *capture) ids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ids []string
	for _, m := range c.msgs {
		ids = append(ids, m.ID)
	}
	return ids
}

// countMetrics records what the reader counts.
type countMetrics struct {
	nopMetrics
	mu     sync.Mutex
	ahead  map[string]bool
	epochs int
	lag    int64
	pubErr int
}

func (m *countMetrics) CursorAhead(p string, a bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ahead == nil {
		m.ahead = map[string]bool{}
	}
	m.ahead[p] = a
}
func (m *countMetrics) EpochChanged(string)   { m.mu.Lock(); m.epochs++; m.mu.Unlock() }
func (m *countMetrics) Lag(_ string, n int64) { m.mu.Lock(); m.lag = n; m.mu.Unlock() }
func (m *countMetrics) PublishError(string)   { m.mu.Lock(); m.pubErr++; m.mu.Unlock() }

func newTestReader(t *testing.T, dir string, src Source, a Adapter, m Metrics, log *slog.Logger) *Reader {
	t.Helper()
	cursors, err := OpenCursors(dir)
	if err != nil {
		t.Fatalf("OpenCursors: %v", err)
	}
	return NewReader(ReaderConfig{Project: projectA, Source: DefaultSource, Page: 4, Src: src, Adapter: a, Cursors: cursors, Metrics: m, Logger: log})
}

// dataDir is a data directory not made yet, in a test's temporary
// directory, whose mode the system chooses.
func dataDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "data")
}

func ids(epoch string, from, to int) []string {
	var out []string
	for seq := from; seq <= to; seq++ {
		out = append(out, projectA+":"+epoch+":"+itoa(seq))
	}
	return out
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// The reader delivers the log a page at a time, each event a CloudEvent
// of the sink's log.event shape, and resumes from its cursor: a reader
// made again over the same data directory, as after a restart, delivers
// only what came since.
func TestReaderDeliversAndResumes(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "data")
	log := &fakeLog{epoch: epoch1}
	log.add(10)
	a := &capture{}
	if err := newTestReader(t, dir, log, a, nil, nil).CatchUp(t.Context()); err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	if got, want := a.ids(), ids(epoch1, 1, 10); !slices.Equal(got, want) {
		t.Fatalf("delivered %q, want %q", got, want)
	}
	if !slices.Equal(log.limits, []int{4, 4, 4}) {
		t.Errorf("pages asked for %v, want three of 4", log.limits)
	}
	var ce map[string]any
	if err := json.Unmarshal(a.msgs[0].Event, &ce); err != nil {
		t.Fatal(err)
	}
	data, _ := ce["data"].(map[string]any)
	if ce["specversion"] != "1.0" || ce["type"] != "aries.v1.log.event" || ce["source"] != DefaultSource || ce["subject"] != projectA ||
		ce["id"] != a.msgs[0].ID || ce["time"] != "2026-12-30T12:00:00Z" || data["seq"] != 1.0 || data["epoch"] != epoch1 ||
		data["op"] != "issue.create" || data["target_kind"] != "issue" || data["issue"] != "ar-abc" || data["principal"] != "p_1" {
		t.Errorf("the first event = %s", a.msgs[0].Event)
	}
	if _, ok := ce["before"]; ok {
		t.Errorf("the event carries a state: %s", a.msgs[0].Event)
	}
	var stub map[string]any
	_ = json.Unmarshal(a.msgs[2].Event, &stub)
	if _, ok := stub["time"]; ok || a.msgs[2].Kind != KindLogEvent || bytes.Contains(a.msgs[2].Event, []byte("\n")) {
		t.Errorf("a stub = %s, want no time, one line", a.msgs[2].Event)
	}

	// A restart: a new reader over the same directory.
	log.add(3)
	b := &capture{}
	if err := newTestReader(t, dir, log, b, nil, nil).CatchUp(t.Context()); err != nil {
		t.Fatalf("CatchUp after a restart: %v", err)
	}
	if got, want := b.ids(), ids(epoch1, 11, 13); !slices.Equal(got, want) {
		t.Errorf("after a restart delivered %q, want %q", got, want)
	}
	// At the head, nothing more.
	if err := newTestReader(t, dir, log, b, nil, nil).CatchUp(t.Context()); err != nil || len(b.ids()) != 3 {
		t.Errorf("CatchUp at the head = %v, delivered %d, want nothing more", err, len(b.ids()))
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, "cursors", projectA+".json"))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("the cursor's file: %v, mode %v; want 0600", err, fi.Mode().Perm())
		}
	}
}

// The cursor moves only once the adapter took a page: a bus that was
// down has the next round deliver from the last page it took.
func TestReaderMovesOnlyAfterTheAdapter(t *testing.T) {
	t.Parallel()
	dir := dataDir(t)
	log := &fakeLog{epoch: epoch1}
	log.add(6)
	m := &countMetrics{}
	a := &capture{fail: errors.New("the bus is down")}
	r := newTestReader(t, dir, log, a, m, nil)
	err := r.CatchUp(t.Context())
	if _, ok := errors.AsType[*publishError](err); !ok {
		t.Fatalf("CatchUp with the bus down = %v, want the adapter's failure", err)
	}
	if cur, _ := r.cursors.Load(projectA); cur.Seq != 0 || m.pubErr != 1 {
		t.Errorf("the cursor after a failed publish = %+v, publish errors %d; want seq 0 and one", cur, m.pubErr)
	}
	a.mu.Lock()
	a.fail = nil
	a.mu.Unlock()
	if err := r.CatchUp(t.Context()); err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	if got, want := a.ids(), ids(epoch1, 1, 6); !slices.Equal(got, want) {
		t.Errorf("delivered %q, want %q", got, want)
	}
	if m.lag != 0 {
		t.Errorf("lag at the head = %d", m.lag)
	}
}

// With the same epoch and the head behind the cursor, the reader refuses
// to move, says so once with a fix, and counts it, until the log passes
// the cursor again; it never skips or replays.
func TestReaderRefusesWhenTheHeadIsBehind(t *testing.T) {
	t.Parallel()
	dir := dataDir(t)
	log := &fakeLog{epoch: epoch1}
	log.add(8)
	a := &capture{}
	m := &countMetrics{}
	var lines bytes.Buffer
	r := newTestReader(t, dir, log, a, m, slog.New(slog.NewJSONHandler(&lines, nil)))
	if err := r.CatchUp(t.Context()); err != nil {
		t.Fatal(err)
	}
	log.restore(5, epoch1) // a restore that kept the epoch
	for range 2 {
		if err := r.CatchUp(t.Context()); !errors.Is(err, ErrCursorAhead) {
			t.Fatalf("CatchUp with the head behind = %v, want ErrCursorAhead", err)
		}
	}
	if !m.ahead[projectA] || strings.Count(lines.String(), EventCursorAhead) != 1 || !strings.Contains(lines.String(), "new-epoch") {
		t.Errorf("ahead %v; log:\n%s\nwant the gauge set and one line with the fix", m.ahead, lines.String())
	}
	if cur, _ := r.cursors.Load(projectA); cur.Seq != 8 || len(a.ids()) != 8 {
		t.Errorf("cursor %+v, delivered %d; want it held at 8", cur, len(a.ids()))
	}
	// The log grows past the cursor again: it moves on from the cursor.
	log.add(5)
	if err := r.CatchUp(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.ahead[projectA] || !strings.Contains(lines.String(), EventCursorMoves) || len(a.ids()) != 10 {
		t.Errorf("after the log passed the cursor: ahead %v, delivered %d; want it cleared and seqs 9 and 10", m.ahead, len(a.ids()))
	}
}

// A new epoch, a restore that renewed it, is logged and counted, and the
// new log is delivered from its first seq under new ids.
func TestReaderTakesANewEpoch(t *testing.T) {
	t.Parallel()
	dir := dataDir(t)
	log := &fakeLog{epoch: epoch1}
	log.add(8)
	a := &capture{}
	m := &countMetrics{}
	var lines bytes.Buffer
	r := newTestReader(t, dir, log, a, m, slog.New(slog.NewJSONHandler(&lines, nil)))
	if err := r.CatchUp(t.Context()); err != nil {
		t.Fatal(err)
	}
	log.restore(5, epoch2)
	if err := r.CatchUp(t.Context()); err != nil {
		t.Fatalf("CatchUp after a new epoch: %v", err)
	}
	if got, want := a.ids()[8:], ids(epoch2, 1, 5); !slices.Equal(got, want) {
		t.Errorf("after the new epoch delivered %q, want %q", got, want)
	}
	if m.epochs != 1 || !strings.Contains(lines.String(), EventEpochNew) {
		t.Errorf("epochs %d; log:\n%s", m.epochs, lines.String())
	}
	if cur, _ := r.cursors.Load(projectA); cur != (Cursor{Epoch: epoch2, Seq: 5}) {
		t.Errorf("cursor %+v", cur)
	}
}

// A failure to read leaves the cursor where it was, and a page with no
// epoch is refused.
func TestReaderReadFailures(t *testing.T) {
	t.Parallel()
	log := &fakeLog{epoch: epoch1, fail: &proto.Error{Code: proto.CodeForbidden, Message: "no"}}
	r := newTestReader(t, dataDir(t), log, &capture{}, nil, nil)
	err := r.CatchUp(t.Context())
	if re, ok := errors.AsType[*readError](err); !ok || re.op != OpEvents || codeOf(err) != "forbidden" {
		t.Errorf("CatchUp on a refusal = %v, want a read error with its code", err)
	}
	log.fail = nil
	log.epoch = ""
	log.add(1)
	if err := r.CatchUp(t.Context()); !errors.Is(err, errNoEpoch) {
		t.Errorf("CatchUp of a page with no epoch = %v", err)
	}
}

// A cursor file the relay did not write is refused, never guessed at.
func TestCursorsRefuseAStrangeFile(t *testing.T) {
	t.Parallel()
	dir := dataDir(t)
	c, err := OpenCursors(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cur, err := c.Load(projectA); err != nil || cur != (Cursor{}) {
		t.Errorf("Load with none = %+v, %v", cur, err)
	}
	if err := c.Save(projectA, Cursor{Epoch: epoch1, Seq: 7}); err != nil {
		t.Fatal(err)
	}
	if cur, err := c.Load(projectA); err != nil || cur != (Cursor{Epoch: epoch1, Seq: 7}) {
		t.Errorf("Load = %+v, %v", cur, err)
	}
	for _, text := range []string{"{", `{"v":2,"epoch":"x","seq":1}`, `{"v":1,"epoch":"x","seq":-1}`} {
		if err := os.WriteFile(filepath.Join(dir, "cursors", projectA+".json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Load(projectA); err == nil || !strings.Contains(err.Error(), "fix: ") {
			t.Errorf("Load(%s) = %v, want a refusal with a fix", text, err)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "cursors"))
	if len(entries) != 1 {
		t.Errorf("the cursors' directory holds %d files, want one: no temporary file left", len(entries))
	}
}

// A data directory others may read is refused.
func TestCursorsRefuseAnOpenDirectory(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("modes are not checked on Windows")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // a directory others may read, which OpenCursors refuses
		t.Fatal(err)
	}
	if _, err := OpenCursors(dir); err == nil {
		t.Errorf("OpenCursors(0755) = nil error")
	}
}

// The stdout adapter writes each event on a line of its own.
func TestStdout(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	s := NewStdout(&out)
	if err := s.Publish(t.Context(), []Message{{Event: []byte(`{"id":"a"}`)}, {Event: []byte(`{"id":"b"}`)}}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "{\"id\":\"a\"}\n{\"id\":\"b\"}\n" {
		t.Errorf("stdout = %q", out.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Publish(ctx, []Message{{Event: []byte(`{}`)}}); err == nil {
		t.Errorf("Publish after the context ended = nil")
	}
}
