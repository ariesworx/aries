// Package gitlab is the forge GitLab, gitlab.com or a self-managed
// instance, read through the glab on PATH with whatever account glab is
// signed in to, in the repository Dir (docs/design/gitlab.md; decision
// 67: the client reads the host, never ariesd). It implements
// [forge.Forge] and maps GitLab's words (MR states, detailed merge
// status, job statuses and failure reasons, allow_failure) to the
// forge's neutral ones; nothing outside it reads them.
//
// It reads GitLab's REST API (v4) through `glab api`, GETs alone, never
// glab's own JSON, whose shape has changed between glab's releases:
// glab fills :id from the checkout's repository. Every call goes
// through forge.Call: a timeout, a bounded retry, and *forge.Unavailable
// for a forge that was not reached.
//
// A GitLab is not safe for concurrent use: it keeps the project's
// settings once read.
package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/forge"
)

// GitLab is the forge over glab. The zero value but Dir reads the
// checkout's own GitLab through the real glab.
type GitLab struct {
	Dir string
	// Host is the self-managed host glab is handed as GITLAB_HOST, ""
	// for gitlab.com (forge.Resolved.Host).
	Host string
	// Environ is the environment glab runs in, with Host set; nil is the
	// process's. Tests replace it.
	Environ func() []string
	// Run runs glab; tests replace it, and nil runs the real one.
	Run forge.Run
	// Policy is each call's timeout and retries; the zero value is
	// forge.Default.
	Policy forge.Policy
	// Remote is the git remote a merge request's head is fetched from;
	// "" is origin.
	Remote string
	// Workflows, when set, are the only pipeline sources (push,
	// merge_request_event, …) whose pipelines count as CI runs.
	Workflows []string
	// Fetch fetches a ref and Ancestor reads git's ancestry; tests
	// replace them, and nil runs git.
	Fetch    func(ctx context.Context, dir, remote, refspec string) error
	Ancestor func(ctx context.Context, dir, a, b string) (bool, error)

	project *glProject
	// recent is the newest merge requests, once read (Changes), and
	// recentCut whether they reached maxMRs.
	recent    []glMR
	recentCut bool
}

var _ forge.Forge = (*GitLab)(nil)

// MaxOpen is the most open merge requests one list reads, the oldest
// first: Open reads at most MaxOpen/perPage pages.
const MaxOpen = forge.MaxOpen

// perPage is the page size of a list Open reads.
const perPage = 100

// Name is the forge's name in a record.
func (g *GitLab) Name() string { return string(forge.GitLab) }

// api runs `glab api PATH` under the forge's policy, with --paginate for
// a list, and decodes what it printed into out.
func (g *GitLab) api(ctx context.Context, out any, path string, list bool) error {
	args := []string{"api", path}
	if list {
		args = append(args, "--paginate")
	}
	b, err := forge.Call(ctx, g.Policy, g.runner(), g.Dir, "glab", args...)
	if err != nil {
		return fmt.Errorf("glab api %s: %w", endpoint(path), err)
	}
	if err := decodeAll(b, out); err != nil {
		return fmt.Errorf("glab api %s: %w", endpoint(path), err)
	}
	return nil
}

// endpoint is path without its query, for an error's text.
func endpoint(path string) string {
	p, _, _ := strings.Cut(path, "?")
	return p
}

// decodeAll decodes b into out; `glab api --paginate` writes one JSON
// array per page, which are appended into one slice.
func decodeAll(b []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	var pages []json.RawMessage
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return fmt.Errorf("printed what is not JSON: %w", err)
		}
		pages = append(pages, raw)
	}
	switch {
	case len(pages) == 0:
		return errors.New("printed nothing")
	case len(pages) == 1:
		return json.Unmarshal(pages[0], out)
	}
	var all []json.RawMessage
	for _, p := range pages {
		var items []json.RawMessage
		if err := json.Unmarshal(p, &items); err != nil {
			return fmt.Errorf("printed pages that are not lists: %w", err)
		}
		all = append(all, items...)
	}
	joined, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return json.Unmarshal(joined, out)
}

