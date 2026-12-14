package gitlab

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/ariesworx/aries/internal/forge"
)

// glDiff is one file of a merge request's diffs: its paths and flags,
// and its hunks with no header.
type glDiff struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	AMode       string `json:"a_mode"`
	BMode       string `json:"b_mode"`
	NewFile     bool   `json:"new_file"`
	RenamedFile bool   `json:"renamed_file"`
	DeletedFile bool   `json:"deleted_file"`
	Diff        string `json:"diff"`
	TooLarge    bool   `json:"too_large"`
	Collapsed   bool   `json:"collapsed"`
}

// Files reads merge request n's changed files against its target
// branch (docs/design/gitlab.md §3.3).
func (g *GitLab) Files(ctx context.Context, n int) ([]forge.File, error) {
	var ds []glDiff
	if err := g.api(ctx, &ds, "projects/:id/merge_requests/"+strconv.Itoa(n)+"/diffs?per_page=100", true); err != nil {
		return nil, err
	}
	out := make([]forge.File, 0, len(ds))
	for _, d := range ds {
		f, err := d.file()
		if err != nil {
			return nil, fmt.Errorf("merge request %d: %w", n, err)
		}
		out = append(out, f)
	}
	return out, nil
}

// file is d as a forge.File: its paths from GitLab's fields, and its
// counts read by forge.ParseDiff from its hunks. A file whose diff
// GitLab cut (too large, collapsed), or left empty with no rename or
// mode change to explain it, is Binary: its counts cannot be trusted,
// and the merge rule holds a test file so marked.
func (d glDiff) file() (forge.File, error) {
	f := forge.File{Path: d.NewPath}
	if d.RenamedFile && d.OldPath != d.NewPath {
		f.Old = d.OldPath
	}
	if d.DeletedFile && f.Path == "" {
		f.Path = d.OldPath
	}
	switch {
	case d.TooLarge || d.Collapsed:
		f.Binary = true
		return f, nil
	case d.Diff == "":
		f.Binary = !d.RenamedFile && d.AMode == d.BMode
		return f, nil
	}
	parsed, err := forge.ParseDiff([]byte("diff --git a/f b/f\n" + d.Diff))
	if err != nil {
		return f, err
	}
	if len(parsed) != 1 || !strings.HasPrefix(d.Diff, "@@") && !strings.HasPrefix(d.Diff, "Binary files ") {
		// hunks GitLab sent in a shape that is not a diff's: what they
		// add or lose cannot be counted
		f.Binary = true
		return f, nil
	}
	p := parsed[0]
	f.Added, f.Removed, f.Skips, f.Binary = p.Added, p.Removed, p.Skips, p.Binary
	return f, nil
}
