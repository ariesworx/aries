package guard

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EnvPolicy names a headless run's snapshot: the dispatcher sets it in
// the run's environment, which a tool call cannot change for the
// harness (docs/design/guard.md §8).
const EnvPolicy = "ARIES_GUARD_POLICY"

// snapshotMagic begins a snapshot's first line.
const snapshotMagic = "# aries guard snapshot 1 "

// Snapshot is the file a session's guard reads: a first line saying the
// session's mode and whether origin/main had a policy file, then the
// file's bytes as they were.
func Snapshot(m Mode, policy []byte, present bool) []byte {
	state := "none"
	if present {
		state = "present"
	} else {
		policy = nil
	}
	return append([]byte(snapshotMagic+"mode="+m.String()+" policy="+state+"\n"), policy...)
}

// ReadSnapshot reads a snapshot: the policy, or the built-in one when
// origin/main had none, and the session's mode.
func ReadSnapshot(b []byte) (*Policy, Mode, error) {
	line, rest, _ := bytes.Cut(b, []byte("\n"))
	fields, ok := strings.CutPrefix(string(line), snapshotMagic)
	if !ok {
		return nil, Desktop, errors.New("not a snapshot of this aries's: take it again at the session's start")
	}
	var m Mode
	var present, pinned bool
	origin := ""
	for _, f := range strings.Fields(fields) {
		switch f {
		case "mode=desktop":
		case "mode=headless":
			m = Headless
		case "policy=present":
			present = true
		case "policy=none":
		case "origin=-":
			pinned = true
		default:
			h, ok := strings.CutPrefix(f, "origin=")
			u, err := hex.DecodeString(h)
			if !ok || err != nil || len(u) == 0 {
				return nil, Desktop, fmt.Errorf("a snapshot field this aries does not know: %q", f)
			}
			pinned, origin = true, string(u)
		}
	}
	p := BuiltinPolicy()
	if present {
		var err error
		if p, err = Load(rest); err != nil {
			return nil, m, fmt.Errorf("%s: %w", File, err)
		}
	}
	p.Origin, p.Pinned = origin, pinned
	return p, m, nil
}

// PinOrigin adds to a snapshot the url a push to origin goes to from
// the checkout whose top is top, as PushOrigin reads it now (or that
// none is trusted), so that the session's pushes are held to it
// whatever the configuration later says (docs/design/guard.md, As
// built: push to the origin). The url is hex-encoded: a snapshot's
// first line is fields split at spaces.
//
// previous is the session's snapshot as it was, or nil: when it pinned
// an origin, that pin is kept, so that taking the snapshot again in the
// same session (`aries prime --hook` run by hand) cannot pin an origin
// moved since.
func PinOrigin(snap []byte, top string, getenv func(string) string, previous []byte) []byte {
	line, rest, _ := bytes.Cut(snap, []byte("\n"))
	field, kept := pinField(previous)
	if !kept {
		field = "origin=-"
		if url, _ := PushOrigin(top, getenv); url != "" {
			field = "origin=" + hex.EncodeToString([]byte(url))
		}
	}
	out := append(append(append(append([]byte(nil), line...), ' '), field...), '\n')
	return append(out, rest...)
}

// pinField is the origin field of a snapshot's first line, when it has
// one ReadSnapshot reads.
func pinField(snap []byte) (string, bool) {
	line, _, _ := bytes.Cut(snap, []byte("\n"))
	fields, ok := strings.CutPrefix(string(line), snapshotMagic)
	if !ok {
		return "", false
	}
	for _, f := range strings.Fields(fields) {
		if h, ok := strings.CutPrefix(f, "origin="); ok {
			if _, err := hex.DecodeString(h); h == "-" || err == nil && h != "" {
				return f, true
			}
		}
	}
	return "", false
}

// SnapshotDir is where sessions' snapshots are kept, under aries's data
// directory, outside every worktree.
func SnapshotDir(dataDir string) string { return filepath.Join(dataDir, "guard") }

// SnapshotPath is the snapshot of the session with id session.
func SnapshotPath(dataDir, session string) (string, error) {
	if session == "" || len(session) > 128 || session[0] == '.' ||
		strings.Trim(session, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") != "" {
		return "", errors.New("the session id cannot name a snapshot")
	}
	return filepath.Join(SnapshotDir(dataDir), session+".yaml"), nil
}

// WriteSnapshot writes b to path, 0600 in a 0700 directory, whole or not
// at all.
func WriteSnapshot(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".snapshot-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// SnapshotAge is how long a Desktop session's snapshot is kept after it
// was last taken; a session resumed later takes it again at its start.
const SnapshotAge = 30 * 24 * time.Hour

// PruneSnapshots removes the snapshots under the data directory last
// written before cutoff, so that one per session does not pile up. The
// denial count is kept. A failure is ignored: pruning changes no answer.
func PruneSnapshots(dataDir string, cutoff time.Time) {
	dir := SnapshotDir(dataDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
