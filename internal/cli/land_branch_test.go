package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// aries land and the pull job read the checkout's branch and the default
// branch by one rule (runner.branches), and refuse alike when they
// cannot: in a directory that is no checkout, and where git names no
// default branch and none is given.
func TestLandAndPullJobBranches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		dir  func(t *testing.T) string
		msg  string // the start of the message
		fix  string
	}{
		{"no checkout", func(t *testing.T) string { return t.TempDir() },
			"read the branch: ", "run it in a checkout of the project's repository"},
		// A repository with no commit has no main or master, and no
		// origin.
		{"no default branch", gitRepo,
			"git does not say which branch is the default", "give it with --branch NAME"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := tc.dir(t)
			for _, args := range [][]string{{"land"}, {"pull-job", "--run"}} {
				code, out, errb := runIn(t, t.TempDir(), append([]string{"-C", dir, "--json"}, args...)...)
				var doc map[string]jsonError
				if err := json.Unmarshal([]byte(out), &doc); err != nil {
					t.Fatalf("aries %v printed %q %q: %v", args, out, errb, err)
				}
				e := doc["error"]
				if code != 1 || !strings.HasPrefix(e.Message, tc.msg) || e.Fix != tc.fix {
					t.Errorf("aries %v = exit %d, %q fix %q; want exit 1, %q... fix %q", args, code, e.Message, e.Fix, tc.msg, tc.fix)
				}
			}
		})
	}
}
