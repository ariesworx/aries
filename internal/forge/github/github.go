// Package github is the forge GitHub, read through the gh on PATH with
// whatever account gh is signed in to, in the repository Dir
// (docs/design/forge.md; decision 67: the client reads the host, never
// ariesd). It implements [forge.Forge] and maps GitHub's words (PR
// states, mergeable, check buckets and conclusions, the merge_group
// event) to the forge's neutral ones; nothing outside it reads them.
//
// It runs gh pr list, view, checks and diff, gh run list and view, and
// for a change's detail gh api's reads of its commits, run attempts,
// reviews, comments and timeline. Every call goes through forge.Call: a
// timeout, a bounded retry, and *forge.Unavailable for a forge that was
// not reached.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ariesworx/aries/internal/forge"
)

// GitHub is the forge over gh. The zero value but Dir reads github.com
// through the real gh.
type GitHub struct {
	Dir string
	// Host is the GitHub Enterprise Server host gh is handed as GH_HOST,
	// "" for github.com (forge.Resolved.Host).
	Host string
	// Remote is the git remote a change's ref is fetched from; "origin"
	// when empty.
	Remote string
	// Workflows, when set, are the only workflows whose runs count as
	// attempts in a change's Detail, by name; empty counts every
	// workflow a change runs.
	Workflows []string
	// Environ is the environment gh runs in, with Host set; nil is the
	// process's. Tests replace it.
	Environ func() []string
	// Run runs gh and Fetch fetches a ref; tests replace them, and nil
	// runs the real ones.
	Run   forge.Run
	Fetch func(ctx context.Context, dir, remote, refspec string) error
	// Policy is each call's timeout and retries; the zero value is
	// forge.Default.
	Policy forge.Policy

	prs   []ghPR
	queue []ghRun
}

var _ forge.Forge = (*GitHub)(nil)

// MaxOpen is the most open pull requests one list reads.
const MaxOpen = forge.MaxOpen

// Name is the forge's name in a record.
func (g *GitHub) Name() string { return string(forge.GitHub) }

// call runs gh under the forge's policy, handing it Host: a forge that
// could not be reached is a *forge.Unavailable.
func (g *GitHub) call(ctx context.Context, args ...string) ([]byte, error) {
	return forge.Call(ctx, g.Policy, g.runner(), g.Dir, "gh", args...)
}

// runner is Run, or else the real command. With Host set (held to the
// checkout's origin, forge.Resolved), gh is handed GH_HOST=Host; and
// unless gh has signed in to that host (hostListed), the enterprise
// tokens are left out of its environment, since gh sends either to any
// host that is not github.com (docs/design/forge.md §3).
func (g *GitHub) runner() forge.Run {
	switch {
	case g.Run != nil:
		return g.Run
	case g.Host == "":
		return forge.Command
	}
	return forge.CommandIn(g.hostEnv(runtime.GOOS))
}

// hostEnv is gh's environment for Host on goos: the process's (or
// Environ's), with GH_HOST set to Host, and the enterprise tokens left
// out unless gh's hosts.yml lists Host. Names are matched as goos
// matches them: on Windows without regard to case (APPDATA,
// gh_enterprise_token).
func (g *GitHub) hostEnv(goos string) []string {
	base := os.Environ()
	if g.Environ != nil {
		base = g.Environ()
	}
	same := func(a, b string) bool {
		if goos == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	getenv := func(k string) string {
		for _, kv := range slices.Backward(base) {
			if name, v, ok := strings.Cut(kv, "="); ok && same(name, k) {
				return v
			}
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	dir := configDir(getenv, home, goos)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(g.Dir, dir) // gh resolves it from where it runs
	}
	drop := []string{"GH_HOST"}
	if !hostListed(dir, g.Host) {
		drop = append(drop, enterpriseTokens...)
	}
	env := make([]string, 0, len(base)+1)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(drop, func(d string) bool { return same(name, d) }) {
			env = append(env, kv)
		}
	}
	return append(env, "GH_HOST="+g.Host)
}

// enterpriseTokens are the variables gh reads a token for a host other
// than github.com from.
var enterpriseTokens = []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}

