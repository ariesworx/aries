package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/activity"
	"github.com/ariesworx/aries/internal/proto"
)

// ariesTop is a repository with a .aries.yaml, as the hooks see one.
func ariesTop(t *testing.T) string {
	t.Helper()
	top := t.TempDir()
	if err := os.Mkdir(filepath.Join(top, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(top, ".aries.yaml"), []byte("server:\n  url: https://aries.example.com\nproject: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return top
}

// dataDir is a data directory that is the user's alone, as aries makes
// one: t.TempDir is open to others under a usual umask.
func dataDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil { //nolint:gosec // a directory: 0700 is owner-only
		t.Fatal(err)
	}
	return d
}

// runHook runs one hook with session sess-1 in cwd, at at, with data as
// the data directory.
func runHook(t *testing.T, args []string, event, cwd, data string, at time.Time) string {
	t.Helper()
	in, _ := json.Marshal(map[string]any{"session_id": "sess-1", "cwd": cwd, "hook_event_name": event,
		"tool_name": "Bash", "tool_input": map[string]string{"command": "go test ./..."}})
	var out, errb bytes.Buffer
	Run(t.Context(), args, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb,
		Getenv: func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] },
		Now:    func() time.Time { return at }})
	return errb.String()
}

// Claude Code's hooks that aries installs keep the session's heartbeat
// (docs/design/idle-claims.md), in an aries project only: the guard's
// PreToolUse creates and touches it; the usage hook at the end of a turn
// or a subagent's touches one the guard made and creates none, so a
// session without the guard (setup --global without --dir) renews as
// before.
// SessionEnd, and another harness's guard hook, touch nothing.
func TestHooksTouchHeartbeat(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	guard, usage := []string{"guard", "--hook"}, []string{"usage", "--hook"}
	for _, tc := range []struct {
		name    string
		project bool
		// first, if set, runs before the hook under test, an hour earlier.
		first []string
		args  []string
		event string
		want  bool
	}{
		{"guard", true, nil, guard, "PreToolUse", true},
		{"guard outside an aries project", false, nil, guard, "PreToolUse", false},
		{"guard for cursor", true, nil, []string{"guard", "--hook=cursor"}, "preToolUse", false},
		{"usage on Stop makes none", true, nil, usage, "Stop", false},
		{"usage on Stop after the guard", true, guard, usage, "Stop", true},
		{"usage on SubagentStop after the guard", true, guard, usage, "SubagentStop", true},
		{"usage on SessionEnd", true, guard, usage, "SessionEnd", false},
		{"usage on Stop outside an aries project", false, guard, usage, "Stop", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := t.TempDir()
			if tc.project {
				top = ariesTop(t)
			}
			data := dataDir(t)
			if tc.first != nil {
				runHook(t, tc.first, "PreToolUse", top, data, at.Add(-time.Hour))
			}
			errb := runHook(t, tc.args, tc.event, top, data, at)
			got, seen := activity.Last(data, "sess-1")
			if (seen && got.Equal(at)) != tc.want {
				t.Errorf("heartbeat = %v, %v; want touched at %v: %v (stderr %q)", got, seen, at, tc.want, errb)
			}
		})
	}
}

// A data directory, or a directory of heartbeats, that others may read
// or write is not touched.
func TestHooksHeartbeatPrivate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes on Windows")
	}
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		open func(data string) error
	}{
		{"data directory", func(data string) error { return os.Chmod(data, 0o755) }},                      //nolint:gosec // the mode aries must refuse
		{"heartbeats' directory", func(data string) error { return os.Mkdir(activity.Dir(data), 0o777) }}, //nolint:gosec // the mode aries must refuse
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top, data := ariesTop(t), dataDir(t)
			if err := tc.open(data); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(activity.Dir(data), 0o777); err != nil && !os.IsNotExist(err) { //nolint:gosec // the mode aries must refuse
				t.Fatal(err) // Mkdir is under the umask
			}
			runHook(t, []string{"guard", "--hook"}, "PreToolUse", top, data, at)
			if _, seen := activity.Last(data, "sess-1"); seen {
				t.Error("the guard touched a heartbeat in a directory others may use")
			}
			// A heartbeat made there anyway, by hand, is not read.
			if err := activity.Touch(data, "sess-1", at); err != nil {
				t.Fatal(err)
			}
			heartbeat := (&runner{env: Env{GOOS: runtime.GOOS, Now: func() time.Time { return at },
				Getenv: func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }}}).
				mcpHeartbeat(func() string { return "sess-1" })
			if heartbeat == nil {
				t.Fatal("no heartbeat reader with a data directory")
			}
			if _, seen := heartbeat(); seen {
				t.Error("aries mcp read a heartbeat in a directory others may use")
			}
		})
	}
}

