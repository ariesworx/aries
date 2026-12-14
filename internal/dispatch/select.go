package dispatch

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/modellabels"
	"github.com/ariesworx/aries/internal/proto"
)

// Action is what a wake does with a ready issue.
type Action string

const (
	// ActStart starts a run on it (or, in a dry run, would).
	ActStart Action = "start"
	// ActSkip passes it over, by Rule.
	ActSkip Action = "skip"
	// ActQueue would start it, but no slot is free.
	ActQueue Action = "queue"
)

// Decision is what a wake does with one issue, and why.
type Decision struct {
	Action Action
	Issue  string
	// Model is the run's model, for a start or a queue.
	Model string
	// Rule names what skipped or queued it; Why says it for a person, in
	// the dispatcher's words, never the issue's.
	Rule string
	Why  string
}

// The rules that skip or queue an issue (dispatcher.md §4; the memory
// `dispatch`, rules 1 and 2).
const (
	RuleRunning        = "running"
	RuleNotOpen        = "not-open"
	RuleEpic           = "epic"
	RuleHuman          = "human"
	RuleWaiting        = "waiting:maintainer"
	RuleHandedOff      = "handed-off"
	RuleAwaitingReview = "awaiting-review"
	RulePRState        = "pr-state"
	RuleBlocked        = "blocked"
	RuleSigning        = "release-signing"
	RuleClaimed        = "claimed"
	RuleModels         = "models"
	RuleNoModel        = "no-model"
	RuleUnknownModel   = "unknown-model"
	RuleOnlyModels     = "only-models"
	RuleOnlyLabels     = "only-labels"
	RuleFailedBefore   = "failed-before"
	RuleUnreadable     = "unreadable"
	RuleForge          = "forge"
	RuleHeld           = "held"
	RuleSlots          = "slots"
	RuleLaunch         = "launch"
)

// why says each rule for a person.
var why = map[string]string{
	RuleRunning:        "one of this dispatcher's runs works it",
	RuleNotOpen:        "it is not open",
	RuleEpic:           "an epic is planned by a person, not run",
	RuleHuman:          "labeled human: a person's to do",
	RuleWaiting:        "labeled waiting:maintainer: it waits on the maintainer's answers",
	RuleHandedOff:      "its last handoff is done: it waits on review or landing",
	RuleAwaitingReview: "its last handoff left a PR open on its branch: it waits on review",
	RulePRState:        "the forge gave its branch's PR no state this aries knows; upgrade aries",
	RuleBlocked:        "its last handoff is blocked and nothing has changed on the issue since",
	RuleSigning:        "it names release signing, which agents never touch (rule 3)",
	RuleClaimed:        "another session holds its claim",
	RuleModels:         "it has more than one model label; a person picks one",
	RuleNoModel:        "it has no model label (model:NAME, a name in " + modellabels.File + " or the built-in haiku, sonnet or opus); a person labels it",
	RuleUnknownModel:   "it has a model label that is not in " + modellabels.File + " (or the built-in haiku, sonnet and opus without it); a person adds the label there by pull request, or relabels the issue",
	RuleOnlyModels:     "its model is not one of --models",
	RuleOnlyLabels:     "it lacks a label --labels requires",
	RuleFailedBefore:   "a run of this dispatcher on it failed or was stopped; a person looks first",
	RuleUnreadable:     "show failed, so it could not be judged",
	RuleForge:          "the forge could not be reached to read its PR",
	RuleHeld:           "another session claimed it first",
	RuleSlots:          "no slot of its principal's run lock, " + RunsLockPattern + ", is free",
	RuleLaunch:         "the run could not be started",
}

// The model labels, their models and harnesses are the project's table,
// .aries/models.yaml, or the built-in one (internal/modellabels; design
// §4, As built: model labels). A Decision names the label's name; a run
// is started with the table's full model id, which its brief records, so
// that the record names what ran, not what a name meant that day
// (aries-pk72yzeh).

