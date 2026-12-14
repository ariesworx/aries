package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/activity"
)

// Claude Code's hooks that aries installs touch the session's heartbeat
// (docs/design/idle-claims.md): the guard's PreToolUse before each call
// it decides, and the usage hook at the end of a turn or a subagent's.
// SessionEnd, and another harness's guard hook, do not.
func TestHooksTouchHeartbeat(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		args  []string
		event string
		want  bool
	}{
		{"guard", []string{"guard", "--hook"}, "PreToolUse", true},
		{"guard for cursor", []string{"guard", "--hook=cursor"}, "preToolUse", false},
		{"usage on Stop", []string{"usage", "--hook"}, "Stop", true},
		{"usage on SubagentStop", []string{"usage", "--hook"}, "SubagentStop", true},
		{"usage on SessionEnd", []string{"usage", "--hook"}, "SessionEnd", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := t.TempDir() // no .aries.yaml: the hooks have nothing else to do
			data := t.TempDir()
			in, _ := json.Marshal(map[string]any{"session_id": "sess-1", "cwd": top, "hook_event_name": tc.event,
				"tool_name": "Bash", "tool_input": map[string]string{"command": "go test ./..."}})
			var out, errb bytes.Buffer
			Run(t.Context(), tc.args, Env{Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errb,
				Getenv: func(k string) string { return map[string]string{"ARIES_DATA_DIR": data}[k] },
				Now:    func() time.Time { return at }})
			got, seen := activity.Last(data, "sess-1")
			if seen != tc.want || (seen && !got.Equal(at)) {
				t.Errorf("heartbeat = %v, %v; want touched %v at %v (stderr %q)", got, seen, tc.want, at, errb.String())
			}
		})
	}
}

// A heartbeat that is a symbolic link is left alone, and the guard still
// decides the call.
func TestGuardHookHeartbeatSymlink(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	data := t.TempDir()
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
	if code != ExitOK || errb.Len() > 0 {
		t.Errorf("guard --hook: %d, stderr %q", code, errb.String())
	}
	if fi, _ := os.Stat(target); !fi.ModTime().Equal(old) {
		t.Errorf("the hook touched the link's target: %v", fi.ModTime())
	}
}
