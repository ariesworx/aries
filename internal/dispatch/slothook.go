package dispatch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/safetext"
)

// The run-slot hook, `aries dispatch slot --hook` (docs/agents.md, Run
// slots; docs/design/dispatcher.md §5, As built: the run-slot hook). A
// coordinator that starts workers as sessions of their own cannot take a
// slot for them: a lock's hold is its session's, and each worker takes
// its own once it runs. So the hook only counts. It refuses a start of a
// worker while the pause is held, or when the slots held in the workers'
// run-slot lock and the starts it let through in the window reach the
// lock's capacity; a start it lets through is recorded, since its worker
// takes its slot some minutes after the session is made. It fails closed:
// what it cannot read, it refuses.

const (
	// CreateSessionTool is Claude Code's tool that starts a cloud session,
	// the one call the hook decides.
	CreateSessionTool = "mcp__claude-code-remote__create_session"
	// DefaultWorkerTag is the session tag that marks a start of a worker.
	DefaultWorkerTag = "aries-worker"
	// DefaultStartWindow is how long a start counts as a slot about to be
	// taken.
	DefaultStartWindow = 15 * time.Minute
	// maxStartWindow bounds --window: a worker takes its slot in minutes.
	maxStartWindow = 24 * time.Hour
	// MaxSlotCapacity bounds --capacity, and maxStarts the starts the
	// file keeps: no more than can count are kept.
	MaxSlotCapacity = 64
	maxStarts       = MaxSlotCapacity
	// maxStartsFile bounds what is read of the starts file.
	maxStartsFile = 64 << 10
	// maxSessionID bounds a session id as recorded.
	maxSessionID = 128
)

// SlotHook is one run of the run-slot hook: Claude Code's PreToolUse
// input in, its decision out.
type SlotHook struct {
	// Principal is the workers' principal, whose run-slot lock
	// (RunsLock) is counted; not the caller's.
	Principal string
	// Tag marks a session start as a worker's.
	Tag string
	// Window is how long a start counts.
	Window time.Duration
	// Capacity is the cap when the lock has no holders, and so no
	// capacity of its own to report.
	Capacity int
	// DataDir is aries's data directory; "" for none, which refuses.
	DataDir string
	// Locks reads a lock: its live holders, and its capacity, 0 when no
	// one holds it.
	Locks func(ctx context.Context, name string) (holders, capacity int, err error)
	Now   func() time.Time
}

// Validate refuses settings the hook cannot run with, naming the flag.
func (h SlotHook) Validate() error {
	switch {
	case h.Principal == "":
		return errors.New("dispatch slot --hook needs --principal, the workers' principal")
	case !validPrincipal(h.Principal):
		return fmt.Errorf("--principal %q is not a principal's name: a lowercase letter, then up to %d of lowercase letters, digits and . _ -",
			safetext.CleanLine(h.Principal), maxPrincipal-1)
	case h.Tag == "" || !safetext.ValidLine(h.Tag):
		return errors.New("--tag needs the session tag that marks a worker's start")
	case h.Window <= 0 || h.Window > maxStartWindow:
		return fmt.Errorf("--window must be more than 0 and at most %s", maxStartWindow)
	case h.Capacity < 1 || h.Capacity > MaxSlotCapacity:
		return fmt.Errorf("--capacity must be from 1 to %d", MaxSlotCapacity)
	}
	return nil
}

// slotInput is the part of the PreToolUse input the hook reads.
type slotInput struct {
	SessionID string          `json:"session_id"`
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
}

// start is one start the hook let through, as the starts file keeps it:
// the time, and the starter's harness session, nothing of what it asked.
type start struct {
	At      time.Time `json:"at"`
	Session string    `json:"session,omitempty"`
}

// Run decides the call in, and returns the JSON to print, or nil for no
// decision: another tool, a start that is not a worker's, or a start
// with a slot free, which the harness's own permissions then decide.
func (h SlotHook) Run(ctx context.Context, in []byte) []byte {
	var call slotInput
	if err := json.Unmarshal(in, &call); err != nil {
		return slotDeny("the hook's input is not Claude Code's PreToolUse JSON",
			"stop, and tell the person: the hook's entry in the settings should be a PreToolUse hook")
	}
	if call.ToolName != CreateSessionTool {
		return nil
	}
	var ti struct {
		Tags []string `json:"tags"`
	}
	if len(call.ToolInput) > 0 {
		if err := json.Unmarshal(call.ToolInput, &ti); err != nil {
			return slotDeny("the session start's input cannot be read: its tags are not a list of strings",
				"give tags as a list of strings")
		}
	}
	if !slices.Contains(ti.Tags, h.Tag) {
		return nil
	}
	return h.decide(ctx, call.SessionID)
}

