package gitlab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/forge"
	"github.com/ariesworx/aries/internal/gitx"
)

// What aries outcome reads (docs/design/outcome-record.md §5,
// docs/design/gitlab.md §3.4): an issue's merge requests, those closed
// unmerged over a window, and one's commits, pipelines, reviews and
// force pushes. A read GitLab cut, or answered in a form this does not
// know, fails the read rather than count what was not seen.

// maxMRs is the most merge requests one list reads: Changes the newest
// as GitHub's does, and Closed refuses a window that holds more.
const maxMRs = 500

// mrPages reads path's merge requests in pages of perPage by page=,
// until a page is short. When maxMRs are read with every page full, it
// reads one page more: empty, the list held exactly maxMRs; otherwise
// it holds more, and with newest set (a list of the newest) it returns
// the first maxMRs and cut true, and without it refuses the list.
func (g *GitLab) mrPages(ctx context.Context, path string, newest bool) (mrs []glMR, cut bool, err error) {
	var all []glMR
	for page := 1; ; page++ {
		var got []glMR
		if err := g.api(ctx, &got, path+"&per_page="+strconv.Itoa(perPage)+"&page="+strconv.Itoa(page), false); err != nil {
			return nil, false, err
		}
		switch {
		case len(all) < maxMRs:
		case len(got) == 0:
			return all, false, nil
		case newest:
			return all, true, nil
		default:
			return nil, false, fmt.Errorf("glab api %s: more than %d merge requests: read a shorter window", endpoint(path), maxMRs)
		}
		all = append(all, got...)
		if len(got) < perPage {
			return all, false, nil
		}
	}
}

// ErrCut is Changes' refusal when the newest merge requests reached
// maxMRs and no branch was named to read by its own filter: the issue's
// may be past them.
var ErrCut = errors.New("the project has more merge requests than aries reads in one list, and the issue's handoffs name no branch to read by itself")

// timed is m as a change with its times, which a merge request merged
// or closed must have.
func (m glMR) timed() (forge.Change, error) {
	c := m.change()
	if m.CreatedAt.IsZero() {
		return c, fmt.Errorf("merge request !%d: GitLab gave no created_at", m.IID)
	}
	c.Opened = m.CreatedAt
	switch c.State {
	case forge.Merged:
		if m.MergedAt == nil || m.MergedAt.IsZero() {
			return c, fmt.Errorf("merge request !%d is merged, and GitLab gave no merged_at", m.IID)
		}
		c.Merged = *m.MergedAt
	case forge.Closed:
		if m.ClosedAt == nil || m.ClosedAt.IsZero() {
			return c, fmt.Errorf("merge request !%d is closed, and GitLab gave no closed_at", m.IID)
		}
		c.Closed = *m.ClosedAt
	}
	return c, nil
}

