package scripts_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// GitHub Actions gives a workflow's env and a job's env only some
// contexts (its table of context availability: env, and
// jobs.<job_id>.env). A workflow that uses another there, runner.temp
// say, is invalid as a whole: GitHub runs none of its jobs and records a
// failed run on every push, whatever its on: says (ar-rx4cld2p).
var (
	workflowEnvContexts = []string{"github", "inputs", "secrets", "vars"}
	jobEnvContexts      = []string{"github", "inputs", "matrix", "needs", "secrets", "strategy", "vars"}
)

var (
	ghExpr = regexp.MustCompile(`\$\{\{(.*?)\}\}`)
	// ghString is a string literal of an expression, whose text names no
	// context: hashFiles('**/go.sum').
	ghString = regexp.MustCompile(`'(?:[^']|'')*'`)
	// ghContext is a name that begins a property path, as runner in
	// runner.temp, and is not itself a property (temp in runner.temp).
	ghContext = regexp.MustCompile(`(?:^|[^\w.-])([A-Za-z_][\w-]*)\s*(?:\.|\[)`)
	// ghTopLevel is a line of a doc's block that makes it a workflow, or
	// a job's body, that must parse.
	ghTopLevel = regexp.MustCompile(`(?m)^(jobs|env|steps):`)
)

// envMisuse is a context an env uses that GitHub does not give it.
type envMisuse struct {
	where, key, context string
}

func (m envMisuse) String() string {
	return m.where + " env " + m.key + " uses " + m.context
}

// contextsOf returns the contexts the expressions of v name.
func contextsOf(v string) []string {
	var out []string
	for _, e := range ghExpr.FindAllStringSubmatch(v, -1) {
		for _, c := range ghContext.FindAllStringSubmatch(ghString.ReplaceAllString(e[1], "''"), -1) {
			out = append(out, c[1])
		}
	}
	return out
}

// envMisuses returns each context that raw's envs use and GitHub does
// not give them: raw is a workflow (with on: or jobs:), whose env and
// jobs' envs it checks, or else a job's body (with steps:), whose env
// it checks as a job's. Anything else has no env it checks.
func envMisuses(raw []byte) ([]envMisuse, error) {
	var top map[string]any
	if err := yaml.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	_, on := top["on"]
	_, jobs := top["jobs"]
	_, steps := top["steps"]
	if !on && !jobs && !steps {
		return nil, nil // not GitHub's, as the guard's policy with its env:
	}
	var wf struct {
		On    any               `yaml:"on"`
		Env   map[string]string `yaml:"env"`
		Steps []any             `yaml:"steps"`
		Jobs  map[string]struct {
			Env map[string]string `yaml:"env"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return nil, err
	}
	var out []envMisuse
	check := func(where string, env map[string]string, allowed []string) {
		for k, v := range env {
			for _, c := range contextsOf(v) {
				if !slices.Contains(allowed, c) {
					out = append(out, envMisuse{where, k, c})
				}
			}
		}
	}
	switch {
	case wf.On != nil || wf.Jobs != nil:
		check("workflow", wf.Env, workflowEnvContexts)
		for name, j := range wf.Jobs {
			check("job "+name, j.Env, jobEnvContexts)
		}
	case wf.Steps != nil:
		check("job", wf.Env, jobEnvContexts)
	}
	slices.SortFunc(out, func(a, b envMisuse) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}

func TestEnvMisuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, yaml string
		want       []string
	}{
		{"runner.temp in a job's env", "jobs:\n  a:\n    env:\n      D: ${{ runner.temp }}/aries\n", []string{"runner"}},
		{"allowed contexts", "jobs:\n  a:\n    env:\n      A: ${{ github.sha }}\n      B: ${{ secrets.X }}-${{ needs.b.result }}\n      C: ${{ vars['Y'] }}\n", nil},
		{"a function of an allowed one", "jobs:\n  a:\n    env:\n      A: ${{ format('{0}.x', github.ref_name) }}\n", nil},
		{"a string literal", "jobs:\n  a:\n    env:\n      A: ${{ hashFiles('**/go.sum') }}\n", nil},
		{"steps and env", "jobs:\n  a:\n    env:\n      A: ${{ steps.s.outputs.o }}\n      B: ${{ env.C }}\n", []string{"env", "steps"}},
		{"no expression", "jobs:\n  a:\n    env:\n      A: plain\n", nil},
		{"a workflow's env", "on: push\nenv:\n  A: ${{ github.sha }}\n  B: ${{ needs.x.result }}\n  C: ${{ runner.os }}\njobs: {}\n", []string{"needs", "runner"}},
		{"a job's body", "env:\n  D: ${{ runner.temp }}/aries\nsteps:\n  - run: true\n", []string{"runner"}},
		{"neither", "env:\n  D: ${{ runner.temp }}\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := envMisuses([]byte(tc.yaml))
			if err != nil {
				t.Fatal(err)
			}
			var ctxs []string
			for _, m := range got {
				ctxs = append(ctxs, m.context)
			}
			slices.Sort(ctxs)
			if !slices.Equal(ctxs, tc.want) {
				t.Errorf("contexts %v; want %v", ctxs, tc.want)
			}
		})
	}
}

// TestEnvContexts holds every workflow of the repository's, and every
// workflow or job's body the docs give, to the contexts GitHub gives a
// workflow's env and a job's.
func TestEnvContexts(t *testing.T) {
	t.Parallel()
	check := func(where string, raw []byte) {
		bad, err := envMisuses(raw)
		if err != nil {
			t.Errorf("%s does not parse: %v", where, err)
			return
		}
		for _, b := range bad {
			t.Errorf("%s: %s, which GitHub does not give it: set it in a step's env, or write it to $GITHUB_ENV in a step", where, b)
		}
	}
	files, err := filepath.Glob("../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows: %v", err)
	}
	for _, f := range files {
		check(f, []byte(readLF(t, f)))
	}
	err = fs.WalkDir(os.DirFS(".."), "docs", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		for i, blk := range fencedBlocks(readLF(t, filepath.Join("..", path)), "yaml") {
			// A block with no such line at its top level is a fragment,
			// a step or a setting, that need not be YAML alone.
			if ghTopLevel.MatchString(blk) {
				check(path+" yaml block "+strconv.Itoa(i+1), []byte(blk))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
