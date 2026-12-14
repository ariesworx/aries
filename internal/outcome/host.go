package outcome

import (
	"context"
	"time"

	"github.com/ariesworx/aries/internal/forge"
)

// Host is a forge as the capture reads it (docs/design/outcome-record.md
// §5, docs/design/forge.md): the changes (pull requests, merge requests)
// of an issue, and for one of them its commits, CI runs and review
// counts, in the forge's neutral types. forge/github's GitHub is the
// first implementation; another forge is another implementation, and
// the record does not change.
//
// Decision 67 holds: a host is read by the client with the person's or
// the machine's own credentials, never by ariesd.
type Host interface {
	// Name is the host's name in a record's change and ci: "github".
	Name() string
	// Changes returns the changes whose branch is one of branches or is
	// the issue's by name (gitx.BranchFor), oldest first.
	Changes(ctx context.Context, issue string, branches []string) ([]Change, error)
	// Closed returns the changes closed without a merge since then, for
	// the capture of pr-closed outcomes over a window.
	Closed(ctx context.Context, since time.Time) ([]Change, error)
	// Detail reads one change's commits, runs and reviews, and fetches
	// its commits into the repository so that git can merge them.
	Detail(ctx context.Context, c Change) (Detail, error)
}

// Change is a pull request or its host's equivalent. Merged and Closed
// are zero while it is open; a change merged is also closed, and its
// State is forge.Closed only when it closed without a merge.
type Change = forge.Change

// Detail is what a host says of one change.
type Detail = forge.Detail

// Commit is one commit of a change: its parents, first parent first, and
// its committer's time.
type Commit = forge.Commit

// Run is one attempt of one workflow on one commit.
type Run = forge.CIRun

// Conclusions a host maps its runs' results to.
const (
	Pass      = forge.Pass      // succeeded, or was skipped or neutral
	Fail      = forge.Fail      // failed
	Cancelled = forge.Cancelled // cancelled, by a person or by a newer push
	Infra     = forge.Infra     // timed out, or never started
	Pending   = forge.Pending   // not finished
)
