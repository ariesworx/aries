package dispatch

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// Config is how the loop paces and bounds itself. DefaultConfig holds
// the values the design and the memory `dispatch` give.
type Config struct {
	// Capacity is the capacity of the principal's run-slot lock
	// (RunsLock): how many runs, of all its dispatchers and sessions
	// together, at once (rule 1). Each principal has its own.
	Capacity int
	// Lease is the lock's hold and the claim's lease when the dispatcher
	// takes them; the run renews both while it lives.
	Lease time.Duration
	// Fallback is the timer that wakes the loop when nothing else has.
	Fallback time.Duration
	// BranchPoll is how often the default branch's ref is read.
	BranchPoll time.Duration
	// LockPoll is how often the loop reads the two locks while it holds
	// for the pause or for a slot: neither change is an event the watch
	// delivers. An idle loop with a free slot does not poll.
	LockPoll time.Duration
	// Tick is how often the loop looks at its runs and the stop file,
	// both on this machine.
	Tick time.Duration
	// Debounce is the least time between two wakes that inbox items and
	// events cause.
	Debounce time.Duration
	// RunLimit is a run's wall-clock limit; StopGrace how long an
	// interrupted run has before it is terminated.
	RunLimit  time.Duration
	StopGrace time.Duration
	// OpusCap is a UTC day's Opus output tokens past which nothing more
	// starts that day (rule 3).
	OpusCap int64
	// MaxFailures is how many CI failures in a row stop it.
	MaxFailures int
	// ReadyLimit is how many ready issues each wake reads and judges.
	// ready has no offset, so the whole backlog is one read: the default
	// is the server's cap on a ready answer, 500, so that no filter and
	// no long backlog hides an issue behind the first page.
	ReadyLimit int
	// Filter limits the run to some of the ready issues.
	Filter Filter
	// DryRun says what it would do and does none of it.
	DryRun bool
}

// DefaultConfig returns the design's values (dispatcher.md §5, §6, §14
// Q11).
func DefaultConfig() Config {
	return Config{
		Capacity:    4,
		Lease:       10 * time.Minute,
		Fallback:    20 * time.Minute,
		BranchPoll:  5 * time.Minute,
		LockPoll:    90 * time.Second,
		Tick:        2 * time.Second,
		Debounce:    10 * time.Second,
		RunLimit:    90 * time.Minute,
		StopGrace:   30 * time.Second,
		OpusCap:     1_300_000,
		MaxFailures: 2,
		ReadyLimit:  500,
	}
}

// The locks the dispatcher uses (dispatcher.md §5, §12).
const (
	// RunsLockPrefix begins the name of each principal's run-slot lock,
	// which RunsLock gives: it bounds the runs of one principal's
	// dispatchers and sessions together, not the project's.
	RunsLockPrefix = "dispatch/runs/"
	// PauseLock, while anyone holds it, starts nothing anywhere.
	PauseLock = "dispatch/pause"
	// RunsLockPattern is how the docs and messages name a run-slot lock.
	RunsLockPattern = RunsLockPrefix + "PRINCIPAL"
)

// maxLockName is the store's MaxLockName, the longest name a lock may
// have; a test holds the two equal, so that dispatch links nothing of
// the store.
const maxLockName = 59

// maxPrincipal is the longest principal name the store takes.
const maxPrincipal = 64

// hashLen is how many hex digits of a long principal's SHA-256 its run
// lock's name keeps.
const hashLen = 8

// RunsLock is the name of principal's run-slot lock: dispatch/runs/ and
// the principal, as whoami reports it. A principal too long for that to
// fit a lock's name keeps as much of itself as leaves room for a slash
// and the first 8 hex digits of its SHA-256, so that two long principals
// with one beginning still get locks of their own. The slash, which a
// lock's name may hold and a principal's never does, keeps a shortened
// name from being any principal's own. A principal the store would not
// take is refused.
func RunsLock(principal string) (string, error) {
	if !validPrincipal(principal) {
		return "", fmt.Errorf("dispatch: %q is not a principal's name: a lowercase letter, then up to %d of lowercase letters, digits and . _ -",
			principal, maxPrincipal-1)
	}
	if len(RunsLockPrefix)+len(principal) <= maxLockName {
		return RunsLockPrefix + principal, nil
	}
	keep := maxLockName - len(RunsLockPrefix) - 1 - hashLen
	return RunsLockPrefix + principal[:keep] + "/" + shortHash(principal), nil
}

// shortHash is the first hashLen hex digits of s's SHA-256.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:hashLen]
}

// validPrincipal reports whether s is a name the store gives a principal
// (store.PrincipalPattern): a lowercase letter, then up to 63 of
// lowercase letters, digits and . _ -.
func validPrincipal(s string) bool {
	if len(s) == 0 || len(s) > maxPrincipal || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// Wake sources: what woke the loop (dispatcher.md §3).
const (
	WakeStart  = "start"
	WakeInbox  = "inbox"
	WakeEvent  = "event"
	WakeResync = "resync"
	WakeExit   = "exit"
	WakeBranch = "branch"
	WakeLock   = "lock"
	WakeTimer  = "timer"
)

// How a run ended.
const (
	// OutcomeOK: the harness exited 0 with no error.
	OutcomeOK = "ok"
	// OutcomeFailed: it ended otherwise, for its own reasons.
	OutcomeFailed = "failed"
	// OutcomeAuth: it failed to authenticate, which stops the dispatcher.
	OutcomeAuth = "auth"
	// OutcomeRefused: the harness never started: the lock was full, or
	// aries failed before it.
	OutcomeRefused = "refused"
	// OutcomeTimeout: past its wall-clock limit, it was interrupted.
	OutcomeTimeout = "timeout"
	// OutcomeStopped: `aries dispatch stop --now` interrupted it.
	OutcomeStopped = "stopped"
	// OutcomeLost: found dead on restart, how it ended unknown.
	OutcomeLost = "lost"
	// OutcomeUnknown: an adopted run ended, how unknown.
	OutcomeUnknown = "unknown"
)

// Stop requests, as `aries dispatch stop` writes them.
const (
	// StopDrain starts nothing more and lets runs end.
	StopDrain = "drain"
	// StopNow also interrupts the runs.
	StopNow = "now"
)

// Harness and effort, as the brief: comment names them. Only Claude Code
// is driven (dispatcher.md §10).
const (
	HarnessClaudeCode = "claude-code"
	EffortDefault     = "default"
)

// KeyName is the name the API key is kept under in the credential store
// (internal/credential).
const KeyName = "anthropic-api-key"