// glMR is what aries reads of a merge request.
type glMR struct {
	IID             int      `json:"iid"`
	WebURL          string   `json:"web_url"`
	Title           string   `json:"title"`
	State           string   `json:"state"`
	TargetBranch    string   `json:"target_branch"`
	SourceBranch    string   `json:"source_branch"`
	SHA             string   `json:"sha"`
	Draft           bool     `json:"draft"`
	WorkInProgress  bool     `json:"work_in_progress"`
	SourceProjectID int64    `json:"source_project_id"`
	TargetProjectID int64    `json:"target_project_id"`
	Labels          []string `json:"labels"`
	HasConflicts    bool     `json:"has_conflicts"`
	MergeStatus     string   `json:"detailed_merge_status"`
	HeadPipeline    *struct {
		ID     int64  `json:"id"`
		SHA    string `json:"sha"`
		Ref    string `json:"ref"`
		Status string `json:"status"`
	} `json:"head_pipeline"`
	// ChangesCount is how many files GitLab stored of the diff, as a
	// string: "1000+" past its limits, when it stored a cut list.
	ChangesCount string     `json:"changes_count"`
	CreatedAt    time.Time  `json:"created_at"`
	MergedAt     *time.Time `json:"merged_at"`
	ClosedAt     *time.Time `json:"closed_at"`
}

// headPipeline reports whether m's head pipeline ran on its head: on
// its head commit, or as a merged-results or merge train pipeline of
// it, whose commit is the merge GitLab made of the target's tip and the
// head: its first parent the target's, its second the head. After a
// push, head_pipeline can still be the last head's merge pipeline, so
// that merge's parents are read (repository/commits) and the second
// must be the head; the first does not count, since a branch reset to
// the target's tip would match it. A merge commit GitLab no longer has
// (404) is not counted, and the check stays pending.
func (g *GitLab) headPipeline(ctx context.Context, m glMR) (bool, error) {
	p := m.HeadPipeline
	switch {
	case p == nil:
		return false, nil
	case p.SHA == m.SHA:
		return true, nil
	}
	pre := "refs/merge-requests/" + strconv.Itoa(m.IID) + "/"
	if p.Ref != pre+"merge" && p.Ref != pre+"train" || !isSHA(p.SHA) {
		return false, nil
	}
	var c struct {
		Parents []string `json:"parent_ids"`
	}
	err := g.api(ctx, &c, "projects/:id/repository/commits/"+p.SHA, false)
	switch {
	case err != nil && !forge.IsUnavailable(err) && strings.Contains(err.Error(), "HTTP 404"):
		return false, nil
	case err != nil:
		return false, err
	}
	return len(c.Parents) == 2 && c.Parents[1] == m.SHA, nil
}

// isSHA reports whether s is a commit's hex id, which alone goes into
// a path glab reads.
func isSHA(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func (m glMR) change() forge.Change {
	return forge.Change{Number: m.IID, URL: m.WebURL, Title: m.Title, Base: m.TargetBranch, Branch: m.SourceBranch,
		Head: m.SHA, State: state(m.State), Draft: m.Draft || m.WorkInProgress,
		Fork:      m.SourceProjectID != 0 && m.TargetProjectID != 0 && m.SourceProjectID != m.TargetProjectID,
		Mergeable: mergeable(m.HasConflicts, m.MergeStatus), Labels: slices.Clone(m.Labels)}
}

// state maps a merge request's state to the forge's. locked (a merge in
// progress) and a state GitLab adds are "", which no reader takes for
// open.
func state(s string) forge.State {
	switch s {
	case "opened":
		return forge.Open
	case "merged":
		return forge.Merged
	case "closed":
		return forge.Closed
	}
	return ""
}

// cleanStatuses are the detailed merge statuses that say the change
// merges without a conflict: mergeable, or a gate aries reads elsewhere
// (approval, a pipeline, a draft, discussions) or that is a person's.
var cleanStatuses = []string{
	"mergeable", "not_approved", "ci_must_pass", "ci_still_running", "discussions_not_resolved",
	"draft_status", "not_open", "need_rebase", "blocked_status", "status_checks_must_pass",
	"requested_changes", "jira_association_missing", "merge_request_blocked",
}

// mergeable maps GitLab's conflicts and detailed merge status to the
// forge's: conflicts are conflicting, a status of cleanStatuses is
// clean, and any other (not yet computed, or one GitLab adds) unknown.
func mergeable(conflicts bool, status string) forge.Merge {
	switch {
	case conflicts || status == "conflict":
		return forge.MergeConflicting
	case slices.Contains(cleanStatuses, status):
		return forge.MergeClean
	}
	return forge.MergeUnknown
}

// Open lists the open merge requests, oldest first, at most MaxOpen:
// their fields, merge state and labels. It leaves Messages and Files
// empty: Files reads a change's paths in full, and only the dispatcher,
// which refuses GitLab, reads its commits' messages.
func (g *GitLab) Open(ctx context.Context) ([]forge.Change, error) {
	var mrs []glMR
	for page := 1; page <= MaxOpen/perPage; page++ {
		var got []glMR
		path := "projects/:id/merge_requests?state=opened&order_by=created_at&sort=asc&per_page=" + strconv.Itoa(perPage) + "&page=" + strconv.Itoa(page)
		if err := g.api(ctx, &got, path, false); err != nil {
			return nil, err
		}
		mrs = append(mrs, got...)
		if len(got) < perPage {
			break
		}
	}
	out := make([]forge.Change, 0, len(mrs))
	for _, m := range mrs {
		out = append(out, m.change())
	}
	slices.SortFunc(out, func(a, b forge.Change) int { return a.Number - b.Number })
	if len(out) > MaxOpen {
		out = out[:MaxOpen]
	}
	return out, nil
}

// mr reads merge request n.
func (g *GitLab) mr(ctx context.Context, n int) (glMR, error) {
	var m glMR
	err := g.api(ctx, &m, "projects/:id/merge_requests/"+strconv.Itoa(n), false)
	return m, err
}

// Change returns the latest merge request whose source branch is
// branch, with every job of its head pipeline as its checks; nil when
// the branch has none.
func (g *GitLab) Change(ctx context.Context, branch string) (*forge.Change, error) {
	var mrs []glMR
	q := "projects/:id/merge_requests?state=all&order_by=created_at&sort=desc&per_page=1&source_branch=" + url.QueryEscape(branch)
	if err := g.api(ctx, &mrs, q, false); err != nil {
		return nil, err
	}
	if len(mrs) == 0 {
		return nil, nil
	}
	m, err := g.mr(ctx, mrs[0].IID)
	if err != nil {
		return nil, err
	}
	c := m.change()
	if ok, err := g.headPipeline(ctx, m); err != nil {
		return nil, err
	} else if !ok {
		return &c, nil
	}
	jobs, err := g.jobs(ctx, m.HeadPipeline.ID)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		c.Checks = append(c.Checks, forge.Check{Name: j.Name, Required: !j.AllowFailure, Conclusion: j.conclusion(), Link: j.WebURL})
	}
	return &c, nil
}

