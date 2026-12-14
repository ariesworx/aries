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
	NewFile     bool   `json:"new_file"`
	RenamedFile bool   `json:"renamed_file"`
	DeletedFile bool   `json:"deleted_file"`
	Diff        string `json:"diff"`
	TooLarge    bool   `json:"too_large"`
	Collapsed   bool   `json:"collapsed"`
}

// glVersion is one stored diff of a merge request: the head commit it
// is of, its state, and how many files it holds, as a string ("1000+"
// past GitLab's limits).
type glVersion struct {
	ID       int64    `json:"id"`
	Head     string   `json:"head_commit_sha"`
	State    string   `json:"state"`
	RealSize string   `json:"real_size"`
	Diffs    []glDiff `json:"diffs"`
}

// Files reads merge request n's changed files against its target
// branch (docs/design/gitlab.md §3.3), from the stored diff version
// whose head is the merge request's head commit, so that what it checks
// and the files it reads are one diff, whatever is pushed meanwhile.
// Past its diff limits GitLab stores a cut list of files, so a version
// in another state than collected or empty (or giving none), or whose
// count of files is not a plain number equal to the files it holds
// ("1000+", "+1" and "-0" are not), is
// refused: the merge rule holds it, since a path it must hold may be
// missing. So is a merge request with no stored version of its head.
func (g *GitLab) Files(ctx context.Context, n int) ([]forge.File, error) {
	m, err := g.mr(ctx, n)
	if err != nil {
		return nil, err
	}
	base := "projects/:id/merge_requests/" + strconv.Itoa(n) + "/versions"
	var vs []glVersion
	if err := g.api(ctx, &vs, base+"?per_page=100", true); err != nil {
		return nil, err
	}
	var id int64
	for _, v := range vs { // newest first
		if v.Head == m.SHA {
			id = v.ID
			break
		}
	}
	if id == 0 || m.SHA == "" {
		return nil, fmt.Errorf("merge request %d: GitLab has no stored diff of its head commit yet; read it again", n)
	}
	var v glVersion
	if err := g.api(ctx, &v, base+"/"+strconv.FormatInt(id, 10), false); err != nil {
		return nil, err
	}
	size := v.RealSize
	if size == "" {
		size = m.ChangesCount
	}
	switch count, err := strconv.Atoi(size); {
	case v.Head != m.SHA:
		return nil, fmt.Errorf("merge request %d: GitLab's diff version %d is not of its head commit", n, id)
	case v.State != "collected" && v.State != "empty":
		return nil, fmt.Errorf("merge request %d: GitLab's diff is %q, not collected: its files cannot all be read", n, v.State)
	case !digits(size) || err != nil || count != len(v.Diffs):
		return nil, fmt.Errorf("merge request %d: GitLab counts %q changed files and listed %d: its diff is cut, so its files cannot all be read", n, size, len(v.Diffs))
	}
	ds := v.Diffs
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

// digits reports whether s is a plain number: ASCII digits alone, no
// sign, no "+" suffix.
func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// file is d as a forge.File: its paths from GitLab's fields, and its
// counts read by forge.ParseDiff from its hunks. A file whose diff is
// empty is Binary, whatever else its entry says: GitLab blanks a diff
// past its size limit, a binary file's among others, and a rename or a
// mode change alone cannot be told from it, so its counts cannot be
// trusted, and the merge rule holds a test file so marked. too_large
// and collapsed, where an instance sends them, say the same.
func (d glDiff) file() (forge.File, error) {
	f := forge.File{Path: d.NewPath}
	if d.RenamedFile && d.OldPath != d.NewPath {
		f.Old = d.OldPath
	}
	if d.DeletedFile && f.Path == "" {
		f.Path = d.OldPath
	}
	if d.TooLarge || d.Collapsed || d.Diff == "" {
		f.Binary = true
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
