package gitlab

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/forge"
)

func recentPage(n int) string {
	return fmt.Sprintf("api projects/:id/merge_requests?state=all&order_by=created_at&sort=desc&per_page=100&page=%d", n)
}

// fillers is a full page of merge requests no issue names.
func fillers(from int) string {
	var b strings.Builder
	b.WriteString("[")
	for i := range perPage {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"iid":%d,"state":"opened","source_branch":"x/ar-zz-%d","created_at":"2026-12-10T00:00:00Z"}`, from+i, from+i)
	}
	return b.String() + "]"
}

// Changes finds the issue's merge requests by branch name among the
// newest, and a named branch's by its own read when the list lacks it,
// oldest first, with their times.
func TestChanges(t *testing.T) {
	t.Parallel()
	tail := `[{"iid":7,"web_url":"u7","state":"merged","target_branch":"main","source_branch":"feature/ar-1-x",
		"created_at":"2026-01-03T00:00:00Z","merged_at":"2026-01-04T00:00:00Z"},
		{"iid":5,"web_url":"u5","state":"closed","target_branch":"main","source_branch":"feature/ar-1-x",
		"created_at":"2026-01-02T00:00:00Z","closed_at":"2026-01-02T12:00:00Z"},
		{"iid":4,"state":"opened","source_branch":"feature/ar-10-y","created_at":"2026-01-02T00:00:00Z"}]`
	named := "api projects/:id/merge_requests?state=all&order_by=created_at&sort=asc&source_branch=named%2Fbranch&per_page=100&page=1"
	g, f := newFake(t, map[string]answer{
		recentPage(1): {out: fillers(1000)},
		recentPage(2): {out: tail},
		named:         {out: `[{"iid":3,"web_url":"u3","state":"opened","target_branch":"main","source_branch":"named/branch","created_at":"2026-01-01T00:00:00Z"}]`},
	})
	got, err := g.Changes(t.Context(), "ar-1", []string{"named/branch", "feature/ar-1-x"})
	if err != nil {
		t.Fatal(err)
	}
	day := func(d, h int) time.Time { return time.Date(2026, 1, d, h, 0, 0, 0, time.UTC) }
	want := []forge.Change{
		{Number: 3, URL: "u3", Base: "main", Branch: "named/branch", State: forge.Open, Opened: day(1, 0)},
		{Number: 5, URL: "u5", Base: "main", Branch: "feature/ar-1-x", State: forge.Closed, Opened: day(2, 0), Closed: day(2, 12)},
		{Number: 7, URL: "u7", Base: "main", Branch: "feature/ar-1-x", State: forge.Merged, Opened: day(3, 0), Merged: day(4, 0)},
	}
	if len(got) != len(want) {
		t.Fatalf("Changes = %+v; want %+v", got, want)
	}
	for i, w := range want {
		c := got[i]
		if c.Number != w.Number || c.URL != w.URL || c.Base != w.Base || c.Branch != w.Branch || c.State != w.State ||
			!c.Opened.Equal(w.Opened) || !c.Merged.Equal(w.Merged) || !c.Closed.Equal(w.Closed) {
			t.Errorf("Changes[%d] = %+v; want %+v", i, c, w)
		}
	}

	// The list is read once: another issue's capture reads no page again.
	n := len(f.calls)
	if _, err := g.Changes(t.Context(), "ar-2", nil); err != nil || len(f.calls) != n {
		t.Errorf("a second Changes = %v after %d more calls; want none", err, len(f.calls)-n)
	}
}

// Changes reads the newest maxMRs merge requests and no more. When they
// reach it, an issue's older merge request may be past them: with no
// branch named it refuses (ErrCut), since the issue's own branch is
// matched by name alone; with one named, each branch named or matched
// is read by its own filter, which covers what the list left out, and
// the list's entries are not used.
func TestChangesCut(t *testing.T) {
	t.Parallel()
	full := map[string]answer{recentPage(maxMRs/perPage + 1): {out: "[]"}}
	for p := 1; p <= maxMRs/perPage; p++ {
		full[recentPage(p)] = answer{out: fillers(p * 1000)}
	}
	// exactly maxMRs is the whole list
	g, f := newFake(t, full)
	if got, err := g.Changes(t.Context(), "ar-zz-1000", nil); err != nil || len(got) != 1 || len(f.calls) != maxMRs/perPage+1 {
		t.Errorf("Changes of exactly %d = %+v, %v after %d calls; want one after %d", maxMRs, got, err, len(f.calls), maxMRs/perPage+1)
	}

	full[recentPage(maxMRs/perPage+1)] = answer{out: fillers(9000)}
	g, f = newFake(t, full)
	if got, err := g.Changes(t.Context(), "ar-zz-1000", nil); !errors.Is(err, ErrCut) || len(f.calls) != maxMRs/perPage+1 {
		t.Errorf("Changes past %d with no branch named = %+v, %v after %d calls; want ErrCut after %d", maxMRs, got, err, len(f.calls), maxMRs/perPage+1)
	}

	byBranch := func(b string) string {
		return "api projects/:id/merge_requests?state=all&order_by=created_at&sort=asc&source_branch=" + b + "&per_page=100&page=1"
	}
	answers := maps.Clone(full)
	// the issue's branch the list matched, with an older merge request
	// past the list's end; and a named branch the list matched too
	answers[byBranch("x%2Far-zz-1000")] = answer{out: `[{"iid":2,"state":"closed","source_branch":"x/ar-zz-1000","created_at":"2025-01-01T00:00:00Z","closed_at":"2025-01-02T00:00:00Z"},
		{"iid":1000,"state":"opened","source_branch":"x/ar-zz-1000","created_at":"2026-12-10T00:00:00Z"}]`}
	answers[byBranch("x%2Far-zz-1001")] = answer{out: `[{"iid":1001,"state":"opened","source_branch":"x/ar-zz-1001","created_at":"2026-12-10T00:00:00Z"}]`}
	g, f = newFake(t, answers)
	got, err := g.Changes(t.Context(), "ar-zz-1000", []string{"x/ar-zz-1001"})
	var ids []int
	for _, c := range got {
		ids = append(ids, c.Number)
	}
	if err != nil || !slices.Equal(ids, []int{2, 1000, 1001}) {
		t.Errorf("Changes past %d with a branch named = %v, %v; want 2, 1000 and 1001, each branch read by itself", maxMRs, ids, err)
	}
	if !slices.Contains(f.calls, byBranch("x%2Far-zz-1000")) || !slices.Contains(f.calls, byBranch("x%2Far-zz-1001")) {
		t.Errorf("calls = %q; want each branch read by its own filter", f.calls)
	}
}

// A merge request merged or closed with no time for it is refused, as
// is a list GitLab cut short or did not answer.
func TestChangesFailsClosed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		page  answer
		unav  bool
		wants string
	}{
		{"merged with no merged_at", answer{out: `[{"iid":7,"state":"merged","source_branch":"feature/ar-1-x","created_at":"2026-01-03T00:00:00Z"}]`}, false, "merged_at"},
		{"closed with no closed_at", answer{out: `[{"iid":7,"state":"closed","source_branch":"feature/ar-1-x","created_at":"2026-01-03T00:00:00Z"}]`}, false, "closed_at"},
		{"no created_at", answer{out: `[{"iid":7,"state":"opened","source_branch":"feature/ar-1-x"}]`}, false, "created_at"},
		{"a cut answer", answer{out: `[{"iid":7,"state":"merged","source_br`}, false, "not JSON"},
		{"GitLab down", answer{stderr: "glab: 502 Bad Gateway (HTTP 502)"}, true, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, _ := newFake(t, map[string]answer{recentPage(1): tc.page})
			_, err := g.Changes(t.Context(), "ar-1", nil)
			switch {
			case err == nil:
				t.Fatal("Changes: no error")
			case forge.IsUnavailable(err) != tc.unav:
				t.Errorf("Changes = %v; Unavailable %v, want %v", err, forge.IsUnavailable(err), tc.unav)
			case !strings.Contains(err.Error(), tc.wants):
				t.Errorf("Changes = %v; want it to name %q", err, tc.wants)
			}
		})
	}
}

