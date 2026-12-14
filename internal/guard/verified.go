package guard

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// verifiedMagic begins a verified copy's first line.
const verifiedMagic = "# aries guard verified 1 "

// Verified is the copy of the policy file a session's start read from
// origin's server, kept for the next start that cannot reach origin: a
// first line saying when, from which commit and whether that commit had
// a policy file, then the file's bytes (docs/design/guard.md, As built:
// the snapshot read from origin).
func Verified(at time.Time, commit string, policy []byte, present bool) []byte {
	state := "none"
	if present {
		state = "present"
	} else {
		policy = nil
	}
	line := verifiedMagic + "at=" + at.UTC().Format(time.RFC3339) + " commit=" + commit + " policy=" + state + "\n"
	return append([]byte(line), policy...)
}

// ReadVerified reads a verified copy: the policy file's bytes, whether
// origin had one, and when it was read.
func ReadVerified(b []byte) (policy []byte, present bool, at time.Time, err error) {
	line, rest, _ := bytes.Cut(b, []byte("\n"))
	fields, ok := strings.CutPrefix(string(line), verifiedMagic)
	if !ok {
		return nil, false, time.Time{}, errors.New("not a verified copy of this aries's")
	}
	var seen bool
	for _, f := range strings.Fields(fields) {
		k, v, _ := strings.Cut(f, "=")
		switch {
		case k == "at":
			if at, err = time.Parse(time.RFC3339, v); err != nil {
				return nil, false, time.Time{}, fmt.Errorf("a verified copy's time: %w", err)
			}
		case k == "commit":
		case f == "policy=present":
			present, seen = true, true
		case f == "policy=none":
			seen = true
		default:
			return nil, false, time.Time{}, fmt.Errorf("a verified copy's field this aries does not know: %q", f)
		}
	}
	if at.IsZero() || !seen {
		return nil, false, time.Time{}, errors.New("a verified copy without its time or policy")
	}
	if !present {
		rest = nil
	}
	return rest, present, at, nil
}

// VerifiedPath is where the copy verified from origin for the checkout
// whose top is top is kept: under the snapshots' directory, which no
// call may write (§4), named for the repository's common git directory,
// so that every worktree of one checkout shares it. ok is false where
// top has no git directory.
func VerifiedPath(dataDir, top string) (path string, ok bool) {
	common, ok := commonDir(top)
	if !ok {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(common); err == nil {
		common = resolved
	}
	sum := sha256.Sum256([]byte(common))
	return filepath.Join(SnapshotDir(dataDir), "origin", hex.EncodeToString(sum[:16])+".yaml"), true
}
