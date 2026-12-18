package forge

import (
	"context"
	"time"
)

// Forge is a forge as aries reads it (docs/design/forge.md): its changes
// (pull requests, merge requests), their required checks and files, and
// for one change its commits, CI runs and review counts. Every type it
// returns is the forge's neutral form; a host's own words (GitHub's
// MERGEABLE, its check buckets, its merge_group event) stay in the
// package that implements it, [github.com/ariesworx/aries/internal/forge/github]
// for GitHub. Each consumer (internal/merges, internal/dispatch,
// internal/outcome) declares the few methods it reads, so that its
// tests' fakes stay small; an implementation satisfies them all.
//
// Decision 67 holds: a forge is read by the client with the person's or
// the machine's own credentials, never by ariesd, and aries passes none
// of them. A forge that could not be reached is an *Unavailable.
type Forge interface {
	// Name is the forge's kind, as a record names its host: "github".
	Name() string
	// Open lists the open changes, oldest first, with what a list
	// gives: their fields, labels, commit messages and changed paths.
	Open(ctx context.Context) ([]Change, error)
	// Change returns the latest change whose head is branch, with all
	// of its checks on its head commit, or nil when it has none.
	Change(ctx context.Context, branch string) (*Change, error)
	// Required returns change n's required checks on its head commit;
	// none is an empty list.
	Required(ctx context.Context, n int) ([]Check, error)
	// Files returns change n's changed files against its base.
	Files(ctx context.Context, n int) ([]File, error)
	// Changes returns the changes whose branch is one of branches or is
	// the issue's by name (gitx.BranchFor), oldest first.
	Changes(ctx context.Context, issue string, branches []string) ([]Change, error)
	// Closed returns the changes closed without a merge since then.
	Closed(ctx context.Context, since time.Time) ([]Change, error)
	// Detail reads one change's commits, runs and reviews, and fetches
	// its commits into the repository so that git can merge them.
	Detail(ctx context.Context, c Change) (Detail, error)
}

// MaxOpen is the most open changes one Open returns: a list that
// reaches it may have left some out. Which ones depends on the forge's
// order: GitHub's list gives the newest, GitLab's the oldest.
const MaxOpen = 200

// State is a change's state; "" is one the forge did not say or that
// this aries does not know, which is none of the three.
type State string

// A change is open, merged, or closed without a merge.
const (
	Open   State = "open"
	Merged State = "merged"
	Closed State = "closed"
)

// Merge is whether a change merges cleanly into its base, as the forge
// computed it.
type Merge string

// MergeUnknown is a merge the forge has not computed yet, as after its
// base moved: the next read decides.
const (
	MergeClean       Merge = "clean"
	MergeConflicting Merge = "conflicting"
	MergeUnknown     Merge = "unknown"
)

// Change is a pull request or its forge's equivalent. Which fields are
// set depends on the read: Open fills Labels, Messages and Files (paths
// alone); Change fills Checks; Changes and Closed the times.
type Change struct {
	Number int
	URL    string
	Title  string
	Base   string
	Branch string
	// Head is the commit the change's branch is at, which its checks
	// ran on.
	Head  string
	State State
	Draft bool
	// Fork is a change from another repository.
	Fork      bool
	Mergeable Merge
	Labels    []string
	// Messages are its commits' messages, oldest first, for their
	// Aries: trailers.
	Messages []string
	// Files are its changed paths as the list gave them; Files reads
	// them in full from the diff.
	Files []File
	// Checks are its checks on Head, required or not.
	Checks []Check
	Opened time.Time
	Merged time.Time
	Closed time.Time
}

// Conclusion is what a check or a CI run came to.
type Conclusion string

// Conclusions a forge maps its checks' and runs' results to. Infra is
// the forge's failure, not the work's: a check or run that timed out in
// the forge's queue, failed to start, or was cancelled before any of it
// ran. A check skipped is Skipped; a run skipped is Pass.
const (
	Pass      Conclusion = "pass"
	Fail      Conclusion = "fail"
	Pending   Conclusion = "pending"
	Infra     Conclusion = "infra"
	Cancelled Conclusion = "cancelled"
	Skipped   Conclusion = "skipped"
)

// Check is one check on a change's head commit. Name is as the forge
// shows it; Link, when set, is the forge's page of it.
type Check struct {
	Name       string
	Required   bool
	Conclusion Conclusion
	Link       string
}

// File is one changed path of a change. Old is the path it had before a
// rename or copy. Added and Removed count the lines it gains and loses,
// and Skips the test skips it gains (t.Skip and its kin), which the merge
// rule's tests condition reads for a test file.
type File struct {
	Path    string
	Old     string
	Added   int
	Removed int
	Skips   int
	// Binary says the diff gave the file as binary (Binary files …
	// differ, or a GIT binary patch): its lines and skips were not
	// counted, so none of the counts above can be trusted.
	Binary bool
}

// Detail is what a forge says of one change.
type Detail struct {
	// Commits are the change's commits, oldest first.
	Commits []Commit
	// Runs are its CI runs, each attempt of each workflow its own entry,
	// on its own commits (Queue false) and in the merge queue (Queue
	// true).
	Runs []CIRun
	// ChangesRequested counts reviews that requested changes; Comments
	// the review comments. Who wrote them is never read (decision 97).
	ChangesRequested int
	Comments         int
	// Rewritten says the change's branch was force-pushed, so its
	// catch-up merges may be gone. RewriteUnread says a force push could
	// not be ruled out (the commits it is read from could not be fetched
	// or read), so the merges counted may not be all of them.
	Rewritten     bool
	RewriteUnread bool
	// Fetched says the commits are in the local repository, for
	// gitx.MergeConflicts; FetchErr says why not.
	Fetched  bool
	FetchErr error
}

// Commit is one commit of a change: its parents, first parent first, and
// its committer's time.
type Commit struct {
	SHA     string
	Parents []string
	At      time.Time
}

// CIRun is one attempt of one workflow on one commit.
type CIRun struct {
	ID         string
	Workflow   string
	Attempt    int
	SHA        string
	Queue      bool
	Conclusion Conclusion
	Started    time.Time
	Finished   time.Time
	// FailedJobs names the attempt's failed jobs, from the workflow's
	// definition; read for failed attempts only.
	FailedJobs []string
}
