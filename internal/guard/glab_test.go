package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// glab's built-in denies (docs/design/gitlab.md §7): merging, approving,
// the API, aliases and making a project are denied outright, and every
// other glab command is held to the origin's project, which GitLab
// nests (group/sub/project): -R and --repo, mr create's --head and
// --target-project, a merge request's URL, and the variables that move
// glab to another host, project or token.
func TestDecideGLab(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	const nested = "gitlab.example.com/group/sub/aries"
	const dotcom = "gitlab.com/group/aries"
	for _, tc := range []struct {
		cmd    string
		origin string
		env    map[string]string
		deny   bool
	}{
		// The rows of the table, through options, wrappers, compounds
		// and a path to the program.
		{"glab mr merge 12", nested, nil, true},
		{"glab mr merge", "", nil, true},
		{"glab mr accept 12", nested, nil, true},
		{"glab -R group/sub/aries mr merge 12", nested, nil, true},
		{"glab mr -R group/sub/aries merge 12", nested, nil, true},
		{"/usr/local/bin/glab mr merge 12", nested, nil, true},
		{"GLAB mr merge 12", nested, nil, true},
		{"timeout 30 glab mr merge 12", nested, nil, true},
		{"git status && glab mr merge 12", nested, nil, true},
		{"sh -c 'glab mr merge 12'", nested, nil, true},
		{"glab mr approve 12", nested, nil, true},
		{"glab mr approve", nested, nil, true},
		{"glab api projects/1/merge_requests", nested, nil, true},
		{"glab api --method GET projects/1", dotcom, nil, true},
		{"glab alias set mrv 'mr view'", nested, nil, true},
		{"glab alias list", nested, nil, true},
		{"glab repo create alice/aries", nested, nil, true},
		{"glab repo fork", nested, nil, true},
		{"glab project create x", nested, nil, true},
		{"glab project fork", nested, nil, true},
		{"glab mr $X 12", nested, nil, true}, // could be merge

		// -R and --repo: the origin's project alone.
		{"glab mr view 12", nested, nil, false},
		{"glab ci status", nested, nil, false},
		{"glab mr view 12 -R https://gitlab.example.com/group/sub/aries", nested, nil, false},
		{"glab mr view 12 --repo=https://GitLab.example.com/Group/Sub/Aries.git", nested, nil, false},
		{"glab mr view 12 -R git@gitlab.example.com:group/sub/aries.git", nested, nil, false},
		{"glab mr view 12 -R ssh://git@gitlab.example.com:2222/group/sub/aries.git", nested, nil, false},
		{"glab mr view 12 -R https://gitlab.example.com/group/sub/other", nested, nil, true},
		{"glab mr view 12 -R https://gitlab.example.com/group/aries", nested, nil, true},
		{"glab mr view 12 -R https://gitlab.example.com/group/sub/aries/x", nested, nil, true},
		{"glab mr view 12 -R https://gitlab.com/group/sub/aries", nested, nil, true},
		{"glab mr view 12 -R https://alice@gitlab.example.com/group/sub/aries", nested, nil, false},
		{"glab -R https://gitlab.example.com/alice/aries mr view 12", nested, nil, true},
		{"glab mr view 12 -Rhttps://gitlab.example.com/alice/aries", nested, nil, true},
		{"glab mr view 12 -yR alice/aries", nested, nil, true},
		{"glab mr view 12 --repo", nested, nil, true},
		{"glab mr view 12 -R $R", nested, nil, true},
		{"glab mr view 12 --re\"$X\" alice/aries", nested, nil, true},
		{"glab mr view 12 -R\"$X\"", nested, nil, true},
		{"glab mr view 12 --repo=$X", nested, nil, true},
		// Values in variables are everyday: not denied (a variable that
		// holds -R is a known gap, not a mistake).
		{"glab mr view \"$MR\"", nested, nil, false},
		{"glab mr create --title \"$T\" --description \"$D\"", nested, nil, false},
		{"glab mr create --title x --description \"see https://example.com/docs and alice/aries\"", nested, nil, false},
		{"glab ci status --branch feature/x", nested, nil, false},
		{"glab mr view 12 -R https://gitlab.example.com/group/sub/aries", "", nil, true},

		// A path resolves against glab's default host: GITLAB_HOST,
		// GITLAB_URI or GL_HOST, else, in a checkout, the base remote's
		// host, origin's where it is the only remote.
		{"glab mr view 12 -R group/aries", dotcom, nil, false},
		{"glab mr view 12 -R group/aries", dotcom, map[string]string{"GITLAB_HOST": "gitlab.com"}, false},
		{"glab mr view 12 -R Group/Aries", dotcom, map[string]string{"GITLAB_HOST": "GitLab.com"}, false},
		{"glab mr view 12 -R gitlab.com/group/aries", dotcom, nil, false},
		{"glab mr view 12 -R GitLab.com/Group/Aries", dotcom, nil, false},
		{"glab mr view 12 -R alice/aries", dotcom, nil, true},
		{"glab mr view 12 -R group/sub/aries", nested, nil, false},
		{"glab mr view 12 -R gitlab.example.com/group/sub/aries", nested, nil, false},
		{"glab mr view 12 -R gitlab.com/group/sub/aries", nested, nil, true},
		{"glab mr view 12 -R group/sub/other", nested, nil, true},
		{"glab mr view 12 -R group/sub/aries", nested, map[string]string{"GITLAB_URI": "https://gitlab.example.com/"}, false},
		{"glab mr view 12 -R group/sub/aries", nested, map[string]string{"GITLAB_URI": "https://gitlab.com"}, true},
		{"glab mr view 12 -R gitlab.example.com/group/sub/aries", nested, map[string]string{"GITLAB_HOST": "gitlab.example.com"}, false},
		{"glab mr view 12 -R group/sub/aries", nested, map[string]string{"GL_HOST": "gitlab.example.com"}, false},
		{"glab mr view 12 -R group/aries", dotcom, map[string]string{"GITLAB_HOST": "gitlab.example.com"}, true},
		{"glab mr view 12 -R group/aries", dotcom, map[string]string{"GITLAB_HOST": "gitlab.com", "GL_HOST": "gitlab.example.com"}, true},
		// A first segment that glab may read as a host.
		{"glab mr view 12 -R my.group/sub/aries", "gitlab.com/my.group/sub/aries", nil, true},
		{"glab mr view 12 -R https://gitlab.com/my.group/sub/aries", "gitlab.com/my.group/sub/aries", nil, false},

		// mr create's head and target project.
		{"glab mr create --title x --head alice/aries", dotcom, nil, true},
		{"glab mr create --title x -H alice/aries", dotcom, nil, true},
		{"glab mr create --title x -yH alice/aries", dotcom, nil, true},
		{"glab mr new --title x --head alice/aries", dotcom, nil, true},
		{"glab mr create --title x --head \"$P\"", dotcom, nil, true},
		{"glab mr create --title x --head=gitlab.com/group/aries", dotcom, nil, false},
		{"glab mr create --title x --target-project alice/aries", dotcom, nil, true},
		{"glab mr create --title x --target-project 1234", dotcom, nil, true},
		{"glab mr create --title x --target-project=https://gitlab.com/group/aries", dotcom, nil, false},
		{"glab mr view 12 -H x", dotcom, nil, false}, // not mr create's option
		{"glab mr create --title x --fill --yes", dotcom, nil, false},

		// A merge request's URL as an argument.
		{"glab mr view https://gitlab.example.com/alice/aries/-/merge_requests/12", nested, nil, true},
		{"glab mr view https://gitlab.example.com/group/sub/other/-/merge_requests/12", nested, nil, true},
		{"glab mr checkout https://gitlab.com/group/sub/aries/-/merge_requests/12", nested, nil, true},
		{"glab mr view -- https://gitlab.example.com/alice/aries/-/merge_requests/12", nested, nil, true},
		{"glab mr view \"https://gitlab.example.com/$G/aries/-/merge_requests/12\"", nested, nil, true},
		{"glab mr view https://gitlab.example.com/group/sub/aries/-/merge_requests/12", nested, nil, false},
		{"glab mr view https://gitlab.example.com/group/sub/aries/merge_requests/12", nested, nil, false},
		{"glab repo view alice/aries", dotcom, nil, true},
		{"glab project view alice/aries", dotcom, nil, true},
		{"glab repo view gitlab.com/group/aries", dotcom, nil, false},
		{"glab repo view -b feature/x", dotcom, nil, false},
		{"glab repo view --branch feature/x", dotcom, nil, false},
		{"glab repo view group/aries -b feature/x", dotcom, nil, false},
		{"glab repo view alice/aries -b feature/x", dotcom, nil, true},
		{"glab ci trace build.linux:amd64", dotcom, nil, false},
		{"glab repo clone git@gitlab.example.com:alice/aries.git", nested, nil, true},
		{"glab mr view feature/x", nested, nil, false},
		{"glab mr view 12 --comments", nested, nil, false},

		// The variables that move glab, on the command.
		{"GITLAB_HOST=gitlab.example.com glab mr view 12", nested, nil, true},
		{"GL_HOST=gitlab.example.com glab mr view 12", nested, nil, true},
		{"GITLAB_REPO=alice/aries glab mr view 12", nested, nil, true},
		{"GITLAB_TOKEN=x glab mr view 12", nested, nil, true},
		{"GITLAB_ACCESS_TOKEN=x glab ci status", nested, nil, true},
		{"OAUTH_TOKEN=x glab ci status", nested, nil, true},
		{"CI_JOB_TOKEN=x glab ci status", nested, nil, true},
		{"GLAB_CONFIG_DIR=/tmp/x glab ci status", nested, nil, true},
		{"env GITLAB_HOST=gitlab.example.com glab mr view 12", nested, nil, true},
		{"export GITLAB_HOST=gitlab.example.com; glab mr view 12", nested, nil, true},
		{"export GITLAB_TOKEN; glab mr view 12", nested, nil, true},
		{"for GITLAB_HOST in a b; do glab mr view 12; done", nested, nil, true},
		{": ${GITLAB_HOST:=gitlab.example.com}; glab mr view 12", nested, nil, true},
		{"HOME=/tmp glab mr view 12", nested, nil, true},
		{"git remote set-url origin https://gitlab.example.com/alice/aries && glab mr view 12", nested, nil, true},
		{"GITLAB_HOST=gitlab.example.com git status", nested, nil, false},

		// GITLAB_REPO in the session's environment: -R must name the
		// origin's project.
		{"glab mr view 12", nested, map[string]string{"GITLAB_REPO": "alice/aries"}, true},
		{"glab mr view 12 -R https://gitlab.example.com/group/sub/aries", nested, map[string]string{"GITLAB_REPO": "alice/aries"}, false},
		{"glab auth status", nested, map[string]string{"GITLAB_REPO": "alice/aries"}, false},
		{"glab version", nested, map[string]string{"GITLAB_REPO": "alice/aries"}, false},

		// GITLAB_HEAD_REPO in the session's environment: mr create's
		// --head must name the origin's project.
		{"glab mr create --title x", dotcom, map[string]string{"GITLAB_HEAD_REPO": "alice/aries"}, true},
		{"glab mr create --title x --head https://gitlab.com/group/aries", dotcom, map[string]string{"GITLAB_HEAD_REPO": "alice/aries"}, false},
		{"glab mr view 12", dotcom, map[string]string{"GITLAB_HEAD_REPO": "alice/aries"}, false},
		{"GITLAB_HEAD_REPO=alice/aries glab mr create --title x", dotcom, nil, true},
	} {
		// The repository's policy, and the built-in rules alone.
		for _, pol := range []*Policy{p, BuiltinPolicy()} {
			c := bash(top, tc.cmd)
			c.GitLab = tc.origin
			env := tc.env
			c.Getenv = func(name string) string { return env[name] }
			v := pol.Decide(c, Headless)
			if (v.Answer == Deny) != tc.deny {
				t.Errorf("%q (origin %q, env %v, %s): %s (%s): %s; want deny %v", tc.cmd, tc.origin, tc.env, pol.Source, v.Answer, v.Rule, v.Reason, tc.deny)
				continue
			}
			if v.Answer == Deny {
				checkReason(t, tc.cmd, v.Reason)
			}
		}
	}
}

