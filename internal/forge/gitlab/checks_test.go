package gitlab

import (
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/forge"
)

const (
	mrPath      = "api projects/:id/merge_requests/8"
	projectPath = "api projects/:id"
	jobsPath    = "api projects/:id/pipelines/41/jobs?per_page=100 --paginate"
	bridgesPath = "api projects/:id/pipelines/41/bridges?per_page=100 --paginate"
	statusPath  = "api projects/:id/merge_requests/8/status_checks --paginate"
	mustSucceed = `{"only_allow_merge_if_pipeline_succeeds":true}`
	mayFail     = `{"only_allow_merge_if_pipeline_succeeds":false}`
	noSetting   = `{"id":7}`
	jobsOut     = `[{"name":"lint","status":"success","allow_failure":false,"web_url":"https://gitlab.example.com/j/1"},
		{"name":"test","status":"failed","failure_reason":"script_failure","allow_failure":false},
		{"name":"deploy","status":"manual","allow_failure":true},
		{"name":"flaky","status":"failed","allow_failure":true}]`
	bridgesOut = `[{"name":"downstream","status":"running","allow_failure":false}]`
	noStatus   = "glab: 404 Not Found (HTTP 404)"
)

// mrJSON is merge request 8 at head abc, with its head pipeline 41 at
// sha and ref and of status, or none when sha is "".
func mrJSON(sha, ref, status, mergeStatus string) string {
	p := "null"
	if sha != "" {
		p = `{"id":41,"sha":"` + sha + `","ref":"` + ref + `","status":"` + status + `"}`
	}
	return `{"iid":8,"state":"opened","sha":"abc","detailed_merge_status":"` + mergeStatus + `","head_pipeline":` + p + `}`
}

var (
	ciJobs = []forge.Check{
		{Name: "lint", Required: true, Conclusion: forge.Pass, Link: "https://gitlab.example.com/j/1"},
		{Name: "test", Required: true, Conclusion: forge.Fail},
		{Name: "downstream", Required: true, Conclusion: forge.Pending},
	}
	pending = forge.Check{Name: PipelineCheck, Required: true, Conclusion: forge.Pending}
)

// merge adds to answers the read of commit sha, a merge pipeline's.
func merge(answers map[string]answer, sha, commit string) map[string]answer {
	answers["api projects/:id/repository/commits/"+sha] = answer{out: commit}
	return answers
}

func pipeline(c forge.Conclusion) forge.Check {
	return forge.Check{Name: PipelineCheck, Required: true, Conclusion: c}
}

