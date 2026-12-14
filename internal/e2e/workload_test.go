package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/cli"
	"github.com/ariesworx/aries/internal/oidc"
	"github.com/ariesworx/aries/internal/oidc/oidctest"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/server"
)

// workload is the daemon's sign-in of service principals, with
// daemonOpts.workload: the providers github-actions and gitlab, which
// are the world's stand-in platforms, made at the first start, for the
// server's first URL. now is the control store's clock.
func (w *world) workload(now func() time.Time, web *server.HTTPS) (*server.Workload, error) {
	if !w.opts.workload || web == nil {
		return nil, nil
	}
	if w.platform == nil {
		w.platform, w.gitlab = oidctest.New(w.t), oidctest.New(w.t)
	}
	w.audience = web.URLs[0]
	o := oidc.Options{Now: now, Skew: 30 * time.Second, MaxAge: 2 * time.Minute, Refetch: time.Minute}
	var ps []*oidc.Workload
	for _, s := range []oidc.WorkloadSettings{
		{Name: "github-actions", Kind: oidc.KindGitHubActions, Issuer: w.platform.URL, CAFile: w.platform.CAFile},
		{Name: "gitlab", Kind: oidc.KindGitLab, Issuer: w.gitlab.URL, CAFile: w.gitlab.CAFile},
	} {
		p, err := oidc.OpenWorkload(s, web.URLs[0], o)
		if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	return &server.Workload{Providers: ps, TokenLifetime: time.Hour, MaxTokenLifetime: 6 * time.Hour, Fresh: 2 * time.Minute}, nil
}

// TestWorkloadGitLab: a GitLab CI job signs in as its service principal
// with the ID token its pipeline gives it in ARIES_WORKLOAD_TOKEN
// (`aries login --workload gitlab`), bound to no key: a rule must pin
// the project's namespace and id, the token signs in once, and a job
// with no token is told how to give it one.
func TestWorkloadGitLab(t *testing.T) {
	t.Parallel()
	pinnedOnce(t)
	w := newWorld(t, daemonOpts{many: true, keys: true, https: true, workload: true, admins: []string{"dana"}})
	dana := w.newUser("dana", "")
	dana.ok("admin", "principal", "add", "alice")
	dana.ok("admin", "principal", "add", "ci-example", "--kind", "service", "--owner", "alice")
	if r := dana.run("v0.2.0", "admin", "trust", "add", "r", "--principal", "ci-example", "--provider", "gitlab", "--claim", "project_id=1234"); r.code == 0 ||
		!strings.Contains(r.stderr, "--claim namespace_id=VALUE") {
		t.Errorf("aries admin trust add without namespace_id = exit %d\n%s%s\nwant refused, naming it", r.code, r.stdout, r.stderr)
	}
	dana.ok("admin", "trust", "add", "ci-example-gitlab", "--principal", "ci-example", "--provider", "gitlab",
		"--claim", "namespace_id=72", "--claim", "project_id=1234", "--claim", "ref=main")

	ci := w.newUser("", "")
	ci.env["CI"] = "true"
	if r := ci.run("v0.2.0", "login", "--workload", "gitlab"); r.code == 0 || !strings.Contains(r.stderr, "id_tokens: ARIES_WORKLOAD_TOKEN") {
		t.Errorf("aries login --workload gitlab with no token = exit %d\n%s%s\nwant a fix naming id_tokens", r.code, r.stdout, r.stderr)
	}
	// Issued after the daemon started, as a token bound to no key must
	// be: its iat is whole seconds.
	now := time.Now().Add(time.Second)
	ci.env["ARIES_WORKLOAD_TOKEN"] = w.gitlab.Sign(map[string]any{"iss": w.gitlab.URL, "aud": w.audience, "iat": now.Unix(), "nbf": now.Unix(),
		"exp": now.Add(5 * time.Minute).Unix(), "jti": "00000000-0000-4000-8000-000000000072", "sub": "project_path:example/parser:ref_type:branch:ref:main",
		"namespace_id": "72", "project_id": "1234", "project_path": "example/parser", "pipeline_id": "5001", "job_id": "9001", "ref": "main", "user_id": "42"})
	out := ci.ok("login", "--workload", "gitlab")
	if !strings.HasPrefix(out, "signed in as ci-example by trust rule ci-example-gitlab at gitlab, until ") {
		t.Fatalf("aries login --workload gitlab = %q, want ci-example by its rule", out)
	}
	if out := ci.ok("whoami"); !strings.Contains(out, "principal  ci-example") {
		t.Errorf("whoami as the job =\n%s", out)
	}
	ci.ok("logout")
	if r := ci.run("v0.2.0", "login", "--workload", "gitlab"); r.code == 0 || !strings.Contains(r.stderr, "exchanged already") {
		t.Errorf("aries login --workload gitlab with a spent token = exit %d\n%s%s\nwant refused", r.code, r.stdout, r.stderr)
	}
}

// actions is a stand-in for GitHub Actions' OIDC token endpoint, on
// loopback: it signs, as the world's platform, a token for the audience
// a job asks for, with the claims of the job's repository, and only for
// the runtime's bearer token.
type actions struct {
	srv    *httptest.Server
	bearer string

	mu     sync.Mutex
	claims map[string]any
}

func (w *world) newActions(t *testing.T, claims map[string]any) *actions {
	t.Helper()
	a := &actions{bearer: "runtime-token-of-the-job", claims: claims}
	a.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "bearer "+a.bearer {
			http.Error(rw, "no", http.StatusUnauthorized)
			return
		}
		a.mu.Lock()
		now := time.Now()
		c := map[string]any{"iss": w.platform.URL, "aud": r.URL.Query().Get("audience"), "iat": now.Unix(), "nbf": now.Unix(),
			"exp": now.Add(5 * time.Minute).Unix(), "jti": now.Format(time.RFC3339Nano)}
		for k, v := range a.claims {
			c[k] = v
		}
		a.mu.Unlock()
		_ = json.NewEncoder(rw).Encode(map[string]string{"value": w.platform.Sign(c)})
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// set changes a claim of the next tokens.
func (a *actions) set(k string, v any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.claims[k] = v
}

// job makes u a GitHub Actions job: CI, its branch, the runtime's token
// endpoint, and a data directory of the job's.
func (a *actions) job(u *user, branch string) {
	u.env["CI"], u.env["GITHUB_HEAD_REF"] = "true", branch
	u.env["ACTIONS_ID_TOKEN_REQUEST_URL"] = a.srv.URL + "/token?api-version=2.0"
	u.env["ACTIONS_ID_TOKEN_REQUEST_TOKEN"] = a.bearer
	u.env["RUNNER_TEMP"] = u.env["ARIES_DATA_DIR"]
}

// TestWorkloadEndToEnd: a CI job signs in as its service principal with
// the token GitHub Actions gives it (`aries login --workload
// github-actions`), with no key or secret of its own, reports a ci
// gate, and can do nothing a person's terminal may; a job from another
// repository is refused, told which claims a rule would pin; and
// `aries logout` ends the job's sign-in.
func TestWorkloadEndToEnd(t *testing.T) {
	t.Parallel()
	pinnedOnce(t)
	w := newWorld(t, daemonOpts{many: true, keys: true, https: true, workload: true, admins: []string{"dana"}})
	dana := w.newUser("dana", "")
	dana.ok("admin", "principal", "add", "alice")
	dana.ok("admin", "principal", "add", "ci-example", "--kind", "service", "--owner", "alice")
	out := dana.ok("admin", "trust", "add", "ci-example-main", "--principal", "ci-example", "--provider", "github-actions",
		"--claim", "repository_owner_id=111111111", "--claim", "repository_id=123456789", "--claim", "ref=refs/heads/main")
	if !strings.Contains(out, "trust rule ci-example-main added") {
		t.Fatalf("aries admin trust add = %q", out)
	}
	if out := dana.ok("admin", "trust", "list"); !strings.Contains(out, "ci-example-main  ci-example  github-actions  active  1h") {
		t.Errorf("aries admin trust list =\n%s", out)
	}
	impl := strings.TrimSpace(dana.ok("create", "Implement the parser"))
	gate := strings.TrimSpace(dana.ok("gate", "add", "--kind", "ci", "--check", "build", "--issue", impl, "--approver", "ci-example"))

	// The job: a key the server does not know, and no secret at all.
	gh := w.newActions(t, map[string]any{"repository_owner_id": "111111111", "repository_id": "123456789", "ref": "refs/heads/main",
		"repository": "example/parser", "run_id": "1001", "run_attempt": "1", "event_name": "push", "workflow_ref": "example/parser/.github/workflows/ci.yml@refs/heads/main"})
	ci := w.newUser("", "")
	gh.job(ci, "feature/"+impl+"-implement-the-parser")
	if r := ci.run("v0.2.0", "gate", "pass", "--check", "build", "--from-branch"); r.code == 0 {
		t.Fatalf("aries gate pass before signing in = exit 0\n%s", r.stdout)
	}
	out = ci.ok("login", "--workload", "github-actions")
	if !strings.HasPrefix(out, "signed in as ci-example by trust rule ci-example-main at github-actions, until ") {
		t.Fatalf("aries login --workload = %q, want ci-example by its rule", out)
	}
	if out := ci.ok("whoami"); !strings.Contains(out, "principal  ci-example") || !strings.Contains(out, "by trust rule ci-example-main") {
		t.Errorf("whoami as the job =\n%s", out)
	}
	if out := ci.ok("gate", "pass", "--check", "build", "--from-branch", "--sha", "fed4321"); !strings.Contains(out, gate+" passed") {
		t.Errorf("aries gate pass as the job = %q, want %s passed", out, gate)
	}
	if r := ci.run("v0.2.0", "admin", "principal", "list"); r.code == 0 || !strings.Contains(r.stderr, "scope ci") {
		t.Errorf("aries admin principal list as the job = exit %d\n%s%s\nwant refused for the scope ci", r.code, r.stdout, r.stderr)
	}
	if out := dana.ok("admin", "signin", "list", "ci-example"); !strings.Contains(out, "github-actions (rule ci-example-main)") || !strings.Contains(out, "live") {
		t.Errorf("aries admin signin list ci-example =\n%s", out)
	}
	if out := ci.ok("logout"); !strings.Contains(out, "signed out of") {
		t.Errorf("aries logout as the job = %q", out)
	}
	if r := ci.run("v0.2.0", "gate", "pass", "--check", "build", "--from-branch"); r.code == 0 {
		t.Errorf("aries gate pass after logout = exit 0\n%s", r.stdout)
	}

	// A job of another repository: no rule, and the refusal names the
	// claims a rule would pin.
	gh.set("repository_id", "987654321")
	r := ci.run("v0.2.0", "login", "--workload", "github-actions")
	if r.code == 0 || !strings.Contains(r.stderr, "no trust rule at github-actions matches") ||
		!strings.Contains(r.stderr, "--claim repository_owner_id=111111111 --claim repository_id=987654321") {
		t.Errorf("aries login --workload from another repository = exit %d\n%s%s\nwant refused, naming the claims to pin", r.code, r.stdout, r.stderr)
	}
	// A job whose workflow may not have a token.
	delete(ci.env, "ACTIONS_ID_TOKEN_REQUEST_URL")
	if r := ci.run("v0.2.0", "login", "--workload", "github-actions"); r.code == 0 || !strings.Contains(r.stderr, "id-token: write") {
		t.Errorf("aries login --workload with no id-token permission = exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

// landedFromCIWorkflow requires landed of every type, reported by the
// service principal ci-landed or by a project admin at their own
// terminal (docs/ci.md, "Landed from CI on every push").
const landedFromCIWorkflow = `version: 1
ci: [ci-landed, "@admins"]
types:
  default:
    acceptance:
      - PR opened from the template
      - text: Reviewed and merged by the maintainer
        check: landed
    checks: [landed]
`

// TestLandFromCI: the job docs/ci.md gives for every push to the default
// branch signs in as its service principal by a trust rule pinned to the
// repository, the branch, the push event and the workflow file, and runs
// `aries land --from` the push's before: it reports landed for each
// commit of the push, from the session ci, and the issues close, landed.
// A person's report of the same gate stands beside it, a rerun changes
// nothing, a push with no commit before reads HEAD alone, a run with the
// server away fails and reports nothing, and the same workflow on a pull
// request, or another workflow on the default branch, is refused.
func TestLandFromCI(t *testing.T) {
	t.Parallel()
	pinnedOnce(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	w := newWorld(t, daemonOpts{many: true, keys: true, https: true, workload: true, admins: []string{"dana"}})
	dana := w.newUser("dana", "")
	dana.ok("admin", "principal", "add", "alice")
	dana.ok("admin", "principal", "add", "ci-landed", "--kind", "service", "--owner", "alice")
	const workflowRef = "example/parser/.github/workflows/aries-landed.yml@refs/heads/main"
	dana.ok("admin", "trust", "add", "ci-landed-push", "--principal", "ci-landed", "--provider", "github-actions",
		"--claim", "repository_owner_id=111111111", "--claim", "repository_id=123456789",
		"--claim", "ref=refs/heads/main", "--claim", "event_name=push", "--claim", "workflow_ref="+workflowRef)
	if out := dana.ok("admin", "workflow", "set", dana.writeWorkflow(t, landedFromCIWorkflow)); !strings.Contains(out, "workflow rev 1 set") {
		t.Fatalf("workflow set = %q", out)
	}
	alice := w.newUser("alice", "")
	create := func(title string) string {
		id := strings.TrimSpace(alice.ok("create", title))
		alice.ok("accept", id, "1")
		return id
	}
	a, b, c := create("First change"), create("Second change"), create("Third change")
	closedLanded := func(id string) bool {
		s := decode[proto.ShowResult](t, alice.ok("show", id, "--json"))
		return s.Issue.Status == "closed" && s.Issue.CloseReason == "landed"
	}

	// The default branch as the job's checkout has it after a push of
	// three commits: one names a, one merged b's branch, one names none.
	gh := w.newActions(t, map[string]any{"repository_owner_id": "111111111", "repository_id": "123456789", "ref": "refs/heads/main",
		"repository": "example/parser", "run_id": "2001", "run_attempt": "1", "event_name": "push", "workflow_ref": workflowRef})
	ci := w.newUser("", "")
	gh.job(ci, "")
	delete(ci.env, "GITHUB_HEAD_REF")
	ci.env["GITHUB_REF_NAME"] = "main"
	repo := ci.repo
	gitIn(t, repo, "init", "-q", "-b", "main")
	before := commitIn(t, repo, "init")
	first := commitIn(t, repo, "first change", "Aries: "+a)
	merge := commitIn(t, repo, "Merge pull request #3 from example/feature/"+b+"-second-change")
	chore := commitIn(t, repo, "chore: bump a thing")

	ci.ok("login", "--workload", "github-actions")
	r := ci.run("v0.2.0", "land", "--from", before, "--branch", "main", "--json")
	if r.code != cli.ExitOK {
		t.Fatalf("aries land --from in the job = exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	var doc struct {
		Reported []struct{ Commit, Issue, Gate string } `json:"reported"`
		Skipped  []struct{ Commit, Reason string }      `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("aries land --json = %q: %v", r.stdout, err)
	}
	if len(doc.Reported) != 2 || doc.Reported[0].Commit != first[:12] || doc.Reported[0].Issue != a ||
		doc.Reported[1].Commit != merge[:12] || doc.Reported[1].Issue != b ||
		len(doc.Skipped) != 1 || doc.Skipped[0].Commit != chore[:12] {
		t.Fatalf("aries land --json in the job = %s\nwant %s and %s reported, %s skipped", r.stdout, a, b, chore[:12])
	}
	for _, id := range []string{a, b} {
		if !closedLanded(id) {
			t.Errorf("%s after the job's land: want closed, landed\n%s", id, alice.ok("show", id))
		}
	}
	// The report is the job's: made by ci-landed, from the session ci.
	gate := decode[proto.HistoryResult](t, alice.ok("history", doc.Reported[0].Gate, "--json"))
	for _, e := range gate.Events {
		if e.Principal != "ci-landed" || e.Session != proto.CISession {
			t.Errorf("gate %s event %s by %s in session %q; want ci-landed in the session ci", doc.Reported[0].Gate, e.Op, e.Principal, e.Session)
		}
	}

	// A rerun of the job, as GitHub's "Re-run jobs" makes it with the same
	// push, changes nothing.
	hist, _ := alice.history(a)
	if r := ci.run("v0.2.0", "land", "--from", before, "--branch", "main"); r.code != cli.ExitOK {
		t.Errorf("aries land, rerun = exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if again, _ := alice.history(a); !slices.Equal(again, hist) {
		t.Errorf("history of %s after a rerun = %v; want %v unchanged", a, again, hist)
	}

	// A project admin reports c landed at their own terminal first; the
	// job's report of the same gate after is a no-op, not a refusal.
	dana.ok("gate", "pass", "--check", "landed", "--issue", c, "--sha", "0a1b2c3")
	if !closedLanded(c) {
		t.Fatalf("%s after dana's report: want closed, landed\n%s", c, alice.ok("show", c))
	}
	hist, _ = alice.history(c)
	third := commitIn(t, repo, "third change", "Aries: "+c)
	if r := ci.run("v0.2.0", "land", "--from", chore, "--branch", "main"); r.code != cli.ExitOK || !strings.Contains(r.stdout, third[:12]+" "+c) {
		t.Errorf("aries land of an issue a person landed = exit %d\n%s%s\nwant it reported again, as a no-op", r.code, r.stdout, r.stderr)
	}
	if again, _ := alice.history(c); !slices.Equal(again, hist) {
		t.Errorf("history of %s after the job's report = %v; want %v unchanged", c, again, hist)
	}

	// The first push of a branch has no commit before it, which GitHub
	// sends as forty zeros: HEAD alone is read.
	zero := strings.Repeat("0", 40)
	if r := ci.run("v0.2.0", "land", "--from", zero, "--branch", "main"); r.code != cli.ExitOK || !strings.Contains(r.stdout, third[:12]+" "+c) {
		t.Errorf("aries land --from %s = exit %d\n%s%s\nwant HEAD alone read", zero[:12], r.code, r.stdout, r.stderr)
	}

	// With the server away the job fails, and reports and queues nothing.
	d := create("Fourth change")
	commitIn(t, repo, "fourth change", "Aries: "+d)
	w.stop()
	if r := ci.run("v0.2.0", "land", "--from", third, "--branch", "main"); r.code != cli.ExitFailure {
		t.Errorf("aries land with the server away = exit %d\n%s%s\nwant it to fail", r.code, r.stdout, r.stderr)
	}
	w.start()
	if closedLanded(d) {
		t.Errorf("%s landed by a run that could not reach the server", d)
	}
	if out := ci.ok("outbox"); strings.Contains(out, "gate") {
		t.Errorf("aries outbox after a land offline = %q, want nothing queued", out)
	}
	ci.ok("logout")

	// The same workflow run for a pull request, or another workflow on the
	// default branch, is admitted by no rule.
	for _, bad := range []map[string]any{
		{"event_name": "pull_request", "ref": "refs/pull/3/merge", "workflow_ref": "example/parser/.github/workflows/aries-landed.yml@refs/pull/3/merge"},
		{"workflow_ref": "example/parser/.github/workflows/other.yml@refs/heads/main"},
		{"event_name": "workflow_dispatch"},
	} {
		for k, v := range bad {
			gh.set(k, v)
		}
		if r := ci.run("v0.2.0", "login", "--workload", "github-actions"); r.code == 0 || !strings.Contains(r.stderr, "no trust rule at github-actions matches") {
			t.Errorf("aries login --workload with %v = exit %d\n%s%s\nwant refused", bad, r.code, r.stdout, r.stderr)
		}
		gh.set("event_name", "push")
		gh.set("ref", "refs/heads/main")
		gh.set("workflow_ref", workflowRef)
	}
}
