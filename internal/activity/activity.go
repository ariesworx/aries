// Package activity is a harness session's heartbeat on this machine: an
// empty file in aries's data directory whose modification time is the
// last time the session was seen at work (docs/design/idle-claims.md).
// The Claude Code hooks aries installs touch it, the guard's PreToolUse
// before each shell command or file edit and the usage hook at the end
// of each turn; `aries mcp` reads it to decide whether its session is
// still at work, and stops renewing its claims once the session has
// been idle for the server's mcp_idle.
//
// Nothing here fails its caller: a heartbeat that cannot be written is
// skipped, and one that cannot be read is not there. It imports the
// standard library alone and opens no connection, since the guard's
// hook runs it before every call it decides.
package activity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Dir is the directory under the data directory that holds the
// heartbeats.
func Dir(dataDir string) string { return filepath.Join(dataDir, "activity") }

// Path is the heartbeat of the session with id session. An id that is
// empty, longer than 128 bytes, starts with a dot or holds anything but
// letters, digits, '.', '_' and '-' names none.
func Path(dataDir, session string) (string, error) {
	if dataDir == "" {
		return "", errors.New("no data directory")
	}
	if session == "" || len(session) > 128 || session[0] == '.' ||
		strings.Trim(session, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") != "" {
		return "", errors.New("the session id cannot name a heartbeat")
	}
	return filepath.Join(Dir(dataDir), session), nil
}

// Touch records that session was at work at now: it creates the
// heartbeat, 0600 in a 0700 directory, or sets its time. It refuses a
// heartbeat that is not a regular file, a symbolic link above all, and
// sets nothing then. A failure is returned for tests and ignored by
// every caller.
func Touch(dataDir, session string, now time.Time) error {
	p, err := Path(dataDir, session)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // aries's own data directory
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	case err != nil:
		return err
	case !fi.Mode().IsRegular():
		return errors.New("the heartbeat is not a regular file")
	}
	return os.Chtimes(p, now, now)
}

// Last is when session was last at work, and false when it has no
// heartbeat, or one that is not a regular file.
func Last(dataDir, session string) (time.Time, bool) {
	p, err := Path(dataDir, session)
	if err != nil {
		return time.Time{}, false
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

// Age is how long a heartbeat is kept after it was last touched. A
// session idle that long renews nothing whether or not it is there.
const Age = 7 * 24 * time.Hour

// Prune removes the heartbeats last touched before cutoff, so that one
// per session does not pile up. A failure is ignored.
func Prune(dataDir string, cutoff time.Time) {
	dir := Dir(dataDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