func closedPage(n int) string {
	return fmt.Sprintf("api projects/:id/merge_requests?state=closed&updated_after=2026-12-01T00%%3A00%%3A00Z&order_by=created_at&sort=asc&per_page=100&page=%d", n)
}

// Closed lists the merge requests closed unmerged since then, by
// GitLab's own filter, and keeps only those closed in the window, each
// once.
func TestClosed(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	page := `[{"iid":9,"web_url":"u9","state":"closed","source_branch":"fix/ar-9-z","target_branch":"main",
		"created_at":"2026-11-20T00:00:00Z","closed_at":"2026-12-02T00:00:00Z"},
		{"iid":9,"web_url":"u9","state":"closed","source_branch":"fix/ar-9-z","target_branch":"main",
		"created_at":"2026-11-20T00:00:00Z","closed_at":"2026-12-02T00:00:00Z"},
		{"iid":8,"state":"closed","source_branch":"fix/ar-8-z","created_at":"2026-11-01T00:00:00Z","closed_at":"2026-11-02T00:00:00Z"},
		{"iid":6,"state":"locked","source_branch":"fix/ar-6-z","created_at":"2026-11-01T00:00:00Z"}]`
	g, _ := newFake(t, map[string]answer{closedPage(1): {out: page}})
	got, err := g.Closed(t.Context(), since)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Number != 9 || got[0].Branch != "fix/ar-9-z" || got[0].State != forge.Closed ||
		!got[0].Closed.Equal(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("Closed = %+v; want merge request 9 alone", got)
	}
}