// glProject is what aries reads of the project's settings. A setting
// GitLab did not give is nil, and read as on: fail closed.
type glProject struct {
	PipelineMustSucceed *bool `json:"only_allow_merge_if_pipeline_succeeds"`
}

// mustSucceed reports whether the project requires a merge request's
// pipeline to succeed; not given is yes.
func (p glProject) mustSucceed() bool { return p.PipelineMustSucceed == nil || *p.PipelineMustSucceed }

// settings reads the project's settings, once.
func (g *GitLab) settings(ctx context.Context) (glProject, error) {
	if g.project != nil {
		return *g.project, nil
	}
	var p glProject
	if err := g.api(ctx, &p, "projects/:id", false); err != nil {
		return p, err
	}
	g.project = &p
	return p, nil
}

// PipelineCheck is the name of the required check that stands for the
// head pipeline as a whole, when the project requires it to succeed:
// pending while the head commit has none.
const PipelineCheck = "pipeline"

// MergeStatusCheck is the name of the required check, pending, of a
// merge request GitLab itself says waits on its pipeline or its status
// checks, or has not checked since its last push: a backstop for what
// the jobs did not show.
const MergeStatusCheck = "merge status"

// waitStatuses are the detailed merge statuses that say GitLab would
// not merge the change for its CI, or has not yet checked it since its
// last push, when what was read may be the last head's.
var waitStatuses = []string{"ci_must_pass", "ci_still_running", "status_checks_must_pass",
	"", "unchecked", "checking", "preparing", "approvals_syncing"}

// pipelineConclusion maps a pipeline's status to the forge's.
func pipelineConclusion(status string) forge.Conclusion {
	switch status {
	case "success":
		return forge.Pass
	case "failed":
		return forge.Fail
	case "canceled", "canceling":
		return forge.Cancelled
	case "skipped":
		return forge.Skipped
	}
	return forge.Pending
}

