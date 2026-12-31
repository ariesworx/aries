package offline

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// The once-a-day record of the key exchange warning (docs/design/pqc.md
// §5.3, the maintainer's option C): an ordinary `aries` command warns on
// stderr of a server whose key exchange is not post-quantum at most once
// a day for each server; doctor and prime say it every time, and `aries
// mcp` once a session, from no record.
const (
	// kexWarnFile is the record, at the top of the data directory.
	kexWarnFile = "kex-warned.json"
	// kexWarnVersion is its format's version; a file of another is read
	// as empty, so the warning is shown again.
	kexWarnVersion = 1
	// maxKexWarned bounds the servers it remembers (rule 18); past it,
	// the one warned of longest ago goes.
	maxKexWarned = 32
	// KexWarnEvery is how often, at most, a server is warned of.
	KexWarnEvery = 24 * time.Hour
)

// kexWarned is the record: when each server, by a hash of where the
// config says it is, was last warned of. It holds no host's text.
type kexWarned struct {
	V  int                  `json:"v"`
	At map[string]time.Time `json:"at"`
}

// KexWarnDue reports whether the warning of server, where the config
// says it is, is due at now under root, the data directory ([DataDir]),
// and records now as its time when it is. A record that cannot be read
// or a directory that is not the user's own ([private]) says it is due,
// so the warning is never lost to the record; a record that cannot be
// written is not an error, and the warning is shown again the next time.
func KexWarnDue(root, server string, now time.Time) bool {
	if root == "" || private(root) != nil {
		return true
	}
	key := hashed("kex", server)
	path := filepath.Join(root, kexWarnFile)
	var w kexWarned
	if b, err := os.ReadFile(path); err == nil { //nolint:gosec // aries's own file, in a directory checked to be the user's
		if json.Unmarshal(b, &w) != nil || w.V != kexWarnVersion {
			w = kexWarned{}
		}
	}
	if at, ok := w.At[key]; ok && now.Sub(at) < KexWarnEvery && !at.After(now) {
		return false
	}
	if w.At == nil {
		w = kexWarned{V: kexWarnVersion, At: map[string]time.Time{}}
	}
	w.At[key] = now
	for len(w.At) > maxKexWarned {
		oldest := ""
		for k, at := range w.At {
			if oldest == "" || at.Before(w.At[oldest]) {
				oldest = k
			}
		}
		delete(w.At, oldest)
	}
	_ = writeKexWarned(root, path, w)
	return true
}

// writeKexWarned writes w to path through a temporary file, after
// making root, 0700, when it is not there and checking it is the user's.
func writeKexWarned(root, path string, w kexWarned) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	if err := private(root); err != nil {
		return err
	}
	b, err := json.Marshal(w)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(root, kexWarnFile+"-*.tmp") // mode 0600
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
