package gitlab

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/forge"
)

// fakeGlab answers glab by its argv, joined with spaces: the output, and
// the stderr of a failure. An argv it does not know fails the test.
type fakeGlab struct {
	t       *testing.T
	answers map[string]answer
	calls   []string
}

type answer struct {
	out    string
	stderr string
}

func (f *fakeGlab) run(_ context.Context, _, name string, args ...string) ([]byte, error) {
	f.t.Helper()
	if name != "glab" {
		f.t.Fatalf("ran %s; want glab", name)
	}
	key := strings.Join(args, " ")
	f.calls = append(f.calls, key)
	a, ok := f.answers[key]
	if !ok {
		f.t.Fatalf("glab %s: not expected", key)
	}
	if a.stderr != "" {
		return []byte(a.out), &forge.ExitError{Err: errors.New("exit status 1"), Stderr: a.stderr}
	}
	return []byte(a.out), nil
}

func newFake(t *testing.T, answers map[string]answer) (*GitLab, *fakeGlab) {
	f := &fakeGlab{t: t, answers: answers}
	return &GitLab{Run: f.run, Policy: forge.Policy{Attempts: 1}}, f
}

func openPage(n int) string {
	return "api projects/:id/merge_requests?state=opened&order_by=created_at&sort=asc&per_page=100&page=" + strconv.Itoa(n)
}

var openPath = openPage(1)

