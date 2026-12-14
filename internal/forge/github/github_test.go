package github

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/forge"
)

// fakeGH answers gh's argv from a table: the joined args to output and
// an error.
type fakeGH map[string]struct {
	out string
	err error
}

func (f fakeGH) run(_ context.Context, _, name string, args ...string) ([]byte, error) {
	if name != "gh" {
		return nil, errors.New("ran " + name)
	}
	r, ok := f[strings.Join(args, " ")]
	if !ok {
		return nil, errors.New("unexpected: gh " + strings.Join(args, " "))
	}
	return []byte(r.out), r.err
}

const openList = "pr list --state open --limit 200 --json " + openFields

// Open maps gh's list to changes, oldest first: merge state, labels,
// commit messages and listed paths, forks marked.
func TestOpen(t *testing.T) {
	t.Parallel()
	f := fakeGH{openList: {out: `[
{"number":9,"url":"https://example.com/pr/9","title":"b","baseRefName":"main","headRefName":"docs/ar-a1b2c3d4-x","headRefOid":"def","isDraft":true,"isCrossRepository":true,"mergeable":"UNKNOWN","labels":[],"commits":[],"files":[]},
{"number":8,"url":"https://example.com/pr/8","title":"a","baseRefName":"main","headRefName":"fix/ar-b1b2c3d4-y","headRefOid":"abc","isDraft":false,"isCrossRepository":false,"mergeable":"MERGEABLE","labels":[{"name":"dispatch:rework"}],"commits":[{"messageHeadline":"y","messageBody":"Aries: ar-b1b2c3d4"}],"files":[{"path":"docs/a.md"},{"path":"go.sum"}]},
{"number":7,"url":"https://example.com/pr/7","title":"c","baseRefName":"main","headRefName":"feature/x","headRefOid":"aaa","isDraft":false,"isCrossRepository":false,"mergeable":"CONFLICTING","labels":[],"commits":[],"files":[]}]`}}
	got, err := (&GitHub{Run: f.run}).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Change{
		{Number: 7, URL: "https://example.com/pr/7", Title: "c", Base: "main", Branch: "feature/x", Head: "aaa", State: forge.Open,
			Mergeable: forge.MergeConflicting},
		{Number: 8, URL: "https://example.com/pr/8", Title: "a", Base: "main", Branch: "fix/ar-b1b2c3d4-y", Head: "abc", State: forge.Open,
			Mergeable: forge.MergeClean, Labels: []string{"dispatch:rework"}, Messages: []string{"y\n\nAries: ar-b1b2c3d4"},
			Files: []forge.File{{Path: "docs/a.md"}, {Path: "go.sum"}}},
		{Number: 9, URL: "https://example.com/pr/9", Title: "b", Base: "main", Branch: "docs/ar-a1b2c3d4-x", Head: "def", State: forge.Open,
			Draft: true, Fork: true, Mergeable: forge.MergeUnknown},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Open =\n%+v\nwant\n%+v", got, want)
	}
	if _, err := (&GitHub{Run: fakeGH{}.run}).Open(t.Context()); err == nil {
		t.Error("Open with gh failing: no error")
	}
}