// configDir is gh's configuration directory, as gh finds it:
// GH_CONFIG_DIR, else XDG_CONFIG_HOME's gh, else on Windows APPDATA's
// "GitHub CLI", else ~/.config/gh. getenv matches names as the system
// does.
func configDir(getenv func(string) string, home, goos string) string {
	switch {
	case getenv("GH_CONFIG_DIR") != "":
		return getenv("GH_CONFIG_DIR")
	case getenv("XDG_CONFIG_HOME") != "":
		return filepath.Join(getenv("XDG_CONFIG_HOME"), "gh")
	case goos == "windows" && getenv("APPDATA") != "":
		return filepath.Join(getenv("APPDATA"), "GitHub CLI")
	}
	return filepath.Join(home, ".config", "gh")
}

// maxHostsFile bounds what hostListed reads of hosts.yml.
const maxHostsFile = 1 << 20

// hostListed reports whether gh's hosts.yml in dir names host as one of
// its top-level keys, the hosts gh has signed in to. It reads the keys
// alone, never a value (a token may be stored there), and logs nothing;
// a file it cannot read or parse, or one that is not a regular file (a
// FIFO would block the read), lists no host. A key must equal host:
// one with a port or a trailing dot does not.
func hostListed(dir, host string) bool {
	path := filepath.Join(dir, "hosts.yml")
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path) //nolint:gosec // gh's own configuration, by gh's rules
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxHostsFile))
	if err != nil {
		return false
	}
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return false
	}
	keys := doc.Content[0].Content
	for i := 0; i < len(keys); i += 2 {
		if strings.EqualFold(keys[i].Value, host) {
			return true
		}
	}
	return false
}

// openFields are what Open reads of each pull request.
const openFields = "number,url,title,baseRefName,headRefName,headRefOid,isDraft,isCrossRepository,mergeable,labels,commits,files"