// Required reads merge request n's required checks on its head commit
// (docs/design/gitlab.md §3.1). With the project's "Pipelines must
// succeed" on, the head pipeline is one, PipelineCheck (pending with no
// pipeline on the head yet), and each of its jobs and bridges not
// allowed to fail is one; with it off, none is. Each external status
// check is required too, where the instance has them; and where GitLab
// says the change waits on its CI, MergeStatusCheck, pending.
func (g *GitLab) Required(ctx context.Context, n int) ([]forge.Check, error) {
	m, err := g.mr(ctx, n)
	if err != nil {
		return nil, err
	}
	p, err := g.settings(ctx)
	if err != nil {
		return nil, err
	}
	res := []forge.Check{}
	if p.mustSucceed() {
		ok, err := g.headPipeline(ctx, m)
		if err != nil {
			return nil, err
		}
		if !ok {
			res = append(res, forge.Check{Name: PipelineCheck, Required: true, Conclusion: forge.Pending})
		} else {
			res = append(res, forge.Check{Name: PipelineCheck, Required: true, Conclusion: pipelineConclusion(m.HeadPipeline.Status)})
			jobs, err := g.jobs(ctx, m.HeadPipeline.ID)
			if err != nil {
				return nil, err
			}
			for _, j := range jobs {
				if !j.AllowFailure {
					res = append(res, forge.Check{Name: j.Name, Required: true, Conclusion: j.conclusion(), Link: j.WebURL})
				}
			}
		}
	}
	sc, err := g.statusChecks(ctx, n)
	if err != nil {
		return nil, err
	}
	res = append(res, sc...)
	if slices.Contains(waitStatuses, m.MergeStatus) {
		res = append(res, forge.Check{Name: MergeStatusCheck, Required: true, Conclusion: forge.Pending})
	}
	return res, nil
}

// glJob is a job or a bridge (a trigger job) of a pipeline.
type glJob struct {
	Name          string     `json:"name"`
	Status        string     `json:"status"`
	AllowFailure  bool       `json:"allow_failure"`
	FailureReason string     `json:"failure_reason"`
	StartedAt     *time.Time `json:"started_at"`
	WebURL        string     `json:"web_url"`
}

// jobs reads pipeline p's jobs, the latest try of each, and its
// bridges, of the checkout's project.
func (g *GitLab) jobs(ctx context.Context, p int64) ([]glJob, error) {
	return g.jobsIn(ctx, 0, p)
}

// jobsIn is jobs of the project whose id is project, 0 for the
// checkout's: a merge request from a fork has pipelines that ran in the
// fork, whose jobs are the fork's.
func (g *GitLab) jobsIn(ctx context.Context, project, p int64) ([]glJob, error) {
	proj := ":id"
	if project != 0 {
		proj = strconv.FormatInt(project, 10)
	}
	pre := "projects/" + proj + "/pipelines/" + strconv.FormatInt(p, 10)
	var jobs, bridges []glJob
	if err := g.api(ctx, &jobs, pre+"/jobs?per_page=100", true); err != nil {
		return nil, err
	}
	if err := g.api(ctx, &bridges, pre+"/bridges?per_page=100", true); err != nil {
		return nil, err
	}
	return append(jobs, bridges...), nil
}

// infraReasons are the failure reasons that are GitLab's or its
// runners' failure, never the work's: a job no runner took in time, a
// runner that broke, a scheduler or API that failed.
var infraReasons = []string{
	"runner_system_failure", "stuck_or_timeout_failure", "scheduler_failure", "api_failure",
	"runner_unsupported", "unmet_prerequisites", "data_integrity_failure", "stale_schedule",
	"archived_failure", "no_matching_runner",
}

// conclusion maps a job's status to the forge's (docs/design/gitlab.md
// §3.2). A failure GitLab blames on itself is Infra, as is a job
// cancelled before it started; a manual job waits for a person and is
// Pending.
func (j glJob) conclusion() forge.Conclusion {
	switch j.Status {
	case "success":
		return forge.Pass
	case "failed":
		if slices.Contains(infraReasons, j.FailureReason) {
			return forge.Infra
		}
		return forge.Fail
	case "canceled", "canceling":
		if j.StartedAt == nil || j.StartedAt.IsZero() {
			return forge.Infra
		}
		return forge.Cancelled
	case "skipped":
		return forge.Skipped
	}
	// created, pending, running, preparing, waiting_for_resource,
	// scheduled, manual, waiting_for_callback, or a status GitLab adds
	return forge.Pending
}

// statusChecks reads merge request n's external status checks, each
// required. An instance or a plan without them answers 403 or 404,
// which is none.
func (g *GitLab) statusChecks(ctx context.Context, n int) ([]forge.Check, error) {
	var v []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	err := g.api(ctx, &v, "projects/:id/merge_requests/"+strconv.Itoa(n)+"/status_checks", true)
	switch {
	case err != nil && !forge.IsUnavailable(err) && (strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), "HTTP 404")):
		return nil, nil
	case err != nil:
		return nil, err
	}
	out := make([]forge.Check, 0, len(v))
	for _, s := range v {
		c := forge.Check{Name: s.Name, Required: true, Conclusion: forge.Pending}
		switch s.Status {
		case "passed":
			c.Conclusion = forge.Pass
		case "failed":
			c.Conclusion = forge.Fail
		}
		out = append(out, c)
	}
	return out, nil
}