// Required maps gh's buckets; a PR with none is an empty list, and gh's
// non-zero exit with its JSON printed is still an answer.
func TestRequired(t *testing.T) {
	t.Parallel()
	f := fakeGH{
		"pr checks 8 --required --json name,bucket,link": {out: `[{"name":"lint","bucket":"pass"},{"name":"test","bucket":"fail"},{"name":"docs","bucket":"skipping"},{"name":"e2e","bucket":"pending"}]`,
			err: errors.New("exit status 1")},
		"pr checks 9 --required --json name,bucket,link":  {err: errors.New("exit status 1: no required checks reported on the 'docs/ar-a1b2c3d4-x' branch")},
		"pr checks 10 --required --json name,bucket,link": {out: "oops"},
	}
	g := &GitHub{Run: f.run}
	got, err := g.Required(t.Context(), 8)
	want := []forge.Check{
		{Name: "lint", Required: true, Conclusion: forge.Pass},
		{Name: "test", Required: true, Conclusion: forge.Fail},
		{Name: "docs", Required: true, Conclusion: forge.Skipped},
		{Name: "e2e", Required: true, Conclusion: forge.Pending},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Required(8) = %+v, %v; want %+v", got, err, want)
	}
	if got, err := g.Required(t.Context(), 9); got != nil || err != nil {
		t.Errorf("Required with none = %+v, %v", got, err)
	}
	if _, err := g.Required(t.Context(), 10); err == nil {
		t.Error("Required of what is not JSON: no error")
	}
	if _, err := g.Required(t.Context(), 1); err == nil {
		t.Error("Required with gh failing: no error")
	}
}

// Files reads the diff; one gh refuses is an error the caller holds on.
func TestFiles(t *testing.T) {
	t.Parallel()
	f := fakeGH{
		"pr diff 8 --color never": {out: "diff --git a/docs/a.md b/docs/a.md\n--- a/docs/a.md\n+++ b/docs/a.md\n@@ -1 +1 @@\n-x\n+y\n"},
		"pr diff 9 --color never": {err: errors.New("exit status 1: HTTP 406: the diff exceeded the maximum number of lines")},
	}
	g := &GitHub{Run: f.run}
	got, err := g.Files(t.Context(), 8)
	if want := []forge.File{{Path: "docs/a.md", Added: 1, Removed: 1}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Files(8) = %+v, %v; want %+v", got, err, want)
	}
	if _, err := g.Files(t.Context(), 9); err == nil || !strings.Contains(err.Error(), "maximum number of lines") {
		t.Errorf("Files(9) = %v", err)
	}
}

// The jobs of fakeJobs, by link.
const (
	queuedJob  = "https://example.com/o/r/actions/runs/1/job/10"
	startedJob = "https://example.com/o/r/actions/runs/1/job/20"
	downJob    = "https://example.com/o/r/actions/runs/1/job/30"
	otherApp   = "https://ci.example.com/build/7"
)

func fakeJobs(link string) (bool, bool, error) {
	switch link {
	case queuedJob:
		return false, true, nil
	case startedJob:
		return true, true, nil
	case downJob:
		return false, true, &forge.Unavailable{Op: "gh run view", Err: errors.New("HTTP 503")}
	}
	return false, false, nil
}