func TestOpen(t *testing.T) {
	t.Parallel()
	page := `[{"iid":12,"web_url":"https://gitlab.example.com/acme/app/-/merge_requests/12","title":"Draft: fix","state":"opened",
		"target_branch":"main","source_branch":"fix/ar-1-x","sha":"bbb","draft":true,"source_project_id":7,"target_project_id":7,
		"labels":["rework"],"has_conflicts":false,"detailed_merge_status":"draft_status"},
		{"iid":3,"web_url":"u3","title":"feature","state":"opened","target_branch":"main","source_branch":"feature/ar-2-y",
		"sha":"aaa","draft":false,"source_project_id":9,"target_project_id":7,"labels":[],"has_conflicts":true,
		"detailed_merge_status":"conflict"},
		{"iid":5,"web_url":"u5","title":"t","state":"opened","target_branch":"main","source_branch":"b","sha":"ccc",
		"source_project_id":7,"target_project_id":7,"detailed_merge_status":"checking"}]`
	g, _ := newFake(t, map[string]answer{openPath: {out: page}})
	got, err := g.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Change{
		{Number: 3, URL: "u3", Title: "feature", Base: "main", Branch: "feature/ar-2-y", Head: "aaa", State: forge.Open,
			Fork: true, Mergeable: forge.MergeConflicting, Labels: []string{}},
		{Number: 5, URL: "u5", Title: "t", Base: "main", Branch: "b", Head: "ccc", State: forge.Open, Mergeable: forge.MergeUnknown},
		{Number: 12, URL: "https://gitlab.example.com/acme/app/-/merge_requests/12", Title: "Draft: fix", Base: "main",
			Branch: "fix/ar-1-x", Head: "bbb", State: forge.Open, Draft: true, Mergeable: forge.MergeClean, Labels: []string{"rework"}},
	}
	if len(got) != len(want) {
		t.Fatalf("Open = %+v; want %+v", got, want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Number != w.Number || g.URL != w.URL || g.Title != w.Title || g.Base != w.Base || g.Branch != w.Branch ||
			g.Head != w.Head || g.State != w.State || g.Draft != w.Draft || g.Fork != w.Fork || g.Mergeable != w.Mergeable ||
			strings.Join(g.Labels, ",") != strings.Join(w.Labels, ",") {
			t.Errorf("Open[%d] = %+v; want %+v", i, g, w)
		}
	}
}

// Open reads full pages until one is short, and never past MaxOpen.
func TestOpenPages(t *testing.T) {
	t.Parallel()
	pageOf := func(from int) string {
		var b strings.Builder
		b.WriteString("[")
		for i := range perPage {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"iid":%d,"state":"opened","detailed_merge_status":"mergeable"}`, from+i)
		}
		return b.String() + "]"
	}
	g, f := newFake(t, map[string]answer{openPage(1): {out: pageOf(1)}, openPage(2): {out: pageOf(101)}})
	got, err := g.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != MaxOpen || len(f.calls) != MaxOpen/perPage || got[0].Number != 1 || got[MaxOpen-1].Number != MaxOpen {
		t.Errorf("Open read %d pages and %d changes; want %d pages and %d, oldest first", len(f.calls), len(got), MaxOpen/perPage, MaxOpen)
	}

	short, f := newFake(t, map[string]answer{openPage(1): {out: pageOf(1)}, openPage(2): {out: "[]"}})
	if got, err := short.Open(t.Context()); err != nil || len(got) != perPage || len(f.calls) != 2 {
		t.Errorf("Open = %d changes, %v after %d calls; want %d after 2", len(got), err, len(f.calls), perPage)
	}
}

func TestOpenNotJSON(t *testing.T) {
	t.Parallel()
	g, _ := newFake(t, map[string]answer{openPath: {out: "<html>"}})
	if _, err := g.Open(t.Context()); err == nil {
		t.Fatal("Open of what is not JSON: no error")
	}
}

// A glab that could not reach GitLab, or whose sign-in GitLab refused,
// is Unavailable, never an answer.
func TestOpenUnavailable(t *testing.T) {
	t.Parallel()
	for _, stderr := range []string{"glab: 503 Service Unavailable (HTTP 503)", "glab: 401 Unauthorized (HTTP 401)"} {
		g, _ := newFake(t, map[string]answer{openPath: {stderr: stderr}})
		_, err := g.Open(t.Context())
		if !forge.IsUnavailable(err) {
			t.Errorf("%s: Open = %v; want Unavailable", stderr, err)
		}
	}
}

func TestStateAndMerge(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]forge.State{"opened": forge.Open, "merged": forge.Merged, "closed": forge.Closed, "locked": "", "": "", "reopened": ""} {
		if got := state(in); got != want {
			t.Errorf("state(%q) = %q; want %q", in, got, want)
		}
	}
	for _, tc := range []struct {
		conflicts bool
		status    string
		want      forge.Merge
	}{
		{false, "mergeable", forge.MergeClean},
		{false, "not_approved", forge.MergeClean},
		{false, "ci_must_pass", forge.MergeClean},
		{false, "need_rebase", forge.MergeClean},
		{false, "status_checks_must_pass", forge.MergeClean},
		{true, "mergeable", forge.MergeConflicting},
		{false, "conflict", forge.MergeConflicting},
		{false, "unchecked", forge.MergeUnknown},
		{false, "checking", forge.MergeUnknown},
		{false, "preparing", forge.MergeUnknown},
		{false, "approvals_syncing", forge.MergeUnknown},
		{false, "", forge.MergeUnknown},
		{false, "a_status_gitlab_adds", forge.MergeUnknown},
	} {
		if got := mergeable(tc.conflicts, tc.status); got != tc.want {
			t.Errorf("mergeable(%v, %q) = %q; want %q", tc.conflicts, tc.status, got, tc.want)
		}
	}
}

func TestJobConclusion(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		job  glJob
		want forge.Conclusion
	}{
		{glJob{Status: "success"}, forge.Pass},
		{glJob{Status: "failed", FailureReason: "script_failure"}, forge.Fail},
		{glJob{Status: "failed", FailureReason: "job_execution_timeout"}, forge.Fail},
		{glJob{Status: "failed"}, forge.Fail},
		{glJob{Status: "failed", FailureReason: "a_reason_gitlab_adds"}, forge.Fail},
		{glJob{Status: "failed", FailureReason: "runner_system_failure"}, forge.Infra},
		{glJob{Status: "failed", FailureReason: "stuck_or_timeout_failure"}, forge.Infra},
		{glJob{Status: "failed", FailureReason: "scheduler_failure"}, forge.Infra},
		{glJob{Status: "failed", FailureReason: "api_failure"}, forge.Infra},
		{glJob{Status: "failed", FailureReason: "runner_unsupported"}, forge.Infra},
		{glJob{Status: "failed", FailureReason: "unmet_prerequisites"}, forge.Infra},
		{glJob{Status: "failed", FailureReason: "data_integrity_failure"}, forge.Infra},
		{glJob{Status: "failed", FailureReason: "no_matching_runner"}, forge.Infra},
		{glJob{Status: "canceled", StartedAt: &started}, forge.Cancelled},
		{glJob{Status: "canceled"}, forge.Infra},
		{glJob{Status: "canceled", StartedAt: &time.Time{}}, forge.Infra},
		{glJob{Status: "skipped"}, forge.Skipped},
		{glJob{Status: "manual"}, forge.Pending},
		{glJob{Status: "created"}, forge.Pending},
		{glJob{Status: "pending"}, forge.Pending},
		{glJob{Status: "running"}, forge.Pending},
		{glJob{Status: "waiting_for_resource"}, forge.Pending},
		{glJob{Status: "a_status_gitlab_adds"}, forge.Pending},
	} {
		if got := tc.job.conclusion(); got != tc.want {
			t.Errorf("%+v.conclusion() = %q; want %q", tc.job, got, tc.want)
		}
	}
}

func TestPipelineConclusion(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]forge.Conclusion{"success": forge.Pass, "failed": forge.Fail, "canceled": forge.Cancelled,
		"skipped": forge.Skipped, "running": forge.Pending, "created": forge.Pending, "manual": forge.Pending, "": forge.Pending} {
		if got := pipelineConclusion(in); got != want {
			t.Errorf("pipelineConclusion(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestNotBuilt(t *testing.T) {
	t.Parallel()
	g := &GitLab{}
	if g.Name() != "gitlab" {
		t.Errorf("Name() = %q", g.Name())
	}
	if _, err := g.Changes(t.Context(), "ar-1", nil); !errors.Is(err, ErrNotBuilt) {
		t.Errorf("Changes = %v; want ErrNotBuilt", err)
	}
	if _, err := g.Closed(t.Context(), time.Time{}); !errors.Is(err, ErrNotBuilt) {
		t.Errorf("Closed = %v; want ErrNotBuilt", err)
	}
	if _, err := g.Detail(t.Context(), forge.Change{}); !errors.Is(err, ErrNotBuilt) {
		t.Errorf("Detail = %v; want ErrNotBuilt", err)
	}
}
