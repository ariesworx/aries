package guard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A cloud worker opens its own pull request and reads pull requests,
// their checks and their runs through gh api, under the starting
// policy, which allows the porcelain each call stands for; every other
// gh api call is denied by the policy's gh api rule (docs/design/guard.md
// §14, As built: gh api).
func TestDecideGHAPI(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	if err := os.Symlink("/etc/passwd", filepath.Join(top, "out")); err != nil {
		t.Fatal(err)
	}
	const repoPulls = "'repos/{owner}/{repo}/pulls'"
	const open = " -f title='fix: x' -f base=main -F 'head={branch}'"
	for _, tc := range []struct {
		cmd    string
		answer Answer
		why    string // in the reason of a denial
	}{
		// Reads.
		{"gh api 'repos/{owner}/{repo}/pulls/12'", Allow, ""},
		{"gh api '/repos/{owner}/{repo}/pulls/12' --jq .head.sha", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/pulls/12' -q '.mergeable_state'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq=.state --silent", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/pulls?head={owner}:feature/x&state=open'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/pulls/12/files' --paginate --slurp", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/pulls/12/comments'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/pulls/12/reviews'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/issues/12/comments'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/commits/0123abc/check-runs'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/commits/0123456789abcdef0123456789abcdef01234567/status'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/commits/{branch}/check-runs' --jq '.check_runs[].conclusion'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/commits/0123abc/check-suites'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/commits/0123abc/statuses'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/rules/branches/main'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/actions/runs/123456'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/actions/runs/123456/jobs'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/actions/jobs/99'", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/actions/jobs/99/logs' | tail -50", Allow, ""},
		{"timeout 30 gh api 'repos/{owner}/{repo}/pulls/12'", Allow, ""},
		{"scripts/leftovers.sh gh api 'repos/{owner}/{repo}/pulls/12'", Allow, ""},

		// The endpoint unquoted, the form docs/agents.md gives
		// (ar-rsml2u5f): {owner} has no comma or .., so the shell
		// leaves it as it is, and it is read as the quoted form is.
		{"gh api repos/{owner}/{repo}/rules/branches/main", Allow, ""},
		{"gh api repos/{owner}/{repo}/commits/{branch}/check-runs", Allow, ""},
		{"gh api repos/{owner}/{repo}/commits/0123abc/check-runs --jq .check_runs", Allow, ""},
		{"gh api repos/{owner}/{repo}/actions/runs/123/jobs --jq .jobs", Allow, ""},
		{"gh api repos/{owner}/{repo}/actions/jobs/456/logs", Allow, ""},
		{"gh api repos/{owner}/{repo}/pulls/12 --jq .head.sha", Allow, ""},
		{"gh api /repos/{owner}/{repo}/pulls/12", Allow, ""},
		{"gh api repos/{owner}/{repo}/pulls" + open, Allow, ""},
		{"gh api repos/{owner}/{repo}/pulls -f title=x -f base=main -F head={branch} -F body=@-", Allow, ""},
		{"gh api repos/{owner}/{repo}/pulls/1/merge -X PUT", Deny, "-X or --method"},
		{"gh api repos/{owner}/{repo}/pulls/1 --method=PATCH", Deny, "-X or --method"},
		{"gh api repos/{owner}/{repo}/pulls/12/reviews -f event=APPROVE", Deny, "posting fields"},
		{"gh api repos/{owner}/{repo}/actions/runs/1/rerun -F x=1", Deny, ""},
		{"gh api repos/{owner}/{repo}/pulls/12 --hostname example.com", Deny, "option the guard does not read"},
		{"gh api repos/{owner}/{repo}/pulls/12 -i", Deny, "option the guard does not read"},
		{"gh api repos/{owner}/{repo}/pulls/12 --input body.json", Deny, "--input"},
		{"gh api repos/{owner}/{repo}/pulls/12 repos/alice/aries/pulls/1", Deny, "second endpoint"},
		{"gh api repos/alice/aries/pulls/12", Deny, "outside repos/{owner}/{repo}/"},
		// A brace list is one the shell expands, into other words.
		{"gh api repos/{owner,alice}/{repo}/pulls/12", Deny, ""},
		{"gh api repos/{owner}/{repo}/pulls/{1..2}", Deny, ""},
		{"gh api repos/{owner}/{repo}/pulls/12 {-XPUT,}", Deny, ""},
		{"gh api repos/{owner}/{repo}/pulls/12 -{X,}PUT", Deny, ""},
		{"gh api repos/{owner}/{repo}/pulls/{a{1,2}}", Deny, ""},

		// Opening one's own pull request: fields make it a post.
		{"gh api " + repoPulls + open, Allow, ""},
		{"gh api " + repoPulls + open + " -F body=@pr.md", Deny, "standard input"},
		{"gh api " + repoPulls + open + " -F draft=true -F maintainer_can_modify=false", Allow, ""},
		{"gh api " + repoPulls + " --raw-field title=x --field 'head={branch}' --raw-field=base=main", Allow, ""},
		{"gh api " + repoPulls + " -ftitle=x '-Fhead={branch}' --field=body=@-", Allow, ""},
		{"gh api " + repoPulls + open + " --jq .html_url", Allow, ""},

		// The method, however it is spelled.
		{"gh api -X POST " + repoPulls + open, Deny, "an option before its endpoint"},
		{"gh api " + repoPulls + " -X POST" + open, Deny, "-X or --method"},
		{"gh api " + repoPulls + " -XPOST" + open, Deny, "-X or --method"},
		{"gh api " + repoPulls + " --method POST" + open, Deny, "-X or --method"},
		{"gh api " + repoPulls + " --method=POST" + open, Deny, "-X or --method"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' -X GET", Deny, "-X or --method"},
		{"gh api 'repos/{owner}/{repo}/pulls/12/merge' -X PUT", Deny, "-X or --method"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' -X PATCH -f state=closed", Deny, "-X or --method"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --method delete", Deny, "-X or --method"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' -f state=closed", Deny, "posting fields"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' -F state=closed", Deny, "posting fields"},
		{"gh api 'repos/{owner}/{repo}/pulls/12/reviews' -f event=APPROVE", Deny, "posting fields"},
		{"gh api 'repos/{owner}/{repo}/pulls/12/merge' -f merge_method=squash", Deny, "other than a pull request's"},
		{"gh api 'repos/{owner}/{repo}/commits/0123abc/check-runs' -f name=x", Deny, "posting fields"},
		{"gh api 'repos/{owner}/{repo}/actions/runs/1/rerun' -f x=y", Deny, "other than a pull request's"},

		// Other options.
		{"gh api 'repos/{owner}/{repo}/pulls/12' -H 'X-HTTP-Method-Override: PUT'", Deny, "option the guard does not read"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --header=X:y", Deny, "option the guard does not read"},
		{"gh api 'repos/{owner}/{repo}/pulls' --input body.json", Deny, "--input"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --hostname example.com", Deny, "option the guard does not read"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' -iX PUT", Deny, "option the guard does not read"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq", Deny, "no filter"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' 'repos/{owner}/{repo}/pulls/13'", Deny, "a second endpoint"},
		{"gh -R example/other api 'repos/{owner}/{repo}/pulls/12'", Deny, "`gh api`"},
		{"gh api", Deny, "no endpoint"},

		// Opening a pull request from anything but the branch checked out.
		{"gh api " + repoPulls + " -f title=x -f base=main -f head=other", Deny, "head other than"},
		{"gh api " + repoPulls + " -f title=x -f 'head={branch}'", Deny, "head other than"},
		{"gh api " + repoPulls + " -f title=x -F head=alice:main", Deny, "head other than"},
		{"gh api " + repoPulls + " -f title=x -f base=main", Deny, "without -F 'head={branch}'"},
		{"gh api " + repoPulls + open + " -F 'head={branch}'", Deny, "given twice"},
		{"gh api " + repoPulls + open + " -f issue=12", Deny, "field other than"},
		{"gh api " + repoPulls + open + " -F 'head[]=x'", Deny, "field other than"},
		{"gh api " + repoPulls + " -F title=@/etc/passwd -F 'head={branch}'", Deny, "read from a file"},
		{"gh api " + repoPulls + "?x=1" + open, Deny, "`gh api`"}, // the quoted word ends at the quote
		{"gh api 'repos/{owner}/{repo}/pulls?x=1'" + open, Deny, "posting with a query"},
		{"gh api " + repoPulls + " -f title", Deny, "not key=value"},

		// Endpoints: another repository, .. and others.
		{"gh api repos/example/other/pulls/12", Deny, "outside repos/{owner}/{repo}/"},
		{"gh api 'repos/{owner}/other/pulls/12'", Deny, "outside repos/{owner}/{repo}/"},
		{"gh api 'repos/{owner}/{repo}/../../example/other/pulls/12'", Deny, "other than a pull request's"},
		{"gh api 'repos/{owner}/{repo}/pulls/../merges'", Deny, "other than a pull request's"},
		{"gh api 'repos/{owner}/{repo}/pulls/12/../../merges' -f base=main", Deny, "other than a pull request's"},
		{"gh api 'repos/{owner}/{repo}/pulls/%31%32'", Deny, "other than a pull request's"},
		{"gh api 'repos/{owner}/{repo}/pulls//12'", Deny, "other than a pull request's"},
		{"gh api 'repos/{owner}/{repo}/rules/branches/..'", Deny, "other than a pull request's"},
		{"gh api 'repos/{owner}/{repo}/commits/main/check-runs'", Deny, "other than a pull request's"},
		{"gh api 'repos/{owner}/{repo}/pulls/12?x=1#y'", Deny, "query the guard does not read"},
		{"gh api https://api.github.com/repos/o/r/pulls/12", Deny, "outside repos/{owner}/{repo}/"},
		{"gh api 'repos/{owner}/{repo}'", Deny, "outside repos/{owner}/{repo}/"},
		{"gh api 'repos/{owner}/{repo}/contents/x'", Deny, "other than a pull request's"},
		{"gh api graphql -f query=x", Deny, "outside repos/{owner}/{repo}/"},
		{"gh api user", Deny, "outside repos/{owner}/{repo}/"},

		// What the guard cannot read.
		{"gh api \"repos/{owner}/{repo}/pulls/$n\"", Deny, "cannot be ruled out"},
		{"gh api " + repoPulls + open + " -f body=\"$(cat pr.md)\"", Deny, "cannot be ruled out"},
		{"echo 12 | xargs gh api", Deny, "cannot be ruled out"},

		// A jq filter is read: one not known could add arguments, and jq
		// can read the environment, which holds gh's token.
		{"gh api 'repos/{owner}/{repo}/pulls/12/reviews' --jq {.,-fevent=APPROVE}", Deny, "cannot be ruled out"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq {.,-XPATCH,-fstate=closed}", Deny, "cannot be ruled out"},
		{"gh api 'repos/{owner}/{repo}/pulls/12/reviews' -q {.,-fevent=APPROVE}", Deny, "cannot be ruled out"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' -q {.,-XPATCH,-fstate=closed}", Deny, "cannot be ruled out"},
		{"gh api 'repos/{owner}/{repo}/pulls/12/reviews' -q *", Deny, "cannot be ruled out"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq $X", Deny, "cannot be ruled out"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' -q \"$X\"", Deny, "cannot be ruled out"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq '$ENV.GH_TOKEN'", Deny, "environment"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq 'env.GH_TOKEN'", Deny, "environment"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq=env", Deny, "environment"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' '-q[env][]'", Deny, "environment"},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq '.environment_url'", Allow, ""},

		// Another directory is another repository for {owner}/{repo}.
		{"cd ../other && gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "directory"},
		{"cd /tmp; gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "directory"},
		{"env -C ../other gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "directory"},
		{"env --chdir=../other gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "directory"},
		{"(cd ../other && gh api 'repos/{owner}/{repo}/pulls/12')", Deny, "directory"},
		{"GIT_DIR=../other/.git gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},
		{"GIT_WORK_TREE=../other gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},
		{"export GIT_DIR=x; gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},
		{"set -a; read GH_REPO <<< example/other; gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},
		{"set -a; printf -v GH_REPO example/other; gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},
		{"set -a; printf -vGH_REPO example/other; gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},

		// A remote, a default repository or gh's configuration changed in
		// the same command.
		{"git remote set-url origin https://example.com/example/other && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git remote add upstream https://example.com/x; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git -C . remote rename origin x; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config remote.origin.gh-resolved base && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config --local Remote.Origin.URL x && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config url.https://example.com/.insteadOf https://github.com/ && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		// An include or an unknown key could set the identity too, which
		// the built-in identity rule refuses first.
		{"git config include.path x && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "the git identity is the session's"},
		{"git config $K x && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "the git identity is the session's"},
		{"git -c url.x.insteadOf=y status && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"gh repo set-default example/other && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config --file .git/config remote.origin.url X; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config -f .git/config remote.origin.url X; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config --comment x remote.origin.url X; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config --default x remote.origin.url; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config --blob x remote.origin.url X; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"git config set remote.origin.url X; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"cat x > .git/config && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"cat x >> .git/config; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"cat x | tee .git/config; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"cp x .git/config; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"mv x ./.git/config && gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"install -m 644 x .git/config; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"dd if=x of=.git/config; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"ln -sf /tmp/c .git/config; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"truncate -s 0 .git/config; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"perl -pi -e s/x/y/ .git/config; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"cp x /abs/top/.git; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"ls docs/git && gh api 'repos/{owner}/{repo}/pulls/1'", Allow, ""},
		{"ls .github && gh api 'repos/{owner}/{repo}/pulls/1'", Allow, ""},
		{"gh alias set ap 'api -X PUT repos/{owner}/{repo}/pulls/1/merge' && gh ap", Deny, "`gh alias`"},
		{"gh alias list", Deny, "`gh alias`"},
		{"git config color.ui auto && gh api 'repos/{owner}/{repo}/pulls/1'", Allow, ""},
		{"git status && gh api 'repos/{owner}/{repo}/pulls/1'", Allow, ""},

		// Variables that move gh's configuration, and ways of setting one
		// the guard does not follow.
		{"HOME=/tmp/h gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"XDG_CONFIG_HOME=/tmp/h gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"export HOME=/tmp/h; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"set -a; declare -n r=GH_REPO; r=x; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"declare -n r=HOME; r=/tmp; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"set -a; : ${GH_REPO:=x}; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"set -o allexport; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"set -ea; gh api 'repos/{owner}/{repo}/pulls/1'", Deny, "repository"},
		{"for GH_REPO in x; do gh api 'repos/{owner}/{repo}/pulls/1'; done", Deny, "repository"},
		{"for HOME in /tmp; do gh api 'repos/{owner}/{repo}/pulls/1'; done", Deny, "repository"},
		{"set -e; gh api 'repos/{owner}/{repo}/pulls/1'", None, ""},
		{"for i in 1 2; do gh api 'repos/{owner}/{repo}/pulls/1'; done", Allow, ""},

		// A body read from standard input alone: a path checked first
		// could be made a link by a git checkout earlier in the command.
		{"gh api " + repoPulls + open + " -F body=@/etc/passwd", Deny, "standard input"},
		{"gh api " + repoPulls + open + " -F body=@../x.md", Deny, "standard input"},
		{"gh api " + repoPulls + open + " -F 'body=@~/x.md'", Deny, "standard input"},
		{"gh api " + repoPulls + open + " -F body=@b.md", Deny, "standard input"},
		{"gh api " + repoPulls + open + " --field body=@x", Deny, "standard input"},
		{"gh api " + repoPulls + open + " --field=body=@x", Deny, "standard input"},
		{"git apply s.patch && gh api " + repoPulls + open + " -F body=@pr.md", Deny, "standard input"},
		{"gh api " + repoPulls + open + " -F body=@.git/config", Deny, "standard input"},
		{"gh api " + repoPulls + open + " -F body=@", Deny, "standard input"},
		{"gh api " + repoPulls + open + " -F body=@out", Deny, "standard input"},
		{"gh api " + repoPulls + open + " -F body=@-", Allow, ""},
		{"gh api " + repoPulls + open + " -F body=@- < pr.md", Allow, ""},

		// --input: a whole body, whose head the guard cannot read.
		{"gh api " + repoPulls + " --input b.json", Deny, "--input"},
		{"gh api " + repoPulls + " --input=b.json", Deny, "--input"},
		{"gh api " + repoPulls + " --input", Deny, "--input"},
		{"gh api " + repoPulls + " --input -", Deny, "--input"},
		{"gh api " + repoPulls + " --input=- < pr.json", Deny, "--input"},
		{"gh api 'repos/{owner}/{repo}/issues/1/comments' --input -", Deny, "--input"},

		// A GH_ variable could point {owner}/{repo} elsewhere.
		{"GH_REPO=example/other gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},
		{"export GH_HOST=example.com; gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},
		{"env GH_REPO=example/other gh api 'repos/{owner}/{repo}/pulls/12'", Deny, "repository"},
		{"gh api 'repos/{owner}/{repo}/pulls/12'; export GH_REPO=x", Deny, "repository"},
	} {
		v := p.Decide(bash(top, tc.cmd), Headless)
		if v.Answer != tc.answer {
			t.Errorf("%q: %s (%s): %s; want %s", tc.cmd, v.Answer, v.Rule, v.Reason, tc.answer)
			continue
		}
		if tc.answer == Deny && !strings.Contains(v.Reason, tc.why) {
			t.Errorf("%q: reason %q; want it to say %q", tc.cmd, v.Reason, tc.why)
		}
	}
}

// A gh api call the guard reads is decided as the porcelain it stands
// for: with no policy file the built-in rule lets it through to Claude
// Code's own rules; a policy that denies the porcelain denies the call;
// one that does not allow it decides nothing.
func TestDecideGHAPIAsPorcelain(t *testing.T) {
	t.Parallel()
	top, _ := repo(t)
	const read = "gh api 'repos/{owner}/{repo}/pulls/12'"
	const open = "gh api 'repos/{owner}/{repo}/pulls' -f title=x -f base=main -F 'head={branch}'"
	load := func(s string) *Policy {
		p, err := Load([]byte("version: 1\n" + s))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		name   string
		p      *Policy
		cmd    string
		answer Answer
		rule   string
	}{
		{"builtin, a read", BuiltinPolicy(), read, None, ""},
		{"builtin, opening", BuiltinPolicy(), open, None, ""},
		{"builtin, a merge", BuiltinPolicy(), "gh api 'repos/{owner}/{repo}/pulls/1/merge' -X PUT", Deny, "builtin"},
		{"view allowed, a read", load("allow:\n  - run: [gh pr view]\n"), read, Allow, ""},
		{"view allowed, opening", load("allow:\n  - run: [gh pr view]\n"), open, None, ""},
		{"create denied", load("allow:\n  - run: [gh]\ndeny:\n  - run: gh pr create\n    fix: hand off\n"), open, Deny, "deny 1"},
		{"view denied", load("allow:\n  - run: [gh]\ndeny:\n  - run: gh pr\n    fix: hand off\n"), read, Deny, "deny 1"},
		{"gh allowed, a write", load("allow:\n  - run: [gh]\n"), "gh api 'repos/{owner}/{repo}/pulls/1' -f state=closed", Deny, "builtin"},
	} {
		v := tc.p.Decide(bash(top, tc.cmd), Headless)
		if v.Answer != tc.answer || v.Rule != tc.rule {
			t.Errorf("%s: %s (%s): %s; want %s (%s)", tc.name, v.Answer, v.Rule, v.Reason, tc.answer, tc.rule)
		}
	}
}

// FuzzGHAPI holds the gh api reader to what it lets through: an
// endpoint under repos/{owner}/{repo}/ with no . or .. segment, no
// method option, and fields only to open a pull request from
// {branch}; and the porcelain is one the reader names.
func FuzzGHAPI(f *testing.F) {
	for _, s := range []string{
		"gh api 'repos/{owner}/{repo}/pulls/12' --jq .x",
		"gh api 'repos/{owner}/{repo}/pulls' -f title=x -F 'head={branch}' -F body=@f",
		"gh api 'repos/{owner}/{repo}/pulls/12/merge' -X PUT",
		"gh api 'repos/{owner}/{repo}/../x/pulls?a=b' --method=POST -fhead=x",
	} {
		f.Add(s)
	}
	porcelain := []string{"pr list", "pr create", "pr view", "pr checks", "run view"}
	f.Fuzz(func(t *testing.T, cmd string) {
		for _, c := range Parse(cmd).Commands {
			if len(c.Words) == 0 || !c.Words[0].Known || c.Words[0].Text != "gh" {
				continue
			}
			args := c.Words[1:]
			api := ghAPI(args, false)
			if !api.ok() {
				continue
			}
			for _, w := range args {
				if !w.Known {
					t.Fatalf("%q is allowed with an argument not known", cmd)
				}
			}
			var pw []string
			for _, w := range api.porcelain {
				pw = append(pw, w.Text)
			}
			if !slices.Contains(porcelain, strings.Join(pw, " ")) {
				t.Fatalf("%q reads as %q", cmd, pw)
			}
			ep := strings.TrimPrefix(args[1].Text, "/")
			path, _, _ := strings.Cut(ep, "?")
			if !strings.HasPrefix(path, "repos/{owner}/{repo}/") {
				t.Fatalf("%q is allowed outside the repository", cmd)
			}
			for _, s := range strings.Split(path, "/") {
				if s == "" || s == "." || s == ".." {
					t.Fatalf("%q is allowed with a segment %q", cmd, s)
				}
			}
			post, head := false, false
			for i, w := range args[2:] {
				x := w.Text
				if x == "-X" || strings.HasPrefix(x, "-X") || strings.HasPrefix(x, "--method") {
					t.Fatalf("%q is allowed with a method", cmd)
				}
				if strings.HasPrefix(x, "-f") || strings.HasPrefix(x, "-F") || strings.HasPrefix(x, "--field") || strings.HasPrefix(x, "--raw-field") {
					post = true
				}
				if strings.Contains(x, "head={branch}") && (i == 0 || args[1+i].Text != "--jq" && args[1+i].Text != "-q") {
					head = true
				}
			}
			if post && (strings.Join(pw, " ") != "pr create" || !head) {
				t.Fatalf("%q posts as %q, head %v", cmd, pw, head)
			}
		}
	})
}