// Each check of a rollup as gh reports it, mapped to the forge's.
func TestRollupConclusion(t *testing.T) {
	t.Parallel()
	run := func(status, conclusion string) ghCheck { return ghCheck{Status: status, Conclusion: conclusion} }
	canceled := func(link string) ghCheck {
		return ghCheck{Status: "COMPLETED", Conclusion: "CANCELLED", DetailsURL: link}
	}
	tests := []struct {
		name  string
		check ghCheck
		want  forge.Conclusion
		down  bool
	}{
		{name: "success", check: run("COMPLETED", "SUCCESS"), want: forge.Pass},
		{name: "neutral passes", check: run("COMPLETED", "NEUTRAL"), want: forge.Pass},
		{name: "skipped", check: run("COMPLETED", "SKIPPED"), want: forge.Skipped},
		{name: "a status succeeded", check: ghCheck{State: "SUCCESS"}, want: forge.Pass},
		{name: "failed", check: run("COMPLETED", "FAILURE"), want: forge.Fail},
		{name: "running", check: run("IN_PROGRESS", ""), want: forge.Pending},
		{name: "queued", check: run("QUEUED", ""), want: forge.Pending},
		{name: "a status pending", check: ghCheck{State: "PENDING"}, want: forge.Pending},
		{name: "a status error", check: ghCheck{State: "ERROR"}, want: forge.Fail},
		{name: "timed out is the work's", check: run("COMPLETED", "TIMED_OUT"), want: forge.Fail},
		{name: "action required is the work's", check: run("COMPLETED", "ACTION_REQUIRED"), want: forge.Fail},
		// A cancel is the forge's only when its job ran no step.
		{name: "cancelled in the queue", check: canceled(queuedJob), want: forge.Infra},
		{name: "cancelled after its steps began", check: canceled(startedJob), want: forge.Cancelled},
		{name: "cancelled, another app's check", check: canceled(otherApp), want: forge.Cancelled},
		{name: "cancelled, no link", check: run("COMPLETED", "CANCELLED"), want: forge.Cancelled},
		{name: "cancelled, the forge down", check: canceled(downJob), down: true},
		{name: "startup failure", check: run("COMPLETED", "STARTUP_FAILURE"), want: forge.Infra},
		{name: "stale", check: run("COMPLETED", "STALE"), want: forge.Infra},
	}
	for _, tc := range tests {
		got, err := rollupConclusion(tc.check, fakeJobs)
		if forge.IsUnavailable(err) != tc.down || got != tc.want {
			t.Errorf("%s: rollupConclusion = %q, %v; want %q (unavailable %v)", tc.name, got, err, tc.want, tc.down)
		}
	}
	c, err := parseView([]byte(`{"number":7,"url":"https://example.com/pr/7","state":"OPEN","headRefOid":"abc","statusCheckRollup":[{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"CANCELLED","detailsUrl":"`+queuedJob+`"},{"__typename":"StatusContext","context":"cla","state":"SUCCESS"}]}`), "fix/x", fakeJobs)
	want := &forge.Change{Number: 7, URL: "https://example.com/pr/7", Branch: "fix/x", State: forge.Open, Head: "abc", Checks: []forge.Check{
		{Name: "test", Conclusion: forge.Infra, Link: queuedJob}, {Name: "cla", Conclusion: forge.Pass}}}
	if err != nil || !reflect.DeepEqual(c, want) {
		t.Errorf("parseView = %+v, %v; want %+v", c, err, want)
	}
}

func TestState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s      string
		merged bool
		want   forge.State
	}{
		{"OPEN", false, forge.Open}, {"MERGED", true, forge.Merged}, {"MERGED", false, forge.Merged},
		{"CLOSED", false, forge.Closed}, {"CLOSED", true, forge.Merged},
		{"open", false, forge.Open}, {"", false, ""}, {"LOCKED", false, ""},
	} {
		if got := state(tc.s, tc.merged); got != tc.want {
			t.Errorf("state(%q, %v) = %q; want %q", tc.s, tc.merged, got, tc.want)
		}
	}
}

func TestActionsJob(t *testing.T) {
	t.Parallel()
	tests := []struct {
		link, run, job string
		ok             bool
	}{
		{"https://example.com/o/r/actions/runs/144383947351/job/412345678901", "144383947351", "412345678901", true},
		{"https://example.com/o/r/actions/runs/1/job/2?pr=400", "1", "2", true},
		{"https://example.com/o/r/actions/runs/1", "", "", false},
		{"https://example.com/o/r/actions/runs/x/job/2", "", "", false},
		{"https://ci.example.com/build/7", "", "", false},
		{"", "", "", false},
	}
	for _, tc := range tests {
		run, job, ok := actionsJob(tc.link)
		if run != tc.run || job != tc.job || ok != tc.ok {
			t.Errorf("actionsJob(%q) = %q, %q, %v; want %q, %q, %v", tc.link, run, job, ok, tc.run, tc.job, tc.ok)
		}
	}
}

