package dispatch

import (
	"context"
	"slices"

	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/gitx"
)

// Changes is what the dispatcher reads of the forge (docs/design/forge.md):
// its open changes, a branch's change with its checks, and a change's
// required checks. forge/github's GitHub is one.
type Changes interface {
	Open(ctx context.Context) ([]forge.Change, error)
	Change(ctx context.Context, branch string) (*forge.Change, error)
	Required(ctx context.Context, n int) ([]forge.Check, error)
}

// ForgeOf is the dispatcher's Forge over the forge's changes. A forge
// that could not be reached is a *forge.Unavailable from each read,
// never an answer about the work.
type ForgeOf struct{ F Changes }

// PR is branch's change, with its checks on its head summed up; nil when
// it has none.
func (f ForgeOf) PR(ctx context.Context, branch string) (*PR, error) {
	c, err := f.F.Change(ctx, branch)
	if err != nil || c == nil {
		return nil, err
	}
	return &PR{Number: c.Number, URL: c.URL, State: c.State, Checks: Summary(c.Checks), Head: c.Head}, nil
}

// Open lists the open PRs of the repository, forks left out, each with
// its issue from the last of its commits with an Aries: trailer, else
// from its branch's name; and the required checks of each PR an issue
// names that does not conflict: the sweep acts on those alone
// (dispatcher.md §8). A PR whose required checks could not be read has
// none, so the sweep leaves it until the next; a forge that could not
// be reached fails the whole list.
func (f ForgeOf) Open(ctx context.Context) ([]OpenPR, error) {
	cs, err := f.F.Open(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]OpenPR, 0, len(cs))
	for _, c := range cs {
		if c.Fork {
			continue
		}
		pr := OpenPR{Number: c.Number, URL: c.URL, Branch: c.Branch, Head: c.Head, Mergeable: c.Mergeable,
			Labels: slices.Clone(c.Labels)}
		for _, m := range slices.Backward(c.Messages) {
			if id, ok := gitx.IDFromMessage(m); ok {
				pr.Issue = id
				break
			}
		}
		if pr.Issue == "" {
			pr.Issue, _ = gitx.IDFromBranch(c.Branch, "")
		}
		if pr.Issue != "" && pr.Mergeable != MergeConflicting {
			req, err := f.F.Required(ctx, c.Number)
			if forge.IsUnavailable(err) {
				return nil, err
			}
			if err == nil {
				pr.Checks = Summary(req)
			}
		}
		out = append(out, pr)
	}
	return out, nil
}

// Summary sums a PR's checks up: any failed, or cancelled after it ran
// (the forge marks one it never ran Infra), is ChecksFail; else any not
// finished is ChecksPending, since a rerun may still pass; else any the
// forge never ran is ChecksInfra; else, all passed or skipped,
// ChecksPass. None is "".
func Summary(cs []forge.Check) string {
	if len(cs) == 0 {
		return ""
	}
	var fail, pending, infra bool
	for _, c := range cs {
		switch c.Conclusion {
		case forge.Pass, forge.Skipped:
		case forge.Fail, forge.Cancelled:
			fail = true
		case forge.Infra:
			infra = true
		default:
			pending = true
		}
	}
	switch {
	case fail:
		return ChecksFail
	case pending:
		return ChecksPending
	case infra:
		return ChecksInfra
	}
	return ChecksPass
}