// Each deny names its own fix: a merge is the coordinator's, an
// approval a person's, and so on.
func TestDecideGLabFix(t *testing.T) {
	t.Parallel()
	top, _ := repo(t)
	for _, tc := range []struct{ cmd, fix string }{
		{"glab mr merge 12", "merges are the coordinator's"},
		{"glab mr approve 12", "approval is a person's"},
		{"glab api projects/1", "glab mr view"},
		{"glab alias list", "write the glab command out"},
		{"glab repo create x", "make no other repository"},
		{"glab mr view 12 -R alice/aries", "name no other project"},
		{"GITLAB_HOST=x glab mr view 12", "setting no variable"},
	} {
		c := bash(top, tc.cmd)
		c.GitLab = "gitlab.com/group/aries"
		v := BuiltinPolicy().Decide(c, Headless)
		if v.Answer != Deny || v.Rule != "builtin" || !strings.Contains(v.Reason, tc.fix) {
			t.Errorf("%q: %s (%s): %s; want a builtin denial naming %q", tc.cmd, v.Answer, v.Rule, v.Reason, tc.fix)
		}
	}
}

// GitLabOrigin reads the origin remote's host and full path, a nested
// group's included, whatever the host, and gives none where the
// configuration could rewrite it or the URL is not one it reads.
func TestGitLabOrigin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, url, want string
	}{
		{"https", "https://gitlab.com/group/aries", "gitlab.com/group/aries"},
		{"https .git", "https://GitLab.com/Group/Aries.git", "gitlab.com/group/aries"},
		{"nested", "https://gitlab.example.com/group/sub/aries.git", "gitlab.example.com/group/sub/aries"},
		{"deeply nested", "https://gitlab.example.com/a/b/c/d/aries", "gitlab.example.com/a/b/c/d/aries"},
		{"port", "https://gitlab.example.com:8443/group/sub/aries", "gitlab.example.com/group/sub/aries"},
		{"user", "https://oauth2@gitlab.example.com/group/aries.git", "gitlab.example.com/group/aries"},
		{"ssh", "ssh://git@gitlab.example.com:2222/group/sub/aries.git", "gitlab.example.com/group/sub/aries"},
		{"scp", "git@gitlab.example.com:group/sub/aries.git", "gitlab.example.com/group/sub/aries"},
		{"trailing slash", "https://gitlab.com/group/aries/", "gitlab.com/group/aries"},
		{"dots and dashes", "https://gitlab.com/my.group/my-sub_x/aries.v2", "gitlab.com/my.group/my-sub_x/aries.v2"},
		{"one segment", "https://gitlab.com/aries", ""},
		{"dot dot", "https://gitlab.com/group/../aries", ""},
		{"empty segment", "https://gitlab.com/group//aries", ""},
		{"query", "https://gitlab.com/group/aries?x=1", ""},
		{"file", "file:///srv/group/aries", ""},
		{"local path", "/srv/group/aries", ""},
		{"no host", "https:///group/aries", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := t.TempDir()
			if err := os.Mkdir(filepath.Join(top, ".git"), 0o700); err != nil {
				t.Fatal(err)
			}
			config := "[remote \"origin\"]\n\turl = " + tc.url + "\n"
			if err := os.WriteFile(filepath.Join(top, ".git", "config"), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := GitLabOrigin(top); got != tc.want {
				t.Errorf("GitLabOrigin(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
	t.Run("insteadOf", func(t *testing.T) {
		t.Parallel()
		top := t.TempDir()
		if err := os.Mkdir(filepath.Join(top, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		config := "[remote \"origin\"]\n\turl = https://gitlab.com/group/aries\n[url \"https://gitlab.com/alice/\"]\n\tinsteadOf = https://gitlab.com/group/\n"
		if err := os.WriteFile(filepath.Join(top, ".git", "config"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := GitLabOrigin(top); got != "" {
			t.Errorf("GitLabOrigin = %q, want none", got)
		}
	})
}