// jobRanSteps reads gh's jobs in the shape GitHub gives: a job canceled
// in the queue has no step, while its check run's start is its creation
// and its end seconds later, so only the steps tell.
func TestJobRanSteps(t *testing.T) {
	t.Parallel()
	const jobs = `{"jobs":[
 {"databaseId":10,"status":"completed","conclusion":"cancelled","startedAt":"2026-12-06T10:00:00Z","completedAt":"2026-12-06T10:00:07Z","steps":[]},
 {"databaseId":20,"status":"completed","conclusion":"cancelled","startedAt":"2026-12-06T10:00:00Z","completedAt":"2026-12-06T10:30:00Z","steps":[
   {"name":"Set up job","status":"completed","conclusion":"success","number":1},
   {"name":"Test","status":"completed","conclusion":"cancelled","number":2},
   {"name":"Post","status":"completed","conclusion":"skipped","number":3}]},
 {"databaseId":30,"status":"completed","conclusion":"cancelled","steps":[
   {"name":"Test","status":"completed","conclusion":"skipped","number":1}]},
 {"databaseId":40,"status":"in_progress","conclusion":"","steps":[
   {"name":"Test","status":"in_progress","conclusion":"","number":1}]}]}`
	tests := []struct {
		job  string
		want bool
	}{
		{"10", false}, // canceled in the queue
		{"20", true},  // canceled at its timeout
		{"30", false}, // every step skipped
		{"40", true},
		{"99", true}, // not listed: the change's
	}
	for _, tc := range tests {
		got, err := jobRanSteps([]byte(jobs), tc.job)
		if err != nil || got != tc.want {
			t.Errorf("jobRanSteps(job %s) = %v, %v; want %v", tc.job, got, err, tc.want)
		}
	}
	if ran, err := jobRanSteps([]byte("not json"), "10"); err == nil || !ran {
		t.Errorf("jobRanSteps of what is not JSON = %v, %v; want ran and an error", ran, err)
	}
}

// A cancelled required check's job is read with gh run view, once, and
// is Infra when the job ran no step; a forge down for that read fails
// the read.
func TestRequiredCancelledJob(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, jobs string
		down       bool
		want       forge.Conclusion
	}{
		{name: "queued", jobs: `{"jobs":[{"databaseId":7,"steps":[]}]}`, want: forge.Infra},
		{name: "started", jobs: `{"jobs":[{"databaseId":7,"steps":[{"status":"completed","conclusion":"success"}]}]}`, want: forge.Cancelled},
		{name: "down", down: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var views []string
			run := func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
				switch {
				case args[0] == "pr" && args[1] == "checks":
					return []byte(`[{"name":"test","bucket":"cancel","link":"https://example.com/o/r/actions/runs/5/job/7"}]`), errors.New("exit status 1")
				case args[0] == "run" && args[1] == "view":
					views = append(views, strings.Join(args, " "))
					if tc.down {
						return nil, &forge.ExitError{Err: errors.New("exit status 1"), Stderr: "HTTP 502: Bad Gateway"}
					}
					return []byte(tc.jobs), nil
				}
				return nil, errors.New("unexpected")
			}
			got, err := (&GitHub{Run: run, Policy: forge.Policy{Attempts: 1}}).Required(t.Context(), 8)
			if tc.down {
				if !forge.IsUnavailable(err) {
					t.Errorf("Required = %v, want unavailable", err)
				}
				return
			}
			if err != nil || len(got) != 1 || got[0].Conclusion != tc.want {
				t.Errorf("Required = %+v, %v; want %q", got, err, tc.want)
			}
			if len(views) != 1 || views[0] != "run view --job 7 --json jobs" {
				t.Errorf("gh was asked %q, want one run view --job 7 --json jobs", views)
			}
		})
	}
}

