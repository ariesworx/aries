package cli

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/safetext/quotetest"
)

// hostileRef is a branch's name git takes, with a quote in it: a ref's
// name holds no space, newline or colon, so what parses as one is
// planted.
const hostileRef = "x\";`id`;$(id)|sh;evil.example.com"

// configValue is s as a value of git's config, in its double-quoted
// form.
func configValue(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// aries land, and the pull job that runs it, name what git and a
// repository say, the default branch's name and git's own error among
// them, only within quotes: in what they print, in --json's document and
// in the hook's line (docs/design/setup.md §3.1, "Whose text").
func TestLandQuotesOutsideText(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses \", | and < in a file's name")
	}
	tests := []struct {
		name string
		// set makes repo's git name p, and returns what it planted.
		set func(t *testing.T, repo, p string) string
		// hook is whether the hook says anything: off the default
		// branch it says nothing.
		hook bool
	}{
		// git echoes the name of a config file it cannot read.
		{"git's error", func(t *testing.T, repo, p string) string {
			writeFile(t, filepath.Join(repo, ".git", p), "[broken\n")
			writeFile(t, filepath.Join(repo, ".git", "config"), "[core]\n\tbare = false\n[include]\n\tpath = "+configValue(p)+"\n")
			return p
		}, true},
		{"origin's default branch", func(t *testing.T, repo, _ string) string {
			if out, err := exec.Command("git", "-C", repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+hostileRef).CombinedOutput(); err != nil { //nolint:gosec // test fixture
				t.Fatalf("git symbolic-ref: %v\n%s", err, out)
			}
			return hostileRef
		}, false},
	}
	for _, tc := range tests {
		for i, p := range quotetest.Payloads {
			t.Run(tc.name+"/"+strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				repo := gitRepo(t)
				planted := tc.set(t, repo, p)
				runs := [][]string{{"land"}, {"--json", "land"}, {"pull-job", "--run"}}
				if tc.hook {
					runs = append(runs, []string{"land", "--hook"})
				}
				for _, args := range runs {
					code, out, errb := runIn(t, t.TempDir(), append([]string{"-C", repo}, args...)...)
					said := out + errb
					if args[0] == "--json" {
						var doc map[string]jsonError
						if err := json.Unmarshal([]byte(out), &doc); err != nil {
							t.Fatalf("aries %v printed %q: %v", args, out, err)
						}
						said = doc["error"].Message + "\n" + doc["error"].Fix
					}
					if !strings.Contains(said, "evil.example.com") {
						t.Fatalf("aries %v = exit %d, %q %q, want a refusal naming what git said", args, code, out, errb)
					}
					for _, l := range strings.Split(strings.TrimSuffix(said, "\n"), "\n") {
						for _, problem := range quotetest.Problems(l, false, planted) {
							t.Errorf("aries %v: %q %s", args, l, problem)
						}
					}
				}
			})
		}
	}
}
