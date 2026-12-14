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

	project *glProject
}

var _ forge.Forge = (*GitLab)(nil)

// MaxOpen is the most open merge requests one list reads.
const MaxOpen = 200

// ErrNotBuilt is a read this aries does not make of GitLab yet: aries
// outcome's (docs/design/gitlab.md §8, slice 2).
var ErrNotBuilt = errors.New("aries does not read this of GitLab yet: upgrade aries when a release says it does")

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
		ID  int64  `json:"id"`
		SHA string `json:"sha"`
	} `json:"head_pipeline"`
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

// mergeable maps GitLab's conflicts and detailed merge status to the
// forge's: a status not yet computed is unknown, conflicts are
// conflicting, and any other status (not approved, a pipeline to pass, a
// draft) is a gate read elsewhere, not a conflict.
func mergeable(conflicts bool, status string) forge.Merge {
	switch {
	case conflicts || status == "conflict":
		return forge.MergeConflicting
	case status == "", status == "unchecked", status == "checking", status == "preparing", status == "approvals_syncing":
		return forge.MergeUnknown
	}
	return forge.MergeClean
}

// Open lists the open merge requests, oldest first, at most MaxOpen:
// their fields, merge state and labels. It leaves Messages and Files
// empty: Files reads a change's paths in full, and only the dispatcher,
// which refuses GitLab, reads its commits' messages.
func (g *GitLab) Open(ctx context.Context) ([]forge.Change, error) {
	var mrs []glMR
	if err := g.api(ctx, &mrs, "projects/:id/merge_requests?state=opened&order_by=created_at&sort=asc&per_page=100", true); err != nil {
		return nil, err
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
	if m.HeadPipeline == nil || m.HeadPipeline.SHA != m.SHA {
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

// glProject is what aries reads of the project's settings.
type glProject struct {
	PipelineMustSucceed bool `json:"only_allow_merge_if_pipeline_succeeds"`
}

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

// PipelineCheck is the name of the one required check of a merge
// request whose head commit has no pipeline yet, when the project
// requires one to pass.
const PipelineCheck = "pipeline"

// Required reads merge request n's required checks on its head commit
// (docs/design/gitlab.md §3.1). With the project's "Pipelines must
// succeed" on, each job and bridge of the head pipeline not allowed to
// fail is required, and with no pipeline on the head commit yet, one
// pending check, PipelineCheck; with it off, none is. Each external
// status check is required too, where the instance has them.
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
	if p.PipelineMustSucceed {
		if m.HeadPipeline == nil || m.HeadPipeline.SHA != m.SHA {
			res = append(res, forge.Check{Name: PipelineCheck, Required: true, Conclusion: forge.Pending})
		} else {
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
	return append(res, sc...), nil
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
// bridges.
func (g *GitLab) jobs(ctx context.Context, p int64) ([]glJob, error) {
	id := strconv.FormatInt(p, 10)
	var jobs, bridges []glJob
	if err := g.api(ctx, &jobs, "projects/:id/pipelines/"+id+"/jobs?per_page=100", true); err != nil {
		return nil, err
	}
	if err := g.api(ctx, &bridges, "projects/:id/pipelines/"+id+"/bridges?per_page=100", true); err != nil {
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

// Changes is not read of GitLab yet (ErrNotBuilt).
func (g *GitLab) Changes(context.Context, string, []string) ([]forge.Change, error) {
	return nil, ErrNotBuilt
}

// Closed is not read of GitLab yet (ErrNotBuilt).
func (g *GitLab) Closed(context.Context, time.Time) ([]forge.Change, error) {
	return nil, ErrNotBuilt
}

// Detail is not read of GitLab yet (ErrNotBuilt).
func (g *GitLab) Detail(context.Context, forge.Change) (forge.Detail, error) {
	return forge.Detail{}, ErrNotBuilt
}