// A heartbeat that is a symbolic link is left alone, and the guard still
// decides the call.
func TestGuardHookHeartbeatSymlink(t *testing.T) {
	t.Parallel()
	top := ariesTop(t)
	data := dataDir(t)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(target, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(activity.Dir(data), 0o700); err != nil {
		t.Fatal(err)
	}
	p, _ := activity.Path(data, "sess-1")
	if err := os.Symlink(target, p); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	in, _ := json.Marshal(map[string]any{"session_id": "sess-1", "cwd": top, "hook_event_name": "PreToolUse",
		"tool_name": "Bash", "tool_input": map[string]string{"command": "gh pr merge 1"}})
	var out, errb bytes.Buffer
	code := Run(t.Context(), []string{"guard", "--hook"}, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb,
		Getenv: func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }})
	if code != ExitOK || errb.Len() > 0 || out.Len() == 0 {
		t.Errorf("guard --hook: %d, %q, stderr %q", code, out.String(), errb.String())
	}
	if fi, _ := os.Stat(target); !fi.ModTime().Equal(old) {
		t.Errorf("the hook touched the link's target: %v", fi.ModTime())
	}
}

// aries mcp reads the heartbeat of the session it runs as, in the data
// directory: a stale one is idle, so mcpserver renews nothing
// (TestRenewStopsWhenIdle); another session's, or none, is not seen.
func TestMCPHeartbeat(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	data := dataDir(t)
	stale := now.Add(-2 * time.Hour)
	if err := activity.Touch(data, "sess-x", stale); err != nil {
		t.Fatal(err)
	}
	if err := activity.Touch(data, "gone", now.Add(-activity.Age-time.Hour)); err != nil {
		t.Fatal(err)
	}
	r := &runner{env: Env{GOOS: runtime.GOOS, Now: func() time.Time { return now },
		Getenv: func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }}}
	session := "sess-x"
	heartbeat := r.mcpHeartbeat(func() string { return session })
	if heartbeat == nil {
		t.Fatal("no heartbeat with a data directory")
	}
	if got, seen := heartbeat(); !seen || !got.Equal(stale) {
		t.Errorf("heartbeat of sess-x = %v, %v; want %v, true", got, seen, stale)
	}
	session = "sess-y"
	if _, seen := heartbeat(); seen {
		t.Error("a session with no heartbeat was seen")
	}
	if _, seen := activity.Last(data, "gone"); seen {
		t.Error("aries mcp did not prune a heartbeat older than activity.Age")
	}
}

// A heartbeat dated after now (a clock stepped back, a file set ahead)
// counts from when aries mcp first saw it: with no touch since, it goes
// stale one window later, though its date is still ahead. A touch gives
// it a new date, which counts again.
func TestMCPHeartbeatAhead(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	data := dataDir(t)
	if err := activity.Touch(data, "sess-x", now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	clock := now
	r := &runner{env: Env{GOOS: runtime.GOOS, Now: func() time.Time { return clock },
		Getenv: func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] }}}
	heartbeat := r.mcpHeartbeat(func() string { return "sess-x" })
	if heartbeat == nil {
		t.Fatal("no heartbeat reader with a data directory")
	}
	if got, _ := heartbeat(); !got.Equal(now) {
		t.Fatalf("a heartbeat ahead, first seen = %v, want %v", got, now)
	}
	clock = now.Add(2 * proto.DefaultMCPIdle)
	got, _ := heartbeat()
	if !got.Equal(now) || clock.Sub(got) < proto.DefaultMCPIdle {
		t.Errorf("a heartbeat ahead, two windows on with no touch = %v, want %v: stale", got, now)
	}
	if err := activity.Touch(data, "sess-x", now.Add(25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := heartbeat(); !got.Equal(clock) {
		t.Errorf("a heartbeat touched again, still ahead = %v, want %v", got, clock)
	}
}

// The guard outside an aries project (a directory added to the session,
// /tmp) still marks a heartbeat the guard made in the project, so work
// there counts; it makes none.
func TestGuardOutsideProjectMarks(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	top, elsewhere, data := ariesTop(t), t.TempDir(), dataDir(t)
	guard := []string{"guard", "--hook"}
	runHook(t, guard, "PreToolUse", top, data, at)
	runHook(t, guard, "PreToolUse", elsewhere, data, at.Add(time.Hour))
	if got, _ := activity.Last(data, "sess-1"); !got.Equal(at.Add(time.Hour)) {
		t.Errorf("heartbeat after work outside the project = %v, want %v", got, at.Add(time.Hour))
	}
}
