package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ariesworx/aries/internal/client"
)

// Cursor is where a project's log was delivered to: the log's epoch and
// the last seq the adapter took under it. The zero Cursor is a log not
// read yet.
type Cursor struct {
	Epoch string `json:"epoch"`
	Seq   int64  `json:"seq"`
}

// cursorVersion is the file's version, so that a later one can be told
// apart and refused rather than misread.
const cursorVersion = 1

// cursorFile is a cursor as it is kept.
type cursorFile struct {
	V int `json:"v"`
	Cursor
}

// Cursors keeps each project's cursor in a file of its own,
// DIR/cursors/PROJECT.json, mode 0600, in a directory that is the
// relay's user's alone (0700, checked as the outbox's is). A write goes
// to a temporary file that is synced and renamed over the last, so a
// crash leaves the last cursor or the new one, never a part of either.
type Cursors struct {
	dir string
}

// OpenCursors checks dataDir and makes its cursors directory.
func OpenCursors(dataDir string) (*Cursors, error) {
	dir := filepath.Join(dataDir, "cursors")
	if err := private(dataDir, dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("relay: make the cursors' directory: %w; fix: give data_dir: a directory the relay's user can write", err)
	}
	// What MkdirAll found there, made by someone else meanwhile.
	if err := private(dataDir, dir); err != nil {
		return nil, err
	}
	return &Cursors{dir: dir}, nil
}

// private refuses dirs that are there and are not the relay's user's
// alone: owned by another, or open to the group or others, as the
// outbox's directories are checked (internal/offline). It changes no
// mode. A directory not there yet passes: the relay makes it 0700. On
// Windows, whose ownership is in ACLs, nothing is checked.
func private(dirs ...string) error {
	for _, dir := range dirs {
		st, err := os.Stat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		why := ""
		switch {
		case err != nil:
			why = fmt.Sprintf("cannot be read: %v", errors.Unwrap(err))
		case !st.IsDir():
			why = "is not a directory"
		case !client.OwnedByUser(st):
			why = "belongs to another user"
		case runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0:
			why = fmt.Sprintf("can be read or written by other users (mode %04o)", st.Mode().Perm())
		}
		if why != "" {
			return fmt.Errorf("relay: data_dir: %q %s; fix: if it is the relay's, chmod 700 it; otherwise set data_dir: to a directory of the relay's user's own", dir, why)
		}
	}
	return nil
}

func (c *Cursors) path(project string) string { return filepath.Join(c.dir, project+".json") }

// Load returns project's cursor, the zero Cursor when it has none. A
// file that does not parse, or of another version, is refused: guessing
// a position would skip or replay part of a log.
func (c *Cursors) Load(project string) (Cursor, error) {
	b, err := os.ReadFile(c.path(project))
	if errors.Is(err, fs.ErrNotExist) {
		return Cursor{}, nil
	}
	if err != nil {
		return Cursor{}, fmt.Errorf("relay: read the cursor of %s: %w", project, err)
	}
	var f cursorFile
	if err := json.Unmarshal(b, &f); err != nil || f.V != cursorVersion || f.Seq < 0 {
		return Cursor{}, fmt.Errorf("relay: the cursor of %s, %s, is not one this relay wrote; fix: restore it, or remove it to deliver the log from its first seq", project, c.path(project))
	}
	return f.Cursor, nil
}

// Save makes cur project's cursor.
func (c *Cursors) Save(project string, cur Cursor) error {
	b, err := json.Marshal(cursorFile{V: cursorVersion, Cursor: cur})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(c.dir, "."+project+".*.tmp")
	if err != nil {
		return fmt.Errorf("relay: write the cursor of %s: %w", project, err)
	}
	tmp := f.Name()
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, c.path(project))
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("relay: write the cursor of %s: %w", project, err)
	}
	return syncDir(c.dir)
}

// syncDir syncs dir, so that a rename in it survives a crash. Where a
// directory cannot be synced (Windows), the rename is what there is.
func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // the relay's own directory
	if err != nil {
		return nil //nolint:nilerr // nothing to sync on a system that cannot open one
	}
	defer d.Close() //nolint:errcheck // read only
	// A failed sync is ignored: the rename is then lost only to a crash
	// in the next moments, which leaves the previous cursor, and the
	// cost is a page delivered again, never one skipped.
	_ = d.Sync()
	return nil
}
