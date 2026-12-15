package dispatch

import (
	"context"
	"time"

	"github.com/ariesworx/aries/internal/brief"
	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/proto"
)

// Tracker is what the loop asks of aries. [Exec] runs the aries binary;
// tests stand in for it. An error the server returned is a *proto.Error.
type Tracker interface {
	// Ready lists up to n ready issues, in ready's order.
	Ready(ctx context.Context, n int) ([]proto.Summary, error)
	// Show reads one issue in full.
	Show(ctx context.Context, id string) (proto.ShowResult, error)
	// Start claims id under session for lease. A claim another session
	// holds is refused with proto.CodeConflict.
	Start(ctx context.Context, id, session string, lease time.Duration) (Started, error)
	// Handoff leaves note on id from session, releasing the claim when
	// release is set.
	Handoff(ctx context.Context, id, session, note string, release bool) error
	// Brief records text as the brief of the run rec names, on id, from
	// the dispatcher's own session (design §22): a session never briefs
	// itself.
	Brief(ctx context.Context, id string, rec brief.Record, text string) error
	// OpusOutput is the output tokens of the capped models (Opus and the
	// labels marked capped) of the UTC day that holds day.
	OpusOutput(ctx context.Context, day time.Time) (int64, error)
	// Paused reports whether anyone holds PauseLock.
	Paused(ctx context.Context) (bool, error)
	// Comment posts body as a comment on id, from the dispatcher's own
	// session.
	Comment(ctx context.Context, id, body string) error
	// Slots is how many hold lock, the principal's run-slot lock, now.
	Slots(ctx context.Context, lock string) (int, error)
	// Watch calls wake with a source (WakeInbox, WakeEvent, WakeResync)
	// for each inbox item and issue event the server pushes, until ctx
	// ends or the watch does.
	Watch(ctx context.Context, wake func(source string)) error
}

// Started is a claimed issue, as start returns it, with its branch's
// name.
type Started struct {
	Issue   proto.Issue            `json:"issue"`
	Handoff *proto.Handoff         `json:"handoff,omitempty"`
	Claim   *proto.Claim           `json:"claim,omitempty"`
	Items   []proto.AcceptanceItem `json:"items,omitempty"`
	Branch  string                 `json:"branch"`
}

// Launcher starts headless runs under the run-slot lock Spec.Lock. [Claude] starts
// Claude Code; tests stand in for it.
type Launcher interface {
	// Launch starts the run sp describes, in its own process group.
	Launch(ctx context.Context, sp Spec) (Process, error)
	// Adopt finds a run a dispatcher before this one started: pid, still
	// running in session.
	Adopt(pid int, session string) (Process, bool)
}

// Spec is one run to launch.
type Spec struct {
	Issue, Session, Model string
	// Dir is the worktree it runs in, on Branch.
	Dir, Branch string
	// Brief is given on stdin, never in argv or the environment.
	Brief string
	// Env is its whole environment, with ARIES_SESSION and the key.
	Env []string
	// Telemetry is agenttel.Env's settings for the run, also in Env,
	// which its harness's settings pin over any settings file's.
	Telemetry []string
	// Log is the file its output goes to.
	Log string
	// Lock is the run-slot lock it runs under, its principal's
	// (RunsLock); Capacity and Lease are the lock's.
	Lock     string
	Capacity int
	Lease    time.Duration
	// Policy is the run's snapshot of the policy, which Env names to the
	// guard (guard.EnvPolicy); Allowed and Denied are Claude Code's tool
	// lists rendered from it.
	Policy          string
	Allowed, Denied []string
	// Resume resumes the ended run of Session in Dir, rather than
	// starting a new one: the sweep's rework (dispatcher.md §8).
	Resume bool
}

// Process is a launched or adopted run.
type Process interface {
	PID() int
	// Done is closed when the run has ended; Exit then says how.
	Done() <-chan struct{}
	Exit() Exit
	// Interrupt sends its process group SIGINT; Terminate, SIGTERM.
	Interrupt() error
	Terminate() error
}