// Changes returns the merge requests whose source branch is the issue's
// by name (gitx.BranchFor) among the newest maxMRs, or is one of
// branches, oldest first. A named branch the newest lack is read by
// its own filter. When the newest reached maxMRs, an older merge
// request of a branch may be past them, so every branch named or
// matched is read by its own filter; with none named, it refuses
// (ErrCut), since the issue's own branch, matched by name alone, may
// be past them too.
func (g *GitLab) Changes(ctx context.Context, issue string, branches []string) ([]forge.Change, error) {
	if g.recent == nil {
		mrs, cut, err := g.mrPages(ctx, "projects/:id/merge_requests?state=all&order_by=created_at&sort=desc", true)
		if err != nil {
			return nil, err
		}
		g.recent, g.recentCut = append([]glMR{}, mrs...), cut
	}
	seen := map[int]bool{}
	listed := map[string]bool{}
	var sel, matched []glMR
	for _, m := range g.recent {
		listed[m.SourceBranch] = true
		if !seen[m.IID] && (gitx.BranchFor(m.SourceBranch, issue) || slices.Contains(branches, m.SourceBranch)) {
			seen[m.IID] = true
			matched = append(matched, m)
		}
	}
	read := slices.Clone(branches)
	if g.recentCut {
		if !slices.ContainsFunc(branches, func(b string) bool { return b != "" }) {
			return nil, ErrCut
		}
		for _, m := range matched {
			read = append(read, m.SourceBranch)
		}
		listed, seen = map[string]bool{}, map[int]bool{}
	} else {
		sel = matched
	}
	for _, b := range read {
		if b == "" || listed[b] {
			continue
		}
		listed[b] = true
		mrs, _, err := g.mrPages(ctx, "projects/:id/merge_requests?state=all&order_by=created_at&sort=asc&source_branch="+url.QueryEscape(b), false)
		if err != nil {
			return nil, err
		}
		for _, m := range mrs {
			if !seen[m.IID] && m.SourceBranch == b {
				seen[m.IID] = true
				sel = append(sel, m)
			}
		}
	}
	out := make([]forge.Change, 0, len(sel))
	for _, m := range sel {
		c, err := m.timed()
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b forge.Change) int {
		return cmp.Or(a.Opened.Compare(b.Opened), cmp.Compare(a.Number, b.Number))
	})
	return out, nil
}

// Closed returns the merge requests closed without a merge since then:
// GitLab's closed state, which a merge is not, updated since then and
// closed in the window. It pages in the order of creation, which an
// update does not move, and keeps each merge request once.
func (g *GitLab) Closed(ctx context.Context, since time.Time) ([]forge.Change, error) {
	path := "projects/:id/merge_requests?state=closed&updated_after=" + url.QueryEscape(since.UTC().Format(time.RFC3339)) +
		"&order_by=created_at&sort=asc"
	mrs, _, err := g.mrPages(ctx, path, false)
	if err != nil {
		return nil, err
	}
	var out []forge.Change
	seen := map[int]bool{}
	for _, m := range mrs {
		if state(m.State) != forge.Closed || seen[m.IID] {
			continue
		}
		seen[m.IID] = true
		c, err := m.timed()
		if err != nil {
			return nil, err
		}
		if !c.Closed.Before(since) {
			out = append(out, c)
		}
	}
	return out, nil
}