// Open lists the open pull requests, oldest first: their fields, merge
// state, labels, commit messages and changed paths.
func (g *GitHub) Open(ctx context.Context) ([]forge.Change, error) {
	out, err := g.call(ctx, "pr", "list", "--state", "open", "--limit", strconv.Itoa(MaxOpen), "--json", openFields)
	if err != nil {
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	return parseOpen(out)
}

func parseOpen(b []byte) ([]forge.Change, error) {
	var v []struct {
		Number    int    `json:"number"`
		URL       string `json:"url"`
		Title     string `json:"title"`
		Base      string `json:"baseRefName"`
		Branch    string `json:"headRefName"`
		Head      string `json:"headRefOid"`
		Draft     bool   `json:"isDraft"`
		Fork      bool   `json:"isCrossRepository"`
		Mergeable string `json:"mergeable"`
		Labels    []struct {
			Name string `json:"name"`
		} `json:"labels"`
		Commits []struct {
			Headline string `json:"messageHeadline"`
			Body     string `json:"messageBody"`
		} `json:"commits"`
		Files []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("gh pr list printed what is not its JSON: %w", err)
	}
	out := make([]forge.Change, 0, len(v))
	for _, p := range v {
		c := forge.Change{Number: p.Number, URL: p.URL, Title: p.Title, Base: p.Base, Branch: p.Branch, Head: p.Head,
			State: forge.Open, Draft: p.Draft, Fork: p.Fork, Mergeable: mergeable(p.Mergeable)}
		for _, l := range p.Labels {
			c.Labels = append(c.Labels, l.Name)
		}
		for _, m := range p.Commits {
			c.Messages = append(c.Messages, m.Headline+"\n\n"+m.Body)
		}
		for _, f := range p.Files {
			c.Files = append(c.Files, forge.File{Path: f.Path})
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b forge.Change) int { return a.Number - b.Number })
	return out, nil
}

// mergeable maps GitHub's mergeable to the forge's.
func mergeable(s string) forge.Merge {
	switch strings.ToUpper(s) {
	case "MERGEABLE":
		return forge.MergeClean
	case "CONFLICTING":
		return forge.MergeConflicting
	}
	return forge.MergeUnknown
}

// state maps a pull request's state to the forge's; a PR closed is
// Closed only when it was not merged. A state gh left empty or one it
// adds is "", which no reader takes for open.
func state(s string, merged bool) forge.State {
	switch {
	case strings.EqualFold(s, "MERGED") || merged:
		return forge.Merged
	case strings.EqualFold(s, "CLOSED"):
		return forge.Closed
	case strings.EqualFold(s, "OPEN"):
		return forge.Open
	}
	return ""
}

// Required reads pull request n's required checks on its head commit.
// gh exits non-zero when one failed or is pending, and prints them all
// the same; a pull request with none is an empty list. A cancelled
// check whose job ran no step is Infra (cancelled reads why).
func (g *GitHub) Required(ctx context.Context, n int) ([]forge.Check, error) {
	out, err := g.call(ctx, "pr", "checks", strconv.Itoa(n), "--required", "--json", "name,bucket,link")
	var cs []struct {
		Name   string `json:"name"`
		Bucket string `json:"bucket"`
		Link   string `json:"link"`
	}
	trimmed := strings.TrimSpace(string(out))
	if jerr := json.Unmarshal([]byte(trimmed), &cs); jerr != nil || trimmed == "" {
		if err != nil && strings.Contains(err.Error(), "no required checks reported") {
			return nil, nil
		}
		if err == nil {
			err = errors.New("printed what is not its JSON")
		}
		return nil, fmt.Errorf("gh pr checks: %w", err)
	}
	res := make([]forge.Check, 0, len(cs))
	ran := g.ranSteps(ctx)
	for _, c := range cs {
		ch := forge.Check{Name: c.Name, Required: true, Link: c.Link}
		switch c.Bucket {
		case "pass":
			ch.Conclusion = forge.Pass
		case "fail":
			ch.Conclusion = forge.Fail
		case "skipping":
			ch.Conclusion = forge.Skipped
		case "cancel":
			if ch.Conclusion, err = cancelled(c.Link, ran); err != nil {
				return nil, err
			}
		default: // pending, or a bucket gh adds
			ch.Conclusion = forge.Pending
		}
		res = append(res, ch)
	}
	return res, nil
}

// Files reads pull request n's diff against its base.
func (g *GitHub) Files(ctx context.Context, n int) ([]forge.File, error) {
	out, err := g.call(ctx, "pr", "diff", strconv.Itoa(n), "--color", "never")
	if err != nil {
		return nil, fmt.Errorf("gh pr diff: %w", err)
	}
	fs, err := forge.ParseDiff(out)
	if err != nil {
		return nil, fmt.Errorf("gh pr diff: %w", err)
	}
	return fs, nil
}

// Change runs `gh pr view BRANCH --json number,url,state,headRefOid,
// statusCheckRollup`, and `gh run view` for each cancelled check
// (cancelled); nil when the branch has no pull request.
func (g *GitHub) Change(ctx context.Context, branch string) (*forge.Change, error) {
	out, err := g.call(ctx, "pr", "view", branch, "--json", "number,url,state,headRefOid,statusCheckRollup")
	if err != nil {
		if !forge.IsUnavailable(err) && strings.Contains(err.Error(), "no pull requests found") {
			return nil, nil
		}
		return nil, fmt.Errorf("gh pr view: %w", err)
	}
	return parseView(out, branch, g.ranSteps(ctx))
}

// ghCheck is one entry of gh's statusCheckRollup: a check run (name,
// status, conclusion and its details link) or a commit status (context
// and state).
type ghCheck struct {
	Name       string `json:"name"`
	Context    string `json:"context"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
	DetailsURL string `json:"detailsUrl"`
}

func parseView(b []byte, branch string, ran jobRan) (*forge.Change, error) {
	var v struct {
		Number int       `json:"number"`
		URL    string    `json:"url"`
		State  string    `json:"state"`
		Head   string    `json:"headRefOid"`
		Checks []ghCheck `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("gh pr view printed what is not its JSON: %w", err)
	}
	c := &forge.Change{Number: v.Number, URL: v.URL, Branch: branch, State: state(v.State, false), Head: v.Head}
	for _, k := range v.Checks {
		concl, err := rollupConclusion(k, ran)
		if err != nil {
			return nil, err
		}
		c.Checks = append(c.Checks, forge.Check{Name: cmpOr(k.Name, k.Context), Conclusion: concl, Link: k.DetailsURL})
	}
	return c, nil
}

