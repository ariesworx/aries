package proto

import "time"

// Landed, defined once (docs/concepts.md, Glossary; design
// domain-review.md §8 question 5). An issue landed when a close of it
// gave the reason ReasonLanded, which the closing pass of a required
// check records, or when its landed check had passed by the time of
// that close: an issue closed by hand after its change merged landed
// too. aries cost's group by outcome (internal/store) and the outcome
// record (internal/outcome) both decide by Landed.
const (
	// CheckLanded is the check a merged commit's issue passes, reported
	// by aries land or a CI job.
	CheckLanded = "landed"
	// ReasonLanded is the close reason of the closing pass that follows
	// a required check's pass.
	ReasonLanded = "landed"
)

// StaleReportAfter is how long a required check may go unreported while
// issues handed off wait for it before dates calls it stale
// (DatesResult.Stale) and prime says so: whatever reports it (aries land
// for landed, a CI job) has probably stopped. The one place it is set.
const StaleReportAfter = 24 * time.Hour

// HandedOffWarning is the one line a client gives on starting an issue
// whose last handoff, h, has state done: its work may be finished and
// only waiting to land. Empty for any other handoff, or none.
func HandedOffWarning(h *Handoff) string {
	if h == nil || h.State != "done" {
		return ""
	}
	return "its last handoff, " + h.CreatedAt.UTC().Format("2006-01-02T15:04Z") +
		", was done: its work may be finished and only waiting to land; check its pull request before redoing it"
}

// Landed reports whether a close at t that gave reason was a landing:
// reason is ReasonLanded, or passed, when the issue's landed check
// passed (zero if it has not), is not after t. A check that passed
// after the close does not make that close a landing.
func Landed(reason string, passed, t time.Time) bool {
	return reason == ReasonLanded || !passed.IsZero() && !passed.After(t)
}

// LandedAt is when the landed check among checks, an issue's ci gates,
// passed; zero if none has.
func LandedAt(checks []Gate) time.Time {
	for _, g := range checks {
		if g.Check == CheckLanded && g.Outcome == "passed" && g.At != nil {
			return *g.At
		}
	}
	return time.Time{}
}