// glPipeline is what aries reads of a merge request's pipeline.
type glPipeline struct {
	ID int64 `json:"id"`
	// ProjectID is the project the pipeline ran in: a fork's, for a
	// merge request from one.
	ProjectID int64     `json:"project_id"`
	SHA       string    `json:"sha"`
	Ref       string    `json:"ref"`
	Status    string    `json:"status"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// runConclusion maps a pipeline's status to a CIRun's: a pipeline
// skipped is Pass, as a run skipped is; one still going, waiting for a
// person (manual) or of a status GitLab adds is Pending.
func runConclusion(status string) forge.Conclusion {
	switch status {
	case "success", "skipped":
		return forge.Pass
	case "failed":
		return forge.Fail
	case "canceled", "canceling":
		return forge.Cancelled
	}
	return forge.Pending
}

// Detail reads the merge request's commits, its pipelines as CI runs,
// its reviewers' states and diff notes, and fetches its head, from
// which its versions say whether it was force-pushed.
func (g *GitLab) Detail(ctx context.Context, c forge.Change) (forge.Detail, error) {
	var d forge.Detail
	base := "projects/:id/merge_requests/" + strconv.Itoa(c.Number)

	commits, err := g.commits(ctx, base)
	if err != nil {
		return forge.Detail{}, err
	}
	d.Commits = commits
	if d.Runs, err = g.runs(ctx, base, c.Number, commits); err != nil {
		return forge.Detail{}, err
	}

	var reviewers []struct {
		State string `json:"state"`
	}
	if err := g.api(ctx, &reviewers, base+"/reviewers?per_page=100", true); err != nil {
		return forge.Detail{}, err
	}
	for _, r := range reviewers {
		if r.State == "requested_changes" {
			d.ChangesRequested++
		}
	}
	var notes []struct {
		Type   *string `json:"type"`
		System bool    `json:"system"`
	}
	if err := g.api(ctx, &notes, base+"/notes?per_page=100", true); err != nil {
		return forge.Detail{}, err
	}
	for _, n := range notes {
		if !n.System && n.Type != nil && *n.Type == "DiffNote" {
			d.Comments++
		}
	}

	fetch := g.Fetch
	if fetch == nil {
		fetch = gitx.Fetch
	}
	remote := g.Remote
	if remote == "" {
		remote = "origin"
	}
	if err := fetch(ctx, g.Dir, remote, "refs/merge-requests/"+strconv.Itoa(c.Number)+"/head"); err != nil {
		// a force push is read from the fetched commits alone
		d.FetchErr, d.RewriteUnread = err, true
		return d, nil
	}
	d.Fetched = true
	rewritten, err := g.rewritten(ctx, base)
	var ge *gitError
	switch {
	case errors.As(err, &ge):
		d.Fetched, d.FetchErr, d.RewriteUnread = false, ge.err, true
	case err != nil:
		return forge.Detail{}, err
	}
	d.Rewritten = rewritten
	return d, nil
}

// commits reads the merge request's commits, which GitLab gives newest
// first, oldest first; each must give its id and parents.
func (g *GitLab) commits(ctx context.Context, base string) ([]forge.Commit, error) {
	var commits []struct {
		ID        string    `json:"id"`
		Parents   *[]string `json:"parent_ids"`
		Committed time.Time `json:"committed_date"`
	}
	if err := g.api(ctx, &commits, base+"/commits?per_page=100", true); err != nil {
		return nil, err
	}
	out := make([]forge.Commit, 0, len(commits))
	for _, cm := range slices.Backward(commits) {
		if !isSHA(cm.ID) {
			return nil, fmt.Errorf("glab api %s/commits: a commit id that is not one: %q", base, cm.ID)
		}
		if cm.Parents == nil {
			return nil, fmt.Errorf("glab api %s/commits: commit %s without its parent_ids", base, cm.ID)
		}
		out = append(out, forge.Commit{SHA: cm.ID, Parents: slices.Clone(*cm.Parents), At: cm.Committed})
	}
	return out, nil
}

// runs reads merge request n's pipelines as CI runs, oldest first. A
// merge train's pipeline is in the queue, on its own commit; a
// merged-results pipeline, whose commit is the merge GitLab made of the
// target and the head, is on that head (the merge's second parent),
// unless the commit is one of the change's or GitLab no longer has it.
// Each pipeline on a commit, in or out of the queue, is that commit's
// next attempt among the pipelines of its source, as a GitHub workflow's
// reruns are numbered by workflow: a push pipeline and a merged-results
// one on a commit are each its first, so a pass of one is no flake of
// the other. A pipeline of a fork's merge request may have run in the
// fork, and its jobs are read there. A failed pipeline's failed jobs
// not allowed to fail are read, and a failure that is GitLab's alone
// (§3.2) is Infra.
func (g *GitLab) runs(ctx context.Context, base string, n int, commits []forge.Commit) ([]forge.CIRun, error) {
	var pls []glPipeline
	if err := g.api(ctx, &pls, base+"/pipelines?per_page=100", true); err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, c := range commits {
		own[c.SHA] = true
	}
	pre := "refs/merge-requests/" + strconv.Itoa(n) + "/"
	slices.SortFunc(pls, func(a, b glPipeline) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	var out []forge.CIRun
	attempts := map[[3]string]int{}
	for _, p := range pls {
		if p.ID == 0 || !isSHA(p.SHA) {
			return nil, fmt.Errorf("glab api %s/pipelines: a pipeline without its id or commit (%d, %q)", base, p.ID, p.SHA)
		}
		if len(g.Workflows) > 0 && !slices.Contains(g.Workflows, p.Source) {
			continue
		}
		r := forge.CIRun{ID: strconv.FormatInt(p.ID, 10), Workflow: p.Source, SHA: p.SHA, Queue: p.Ref == pre+"train",
			Conclusion: runConclusion(p.Status), Started: p.CreatedAt, Finished: p.UpdatedAt}
		if p.Ref == pre+"merge" && !own[p.SHA] {
			head, err := g.mergedHead(ctx, p.SHA)
			if err != nil {
				return nil, err
			}
			r.SHA = cmp.Or(head, p.SHA)
		}
		k := [3]string{strconv.FormatBool(r.Queue), r.SHA, p.Source}
		attempts[k]++
		r.Attempt = attempts[k]
		if r.Conclusion == forge.Fail {
			jobs, err := g.jobsIn(ctx, p.ProjectID, p.ID)
			if err != nil {
				return nil, err
			}
			work, infra := false, false
			for _, j := range jobs {
				if j.AllowFailure || j.Status != "failed" {
					continue
				}
				r.FailedJobs = append(r.FailedJobs, j.Name)
				if j.conclusion() == forge.Infra {
					infra = true
				} else {
					work = true
				}
			}
			if infra && !work {
				r.Conclusion = forge.Infra
			}
			slices.Sort(r.FailedJobs)
			r.FailedJobs = slices.Compact(r.FailedJobs)
		}
		out = append(out, r)
	}
	return out, nil
}

// mergedHead is the head a merged-results pipeline's commit merged: its
// second parent. A commit GitLab no longer has (404), or one that is
// not a merge of two, is "".
func (g *GitLab) mergedHead(ctx context.Context, sha string) (string, error) {
	var c struct {
		Parents []string `json:"parent_ids"`
	}
	err := g.api(ctx, &c, "projects/:id/repository/commits/"+sha, false)
	switch {
	case err != nil && !forge.IsUnavailable(err) && strings.Contains(err.Error(), "HTTP 404"):
		return "", nil
	case err != nil:
		return "", err
	case len(c.Parents) == 2 && isSHA(c.Parents[1]):
		return c.Parents[1], nil
	}
	return "", nil
}

// gitError is a failure of git's, not GitLab's: the fetched commits
// could not be read.
type gitError struct{ err error }

func (e *gitError) Error() string { return e.err.Error() }

// glVersionHead is one diff version of a merge request as the
// force-push rule reads it: the head it was made for.
type glVersionHead struct {
	ID   int64  `json:"id"`
	Head string `json:"head_commit_sha"`
}

// rewritten reads the merge request's diff versions and reports whether
// an earlier one's head is not in the newest one's history: a force
// push. It runs once the head is fetched, so the newest head and its
// history are here: an earlier head the repository lacks was dropped,
// and is a force push too. The newest head missing, or any other
// failure of git's, is a *gitError: the push could not be ruled out.
func (g *GitLab) rewritten(ctx context.Context, base string) (bool, error) {
	var vs []glVersionHead
	if err := g.api(ctx, &vs, base+"/versions?per_page=100", true); err != nil {
		return false, err
	}
	for _, v := range vs {
		if !isSHA(v.Head) {
			return false, fmt.Errorf("glab api %s/versions: a version whose head is not a commit id: %q", base, v.Head)
		}
	}
	if len(vs) < 2 {
		return false, nil
	}
	slices.SortFunc(vs, func(a, b glVersionHead) int { return cmp.Compare(a.ID, b.ID) })
	ancestor := g.Ancestor
	if ancestor == nil {
		ancestor = gitx.IsAncestor
	}
	newest := vs[len(vs)-1].Head
	for _, v := range vs[:len(vs)-1] {
		if v.Head == newest {
			continue
		}
		ok, err := ancestor(ctx, g.Dir, v.Head, newest)
		if err != nil {
			return false, &gitError{err: err}
		}
		if !ok {
			return true, nil
		}
	}
	return false, nil
}