// rollupConclusion maps one check of a rollup. One that failed, errored,
// timed out or wants an action is the work's (Fail). One that failed to
// start or went stale never ran, and is the forge's (Infra); a
// cancelled one is either, as cancelled says.
func rollupConclusion(c ghCheck, ran jobRan) (forge.Conclusion, error) {
	result := c.Conclusion
	if c.State != "" {
		result = c.State
	}
	switch strings.ToUpper(result) {
	case "SUCCESS", "NEUTRAL":
		return forge.Pass, nil
	case "SKIPPED":
		return forge.Skipped, nil
	case "FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED":
		return forge.Fail, nil
	case "CANCELLED":
		return cancelled(c.DetailsURL, ran)
	case "STARTUP_FAILURE", "STALE":
		return forge.Infra, nil
	}
	// "", PENDING, EXPECTED, or a check run not COMPLETED
	return forge.Pending, nil
}

// jobRan reports whether the Actions job behind a check's link ran any
// step; ok is false when the link names no Actions job.
type jobRan func(link string) (ran, ok bool, err error)

// cancelled is a cancelled check's conclusion: Infra when its job ran
// no step, as a job cancelled in the queue, before a runner took it,
// has none; Cancelled when it ran one (cancelled at its timeout, say),
// when its link names no Actions job, or when the job could not be
// read. A check's own times cannot tell: GitHub starts a queued job's
// check run at its creation. A forge that could not be reached is
// returned.
func cancelled(link string, ran jobRan) (forge.Conclusion, error) {
	if ran == nil {
		return forge.Cancelled, nil
	}
	r, ok, err := ran(link)
	switch {
	case forge.IsUnavailable(err):
		return "", err
	case err == nil && ok && !r:
		return forge.Infra, nil
	}
	return forge.Cancelled, nil
}

// ranSteps is the jobRan of GitHub: `gh run view --job JOB --json jobs`,
// one call for each cancelled check, the job read from its link. It
// reads the job by its id whatever the run's attempt; `gh run view RUN`
// would list the latest attempt's jobs alone.
func (g *GitHub) ranSteps(ctx context.Context) jobRan {
	return func(link string) (bool, bool, error) {
		_, job, ok := actionsJob(link)
		if !ok {
			return false, false, nil
		}
		out, err := g.call(ctx, "run", "view", "--job", job, "--json", "jobs")
		if err != nil {
			return false, true, fmt.Errorf("gh run view --job %s: %w", job, err)
		}
		ran, err := jobRanSteps(out, job)
		return ran, true, err
	}
}

// actionsJob reads the run and job ids from an Actions check's link,
// …/actions/runs/RUN/job/JOB.
func actionsJob(link string) (run, job string, ok bool) {
	_, rest, found := strings.Cut(link, "/actions/runs/")
	if !found {
		return "", "", false
	}
	run, rest, found = strings.Cut(rest, "/job/")
	if !found {
		return "", "", false
	}
	job, _, _ = strings.Cut(rest, "?")
	job = strings.TrimSuffix(job, "/")
	if !isNumber(run) || !isNumber(job) {
		return "", "", false
	}
	return run, job, true
}

func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// jobRanSteps reads `gh run view --json jobs` and reports whether job
// ran a step: one in progress, or completed other than skipped. A job
// the run does not list counts as having run, so that what cannot be
// read stays the change's.
func jobRanSteps(b []byte, job string) (bool, error) {
	var v struct {
		Jobs []struct {
			ID    int64 `json:"databaseId"`
			Steps []struct {
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"steps"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return true, fmt.Errorf("gh run view printed what is not its JSON: %w", err)
	}
	for _, j := range v.Jobs {
		if strconv.FormatInt(j.ID, 10) != job {
			continue
		}
		for _, st := range j.Steps {
			status, concl := strings.ToLower(st.Status), strings.ToLower(st.Conclusion)
			if status == "in_progress" || (status == "completed" && concl != "skipped" && concl != "") {
				return true, nil
			}
		}
		return false, nil
	}
	return true, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
