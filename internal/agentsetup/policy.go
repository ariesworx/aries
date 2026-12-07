package agentsetup

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/ariesworx/aries/internal/guard"
)

// PolicyState is what a repository has of the guard's policy file,
// .aries/guard.yaml (docs/design/guard.md §4).
type PolicyState int

// States of the policy file.
const (
	PolicyPresent    PolicyState = iota // a file is there
	PolicyAbsent                        // no file: the guard has its built-in denies alone
	PolicyUnreadable                    // something is there that cannot be read as a file
)

func (s PolicyState) String() string {
	return [...]string{"present", "absent", "unreadable"}[s]
}

// GuardPolicyState reports whether the repository whose top is root has a
// guard policy file. It reads the person's checkout, as setup does for the
// coarse copy of the policy; a session reads a snapshot of the default
// branch's instead (docs/design/guard.md §8). Whether the file loads is
// the guard's to say (guard.Load). The error is the one that made it
// unreadable.
func GuardPolicyState(root string) (PolicyState, error) {
	_, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(guard.File))) //nolint:gosec // the repository's own policy file
	switch {
	case err == nil:
		return PolicyPresent, nil
	case errors.Is(err, os.ErrNotExist):
		return PolicyAbsent, nil
	}
	return PolicyUnreadable, err
}

// Finding is what setup says of the state: the message and the fix, each a
// line of its own with no newline, for a missing file; ok is false for
// a state that is no finding. An unreadable file is no finding here: the
// error that GuardPolicyState returns is what setup refuses with.
func (s PolicyState) Finding() (msg, fix string, ok bool) {
	if s != PolicyAbsent {
		return "", "", false
	}
	return guard.File + " is missing, so the guard runs on its built-in denies alone (merges, gh api, force pushes, pushes to main, git identity overrides) " +
			"and makes no decision on a command it cannot read (eval, source, sh with a here-document, $CMD, a function body): Claude Code's own rules decide those",
		"add " + guard.File + " to the default branch (docs/design/guard.md §4 has a starting file, and docs/agents.md, The guard, says what each part does), " +
			"check it with aries guard --check, then merge it: sessions read the default branch's copy, taken at their start",
		true
}
