package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeLocks answers SlotHook.Locks from a table: each name's holders and
// capacity, or err for every name.
type fakeLocks struct {
	holders  map[string]int
	capacity map[string]int
	err      error
	asked    []string
}

func (f *fakeLocks) read(_ context.Context, name string) (int, int, error) {
	f.asked = append(f.asked, name)
	if f.err != nil {
		return 0, 0, f.err
	}
	return f.holders[name], f.capacity[name], nil
}

const (
	workerLock  = "dispatch/runs/bob-worker"
	createTool  = "mcp__claude-code-remote__create_session"
	workerStart = `{"session_id":"s1","tool_name":"` + createTool + `","tool_input":{"title":"w","tags":["frontend","aries-worker"]}}`
)

// decision is the hook's output as Claude Code reads it.
type decision struct {
	Specific struct {
		Event    string `json:"hookEventName"`
		Decision string `json:"permissionDecision"`
		Reason   string `json:"permissionDecisionReason"`
	} `json:"hookSpecificOutput"`
}

func newSlotHook(t *testing.T, locks *fakeLocks, now time.Time) SlotHook {
	t.Helper()
	data := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	return SlotHook{Principal: "bob-worker", Project: projectA, Tag: DefaultWorkerTag, Window: DefaultStartWindow,
		Capacity: 4, DataDir: data, Locks: locks.read, Now: func() time.Time { return now }}
}

const (
	projectA = "0f6e5c1a-1111-4222-8333-444455556666"
	projectB = "7d2b9e40-2222-4333-8444-555566667777"
)

