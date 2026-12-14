package merges

import (
	"context"
	"fmt"
	"slices"

	"github.com/ariesworx/aries/internal/forge"
)

// Forge is what the merge rule reads of the forge (docs/design/forge.md):
// its open changes, and of one its required checks on the head commit
// and its changed files. forge/github's GitHub is one.
type Forge interface {
	Open(ctx context.Context) ([]forge.Change, error)
	Required(ctx context.Context, n int) ([]Check, error)
	Files(ctx context.Context, n int) ([]Change, error)
}

// FromChange is an open change as the list gave it, to read in full and
// classify: its paths are the list's until Read reads its diff.
func FromChange(c forge.Change) PR {
	return PR{Number: c.Number, URL: c.URL, Title: c.Title, Base: c.Base, Branch: c.Branch, Head: c.Head, Draft: c.Draft,
		Files: slices.Clone(c.Files)}
}

// Read reads one open pull request in full: its required checks and its
// diff, whose paths it joins to those the list gave, so that a path
// either names is classified. What it cannot read it records on the
// pull request, for the classifier to hold on; a forge that could not be
// reached is returned instead, as a *forge.Unavailable, since every later
// read would meet it too.
func Read(ctx context.Context, f Forge, pr PR) (PR, error) {
	cs, err := f.Required(ctx, pr.Number)
	if forge.IsUnavailable(err) {
		return pr, fmt.Errorf("pull request %d: %w", pr.Number, err)
	}
	if err != nil {
		pr.ChecksErr = err.Error()
	}
	pr.Checks = cs
	listed := pr.Files
	diff, err := f.Files(ctx, pr.Number)
	if forge.IsUnavailable(err) {
		return pr, fmt.Errorf("pull request %d: %w", pr.Number, err)
	}
	if err != nil {
		pr.FilesErr = err.Error()
		return pr, nil
	}
	pr.Files = diff
	known := paths(diff)
	for _, c := range listed {
		if !slices.Contains(known, c.Path) {
			pr.Files = append(pr.Files, c)
		}
	}
	return pr, nil
}
