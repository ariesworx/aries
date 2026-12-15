package dispatch

import "fmt"

// What holds every start (dispatcher.md §6, §12).
const (
	HoldStop        = "stop"
	HoldAuth        = "auth"
	HoldFailures    = "ci-failures"
	HoldBudget      = "budget"
	HoldPause       = "pause"
	HoldSlots       = "slots"
	HoldUnreachable = "unreachable"
	HoldForge       = "forge"
	// HoldOrigin is a wake whose pin could not be read from origin's
	// server: no run starts from a local ref instead.
	HoldOrigin = "origin"
)

// lasting are the holds that stop the dispatcher until a person acts or
// the day turns, logged once as a stop; the rest are logged at each wake.
var lasting = map[string]bool{HoldStop: true, HoldAuth: true, HoldFailures: true, HoldBudget: true}

// Inputs are what Hold reads besides the state: the stop asked for; why
// the forge could not be reached in this wake ("" when it answered or
// was not asked) and whether it refused gh's sign-in; the pause lock;
// the day's Opus output so far; and the free slots.
type Inputs struct {
	Stop       string
	Forge      string
	ForgeAuth  bool
	Paused     bool
	OpusOutput int64
	Free       int
}

// Hold returns what holds starting, the most lasting first, and says why;
// "" when a run may start.
func Hold(cfg Config, s *State, in Inputs) (rule, why string) {
	switch {
	case in.Stop != "":
		return HoldStop, "aries dispatch stop asked it to start nothing more"
	case s.Stopped == HoldAuth:
		return HoldAuth, "a run failed to authenticate, and every later one would; check the API key, then run again with --clear"
	case s.Failures >= cfg.MaxFailures:
		return HoldFailures, fmt.Sprintf("%d CI failures in a row on PRs its runs opened; look at them, then run again with --clear", s.Failures)
	case in.OpusOutput >= cfg.OpusCap:
		return HoldBudget, fmt.Sprintf("today's capped output (Opus and the labels marked capped) is %d tokens, at or past the cap of %d (UTC day)", in.OpusOutput, cfg.OpusCap)
	case in.Forge != "" && in.ForgeAuth:
		return HoldForge, "the forge refused gh's sign-in (" + in.Forge + "); run `gh auth status` and sign gh in; not a CI failure or the model's key, and starts resume by themselves once gh is signed in"
	case in.Forge != "":
		return HoldForge, "the forge could not be reached (" + in.Forge + "); not a CI failure, and starts resume by themselves once it answers"
	case in.Paused:
		return HoldPause, "the lock " + PauseLock + " is held"
	case in.Free <= 0:
		return HoldSlots, "no slot of its principal's run lock, " + RunsLockPattern + ", is free"
	}
	return "", ""
}

// RecordCI counts a CI result of a PR its runs opened: a failure adds one,
// a pass resets the count. It reports whether this result tripped the
// stop.
func RecordCI(cfg Config, s *State, pass bool) (tripped bool) {
	if pass {
		s.Failures = 0
		return false
	}
	s.Failures++
	return s.Failures == cfg.MaxFailures
}

// Counted reports whether another of the runs already counted the CI result
// of r's PR at r's commit. Two runs on one branch share a PR: the lost run
// and its replacement read the same checks, and that is one result.
func (s *State) Counted(r *Run) bool {
	for _, o := range s.Runs {
		if o != r && o.CI != "" && o.PR == r.PR && o.Head == r.Head {
			return true
		}
	}
	return false
}

// RecordExit counts how a run ended: an auth failure stops the
// dispatcher at once; nothing else that ends a run is a CI failure.
func RecordExit(s *State, outcome string) {
	if outcome == OutcomeAuth {
		s.Stopped = HoldAuth
	}
}