// labelModels sorts an issue's model labels: the names of those the
// table has, each once, and whether any it does not have.
func labelModels(labels []string, tb *modellabels.Table) (found []string, unknown bool) {
	for _, l := range labels {
		m, known, isModel := tb.Lookup(l)
		switch {
		case !isModel:
		case !known:
			unknown = true
		case !slices.Contains(found, m.Name):
			found = append(found, m.Name)
		}
	}
	return found, unknown
}

// signing are the words that tie an issue to release signing, which holds
// it for a person rather than guessing (dispatcher.md §4). They are paths
// as AGENTS.md rule 3 names them: a bare file name such as keys.go would
// also catch internal/server/keys.go, which is not signing. internal/release
// covers internal/release/keys.go.
var signing = []string{"internal/release", "release signing", "release workflow", ".github/workflows/release.yml"}

// Judge applies the picking rules to one ready issue: the first rule that
// fits skips it; an issue no rule skips is started with the model its
// label names in tb (nil is the built-in table). running reports whether
// one of the dispatcher's runs works an issue; pr is the pull request on
// its last handoff's branch, nil when it has none or none was read. It
// reads nothing but its arguments.
func Judge(sr proto.ShowResult, tb *modellabels.Table, running func(id string) bool, pr *PR, now time.Time) Decision {
	is := sr.Issue
	skip := func(rule string) Decision {
		return Decision{Action: ActSkip, Issue: is.ID, Rule: rule, Why: why[rule]}
	}
	switch {
	case running(is.ID):
		return skip(RuleRunning)
	case is.Status != "open":
		return skip(RuleNotOpen)
	case is.Type == "epic":
		return skip(RuleEpic)
	case slices.Contains(is.Labels, "human"):
		return skip(RuleHuman)
	case slices.Contains(is.Labels, "waiting:maintainer"):
		return skip(RuleWaiting)
	case sr.Handoff != nil && sr.Handoff.State == "done":
		return skip(RuleHandedOff)
	case sr.Handoff != nil && waitsOnReview(sr.Handoff, pr):
		return skip(RuleAwaitingReview)
	case sr.Handoff != nil && handedOver(sr.Handoff) && pr != nil && pr.State == "":
		// The PR may still be open: never start a run beside it.
		d := skip(RulePRState)
		d.Why = fmt.Sprintf("the forge gave PR %d no state this aries knows; upgrade aries", pr.Number)
		return d
	case sr.Handoff != nil && sr.Handoff.State == "blocked" && !is.UpdatedAt.After(sr.Handoff.CreatedAt):
		return skip(RuleBlocked)
	case namesSigning(is):
		return skip(RuleSigning)
	case sr.Claim != nil && sr.Claim.ExpiresAt.After(now):
		return skip(RuleClaimed)
	}
	found, unknown := labelModels(is.Labels, tb)
	switch {
	case unknown:
		return skip(RuleUnknownModel)
	case len(found) == 0:
		return skip(RuleNoModel)
	case len(found) == 1:
		return Decision{Action: ActStart, Issue: is.ID, Model: found[0]}
	}
	return skip(RuleModels)
}

// namesSigning reports whether the issue's text names release signing.
func namesSigning(is proto.Issue) bool {
	text := strings.ToLower(strings.Join([]string{is.Title, is.Body, is.Design, is.Acceptance, is.Notes}, "\n"))
	for _, w := range signing {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// waitsOnReview reports whether a partial or blocked handoff left a PR
// open on its branch: the work is done and waits on a person, so a second
// session would only repeat it. A merged or closed PR releases the issue.
// The handoff's text is never read.
func waitsOnReview(h *proto.Handoff, pr *PR) bool {
	return handedOver(h) && pr != nil && pr.State == forge.Open
}

// handedOver reports whether a handoff is partial or blocked: the ones
// whose branch's PR is read.
func handedOver(h *proto.Handoff) bool { return h.State == "partial" || h.State == "blocked" }