// A forge that is down is retried and then read as unavailable, not as
// an answer about the pull requests; a branch with no pull request is
// nil.
func TestOutage(t *testing.T) {
	t.Parallel()
	noWait := forge.Policy{Attempts: 2, Sleep: func(context.Context, time.Duration) error { return nil }}
	calls := 0
	run := func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
		calls++
		if args[1] == "view" && args[2] == "none" {
			return nil, &forge.ExitError{Err: errors.New("exit status 1"), Stderr: `no pull requests found for branch "none"`}
		}
		return nil, &forge.ExitError{Err: errors.New("exit status 1"), Stderr: "HTTP 503: Service Unavailable"}
	}
	g := &GitHub{Run: run, Policy: noWait}
	if _, err := g.Open(t.Context()); !forge.IsUnavailable(err) || calls != 2 {
		t.Errorf("Open = %v after %d calls, want unavailable after 2", err, calls)
	}
	calls = 0
	if _, err := g.Required(t.Context(), 8); !forge.IsUnavailable(err) || calls != 2 {
		t.Errorf("Required = %v after %d calls, want unavailable after 2", err, calls)
	}
	calls = 0
	if _, err := g.Change(t.Context(), "fix/ar-2-y"); !forge.IsUnavailable(err) || calls != 2 {
		t.Errorf("Change = %v after %d calls, want unavailable after 2", err, calls)
	}
	if c, err := g.Change(t.Context(), "none"); c != nil || err != nil {
		t.Errorf("Change of a branch with none = %v, %v", c, err)
	}
}

// Host is handed to gh as GH_HOST, and github.com's is not: the runner
// call uses, run here with sh in gh's place, sees the variable.
func TestHost(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	show := []string{"-c", `printf '%s' "${GH_HOST-unset}"`}
	for host, want := range map[string]string{"git.example.com": "git.example.com", "": "unset"} {
		if host == "" && os.Getenv("GH_HOST") != "" {
			continue // the developer's own; the runner passes the process's environment
		}
		out, err := (&GitHub{Host: host}).runner()(t.Context(), t.TempDir(), sh, show...)
		if err != nil || string(out) != want {
			t.Errorf("Host %q: gh saw GH_HOST %q, %v; want %q", host, out, err, want)
		}
	}
	stub := func(context.Context, string, string, ...string) ([]byte, error) { return []byte("stub"), nil }
	if out, _ := (&GitHub{Host: "git.example.com", Run: stub}).runner()(t.Context(), "", "gh"); string(out) != "stub" {
		t.Error("a Run given is not the one used")
	}
}

