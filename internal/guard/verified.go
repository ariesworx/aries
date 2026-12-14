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
// origin's server at url, kept for the next start that cannot reach
// origin: a first line saying from which url (hex-encoded, as a
// snapshot's pin is), when, from which commit and whether that commit
// had a policy file, then the file's bytes (docs/design/guard.md, As
// built: the snapshot read from origin).
func Verified(at time.Time, url, commit string, policy []byte, present bool) []byte {
	state := "none"
	if present {
		state = "present"
	} else {
		policy = nil
	}
	line := verifiedMagic + "url=" + hex.EncodeToString([]byte(url)) + " at=" + at.UTC().Format(time.RFC3339) +
		" commit=" + commit + " policy=" + state + "\n"
	return append([]byte(line), policy...)
}

// ReadVerified reads a verified copy read from origin at url: the
// policy file's bytes, whether origin had one, and when it was read. A
// copy read from another url is refused: the checkout's origin is not
// the one it was verified from.
func ReadVerified(b []byte, url string) (policy []byte, present bool, at time.Time, err error) {
	line, rest, _ := bytes.Cut(b, []byte("\n"))
	fields, ok := strings.CutPrefix(string(line), verifiedMagic)
	if !ok {
		return nil, false, time.Time{}, errors.New("not a verified copy of this aries's")
	}
	var seen, sameURL bool
	for _, f := range strings.Fields(fields) {
		k, v, _ := strings.Cut(f, "=")
		switch {
		case k == "url":
			u, err := hex.DecodeString(v)
			if err != nil {
				return nil, false, time.Time{}, fmt.Errorf("a verified copy's url: %w", err)
			}
			sameURL = string(u) == url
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
	if !sameURL {
		return nil, false, time.Time{}, errors.New("a verified copy read from another origin")
	}
	if !present {
		rest = nil
	}
	return rest, present, at, nil
}

// RefusedPolicy is the policy file of a session whose git configuration
// ReadOrigin refuses (docs/design/guard.md, As built: the snapshot read
// from origin): over the built-in denies, it denies every write to a
// file in the checkout, by the file tools, a redirect, cp, mv, rm or
// touch (path **), and every git push, until a person repairs the
// setting the session's first line names and starts a new session.
// Reading, building and testing stay as the built-in rules leave them.
func RefusedPolicy() []byte {
	const fix = "the checkout's git configuration is not one the guard trusts, so this session may not write or push: " +
		"say in your handoff which setting the session's first line named, for a person to repair"
	return []byte("version: 1\ndeny:\n" +
		"  - path: [\"**\"]\n    fix: \"" + fix + "\"\n" +
		"  - run: git push\n    fix: \"" + fix + "\"\n")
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
