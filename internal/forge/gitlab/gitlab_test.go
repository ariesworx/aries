package gitlab

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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

const openPath = "api projects/:id/merge_requests?state=opened&order_by=created_at&sort=asc&per_page=100 --paginate"

func TestOpen(t *testing.T) {
	t.Parallel()
	// two pages, as --paginate prints them
	page1 := `[{"iid":12,"web_url":"https://gitlab.example.com/acme/app/-/merge_requests/12","title":"Draft: fix","state":"opened",
		"target_branch":"main","source_branch":"fix/ar-1-x","sha":"bbb","draft":true,"source_project_id":7,"target_project_id":7,
		"labels":["rework"],"has_conflicts":false,"detailed_merge_status":"draft_status"}]`
	page2 := `[{"iid":3,"web_url":"u3","title":"feature","state":"opened","target_branch":"main","source_branch":"feature/ar-2-y",
		"sha":"aaa","draft":false,"source_project_id":9,"target_project_id":7,"labels":[],"has_conflicts":true,
		"detailed_merge_status":"conflict"},
		{"iid":5,"web_url":"u5","title":"t","state":"opened","target_branch":"main","source_branch":"b","sha":"ccc",
		"source_project_id":7,"target_project_id":7,"detailed_merge_status":"checking"}]`
	g, _ := newFake(t, map[string]answer{openPath: {out: page1 + "\n" + page2}})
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
			!slices.Equal(g.Labels, w.Labels) {
			t.Errorf("Open[%d] = %+v; want %+v", i, g, w)
		}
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
		{true, "mergeable", forge.MergeConflicting},
		{false, "conflict", forge.MergeConflicting},
		{false, "unchecked", forge.MergeUnknown},
		{false, "checking", forge.MergeUnknown},
		{false, "preparing", forge.MergeUnknown},
		{false, "approvals_syncing", forge.MergeUnknown},
		{false, "", forge.MergeUnknown},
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

const (
	mrPath       = "api projects/:id/merge_requests/8"
	projectPath  = "api projects/:id"
	jobsPath     = "api projects/:id/pipelines/41/jobs?per_page=100 --paginate"
	bridgesPath  = "api projects/:id/pipelines/41/bridges?per_page=100 --paginate"
	statusPath   = "api projects/:id/merge_requests/8/status_checks --paginate"
	mrWithHead   = `{"iid":8,"state":"opened","sha":"abc","head_pipeline":{"id":41,"sha":"abc"}}`
	mrStaleHead  = `{"iid":8,"state":"opened","sha":"def","head_pipeline":{"id":41,"sha":"abc"}}`
	mrNoPipeline = `{"iid":8,"state":"opened","sha":"abc","head_pipeline":null}`
	mustSucceed  = `{"only_allow_merge_if_pipeline_succeeds":true}`
	mayFail      = `{"only_allow_merge_if_pipeline_succeeds":false}`
	jobsOut      = `[{"name":"lint","status":"success","allow_failure":false,"web_url":"https://gitlab.example.com/j/1"},
		{"name":"test","status":"failed","failure_reason":"script_failure","allow_failure":false},
		{"name":"deploy","status":"manual","allow_failure":true},
		{"name":"flaky","status":"failed","allow_failure":true}]`
	bridgesOut = `[{"name":"downstream","status":"running","allow_failure":false}]`
)

func TestRequired(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		answers map[string]answer
		want    []forge.Check
		err     string
		unavail bool
	}{
		{
			name: "pipelines must succeed: the jobs and bridges not allowed to fail",
			answers: map[string]answer{mrPath: {out: mrWithHead}, projectPath: {out: mustSucceed}, jobsPath: {out: jobsOut},
				bridgesPath: {out: bridgesOut}, statusPath: {stderr: "glab: 404 Not Found (HTTP 404)"}},
			want: []forge.Check{
				{Name: "lint", Required: true, Conclusion: forge.Pass, Link: "https://gitlab.example.com/j/1"},
				{Name: "test", Required: true, Conclusion: forge.Fail},
				{Name: "downstream", Required: true, Conclusion: forge.Pending},
			},
		},
		{
			name:    "pipelines need not succeed: none",
			answers: map[string]answer{mrPath: {out: mrWithHead}, projectPath: {out: mayFail}, statusPath: {stderr: "glab: 403 Forbidden (HTTP 403)"}},
			want:    []forge.Check{},
		},
		{
			name: "no pipeline on the head yet: one pending",
			answers: map[string]answer{mrPath: {out: mrNoPipeline}, projectPath: {out: mustSucceed},
				statusPath: {out: "[]"}},
			want: []forge.Check{{Name: PipelineCheck, Required: true, Conclusion: forge.Pending}},
		},
		{
			name: "the head pipeline is an older commit's: one pending",
			answers: map[string]answer{mrPath: {out: mrStaleHead}, projectPath: {out: mustSucceed},
				statusPath: {out: "[]"}},
			want: []forge.Check{{Name: PipelineCheck, Required: true, Conclusion: forge.Pending}},
		},
		{
			name: "external status checks are required",
			answers: map[string]answer{mrPath: {out: mrWithHead}, projectPath: {out: mayFail},
				statusPath: {out: `[{"name":"security","status":"passed"},{"name":"legal","status":"failed"},{"name":"perf","status":"pending"}]`}},
			want: []forge.Check{
				{Name: "security", Required: true, Conclusion: forge.Pass},
				{Name: "legal", Required: true, Conclusion: forge.Fail},
				{Name: "perf", Required: true, Conclusion: forge.Pending},
			},
		},
		{
			name: "status checks failing otherwise is an error",
			answers: map[string]answer{mrPath: {out: mrWithHead}, projectPath: {out: mayFail},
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
				t.Errorf("Required = %+v; want %+v", got, tc.want)
			}
		})
	}
}