func TestRequired(t *testing.T) {
	t.Parallel()
	withJobs := func(mr, project string) map[string]answer {
		return map[string]answer{mrPath: {out: mr}, projectPath: {out: project}, jobsPath: {out: jobsOut},
			bridgesPath: {out: bridgesOut}, statusPath: {stderr: noStatus}}
	}
	noJobs := func(mr, project string) map[string]answer {
		return map[string]answer{mrPath: {out: mr}, projectPath: {out: project}, statusPath: {out: "[]"}}
	}
	for _, tc := range []struct {
		name    string
		answers map[string]answer
		want    []forge.Check
		err     string
		unavail bool
	}{
		{
			name:    "pipelines must succeed: the pipeline, and the jobs and bridges not allowed to fail",
			answers: withJobs(mrJSON("abc", "feature", "failed", "ci_must_pass"), mustSucceed),
			want: append(append([]forge.Check{pipeline(forge.Fail)}, ciJobs...),
				forge.Check{Name: MergeStatusCheck, Required: true, Conclusion: forge.Pending}),
		},
		{
			name: "a pipeline that failed with no jobs (a broken .gitlab-ci.yml)",
			answers: map[string]answer{mrPath: {out: mrJSON("abc", "feature", "failed", "mergeable")}, projectPath: {out: mustSucceed},
				jobsPath: {out: "[]"}, bridgesPath: {out: "[]"}, statusPath: {out: "[]"}},
			want: []forge.Check{pipeline(forge.Fail)},
		},
		{
			name: "every job allowed to fail, still running: the pipeline holds",
			answers: map[string]answer{mrPath: {out: mrJSON("abc", "feature", "running", "mergeable")}, projectPath: {out: mustSucceed},
				jobsPath: {out: `[{"name":"x","status":"running","allow_failure":true}]`}, bridgesPath: {out: "[]"}, statusPath: {out: "[]"}},
			want: []forge.Check{pipeline(forge.Pending)},
		},
		{
			name:    "the setting missing is read as on",
			answers: withJobs(mrJSON("abc", "feature", "success", "mergeable"), noSetting),
			want:    append([]forge.Check{pipeline(forge.Pass)}, ciJobs...),
		},
		{
			name: "a merged-results pipeline counts though its commit is the merge, a merge of the head",
			answers: merge(withJobs(mrJSON("e3e3e3e", "refs/merge-requests/8/merge", "success", "mergeable"), mustSucceed),
				"e3e3e3e", `{"parent_ids":["5ba5e","abc"]}`),
			want: append([]forge.Check{pipeline(forge.Pass)}, ciJobs...),
		},
		{
			name: "a merge train's pipeline counts",
			answers: merge(withJobs(mrJSON("7a7a7a7", "refs/merge-requests/8/train", "success", "mergeable"), mustSucceed),
				"7a7a7a7", `{"parent_ids":["5ba5e","abc"]}`),
			want: append([]forge.Check{pipeline(forge.Pass)}, ciJobs...),
		},
		{
			name: "a merged-results pipeline of an older head does not: pending",
			answers: merge(noJobs(mrJSON("e3e3e3e", "refs/merge-requests/8/merge", "success", "mergeable"), mustSucceed),
				"e3e3e3e", `{"parent_ids":["5ba5e","0ld"]}`),
			want: []forge.Check{pending},
		},
		{
			name: "nor one whose first parent, the target's tip, is the head (a branch reset to the target)",
			answers: merge(noJobs(mrJSON("e3e3e3e", "refs/merge-requests/8/merge", "success", "mergeable"), mustSucceed),
				"e3e3e3e", `{"parent_ids":["abc","0ld"]}`),
			want: []forge.Check{pending},
		},
		{
			name: "nor one with the head as a parent among three",
			answers: merge(noJobs(mrJSON("e3e3e3e", "refs/merge-requests/8/merge", "success", "mergeable"), mustSucceed),
				"e3e3e3e", `{"parent_ids":["5ba5e","abc","0ld"]}`),
			want: []forge.Check{pending},
		},
		{
			name: "a merge commit GitLab no longer has is pending, not a failure",
			answers: map[string]answer{mrPath: {out: mrJSON("e3e3e3e", "refs/merge-requests/8/merge", "success", "mergeable")},
				projectPath: {out: mustSucceed}, statusPath: {out: "[]"},
				"api projects/:id/repository/commits/e3e3e3e": {stderr: "glab: 404 Not Found (HTTP 404)"}},
			want: []forge.Check{pending},
		},
		{
			name: "reading the merge commit with GitLab down is unavailable",
			answers: map[string]answer{mrPath: {out: mrJSON("e3e3e3e", "refs/merge-requests/8/merge", "success", "mergeable")},
				projectPath: {out: mustSucceed},
				"api projects/:id/repository/commits/e3e3e3e": {stderr: "glab: 502 Bad Gateway (HTTP 502)"}},
			unavail: true,
		},
		{
			name:    "another merge request's merge ref does not",
			answers: noJobs(mrJSON("e3e3e3e", "refs/merge-requests/9/merge", "success", "mergeable"), mustSucceed),
			want:    []forge.Check{pending},
		},
		{
			name:    "nor one whose number only begins with this one's",
			answers: noJobs(mrJSON("e3e3e3e", "refs/merge-requests/80/merge", "success", "mergeable"), mustSucceed),
			want:    []forge.Check{pending},
		},
		{
			name:    "a merge ref whose commit is not an id is not read",
			answers: noJobs(mrJSON("../x", "refs/merge-requests/8/merge", "success", "mergeable"), mustSucceed),
			want:    []forge.Check{pending},
		},
		{
			name: "GitLab has not checked the merge request since its push: held",
			answers: map[string]answer{mrPath: {out: mrJSON("abc", "feature", "success", "checking")}, projectPath: {out: mayFail},
				statusPath: {out: "[]"}},
			want: []forge.Check{{Name: MergeStatusCheck, Required: true, Conclusion: forge.Pending}},
		},
		{
			name:    "pipelines need not succeed: none",
			answers: map[string]answer{mrPath: {out: mrJSON("abc", "feature", "failed", "mergeable")}, projectPath: {out: mayFail}, statusPath: {stderr: "glab: 403 Forbidden (HTTP 403)"}},
			want:    []forge.Check{},
		},
		{
			name:    "no pipeline on the head yet: one pending",
			answers: noJobs(mrJSON("", "", "", "ci_still_running"), mustSucceed),
			want:    []forge.Check{pending, {Name: MergeStatusCheck, Required: true, Conclusion: forge.Pending}},
		},
		{
			name:    "the head pipeline is an older commit's: one pending",
			answers: noJobs(mrJSON("0ld", "feature", "success", "mergeable"), mustSucceed),
			want:    []forge.Check{pending},
		},
		{
			name: "external status checks are required",
			answers: map[string]answer{mrPath: {out: mrJSON("abc", "feature", "success", "mergeable")}, projectPath: {out: mayFail},
				statusPath: {out: `[{"name":"security","status":"passed"},{"name":"legal","status":"failed"},{"name":"perf","status":"pending"}]`}},
			want: []forge.Check{
				{Name: "security", Required: true, Conclusion: forge.Pass},
				{Name: "legal", Required: true, Conclusion: forge.Fail},
				{Name: "perf", Required: true, Conclusion: forge.Pending},
			},
		},
		{
			name:    "GitLab says status checks must pass: held though none was read",
			answers: map[string]answer{mrPath: {out: mrJSON("abc", "feature", "success", "status_checks_must_pass")}, projectPath: {out: mayFail}, statusPath: {stderr: noStatus}},
			want:    []forge.Check{{Name: MergeStatusCheck, Required: true, Conclusion: forge.Pending}},
		},
		{
			name: "status checks failing otherwise is an error",
			answers: map[string]answer{mrPath: {out: mrJSON("abc", "feature", "success", "mergeable")}, projectPath: {out: mayFail},
				statusPath: {stderr: "glab: 400 Bad Request (HTTP 400)"}},
			err: "HTTP 400",
		},
		{
			name:    "the merge request not found is an error",
			answers: map[string]answer{mrPath: {stderr: "glab: 404 Not Found (HTTP 404)"}},
			err:     "404",
		},
		{
			name:    "GitLab down is unavailable",
			answers: map[string]answer{mrPath: {stderr: "glab: 502 Bad Gateway (HTTP 502)"}},
			unavail: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, _ := newFake(t, tc.answers)
			got, err := g.Required(t.Context(), 8)
			switch {
			case tc.unavail:
				if !forge.IsUnavailable(err) {
					t.Fatalf("Required = %v; want Unavailable", err)
				}
				return
			case tc.err != "":
				if err == nil || !strings.Contains(err.Error(), tc.err) || forge.IsUnavailable(err) {
					t.Fatalf("Required = %+v, %v; want an error naming %q", got, err, tc.err)
				}
				return
			case err != nil:
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("Required =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

// The project's settings are read once for a list of merge requests.
func TestRequiredReadsSettingsOnce(t *testing.T) {
	t.Parallel()
	g, f := newFake(t, map[string]answer{mrPath: {out: mrJSON("abc", "feature", "success", "mergeable")}, projectPath: {out: mayFail}, statusPath: {out: "[]"}})
	for range 3 {
		if _, err := g.Required(t.Context(), 8); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for _, c := range f.calls {
		if c == projectPath {
			n++
		}
	}
	if n != 1 {
		t.Errorf("read the project %d times; want once", n)
	}
}

func TestChange(t *testing.T) {
	t.Parallel()
	list := "api projects/:id/merge_requests?state=all&order_by=created_at&sort=desc&per_page=1&source_branch=fix%2Far-1+x"
	g, _ := newFake(t, map[string]answer{
		list:     {out: `[{"iid":8}]`},
		mrPath:   {out: `{"iid":8,"web_url":"u8","state":"merged","source_branch":"fix/ar-1 x","sha":"abc","head_pipeline":{"id":41,"sha":"abc"}}`},
		jobsPath: {out: jobsOut}, bridgesPath: {out: bridgesOut},
	})
	c, err := g.Change(t.Context(), "fix/ar-1 x")
	if err != nil {
		t.Fatal(err)
	}
	if c == nil || c.Number != 8 || c.State != forge.Merged || c.Head != "abc" || len(c.Checks) != 5 {
		t.Fatalf("Change = %+v; want MR 8, merged, with 5 checks", c)
	}
	if c.Checks[2] != (forge.Check{Name: "deploy", Conclusion: forge.Pending}) {
		t.Errorf("Change's deploy check = %+v; want pending, not required", c.Checks[2])
	}

	none, _ := newFake(t, map[string]answer{
		"api projects/:id/merge_requests?state=all&order_by=created_at&sort=desc&per_page=1&source_branch=b": {out: "[]"}})
	if c, err := none.Change(t.Context(), "b"); c != nil || err != nil {
		t.Errorf("Change of a branch with no MR = %+v, %v; want nil, nil", c, err)
	}
}
