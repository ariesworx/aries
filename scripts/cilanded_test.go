package scripts_test

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// landedSection is the heading of docs/ci.md's job that reports landed
// on every push to the default branch.
const landedSection = "## Landed from CI on every push"

// dataDirStep is the first step of a GitHub Actions job of the guide's
// that signs in: it keeps the sign-in in the runner's temporary
// directory, emptied after the job, for every later step, in bash on any
// runner (shell: bash). It is a step,
// not the job's env, because GitHub gives a job's env no runner context
// and refuses the whole workflow file that uses one there (ar-rx4cld2p).
const dataDirStep = `echo "ARIES_DATA_DIR=$RUNNER_TEMP/aries" >> "$GITHUB_ENV"`

// landedWorkflow is the part of a GitHub Actions workflow the test reads.
type landedWorkflow struct {
	Name        string                                 `yaml:"name"`
	On          map[string]struct{ Branches []string } `yaml:"on"`
	Permissions map[string]string                      `yaml:"permissions"`
	Concurrency any                                    `yaml:"concurrency"`
	Jobs        map[string]struct {
		TimeoutMinutes int               `yaml:"timeout-minutes"`
		Permissions    map[string]string `yaml:"permissions"`
		Env            map[string]string `yaml:"env"`
		Steps          []struct {
			Name  string            `yaml:"name"`
			Uses  string            `yaml:"uses"`
			If    string            `yaml:"if"`
			Run   string            `yaml:"run"`
			Shell string            `yaml:"shell"`
			With  map[string]any    `yaml:"with"`
			Env   map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// readLF returns the file at path with each "\r\n" read as "\n", so that
// a checkout with core.autocrlf=true, as on Windows, compares as one
// with "\n" does (ar-tpn57soh).
func readLF(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a file of the repository's, named by the test
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// fencedBlocks returns the code blocks of md fenced as lang, each with
// the indentation of its opening fence taken off, as a list item
// indents them. A line's trailing "\r" is dropped, so a doc with CRLF
// line endings gives the blocks one with LF gives.
func fencedBlocks(md, lang string) []string {
	var out []string
	var cur []string
	indent, in := "", false
	for l := range strings.SplitSeq(md, "\n") {
		l = strings.TrimSuffix(l, "\r")
		t := strings.TrimLeft(l, " ")
		switch {
		case !in && t == "```"+lang:
			in, indent, cur = true, l[:len(l)-len(t)], nil
		case in && t == "```":
			in = false
			out = append(out, strings.Join(cur, "\n")+"\n")
		case in:
			cur = append(cur, strings.TrimPrefix(l, indent))
		}
	}
	return out
}

// TestCILandedExample holds the job docs/ci.md gives for reporting
// landed on every push to the default branch to what Aries needs of it,
// and its trust rule and workflow line to the job: a push to main alone,
// the job's OIDC token and nothing else written, every commit of the
// push read from its before, a sign-in that ends with the job, a rule
// pinning the repository's ids, the branch, the push event and this
// workflow's file, and the workflow's `ci` naming the rule's service.
func TestCILandedExample(t *testing.T) {
	t.Parallel()
	doc := readLF(t, "../docs/ci.md")
	_, sec, ok := strings.Cut(doc, "\n"+landedSection+"\n")
	if !ok {
		t.Fatalf("docs/ci.md has no section %q", landedSection)
	}
	sec, _, _ = strings.Cut(sec, "\n## ")

	var raw string
	var ciLine string
	for _, blk := range fencedBlocks(sec, "yaml") {
		switch {
		case strings.HasPrefix(blk, "name: aries-landed\n"):
			raw = blk
		case strings.HasPrefix(blk, "ci: "):
			ciLine = blk
		}
	}
	if raw == "" || ciLine == "" {
		t.Fatalf("the section lacks the workflow (name: aries-landed) or the workflow's ci line")
	}
	var wf landedWorkflow
	if err := yaml.Unmarshal([]byte(raw), &wf); err != nil {
		t.Fatalf("the example workflow does not parse: %v", err)
	}

	file := regexp.MustCompile("`\\.github/workflows/([a-z0-9-]+\\.yml)`, which the trust\n").FindStringSubmatch(sec)
	if file == nil {
		t.Fatal("the section does not name the workflow's file as `.github/workflows/NAME.yml`, which the trust rule names")
	}
	if len(wf.On) != 1 || len(wf.On["push"].Branches) != 1 {
		t.Fatalf("on = %v; want push to one branch alone: the rule pins event_name=push and the branch", wf.On)
	}
	branch := wf.On["push"].Branches[0]
	if !maps.Equal(wf.Permissions, map[string]string{"contents": "read"}) {
		t.Errorf("the workflow's permissions = %v; want contents: read alone", wf.Permissions)
	}
	if wf.Concurrency != nil {
		t.Errorf("concurrency = %v; want none: GitHub keeps one run of a group waiting and cancels it when a third arrives, and a cancelled push's commits would not be read", wf.Concurrency)
	}
	if len(wf.Jobs) != 1 {
		t.Fatalf("jobs = %d; want one", len(wf.Jobs))
	}
	for name, job := range wf.Jobs {
		if job.TimeoutMinutes <= 0 {
			t.Errorf("job %s has no timeout-minutes", name)
		}
		if !maps.Equal(job.Permissions, map[string]string{"contents": "read", "id-token": "write"}) {
			t.Errorf("job %s permissions = %v; want contents: read and id-token: write", name, job.Permissions)
		}
		if _, ok := job.Env["ARIES_DATA_DIR"]; ok {
			t.Errorf("job %s sets ARIES_DATA_DIR in its env; want it written to $GITHUB_ENV by its first step: a job's env has no runner context", name)
		}
		login, land, logout, checkout, dataDir := -1, -1, -1, -1, -1
		for i, s := range job.Steps {
			switch {
			case s.Run == dataDirStep:
				dataDir = i
				if s.Shell != "bash" {
					t.Errorf("the data directory step's shell = %q; want bash, which a Windows runner, whose default is pwsh, runs it in too", s.Shell)
				}
			case strings.HasPrefix(s.Uses, "actions/checkout@"):
				checkout = i
				if !regexp.MustCompile(`^actions/checkout@[0-9a-f]{40}$`).MatchString(s.Uses) || !strings.Contains(raw, s.Uses+" # v") {
					t.Errorf("checkout = %q; want pinned by commit, with a version comment", s.Uses)
				}
				if d, ok := s.With["fetch-depth"].(int); !ok || d != 0 {
					t.Errorf("checkout fetch-depth = %v; want 0, so that the push's before is in the history", s.With["fetch-depth"])
				}
			case regexp.MustCompile(`aries"? login --workload github-actions\n`).MatchString(s.Run):
				login = i
			case strings.HasPrefix(s.Run, "aries land "):
				land = i
				if s.Run != `aries land --from "$BEFORE" --branch "$BRANCH"` || s.Env["BEFORE"] != "${{ github.event.before }}" ||
					s.Env["BRANCH"] != "${{ github.ref_name }}" || s.If != "" {
					t.Errorf("the land step = %+v; want aries land --from the push's before, on its branch, always run", s)
				}
			case s.Run == "aries logout":
				logout = i
				if s.If != "always()" {
					t.Errorf("the logout step runs if %q; want always()", s.If)
				}
			}
		}
		if dataDir != 0 || checkout < 0 || login < checkout || land < login || logout != len(job.Steps)-1 {
			t.Errorf("job %s steps: data directory %d, checkout %d, login %d, land %d, logout %d of %d; want them in that order, the data directory first and logout last",
				name, dataDir, checkout, login, land, logout, len(job.Steps))
		}
	}

	// The rule: the repository's ids, the branch, the push event and this
	// workflow's file at that branch, for the service the workflow's ci
	// names.
	var rule string
	for _, blk := range fencedBlocks(sec, "sh") {
		if strings.Contains(blk, "aries admin trust add ") {
			rule = strings.ReplaceAll(blk, "\\\n", " ")
		}
	}
	if rule == "" {
		t.Fatal("the section has no aries admin trust add")
	}
	m := regexp.MustCompile(`aries admin principal add (\S+) --kind service`).FindStringSubmatch(rule)
	if m == nil {
		t.Fatal("the section adds no service principal")
	}
	svc := m[1]
	for _, want := range []string{
		"--principal " + svc + " ", "--provider github-actions ",
		"--claim repository_owner_id=", "--claim repository_id=",
		"--claim ref=refs/heads/" + branch + " ", "--claim event_name=push ",
		"--claim workflow_ref=OWNER/REPO/.github/workflows/" + file[1] + "@refs/heads/" + branch + "\n",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("the trust rule lacks %q:\n%s", want, rule)
		}
	}
	if !strings.HasPrefix(ciLine, "ci: ["+svc+", ") && ciLine != "ci: ["+svc+"]\n" {
		t.Errorf("the workflow's ci = %q; want it to name %s first", ciLine, svc)
	}

	// One pin of actions/checkout throughout the guide.
	pins := slices.Compact(slices.Sorted(slices.Values(regexp.MustCompile(`actions/checkout@[0-9a-f]{40}`).FindAllString(doc, -1))))
	if len(pins) != 1 {
		t.Errorf("docs/ci.md pins actions/checkout at %v; want one commit throughout", pins)
	}
}

// repoLandedGuard is the line this repository's aries-landed.yml adds
// to docs/ci.md's job: the repository commits no .aries.yaml, so the job
// runs only once the repository variable ARIES_YAML holds one, and is
// skipped, not failed, on a fork or before the server is set up.
const repoLandedGuard = "    if: vars.ARIES_YAML != ''\n"

// docInstall and repoInstall are the guide's install line and the one
// this repository's job runs in its place: the job has checked out
// aries itself, so it runs that commit's install.sh, not main's.
const (
	docInstall  = "          curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh -s -- --require-signature\n"
	repoInstall = "          sh ./install.sh --require-signature\n"
)

// TestRepoLandedWorkflow holds the workflow that reports landed for this
// repository, .github/workflows/aries-landed.yml, to the job docs/ci.md
// gives, which TestCILandedExample holds to what Aries needs: the same
// text, with only the job's guard on ARIES_YAML added and the checked
// out install.sh run in place of main's, so that the guide and the job
// this repository runs cannot drift apart. The workflow
// names no host, principal or project (rule 1): the server and project
// come from the variable, and the service from the server's trust rule.
func TestRepoLandedWorkflow(t *testing.T) {
	t.Parallel()
	repo := readLF(t, "../.github/workflows/aries-landed.yml")
	doc := readLF(t, "../docs/ci.md")
	_, sec, ok := strings.Cut(doc, "\n"+landedSection+"\n")
	if !ok {
		t.Fatalf("docs/ci.md has no section %q", landedSection)
	}
	sec, _, _ = strings.Cut(sec, "\n## ")
	var example string
	for _, blk := range fencedBlocks(sec, "yaml") {
		if strings.HasPrefix(blk, "name: aries-landed\n") {
			example = blk
		}
	}
	if example == "" {
		t.Fatal("docs/ci.md's section has no workflow named aries-landed")
	}

	const job = "  landed:\n"
	if strings.Count(repo, job+repoLandedGuard) != 1 {
		t.Errorf("aries-landed.yml does not guard its job with %q right after %q", repoLandedGuard, job)
	}
	if strings.Count(repo, repoInstall) != 1 || strings.Count(example, docInstall) != 1 {
		t.Errorf("want aries-landed.yml to install with %q once, where docs/ci.md's job has %q", repoInstall, docInstall)
	}
	// Comment lines at the top say why the file is here; the rest is the
	// guide's job.
	lines := strings.SplitAfter(repo, "\n")
	i := 0
	for i < len(lines) && strings.HasPrefix(lines[i], "#") {
		i++
	}
	got := strings.Replace(strings.Join(lines[i:], ""), job+repoLandedGuard, job, 1)
	got = strings.Replace(got, repoInstall, docInstall, 1)
	if got != example {
		t.Errorf("aries-landed.yml, less its header comment, its guard and its install line, differs from docs/ci.md's job:\n--- repository\n%s\n--- docs/ci.md\n%s", got, example)
	}
}