// recordStarts writes n starts at the given ages before now.
func recordStarts(t *testing.T, h SlotHook, now time.Time, ages ...time.Duration) {
	t.Helper()
	dir := filepath.Dir(h.startsPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, a := range ages {
		line, _ := json.Marshal(start{At: now.Add(-a), Session: "earlier"})
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(h.startsPath(), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSlotHook(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the hook refuses every worker start off macOS and Linux")
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		input string
		locks fakeLocks
		ages  []time.Duration // starts already recorded
		setup func(t *testing.T, h *SlotHook)
		// deny: the reason holds each; empty: no decision, nothing printed.
		deny    []string
		records bool // the start is recorded
	}{
		// Refusals first.
		{name: "paused", input: workerStart,
			locks: fakeLocks{holders: map[string]int{PauseLock: 1}},
			deny:  []string{"dispatch/pause is held", "fix: "}},
		{name: "held slots reach the capacity", input: workerStart,
			locks: fakeLocks{holders: map[string]int{workerLock: 4}, capacity: map[string]int{workerLock: 4}},
			deny:  []string{"4 of 4", workerLock, "4 held, 0 started", "fix: "}},
		{name: "held plus recent starts reach the capacity", input: workerStart,
			locks: fakeLocks{holders: map[string]int{workerLock: 2}, capacity: map[string]int{workerLock: 4}},
			ages:  []time.Duration{time.Minute, 14 * time.Minute},
			deny:  []string{"4 of 4", "2 held, 2 started in the last 15m0s", "fix: "}},
		{name: "the lock's own capacity wins over the flag", input: workerStart,
			locks: fakeLocks{holders: map[string]int{workerLock: 2}, capacity: map[string]int{workerLock: 2}},
			deny:  []string{"2 of 2"}},
		{name: "no holders: the flag's capacity", input: workerStart,
			ages: []time.Duration{time.Minute, 2 * time.Minute, 3 * time.Minute, 4 * time.Minute},
			deny: []string{"4 of 4", "0 held, 4 started"}},
		{name: "a start dated ahead still counts", input: workerStart,
			locks: fakeLocks{holders: map[string]int{workerLock: 3}, capacity: map[string]int{workerLock: 4}},
			ages:  []time.Duration{-time.Minute},
			deny:  []string{"4 of 4"}},
		{name: "a lock's capacity past the most counts as the most", input: workerStart,
			locks: fakeLocks{holders: map[string]int{workerLock: MaxSlotCapacity}, capacity: map[string]int{workerLock: 100}},
			deny:  []string{fmt.Sprintf("%d of %d", MaxSlotCapacity, MaxSlotCapacity)}},
		{name: "a start dated within a window ahead counts", input: workerStart,
			locks: fakeLocks{holders: map[string]int{workerLock: 3}, capacity: map[string]int{workerLock: 4}},
			ages:  []time.Duration{-5 * time.Minute},
			deny:  []string{"4 of 4", "3 held, 1 started"}},
		{name: "a settings error refuses a start with any tag", // the tag's own flag may not have parsed
			input: `{"session_id":"s1","tool_name":"` + createTool + `","tool_input":{"tags":["my-worker"]}}`,
			setup: func(_ *testing.T, h *SlotHook) { h.Invalid = errors.New("flag provided but not defined: -windo") },
			deny:  []string{"settings", "-windo", "fix: "}},
		{name: "a .aries.yaml that does not load", input: workerStart,
			setup: func(_ *testing.T, h *SlotHook) {
				h.Project, h.ProjectErr = "", errors.New(".aries.yaml: project is not a UUID")
			},
			deny: []string{"project is not a UUID", "fix: "}},
		{name: "the hook's settings are wrong", input: workerStart,
			setup: func(_ *testing.T, h *SlotHook) { h.Invalid = errors.New("flag provided but not defined: -windo") },
			deny:  []string{"settings", "-windo", "fix: "}},
		{name: "no project", input: workerStart,
			setup: func(_ *testing.T, h *SlotHook) { h.Project = "" },
			deny:  []string{".aries.yaml", "fix: "}},
		{name: "a project id that is not one", input: workerStart,
			setup: func(_ *testing.T, h *SlotHook) { h.Project = "../x" },
			deny:  []string{"project", "fix: "}},
		{name: "a starts file others may read", input: workerStart,
			setup: func(t *testing.T, h *SlotHook) {
				if err := os.MkdirAll(filepath.Dir(h.startsPath()), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(h.startsPath(), nil, 0o644); err != nil { //nolint:gosec // made unfit on purpose
					t.Fatal(err)
				}
			},
			deny: []string{"not a regular file of the user's alone", "fix: "}},
		{name: "a starts directory others may read", input: workerStart,
			setup: func(t *testing.T, h *SlotHook) {
				if err := os.MkdirAll(filepath.Dir(h.startsPath()), 0o755); err != nil { //nolint:gosec // made unfit on purpose
					t.Fatal(err)
				}
				if err := os.Chmod(filepath.Dir(h.startsPath()), 0o755); err != nil { //nolint:gosec // made unfit on purpose
					t.Fatal(err)
				}
			},
			deny: []string{"other users", "fix: "}},
		{name: "the lock cannot be read", input: workerStart,
			locks: fakeLocks{err: errors.New("the server cannot be reached")},
			deny:  []string{"could not read", "the server cannot be reached", "fix: "}},
		{name: "the input is not JSON", input: "{",
			deny: []string{"input", "fix: "}},
		{name: "tags is not a list of strings", input: `{"tool_name":"` + createTool + `","tool_input":{"tags":"aries-worker"}}`,
			deny: []string{"input", "fix: "}},
		{name: "no data directory", input: workerStart,
			setup: func(_ *testing.T, h *SlotHook) { h.DataDir = "" },
			deny:  []string{"data directory", "fix: "}},
		{name: "a data directory others may write", input: workerStart,
			setup: func(t *testing.T, h *SlotHook) {
				if err := os.Chmod(h.DataDir, 0o777); err != nil { //nolint:gosec // the test's own directory, made unfit on purpose
					t.Fatal(err)
				}
			},
			deny: []string{"other users", "fix: "}},
		{name: "a starts file that does not parse", input: workerStart,
			setup: func(t *testing.T, h *SlotHook) {
				if err := os.MkdirAll(filepath.Dir(h.startsPath()), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(h.startsPath(), []byte("not json\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			deny: []string{"cannot be read", "fix: "}},
		{name: "a starts file that is a symbolic link", input: workerStart,
			setup: func(t *testing.T, h *SlotHook) {
				if err := os.MkdirAll(filepath.Dir(h.startsPath()), 0o700); err != nil {
					t.Fatal(err)
				}
				other := filepath.Join(t.TempDir(), "other")
				if err := os.WriteFile(other, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, h.startsPath()); err != nil {
					t.Fatal(err)
				}
			},
			deny: []string{"not a regular file", "fix: "}},
		// Passes.
		{name: "another tool", input: `{"tool_name":"Bash","tool_input":{"command":"ls"}}`},
		{name: "another MCP tool", input: `{"tool_name":"mcp__claude-code-remote__send_message","tool_input":{"tags":["aries-worker"]}}`},
		{name: "a session start without the tag", input: `{"tool_name":"` + createTool + `","tool_input":{"tags":["frontend"]}}`},
		{name: "a session start with no tags", input: `{"tool_name":"` + createTool + `","tool_input":{"title":"t"}}`},
		{name: "a free slot", input: workerStart,
			locks:   fakeLocks{holders: map[string]int{workerLock: 2}, capacity: map[string]int{workerLock: 4}},
			ages:    []time.Duration{time.Minute},
			records: true},
		{name: "starts past the window do not count", input: workerStart,
			locks:   fakeLocks{holders: map[string]int{workerLock: 3}, capacity: map[string]int{workerLock: 4}},
			ages:    []time.Duration{16 * time.Minute, time.Hour},
			records: true},
		{name: "a start dated more than a window ahead is dropped", input: workerStart,
			locks:   fakeLocks{holders: map[string]int{workerLock: 3}, capacity: map[string]int{workerLock: 4}},
			ages:    []time.Duration{-time.Hour, -24 * time.Hour},
			records: true},
		{name: "a settings error passes another tool", input: `{"tool_name":"Bash","tool_input":{"command":"ls"}}`,
			setup: func(_ *testing.T, h *SlotHook) { h.Invalid = errors.New("bad flag") }},
		{name: "a settings error passes a start with no tags", input: `{"tool_name":"` + createTool + `","tool_input":{"title":"t"}}`,
			setup: func(_ *testing.T, h *SlotHook) { h.Invalid = errors.New("bad flag") }},
		{name: "a paused lock of another name does not stop it", input: workerStart,
			locks:   fakeLocks{holders: map[string]int{"dispatch/runs/alice": 4}},
			records: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			locks := tt.locks
			h := newSlotHook(t, &locks, now)
			if len(tt.ages) > 0 {
				recordStarts(t, h, now, tt.ages...)
			}
			if tt.setup != nil {
				tt.setup(t, &h)
			}
			out := h.Run(t.Context(), []byte(tt.input))
			if len(tt.deny) == 0 {
				if out != nil {
					t.Fatalf("Run printed %s, want nothing", out)
				}
			} else {
				var d decision
				if err := json.Unmarshal(out, &d); err != nil {
					t.Fatalf("Run printed %q: %v", out, err)
				}
				if d.Specific.Event != "PreToolUse" || d.Specific.Decision != "deny" {
					t.Fatalf("decision = %+v, want a PreToolUse deny", d.Specific)
				}
				for _, s := range tt.deny {
					if !strings.Contains(d.Specific.Reason, s) {
						t.Errorf("reason %q does not say %q", d.Specific.Reason, s)
					}
				}
			}
			if tt.setup != nil {
				return // the starts file is the case's own
			}
			starts := readStartsFile(t, h)
			want := len(tt.ages)
			if tt.records {
				// Only those within a window either side of now are kept,
				// with this one.
				want = 1
				for _, a := range tt.ages {
					if a < DefaultStartWindow && a > -DefaultStartWindow {
						want++
					}
				}
			}
			if len(starts) != want {
				t.Errorf("starts file has %d starts, want %d", len(starts), want)
			}
			if tt.records && starts[len(starts)-1].Session != "s1" {
				t.Errorf("last start = %+v, want session s1", starts[len(starts)-1])
			}
		})
	}
}

func readStartsFile(t *testing.T, h SlotHook) []start {
	t.Helper()
	if h.DataDir == "" {
		return nil
	}
	b, err := os.ReadFile(h.startsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []start
	for line := range strings.Lines(string(b)) {
		var s start
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			t.Fatalf("starts line %q: %v", line, err)
		}
		out = append(out, s)
	}
	return out
}

// TestSlotHookFileMode: the starts file is the user's alone, in a
// directory of the user's alone.
func TestSlotHookFileMode(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("modes are Unix's")
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	h := newSlotHook(t, &fakeLocks{}, now)
	if out := h.Run(t.Context(), []byte(workerStart)); out != nil {
		t.Fatalf("Run printed %s, want nothing", out)
	}
	dir := filepath.Dir(h.startsPath())
	for path, want := range map[string]os.FileMode{
		h.startsPath():                       0o600,
		dir:                                  0o700 | os.ModeDir,
		filepath.Dir(dir):                    0o700 | os.ModeDir,
		filepath.Join(h.DataDir, "dispatch"): 0o700 | os.ModeDir,
	} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode() != want {
			t.Errorf("%s mode = %v, want %v", path, fi.Mode(), want)
		}
	}
}

// TestSlotHookCapsStarts: the file keeps at most maxStarts starts, the
// newest, however many a long window and a large capacity let in.
func TestSlotHookCapsStarts(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the hook refuses every worker start off macOS and Linux")
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	h := newSlotHook(t, &fakeLocks{}, now)
	h.Window = 24 * time.Hour
	h.Capacity = MaxSlotCapacity
	ages := make([]time.Duration, maxStarts)
	for i := range ages {
		ages[i] = time.Duration(maxStarts-i) * time.Minute
	}
	recordStarts(t, h, now, ages...)
	out := h.Run(t.Context(), []byte(workerStart))
	if out == nil {
		t.Fatal("Run allowed a start past the most it counts")
	}
	if !strings.Contains(string(out), "deny") {
		t.Fatalf("Run printed %s, want a deny", out)
	}
}

// TestSlotHookConcurrent: starts made at once never pass the capacity,
// since each holds the starts file's lock from its read to its write.
func TestSlotHookConcurrent(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the hook refuses every worker start off macOS and Linux")
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	h := newSlotHook(t, &fakeLocks{}, now)
	h.Locks = func(context.Context, string) (int, int, error) { return 0, 0, nil } // the table's map is not safe to share
	const n = 12
	allowed := make(chan bool, n)
	for range n {
		go func() { allowed <- h.Run(t.Context(), []byte(workerStart)) == nil }()
	}
	got := 0
	for range n {
		if <-allowed {
			got++
		}
	}
	if got != h.Capacity {
		t.Errorf("%d of %d starts at once were allowed, want %d", got, n, h.Capacity)
	}
}

// TestSlotHookDeadline: a server that never answers is a refusal within
// the hook's own deadline, well inside the harness's timeout, which would
// let the start through.
func TestSlotHookDeadline(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the hook refuses every worker start off macOS and Linux")
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	h := newSlotHook(t, &fakeLocks{}, now)
	h.Timeout = 200 * time.Millisecond
	release := make(chan struct{})
	defer close(release)
	h.Locks = func(context.Context, string) (int, int, error) {
		<-release // a call that does not heed its context
		return 0, 0, nil
	}
	began := time.Now()
	out := h.Run(t.Context(), []byte(workerStart))
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("Run took %s, past its deadline of %s", took, h.Timeout)
	}
	if !strings.Contains(string(out), `"deny"`) || !strings.Contains(string(out), "did not answer within 200ms") {
		t.Errorf("Run printed %s, want a deny for the deadline", out)
	}
}

// TestSlotHookLockWait: another start that holds the starts file's lock
// past the deadline is a refusal.
func TestSlotHookLockWait(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the hook refuses every worker start off macOS and Linux")
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	h := newSlotHook(t, &fakeLocks{}, now)
	h.Timeout = 200 * time.Millisecond
	if err := os.MkdirAll(filepath.Dir(h.startsPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockStarts(t.Context(), h.startsPath()+".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	out := h.Run(t.Context(), []byte(workerStart))
	if !strings.Contains(string(out), `"deny"`) || !strings.Contains(string(out), "another start held it past 200ms") {
		t.Errorf("Run printed %s, want a deny for the lock", out)
	}
}

// TestSlotHookProjects: each project counts its own starts, as each has
// its own run-slot lock.
func TestSlotHookProjects(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the hook refuses every worker start off macOS and Linux")
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	a := newSlotHook(t, &fakeLocks{}, now)
	recordStarts(t, a, now, time.Minute, 2*time.Minute, 3*time.Minute, 4*time.Minute)
	if out := a.Run(t.Context(), []byte(workerStart)); out == nil {
		t.Fatal("project A allowed a fifth start")
	}
	b := a
	b.Project = projectB
	if out := b.Run(t.Context(), []byte(workerStart)); out != nil {
		t.Errorf("project B refused its first start: %s", out)
	}
}

func TestSlotHookValidate(t *testing.T) {
	t.Parallel()
	ok := SlotHook{Principal: "bob-worker", Tag: DefaultWorkerTag, Window: DefaultStartWindow, Capacity: 4}
	tests := []struct {
		name   string
		change func(*SlotHook)
		want   string
	}{
		{"no principal", func(h *SlotHook) { h.Principal = "" }, "--principal"},
		{"a principal the store would not take", func(h *SlotHook) { h.Principal = "Bob/x" }, "principal"},
		{"no tag", func(h *SlotHook) { h.Tag = "" }, "--tag"},
		{"a window of nothing", func(h *SlotHook) { h.Window = 0 }, "--window"},
		{"a window past a day", func(h *SlotHook) { h.Window = 25 * time.Hour }, "--window"},
		{"no capacity", func(h *SlotHook) { h.Capacity = 0 }, "--capacity"},
		{"a capacity past the most", func(h *SlotHook) { h.Capacity = MaxSlotCapacity + 1 }, "--capacity"},
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("Validate() = %v for %+v", err, ok)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := ok
			tt.change(&h)
			err := h.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Validate() = %v, want an error naming %s", err, tt.want)
			}
		})
	}
}