// The project's settings are read once for a list of merge requests.
func TestRequiredReadsSettingsOnce(t *testing.T) {
	t.Parallel()
	g, f := newFake(t, map[string]answer{mrPath: {out: mrWithHead}, projectPath: {out: mayFail}, statusPath: {out: "[]"}})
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

func TestFiles(t *testing.T) {
	t.Parallel()
	diffs := `[
	 {"old_path":"a.go","new_path":"a.go","a_mode":"100644","b_mode":"100644","diff":"@@ -1,3 +1,3 @@\n ctx\n-old\n+new\n+\tt.Skip(\"x\")\n"},
	 {"old_path":"old.go","new_path":"new name.go","a_mode":"100644","b_mode":"100644","renamed_file":true,"diff":""},
	 {"old_path":"gone_test.go","new_path":"gone_test.go","a_mode":"100644","b_mode":"0","deleted_file":true,"diff":"@@ -1,2 +0,0 @@\n-a\n-b\n"},
	 {"old_path":"big_test.go","new_path":"big_test.go","a_mode":"100644","b_mode":"100644","too_large":true,"diff":""},
	 {"old_path":"c_test.go","new_path":"c_test.go","a_mode":"100644","b_mode":"100644","collapsed":true,"diff":""},
	 {"old_path":"img.png","new_path":"img.png","a_mode":"100644","b_mode":"100644","diff":"Binary files a/img.png and b/img.png differ\n"},
	 {"old_path":"empty","new_path":"empty","a_mode":"100644","b_mode":"100644","diff":""},
	 {"old_path":"run.sh","new_path":"run.sh","a_mode":"100644","b_mode":"100755","diff":""},
	 {"old_path":"odd.go","new_path":"odd.go","a_mode":"100644","b_mode":"100644","diff":"not a hunk\n+x\n"}
	]`
	g, _ := newFake(t, map[string]answer{"api projects/:id/merge_requests/8/diffs?per_page=100 --paginate": {out: diffs}})
	got, err := g.Files(t.Context(), 8)
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.File{
		{Path: "a.go", Added: 2, Removed: 1, Skips: 1},
		{Path: "new name.go", Old: "old.go"},
		{Path: "gone_test.go", Removed: 2},
		{Path: "big_test.go", Binary: true},
		{Path: "c_test.go", Binary: true},
		{Path: "img.png", Binary: true},
		{Path: "empty", Binary: true},
		{Path: "run.sh"},
		{Path: "odd.go", Binary: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Files =\n%+v\nwant\n%+v", got, want)
	}
}

// Whatever hunks GitLab sends, a file is read as the one its entry
// names, and nothing panics.
func FuzzDiffFile(f *testing.F) {
	f.Add("@@ -1 +1 @@\n-a\n+b\n")
	f.Add("diff --git a/x b/y\n@@ -1 +1 @@\n+z\n")
	f.Add("Binary files a/x and b/x differ\n")
	f.Add("@@\n+++ b/other\n")
	f.Fuzz(func(t *testing.T, body string) {
		d := glDiff{OldPath: "p", NewPath: "p", AMode: "100644", BMode: "100644", Diff: body}
		got, err := d.file()
		if err != nil {
			return
		}
		if got.Path != "p" || got.Old != "" {
			t.Errorf("file() = %+v; want path p alone", got)
		}
		if got.Added < 0 || got.Removed < 0 || got.Skips > got.Added {
			t.Errorf("file() = %+v: counts out of range", got)
		}
	})
}

// With a self-managed host, glab is handed GITLAB_HOST, the other host
// variables are left out, and the tokens only go to a host glab's
// config.yml lists.
func TestHostEnv(t *testing.T) {
	t.Parallel()
	listed := t.TempDir()
	writeFile(t, filepath.Join(listed, "config.yml"), "git_protocol: ssh\nhosts:\n  gitlab.example.com:\n    token: SECRET-NOT-READ\n    api_protocol: https\n")
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "config.yml"), "hosts:\n  gitlab.com:\n    token: x\n")
	notMap := t.TempDir()
	writeFile(t, filepath.Join(notMap, "config.yml"), "hosts: gitlab.example.com\n")
	fifo := t.TempDir()
	if err := os.Mkdir(filepath.Join(fifo, "config.yml"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := []string{"PATH=/usr/bin", "GITLAB_TOKEN=t1", "GITLAB_ACCESS_TOKEN=t2", "OAUTH_TOKEN=t3", "GITLAB_HOST=evil.example.com",
		"GL_HOST=evil.example.com", "GITLAB_URI=evil.example.com"}
	for _, tc := range []struct {
		name   string
		dir    string
		goos   string
		tokens bool
	}{
		{name: "listed", dir: listed, goos: "linux", tokens: true},
		{name: "another host listed", dir: other, goos: "linux"},
		{name: "hosts not a mapping", dir: notMap, goos: "linux"},
		{name: "config not a regular file", dir: fifo, goos: "linux"},
		{name: "no config", dir: t.TempDir(), goos: "linux"},
		{name: "listed, on windows", dir: listed, goos: "windows", tokens: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := append(slices.Clone(base), "GLAB_CONFIG_DIR="+tc.dir)
			if tc.goos == "windows" {
				env = append(env, "gitlab_token=t4")
			}
			g := &GitLab{Host: "gitlab.example.com", Environ: func() []string { return env }}
			got := g.hostEnv(tc.goos)
			if got[len(got)-1] != "GITLAB_HOST=gitlab.example.com" {
				t.Errorf("env ends %q; want GITLAB_HOST=gitlab.example.com", got[len(got)-1])
			}
			for _, kv := range got[:len(got)-1] {
				name, _, _ := strings.Cut(kv, "=")
				if slices.ContainsFunc(hostVars, func(h string) bool { return strings.EqualFold(h, name) }) {
					t.Errorf("env keeps %s", kv)
				}
				if slices.ContainsFunc(tokens, func(h string) bool { return strings.EqualFold(h, name) }) != tc.tokens &&
					slices.ContainsFunc(tokens, func(h string) bool { return strings.EqualFold(h, name) }) {
					t.Errorf("env keeps %s; want the tokens left out", kv)
				}
			}
			n := 0
			for _, kv := range got {
				if strings.HasPrefix(strings.ToUpper(kv), "GITLAB_TOKEN=") {
					n++
				}
			}
			if tc.tokens && n == 0 {
				t.Errorf("env = %v; want the tokens kept for a host glab lists", got)
			}
		})
	}
}

func TestConfigDir(t *testing.T) {
	t.Parallel()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, tc := range []struct {
		vars map[string]string
		want string
	}{
		{map[string]string{"GLAB_CONFIG_DIR": "/c", "XDG_CONFIG_HOME": "/x"}, "/c"},
		{map[string]string{"XDG_CONFIG_HOME": "/x"}, filepath.Join("/x", "glab-cli")},
		{map[string]string{}, filepath.Join("/home/alice", ".config", "glab-cli")},
	} {
		if got := configDir(env(tc.vars), "/home/alice"); got != tc.want {
			t.Errorf("configDir(%v) = %q; want %q", tc.vars, got, tc.want)
		}
	}
}

// With no host, glab runs in the process's environment; a test's Run
// replaces it either way.
func TestRunner(t *testing.T) {
	t.Parallel()
	stub := func(context.Context, string, string, ...string) ([]byte, error) { return []byte("stub"), nil }
	if out, _ := (&GitLab{Host: "gitlab.example.com", Run: stub}).runner()(t.Context(), "", "glab"); string(out) != "stub" {
		t.Errorf("runner ignored Run")
	}
	if (&GitLab{}).runner() == nil {
		t.Error("runner is nil with no host")
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