// Closed reads every page, and refuses a list past maxMRs rather than
// leave a change out.
func TestClosedPages(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	full := func(from int) string {
		var b strings.Builder
		b.WriteString("[")
		for i := range perPage {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"iid":%d,"state":"closed","created_at":"2026-12-01T00:00:00Z","closed_at":"2026-12-02T00:00:00Z"}`, from+i)
		}
		return b.String() + "]"
	}
	g, f := newFake(t, map[string]answer{closedPage(1): {out: full(1)}, closedPage(2): {out: "[]"}})
	if got, err := g.Closed(t.Context(), since); err != nil || len(got) != perPage || len(f.calls) != 2 {
		t.Errorf("Closed = %d changes, %v after %d calls; want %d after 2", len(got), err, len(f.calls), perPage)
	}

	// exactly maxMRs: the page past them is empty
	answers := map[string]answer{closedPage(maxMRs/perPage + 1): {out: "[]"}}
	for p := 1; p <= maxMRs/perPage; p++ {
		answers[closedPage(p)] = answer{out: full(p * 1000)}
	}
	g, f = newFake(t, answers)
	if got, err := g.Closed(t.Context(), since); err != nil || len(got) != maxMRs || len(f.calls) != maxMRs/perPage+1 {
		t.Errorf("Closed of exactly %d = %d changes, %v after %d calls; want them all after %d", maxMRs, len(got), err, len(f.calls), maxMRs/perPage+1)
	}

	answers[closedPage(maxMRs/perPage+1)] = answer{out: full(9000)}
	g, f = newFake(t, answers)
	if _, err := g.Closed(t.Context(), since); err == nil || !strings.Contains(err.Error(), "more than") || len(f.calls) != maxMRs/perPage+1 {
		t.Errorf("Closed past %d = %v after %d calls; want a refusal after %d", maxMRs, err, len(f.calls), maxMRs/perPage+1)
	}
}

const (
	mr7         = "api projects/:id/merge_requests/7"
	commitsPath = mr7 + "/commits?per_page=100 --paginate"
	plPath      = mr7 + "/pipelines?per_page=100 --paginate"
	reviewPath  = mr7 + "/reviewers?per_page=100 --paginate"
	notesPath   = mr7 + "/notes?per_page=100 --paginate"
	versions7   = mr7 + "/versions?per_page=100 --paginate"
)

func jobsOf(project string, p int) string {
	return fmt.Sprintf("api projects/%s/pipelines/%d/jobs?per_page=100 --paginate", project, p)
}

func bridgesOf(project string, p int) string {
	return fmt.Sprintf("api projects/%s/pipelines/%d/bridges?per_page=100 --paginate", project, p)
}

// detailAnswers are a merge request's reads: two commits over two pages
// newest first, pipelines of each kind, a review that requested
// changes, notes of each kind, and three versions.
func detailAnswers() map[string]answer {
	return map[string]answer{
		commitsPath: {out: `[{"id":"c2c2c2c","parent_ids":["c1c1c1c","b0b0b0b"],"committed_date":"2026-01-02T00:00:00Z"}]
[{"id":"c1c1c1c","parent_ids":["b0b0b0b"],"committed_date":"2026-01-01T00:00:00Z"}]`},
		plPath: {out: `[
{"id":107,"sha":"c2c2c2c","ref":"feature/ar-1-x","status":"skipped","source":"push","created_at":"2026-01-02T12:40:00Z","updated_at":"2026-01-02T12:41:00Z"},
{"id":106,"sha":"c2c2c2c","ref":"feature/ar-1-x","status":"running","source":"push","created_at":"2026-01-02T12:30:00Z","updated_at":"2026-01-02T12:31:00Z"},
{"id":105,"sha":"d1d1d1d","ref":"refs/merge-requests/7/train","status":"success","source":"merge_request_event","created_at":"2026-01-02T12:00:00Z","updated_at":"2026-01-02T12:10:00Z"},
{"id":104,"sha":"c2c2c2c","ref":"feature/ar-1-x","status":"canceled","source":"push","created_at":"2026-01-02T11:01:00Z","updated_at":"2026-01-02T11:02:00Z"},
{"id":103,"sha":"e1e1e1e","ref":"refs/merge-requests/7/merge","status":"success","source":"merge_request_event","created_at":"2026-01-02T11:00:00Z","updated_at":"2026-01-02T11:09:00Z"}]
[{"id":102,"project_id":7,"sha":"c1c1c1c","ref":"feature/ar-1-x","status":"failed","source":"push","created_at":"2026-01-01T10:10:00Z","updated_at":"2026-01-01T10:15:00Z"},
{"id":101,"project_id":57,"sha":"c1c1c1c","ref":"feature/ar-1-x","status":"failed","source":"push","created_at":"2026-01-01T10:00:00Z","updated_at":"2026-01-01T10:05:00Z"}]`},
		// 101 ran in the source fork, project 57, and its jobs are there
		jobsOf("57", 101):    {out: `[{"name":"test","status":"failed","failure_reason":"script_failure"},{"name":"lint","status":"failed","allow_failure":true},{"name":"build","status":"success"}]`},
		bridgesOf("57", 101): {out: `[{"name":"deploy","status":"failed","failure_reason":"downstream_pipeline_failed"}]`},
		jobsOf("7", 102):     {out: `[{"name":"test","status":"failed","failure_reason":"runner_system_failure"}]`},
		bridgesOf("7", 102):  {out: `[]`},
		"api projects/:id/repository/commits/e1e1e1e": {out: `{"id":"e1e1e1e","parent_ids":["b0b0b0b","c2c2c2c"]}`},
		reviewPath: {out: `[{"user":{"id":1},"state":"requested_changes"},{"user":{"id":2},"state":"reviewed"},{"user":{"id":3},"state":"unreviewed"}]`},
		notesPath: {out: `[{"type":"DiffNote","system":false},{"type":"DiffNote","system":false}]
[{"type":null,"system":true},{"type":"DiscussionNote","system":false},{"type":"DiffNote","system":true}]`},
		versions7: {out: `[{"id":3,"head_commit_sha":"c2c2c2c"},{"id":2,"head_commit_sha":"c9c9c9c"},{"id":1,"head_commit_sha":"c1c1c1c"}]`},
	}
}

// fakeGit stands in for the fetch and git's ancestry.
type fakeGit struct {
	fetchErr  error
	fetched   []string
	ancestors map[[2]string]bool
	asked     [][2]string
}

func (f *fakeGit) fetch(_ context.Context, _, remote, refspec string) error {
	f.fetched = append(f.fetched, remote+" "+refspec)
	return f.fetchErr
}

func (f *fakeGit) ancestor(_ context.Context, _, a, b string) (bool, error) {
	f.asked = append(f.asked, [2]string{a, b})
	return f.ancestors[[2]string{a, b}], nil
}

func newDetail(t *testing.T, answers map[string]answer, git *fakeGit) (*GitLab, *fakeGlab) {
	g, f := newFake(t, answers)
	g.Fetch, g.Ancestor = git.fetch, git.ancestor
	return g, f
}

// Detail reads a merge request's commits oldest first, each pipeline as
// a run (a merged-results one on the head it merged, a train's in the
// queue, each pipeline on one commit the next attempt), a failed
// pipeline's failed jobs, the reviews and diff notes, and a force push
// from its versions once its head is fetched.
func TestDetail(t *testing.T) {
	t.Parallel()
	git := &fakeGit{ancestors: map[[2]string]bool{{"c1c1c1c", "c2c2c2c"}: true}}
	g, _ := newDetail(t, detailAnswers(), git)
	d, err := g.Detail(t.Context(), forge.Change{Number: 7, Branch: "feature/ar-1-x"})
	if err != nil {
		t.Fatal(err)
	}
	at := func(d, h, m int) time.Time { return time.Date(2026, 1, d, h, m, 0, 0, time.UTC) }
	wantCommits := []forge.Commit{
		{SHA: "c1c1c1c", Parents: []string{"b0b0b0b"}, At: at(1, 0, 0)},
		{SHA: "c2c2c2c", Parents: []string{"c1c1c1c", "b0b0b0b"}, At: at(2, 0, 0)},
	}
	if !slices.EqualFunc(d.Commits, wantCommits, func(a, b forge.Commit) bool {
		return a.SHA == b.SHA && slices.Equal(a.Parents, b.Parents) && a.At.Equal(b.At)
	}) {
		t.Errorf("Commits = %+v; want %+v", d.Commits, wantCommits)
	}
	wantRuns := []forge.CIRun{
		{ID: "101", Workflow: "push", Attempt: 1, SHA: "c1c1c1c", Conclusion: forge.Fail, Started: at(1, 10, 0), Finished: at(1, 10, 5), FailedJobs: []string{"deploy", "test"}},
		{ID: "102", Workflow: "push", Attempt: 2, SHA: "c1c1c1c", Conclusion: forge.Infra, Started: at(1, 10, 10), Finished: at(1, 10, 15), FailedJobs: []string{"test"}},
		{ID: "103", Workflow: "merge_request_event", Attempt: 1, SHA: "c2c2c2c", Conclusion: forge.Pass, Started: at(2, 11, 0), Finished: at(2, 11, 9)},
		// a push pipeline on the commit a merged-results one ran on is
		// its source's first attempt, not the commit's second
		{ID: "104", Workflow: "push", Attempt: 1, SHA: "c2c2c2c", Conclusion: forge.Cancelled, Started: at(2, 11, 1), Finished: at(2, 11, 2)},
		{ID: "105", Workflow: "merge_request_event", Attempt: 1, SHA: "d1d1d1d", Queue: true, Conclusion: forge.Pass, Started: at(2, 12, 0), Finished: at(2, 12, 10)},
		{ID: "106", Workflow: "push", Attempt: 2, SHA: "c2c2c2c", Conclusion: forge.Pending, Started: at(2, 12, 30), Finished: at(2, 12, 31)},
		{ID: "107", Workflow: "push", Attempt: 3, SHA: "c2c2c2c", Conclusion: forge.Pass, Started: at(2, 12, 40), Finished: at(2, 12, 41)},
	}
	if !slices.EqualFunc(d.Runs, wantRuns, func(a, b forge.CIRun) bool {
		return a.ID == b.ID && a.Workflow == b.Workflow && a.Attempt == b.Attempt && a.SHA == b.SHA && a.Queue == b.Queue &&
			a.Conclusion == b.Conclusion && a.Started.Equal(b.Started) && a.Finished.Equal(b.Finished) && slices.Equal(a.FailedJobs, b.FailedJobs)
	}) {
		t.Errorf("Runs =\n%+v\nwant\n%+v", d.Runs, wantRuns)
	}
	if d.ChangesRequested != 1 || d.Comments != 2 {
		t.Errorf("ChangesRequested, Comments = %d, %d; want 1, 2", d.ChangesRequested, d.Comments)
	}
	if !d.Fetched || d.FetchErr != nil || !slices.Equal(git.fetched, []string{"origin refs/merge-requests/7/head"}) {
		t.Errorf("Fetched %v (%v) by %q; want origin refs/merge-requests/7/head", d.Fetched, d.FetchErr, git.fetched)
	}
	if !d.Rewritten || d.RewriteUnread || !slices.Equal(git.asked, [][2]string{{"c1c1c1c", "c2c2c2c"}, {"c9c9c9c", "c2c2c2c"}}) {
		t.Errorf("Rewritten = %v (unread %v) after asking %q; want true once c9c9c9c is not in the newest head's history", d.Rewritten, d.RewriteUnread, git.asked)
	}
}

// Versions each in the next one's history are no force push.
func TestDetailNotRewritten(t *testing.T) {
	t.Parallel()
	git := &fakeGit{ancestors: map[[2]string]bool{{"c1c1c1c", "c2c2c2c"}: true, {"c9c9c9c", "c2c2c2c"}: true}}
	g, _ := newDetail(t, detailAnswers(), git)
	g.Remote = "upstream"
	d, err := g.Detail(t.Context(), forge.Change{Number: 7})
	if err != nil || d.Rewritten || !slices.Equal(git.fetched, []string{"upstream refs/merge-requests/7/head"}) {
		t.Errorf("Detail = Rewritten %v, %v, fetched %q; want false from upstream", d.Rewritten, err, git.fetched)
	}
}

// The force-push rule over a real repository, through gitx.IsAncestor:
// versions each in the next one's history are no force push; an older
// version's head the repository lacks once the newest is here (a push
// that dropped it) is one, as is a head on another line.
func TestDetailRewrittenGit(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...).Output() //nolint:gosec // fixed binary, the test's own argv
		if err != nil {
			t.Fatalf("git %s: %v", strings.Join(args, " "), err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "one")
	one := git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m", "two")
	two := git("rev-parse", "HEAD")
	git("switch", "-q", "-c", "other", one)
	git("commit", "-q", "--allow-empty", "-m", "apart")
	apart := git("rev-parse", "HEAD")
	const missing = "0123456789abcdef0123456789abcdef01234567"

	tests := []struct {
		name   string
		heads  []string // oldest first
		want   bool
		unread bool
	}{
		{"each in the next one's history", []string{one, two}, false, false},
		{"one version", []string{two}, false, false},
		{"an older head the repository lacks", []string{missing, two}, true, false},
		{"a middle head the repository lacks", []string{one, missing, two}, true, false},
		{"a head on another line", []string{apart, two}, true, false},
		{"the newest head missing", []string{one, missing}, false, true},
	}
	for _, tc := range tests {
		answers := detailAnswers()
		var vs []string
		for i, h := range slices.Backward(tc.heads) {
			vs = append(vs, fmt.Sprintf(`{"id":%d,"head_commit_sha":%q}`, i+1, h))
		}
		answers[versions7] = answer{out: "[" + strings.Join(vs, ",") + "]"}
		g, _ := newFake(t, answers)
		g.Dir = dir
		g.Fetch = func(context.Context, string, string, string) error { return nil }
		d, err := g.Detail(t.Context(), forge.Change{Number: 7})
		if err != nil || d.Fetched == tc.unread || d.Rewritten != tc.want || d.RewriteUnread != tc.unread {
			t.Errorf("%s: Detail = Rewritten %v, unread %v, Fetched %v (%v), %v; want Rewritten %v, unread %v", tc.name, d.Rewritten, d.RewriteUnread, d.Fetched, d.FetchErr, err, tc.want, tc.unread)
		}
	}
}

// A head that could not be fetched leaves Rewritten false with the
// fetch's error, and the versions unread.
func TestDetailFetchFails(t *testing.T) {
	t.Parallel()
	answers := detailAnswers()
	delete(answers, versions7)
	git := &fakeGit{fetchErr: errors.New("git fetch: no such ref")}
	g, _ := newDetail(t, answers, git)
	d, err := g.Detail(t.Context(), forge.Change{Number: 7})
	if err != nil || d.Fetched || d.FetchErr == nil || d.Rewritten || !d.RewriteUnread || len(git.asked) > 0 {
		t.Errorf("Detail = Fetched %v, FetchErr %v, Rewritten %v, unread %v, %v; want the fetch's error and a force push not ruled out", d.Fetched, d.FetchErr, d.Rewritten, d.RewriteUnread, err)
	}
}

// git failing to read the fetched commits is the fetch's failure, as
// the record counts it, not GitLab's.
func TestDetailGitFails(t *testing.T) {
	t.Parallel()
	g, _ := newDetail(t, detailAnswers(), &fakeGit{})
	g.Ancestor = func(context.Context, string, string, string) (bool, error) {
		return false, errors.New("git rev-parse: broken")
	}
	d, err := g.Detail(t.Context(), forge.Change{Number: 7})
	if err != nil || d.Fetched || d.FetchErr == nil || d.Rewritten || !d.RewriteUnread || len(d.Runs) == 0 {
		t.Errorf("Detail = Fetched %v, FetchErr %v, Rewritten %v, unread %v, %v; want git's error as the fetch's, a force push not ruled out, the rest read", d.Fetched, d.FetchErr, d.Rewritten, d.RewriteUnread, err)
	}
}

// --workflow names the pipelines' sources that count; the others are
// neither read nor numbered.
func TestDetailWorkflows(t *testing.T) {
	t.Parallel()
	answers := detailAnswers()
	delete(answers, "api projects/:id/repository/commits/e1e1e1e")
	g, _ := newDetail(t, answers, &fakeGit{})
	g.Workflows = []string{"push"}
	d, err := g.Detail(t.Context(), forge.Change{Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range d.Runs {
		ids = append(ids, r.ID+"/"+strconv.Itoa(r.Attempt))
	}
	if !slices.Equal(ids, []string{"101/1", "102/2", "104/1", "106/2", "107/3"}) {
		t.Errorf("Runs = %q; want the pushes' alone, numbered among themselves", ids)
	}
}

// What Detail cannot read whole, or reads in a form it does not know,
// fails it: the record says the host's part is missing rather than
// count what it did not see.
func TestDetailFailsClosed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		edit  map[string]answer
		unav  bool
		wants string
	}{
		{"a cut answer", map[string]answer{commitsPath: {out: `[{"id":"c2c2c2c","parent_ids":["c1c1`}}, false, "not JSON"},
		{"GitLab down", map[string]answer{plPath: {stderr: "glab: 502 Bad Gateway (HTTP 502)"}}, true, ""},
		{"a commit with no parents given", map[string]answer{commitsPath: {out: `[{"id":"c2c2c2c","committed_date":"2026-01-02T00:00:00Z"}]`}}, false, "parent_ids"},
		{"a commit id that is not hex", map[string]answer{commitsPath: {out: `[{"id":"main","parent_ids":[],"committed_date":"2026-01-02T00:00:00Z"}]`}}, false, "commit id"},
		{"a pipeline with no id", map[string]answer{plPath: {out: `[{"sha":"c1c1c1c","status":"success","created_at":"2026-01-01T00:00:00Z"}]`}}, false, "pipeline"},
		{"reviewers not answered", map[string]answer{reviewPath: {stderr: "glab: 404 Not Found (HTTP 404)"}}, false, "reviewers"},
		{"a version head that is not hex", map[string]answer{versions7: {out: `[{"id":2,"head_commit_sha":"c2c2c2c"},{"id":1,"head_commit_sha":"HEAD"}]`}}, false, "version"},
		{"a merge pipeline's commit not answered", map[string]answer{"api projects/:id/repository/commits/e1e1e1e": {stderr: "glab: 502 Bad Gateway (HTTP 502)"}}, true, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			answers := detailAnswers()
			maps.Copy(answers, tc.edit)
			g, _ := newDetail(t, answers, &fakeGit{})
			g.Policy = forge.Policy{Attempts: 1}
			_, err := g.Detail(t.Context(), forge.Change{Number: 7})
			switch {
			case err == nil:
				t.Fatal("Detail: no error")
			case forge.IsUnavailable(err) != tc.unav:
				t.Errorf("Detail = %v; Unavailable %v, want %v", err, forge.IsUnavailable(err), tc.unav)
			case !strings.Contains(err.Error(), tc.wants):
				t.Errorf("Detail = %v; want it to name %q", err, tc.wants)
			}
		})
	}
}

// A merged-results pipeline whose merge GitLab no longer has (404) stays
// on its own commit: it counts, on no commit of the change.
func TestDetailMergeCommitGone(t *testing.T) {
	t.Parallel()
	answers := detailAnswers()
	answers["api projects/:id/repository/commits/e1e1e1e"] = answer{stderr: "glab: 404 Not Found (HTTP 404)"}
	g, _ := newDetail(t, answers, &fakeGit{})
	d, err := g.Detail(t.Context(), forge.Change{Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(d.Runs, func(r forge.CIRun) bool { return r.ID == "103" })
	if i < 0 || d.Runs[i].SHA != "e1e1e1e" || d.Runs[i].Attempt != 1 {
		t.Errorf("Runs = %+v; want 103 on e1e1e1e, attempt 1", d.Runs)
	}
}