// gh sends GH_ENTERPRISE_TOKEN or GITHUB_ENTERPRISE_TOKEN to any host
// that is not github.com: with a host gh has not signed in to (its
// hosts.yml does not list it), the runner leaves both out, so a host
// the setting names cannot collect them; with one it lists, they pass.
func TestEnterpriseTokens(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	known := t.TempDir()
	if err := os.WriteFile(filepath.Join(known, "hosts.yml"),
		[]byte("git.example.com:\n    user: alice\n    git_protocol: https\ngithub.com:\n    user: alice\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	show := []string{"-c", `printf '%s|%s|%s|%s' "${GH_ENTERPRISE_TOKEN-none}" "${GITHUB_ENTERPRISE_TOKEN-none}" "$GH_HOST" "$KEEP"`}
	for _, tc := range []struct {
		name, host, config, want string
	}{
		{name: "a host gh knows", host: "git.example.com", config: known, want: "e1|e2|git.example.com|k"},
		{name: "a host gh does not know", host: "other.example.com", config: known, want: "none|none|other.example.com|k"},
		{name: "no hosts.yml", host: "git.example.com", config: t.TempDir(), want: "none|none|git.example.com|k"},
	} {
		env := []string{"GH_CONFIG_DIR=" + tc.config, "GH_ENTERPRISE_TOKEN=e1", "GITHUB_ENTERPRISE_TOKEN=e2", "GH_HOST=stale.example.com", "KEEP=k"}
		g := &GitHub{Host: tc.host, Environ: func() []string { return env }}
		out, err := g.runner()(t.Context(), t.TempDir(), sh, show...)
		if err != nil || string(out) != tc.want {
			t.Errorf("%s: gh saw %q, %v; want %q", tc.name, out, err, tc.want)
		}
	}
}

// gh's configuration directory, as gh finds it.
func TestConfigDir(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		env  map[string]string
		goos string
		want string
	}{
		{map[string]string{"GH_CONFIG_DIR": "/cfg", "XDG_CONFIG_HOME": "/xdg"}, "linux", "/cfg"},
		{map[string]string{"XDG_CONFIG_HOME": "/xdg"}, "linux", filepath.Join("/xdg", "gh")},
		{map[string]string{"APPDATA": `C:\a`}, "windows", filepath.Join(`C:\a`, "GitHub CLI")},
		{map[string]string{"APPDATA": `C:\a`}, "linux", filepath.Join("/home/alice", ".config", "gh")},
		{map[string]string{}, "darwin", filepath.Join("/home/alice", ".config", "gh")},
	} {
		got := configDir(func(k string) string { return tc.env[k] }, "/home/alice", tc.goos)
		if got != tc.want {
			t.Errorf("configDir(%v, %s) = %q; want %q", tc.env, tc.goos, got, tc.want)
		}
	}
}

// On Windows a variable's name matches without regard to case, as the
// system has it: AppData is found as APPDATA, and a lower-case
// gh_enterprise_token is left out. A relative GH_CONFIG_DIR is the
// repository's, as gh resolves it there.
func TestHostEnvNames(t *testing.T) {
	t.Parallel()
	appData := t.TempDir()
	if err := os.MkdirAll(filepath.Join(appData, "GitHub CLI"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{"AppData=" + appData, "gh_enterprise_token=e1", "Gh_Host=stale.example.com", "KEEP=k"}
	g := &GitHub{Host: "git.example.com", Environ: func() []string { return env }}
	got := strings.Join(g.hostEnv("windows"), " ")
	if want := "AppData=" + appData + " KEEP=k GH_HOST=git.example.com"; got != want {
		t.Errorf("windows env = %q; want %q", got, want)
	}
	// Listed in APPDATA's hosts.yml, the token passes.
	if err := os.WriteFile(filepath.Join(appData, "GitHub CLI", "hosts.yml"), []byte("git.example.com:\n    user: alice\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(g.hostEnv("windows"), " "); !strings.Contains(got, "gh_enterprise_token=e1") {
		t.Errorf("a host listed under APPDATA: env %q lacks the token", got)
	}

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "ghcfg"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "ghcfg", "hosts.yml"), []byte("git.example.com:\n    user: alice\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel := &GitHub{Dir: repo, Host: "git.example.com", Environ: func() []string {
		return []string{"GH_CONFIG_DIR=ghcfg", "GH_ENTERPRISE_TOKEN=e1"}
	}}
	if got := strings.Join(rel.hostEnv("linux"), " "); !strings.Contains(got, "GH_ENTERPRISE_TOKEN=e1") {
		t.Errorf("a relative GH_CONFIG_DIR was not read from the repository: env %q", got)
	}
}

// hostListed reads hosts.yml's host names alone; a file it cannot
// read or parse, or one that is not a regular file, lists none; a key
// with a port or a trailing dot is not the host.
func TestHostsListed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "hosts.yml"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Git.Example.com:\n    oauth_token: not-read\n")
	if !hostListed(dir, "git.example.com") || hostListed(dir, "github.com") {
		t.Error("hosts.yml's keys were not read as listed")
	}
	write("git.example.com:443:\n    user: alice\ngit.example.com.:\n    user: alice\n")
	if hostListed(dir, "git.example.com") {
		t.Error("a key with a port or a trailing dot lists the host")
	}
	write("- not\n- a mapping\n")
	if hostListed(dir, "git.example.com") {
		t.Error("a hosts.yml that is not a mapping lists a host")
	}
	if hostListed(t.TempDir(), "git.example.com") {
		t.Error("no hosts.yml lists a host")
	}
}