// decide counts the slots for a start of a worker, under the starts
// file's lock, so that two starts at once cannot both take the last.
func (h SlotHook) decide(ctx context.Context, session string) []byte {
	const fixRead = "stop starting workers, and tell the person; `aries doctor` checks aries"
	if err := h.Validate(); err != nil {
		return slotDeny("the hook's settings are wrong: "+err.Error(), "stop, and tell the person: the hook's command in the settings needs fixing")
	}
	if h.DataDir == "" {
		return slotDeny("aries has no data directory to keep its starts in", fixRead)
	}
	dir := filepath.Dir(h.startsPath())
	if err := offline.Private(h.DataDir, filepath.Dir(dir), dir); err != nil {
		return slotDeny(safetext.CleanLine(err.Error()), "stop starting workers, and tell the person, who makes the data directory theirs alone")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return slotDeny("the starts directory cannot be made: "+safetext.CleanLine(err.Error()), fixRead)
	}
	unlock, err := lockStarts(h.startsPath() + ".lock")
	if err != nil {
		return slotDeny("the starts file cannot be locked: "+safetext.CleanLine(err.Error()), fixRead)
	}
	defer unlock()

	paused, _, err := h.Locks(ctx, PauseLock)
	if err != nil {
		return slotDeny("could not read the lock "+PauseLock+": "+safetext.CleanLine(err.Error()), fixRead)
	}
	if paused > 0 {
		return slotDeny(PauseLock+" is held, so no worker starts",
			"start none; wait until the person releases it (`aries lock list "+PauseLock+"`)")
	}
	lock, _ := RunsLock(h.Principal) // Validate checked the principal
	held, capacity, err := h.Locks(ctx, lock)
	if err != nil {
		return slotDeny("could not read the run-slot lock "+lock+": "+safetext.CleanLine(err.Error()), fixRead)
	}
	if capacity <= 0 {
		capacity = h.Capacity
	}
	starts, err := h.readStarts()
	if err != nil {
		return slotDeny("the starts file "+safetext.CleanLine(h.startsPath())+" cannot be read: "+safetext.CleanLine(err.Error()),
			"stop, and tell the person: removing the file forgets the recent starts, so wait the window out first")
	}
	now := h.now()
	recent := slices.DeleteFunc(starts, func(s start) bool { return !s.At.After(now.Add(-h.Window)) })
	if taken := held + len(recent); taken >= capacity {
		return slotDeny(fmt.Sprintf("%d of %d run slots of %s are taken (%d held, %d started in the last %s), so no worker starts now",
			taken, capacity, lock, held, len(recent), h.Window),
			fmt.Sprintf("start none until a slot is free: a worker releases its slot at its handoff (`aries lock list %s`), and a start counts for %s; a start over the cap is the person's to make", lock, h.Window))
	}
	if len(session) > maxSessionID {
		session = session[:maxSessionID]
	}
	recent = append(recent, start{At: now, Session: safetext.CleanLine(session)})
	if len(recent) > maxStarts {
		recent = recent[len(recent)-maxStarts:]
	}
	if err := h.writeStarts(recent); err != nil {
		return slotDeny("the start cannot be recorded: "+safetext.CleanLine(err.Error()), fixRead)
	}
	return nil
}

// startsPath is the starts file of the workers' principal.
func (h SlotHook) startsPath() string {
	return filepath.Join(h.DataDir, "dispatch", "starts", h.Principal+".jsonl")
}

// readStarts reads the starts file: none when it is not there. A file
// that is not a regular file of the user's alone, or a line that does
// not parse, is an error.
func (h SlotHook) readStarts() ([]start, error) {
	p := h.startsPath()
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0:
		return nil, errors.New("it is not a regular file of the user's alone")
	case fi.Size() > maxStartsFile:
		return nil, errors.New("it is larger than 64 KiB")
	}
	b, err := os.ReadFile(p) //nolint:gosec // aries's own data directory, checked above
	if err != nil {
		return nil, err
	}
	var out []start
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var s start
		if err := json.Unmarshal([]byte(line), &s); err != nil || s.At.IsZero() {
			return nil, errors.New("a line is not a start")
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

// writeStarts replaces the starts file with starts: a new file, 0600,
// renamed over the old.
func (h SlotHook) writeStarts(starts []start) error {
	var b bytes.Buffer
	for _, s := range starts {
		line, err := json.Marshal(s)
		if err != nil {
			return err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	p := h.startsPath()
	f, err := os.CreateTemp(filepath.Dir(p), ".starts-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b.Bytes())
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (h SlotHook) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// slotDeny is the hook's refusal: Claude Code's PreToolUse deny, its
// reason saying the cause and, on a line of its own, what to do.
func slotDeny(why, fix string) []byte {
	type specific struct {
		HookEventName            string `json:"hookEventName"`
		PermissionDecision       string `json:"permissionDecision"`
		PermissionDecisionReason string `json:"permissionDecisionReason"`
	}
	b, _ := json.Marshal(struct { // plain strings: cannot fail
		Specific specific `json:"hookSpecificOutput"`
	}{specific{"PreToolUse", "deny", "aries dispatch slot: " + why + ".\nfix: " + fix + "."}})
	return b
}