// Exit is how a run ended: its exit code and what it means.
type Exit struct {
	Code    int
	Outcome string
}

// Git makes and removes the dispatcher's worktrees, and reads the
// default branch from the remote's server. [ExecGit] runs git.
type Git interface {
	// Pin is the remote default branch's name and commit as the remote's
	// server names them now, never a local ref: what a wake's runs start
	// from and read their policy and model labels from.
	Pin(ctx context.Context) (Pin, error)
	// ReadFile reads a file of commit, a hash Pin returned, and whether
	// the commit has it.
	ReadFile(ctx context.Context, commit, path string) (b []byte, present bool, err error)
	// AddWorktree makes a worktree at path on branch, from pin's commit.
	// What an earlier run left there or on the branch is kept aside, never
	// committed, and described in found for the brief.
	AddWorktree(ctx context.Context, path, branch string, pin Pin) (found string, err error)
	// ReworkWorktree makes a worktree at path on branch as the remote's
	// server has it, for a run that reworks that branch's PR. What an
	// earlier run left there is kept aside, as AddWorktree keeps it, and
	// described in found.
	ReworkWorktree(ctx context.Context, path, branch string) (found string, err error)
	// RemoveWorktree removes it without --force: one with changes is
	// refused.
	RemoveWorktree(ctx context.Context, path string) error
	// DeleteBranch deletes a local branch whose PR merged.
	DeleteBranch(ctx context.Context, branch string) error
	// OnRemote reports whether the remote has branch at the commit the
	// local branch is at: deleting the local one loses nothing.
	OnRemote(ctx context.Context, branch string) (bool, error)
	// RemoteHead is the remote default branch's commit, which the loop
	// polls to wake when it moves.
	RemoteHead(ctx context.Context) (string, error)
}

// Checks are a PR's checks, summed up. ChecksInfra is checks that never
// ran: one canceled before its job ran a step, a startup failure, or a
// stale check. That is the forge's trouble, not the work's, so it counts
// toward no stop.
const (
	ChecksPass    = "pass"
	ChecksFail    = "fail"
	ChecksPending = "pending"
	ChecksInfra   = "infra"
)

// PR is a pull request, as the forge reports it.
type PR struct {
	Number int
	URL    string
	// State is forge.Open, forge.Merged or forge.Closed.
	State forge.State
	// Checks is ChecksPass, ChecksFail, ChecksPending, ChecksInfra, or ""
	// with none.
	Checks string
	// Head is the commit the PR's branch is at, which its checks ran on.
	Head string
}

// A PR's merge state against its base, as the forge reports it.
// MergeUnknown is one the forge has not computed yet, as after its base
// moved.
const (
	MergeClean       = forge.MergeClean
	MergeConflicting = forge.MergeConflicting
	MergeUnknown     = forge.MergeUnknown
)

// OpenPR is an open pull request as the sweep reads it (dispatcher.md
// §8). A PR from another repository (a fork) is never listed: its branch
// is not the project's to push.
type OpenPR struct {
	Number int
	URL    string
	// Branch is its head branch, and Head the commit it is at.
	Branch, Head string
	// Issue is the issue it is for, from its commits' Aries: trailer,
	// else its branch's name; "" when neither names one.
	Issue string
	// Mergeable is MergeClean, MergeConflicting or MergeUnknown.
	Mergeable forge.Merge
	// Checks are its required checks on Head, summed up as PR.Checks is;
	// "" when it has none or they were not read (a conflicted PR's, or
	// one no issue names).
	Checks string
	Labels []string
}

// Forge reads pull requests. [ForgeOf] reads them from the forge.
type Forge interface {
	// PR returns branch's PR, or nil when it has none.
	PR(ctx context.Context, branch string) (*PR, error)
	// Open lists the open pull requests of the project's repository.
	Open(ctx context.Context) ([]OpenPR, error)
}
