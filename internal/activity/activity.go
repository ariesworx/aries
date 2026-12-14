// Package activity is a harness session's heartbeat on this machine: an
// empty file in aries's data directory whose modification time is the
// last time the session was seen at work (docs/design/idle-claims.md).
// Claude Code's guard hook creates and touches it before each shell
// command or file edit, and the usage hook touches one already there at
// the end of each turn; `aries mcp` reads it to decide whether its
// session is still at work, and stops renewing its claims once the
// session has been idle for the server's mcp_idle.
//
// Nothing here fails its caller: a heartbeat that cannot be written is
// skipped, and one that cannot be read is not there. Its callers check
// that the data directory and this one are the user's alone before they
// touch or read a heartbeat. It imports the standard library alone and
// opens no connection, since the guard's hook runs it before every call
// it decides.
package activity

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Dir is the directory under the data directory that holds the
// heartbeats.
func Dir(dataDir string) string { return filepath.Join(dataDir, "activity") }

// Path is the heartbeat of the session with id session. An id that is
// empty, longer than 128 bytes, starts with a dot, holds anything but
// letters, digits, '.', '_' and '-', or is a name Windows keeps for a
// device (CON, NUL, COM1 and the like, with or without an extension)
// names none.
func Path(dataDir, session string) (string, error) {
	if dataDir == "" {
		return "", errors.New("no data directory")
	}
	if session == "" || len(session) > 128 || session[0] == '.' ||
		strings.Trim(session, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") != "" ||
		device(session) {
		return "", errors.New("the session id cannot name a heartbeat")
	}
	return filepath.Join(Dir(dataDir), session), nil
}

// device says whether name, up to its first dot, is a name Windows keeps
// for a device whatever the directory. It is refused on every system,
// so a session id names the same file everywhere.
func device(name string) bool {
	base, _, _ := strings.Cut(strings.ToUpper(name), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		return base[3] >= '0' && base[3] <= '9'
	}
	return false
}

// Touch records that session was at work at now: it creates the
// heartbeat, 0600 in a 0700 directory, or sets its time. The guard's
// hook calls it: a session the guard sees is one whose every shell
// command and file edit marks it at work.
func Touch(dataDir, session string, now time.Time) error {
	return touch(dataDir, session, now, true)
}

// Mark sets the time of a heartbeat already there and creates none. The
// end of a turn calls it: without the guard, a session's commands mark
// nothing, so a heartbeat the end of a turn made would hold the session
// to a window that a long turn of commands could outlast.
func Mark(dataDir, session string, now time.Time) error {
	return touch(dataDir, session, now, false)
}

// touch sets the heartbeat's time, creating it when create is set. It
// refuses a heartbeat that is not a regular file, a symbolic link above
// all, or that others may write, and sets nothing then. A failure is
// returned for tests and ignored by every caller.
func touch(dataDir, session string, now time.Time, create bool) error {
	p, err := Path(dataDir, session)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, os.ErrNotExist) && create:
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
	case !fit(fi):
		return errors.New("the heartbeat is not a regular file of the user's alone")
	}
	return os.Chtimes(p, now, now)
}

// fit says whether fi is a heartbeat aries could have made: a regular
// file that nobody but its owner may write. The directory, which the
// caller checks is the user's alone, says whose it is.
func fit(fi os.FileInfo) bool {
	return fi.Mode().IsRegular() && (runtime.GOOS == "windows" || fi.Mode().Perm()&0o022 == 0)
}

// Last is when session was last at work, and false when it has no
// heartbeat, or one that is not a regular file of the user's alone. A
// time after now, from a clock stepped back or a file set ahead, is
// taken as now: never later, so a window measured from it is never
// longer than one measured from a touch now.
func Last(dataDir, session string, now time.Time) (time.Time, bool) {
	p, err := Path(dataDir, session)
	if err != nil {
		return time.Time{}, false
	}
	fi, err := os.Lstat(p)
	if err != nil || !fit(fi) {
		return time.Time{}, false
	}
	if t := fi.ModTime(); t.Before(now) {
		return t, true
	}
	return now, true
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
