package scripts_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// jobEnvContexts are the contexts GitHub Actions gives a job's env
// (jobs.<job_id>.env in GitHub's table of context availability). A
// workflow whose job env uses another, runner.temp say, is invalid as a
// whole: GitHub runs none of its jobs and records a failed run on every
// push, whatever its on: says (ar-rx4cld2p).
var jobEnvContexts = map[string]bool{
	"github": true, "needs": true, "strategy": true, "matrix": true,
	"vars": true, "secrets": true, "inputs": true,
}

var (
	ghExpr = regexp.MustCompile(`\$\{\{(.*?)\}\}`)
	// ghContext is a name that begins a property path, as runner in
	// runner.temp, and is not itself a property (temp in runner.temp).
	ghContext = regexp.MustCompile(`(?:^|[^\w.'-])([A-Za-z_][\w-]*)\s*(?:\.|\[)`)
)

// jobEnvMisuses returns, for each job of the workflow in raw, each
// context its env uses that GitHub does not give a job's env.
func jobEnvMisuses(raw []byte) ([]string, error) {
	var wf struct {
		Jobs map[string]struct {
			Env map[string]string `yaml:"env"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return nil, err
	}
	var out []string
	for job, j := range wf.Jobs {
		for k, v := range j.Env {
			for _, e := range ghExpr.FindAllStringSubmatch(v, -1) {
				for _, c := range ghContext.FindAllStringSubmatch(e[1], -1) {
					if !jobEnvContexts[c[1]] {
						out = append(out, "job "+job+" env "+k+" uses "+c[1])
					}
				}
			}
		}
	}
	return out, nil
}

func TestJobEnvMisuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, yaml string
		want       int
	}{
		{"runner.temp", "jobs:\n  a:\n    env:\n      D: ${{ runner.temp }}/aries\n", 1},
		{"allowed contexts", "jobs:\n  a:\n    env:\n      A: ${{ github.sha }}\n      B: ${{ secrets.X }}-${{ needs.b.result }}\n      C: ${{ vars['Y'] }}\n", 0},
		{"a function of an allowed one", "jobs:\n  a:\n    env:\n      A: ${{ format('{0}.x', github.ref_name) }}\n", 0},
		{"steps and env", "jobs:\n  a:\n    env:\n      A: ${{ steps.s.outputs.o }}\n      B: ${{ env.C }}\n", 2},
		{"no expression", "jobs:\n  a:\n    env:\n      A: plain\n", 0},
	} {
		got, err := jobEnvMisuses([]byte(tc.yaml))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(got) != tc.want {
			t.Errorf("%s: %v; want %d", tc.name, got, tc.want)
		}
	}
}

// TestJobEnvContexts holds every job of the repository's workflows, and
// every workflow the docs give, to the contexts GitHub gives a job's env.
func TestJobEnvContexts(t *testing.T) {
	t.Parallel()
	check := func(where string, raw []byte, mustParse bool) {
		bad, err := jobEnvMisuses(raw)
		if err != nil {
			if mustParse {
				t.Errorf("%s does not parse: %v", where, err)
			}
			return
		}
		for _, b := range bad {
			t.Errorf("%s: %s, which GitHub does not give a job's env: set it in a step's env, or write it to $GITHUB_ENV in a step", where, b)
		}
	}
	files, err := filepath.Glob("../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows: %v", err)
	}
	for _, f := range files {
		check(f, []byte(readLF(t, f)), true)
	}
	err = fs.WalkDir(os.DirFS(".."), "docs", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		for i, blk := range fencedBlocks(readLF(t, filepath.Join("..", path)), "yaml") {
			if strings.Contains(blk, "\njobs:\n") || strings.HasPrefix(blk, "jobs:\n") {
				// A doc's block may be a fragment that is not YAML alone.
				check(path+" yaml block "+strconv.Itoa(i+1), []byte(blk), false)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
