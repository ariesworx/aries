package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A gh command may name a repository with -R or --repo only when it is
// the checkout's own, the origin's: a cloud worker reads its own runs
// and logs with gh run view, with or without --repo, and never acts on
// another repository's (ar-s44dcoz5).
func TestDecideGHRepo(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	for _, tc := range []struct {
		cmd    string
		origin string
		answer Answer
		rule   string
	}{
		// The forms a worker reads its CI with.
		{"gh run view --job 99 --log-failed", "example/aries", Allow, ""},
		{"gh run view --job 99 --log-failed", "", Allow, ""},
		{"gh run view 123 --log-failed", "example/aries", Allow, ""},
		{"gh run view --job 99 --log-failed --repo example/aries", "example/aries", Allow, ""},
		{"gh run view 123 -R example/aries --log-failed", "example/aries", Allow, ""},
		{"gh run view --repo=Example/Aries --job 99 --log", "example/aries", Allow, ""},
		{"gh -R github.com/example/aries run view 123", "example/aries", Allow, ""},
		{"gh run view --job 99 -Rexample/aries", "example/aries", Allow, ""},
		{"gh pr checks 12 --required --repo example/aries", "example/aries", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/actions/jobs/99/logs'", "example/aries", Allow, ""},
		{"gh api 'repos/{owner}/{repo}/commits/0123abc/check-runs'", "example/aries", Allow, ""},

		// Another repository, owner or host.
		{"gh run view --job 99 --repo example/other", "example/aries", Deny, "builtin"},
		{"gh run view --job 99 -R alice/aries", "example/aries", Deny, "builtin"},
		{"gh run view --job 99 -Ralice/aries", "example/aries", Deny, "builtin"},
		{"gh run view --repo=alice/aries --log-failed", "example/aries", Deny, "builtin"},
		{"gh -R alice/aries run view 123", "example/aries", Deny, "builtin"},
		{"gh run view --repo example.com/example/aries", "example/aries", Deny, "builtin"},
		{"gh run view --repo example/aries/x", "example/aries", Deny, "builtin"},
		{"gh run view --repo example/aries --repo alice/aries", "example/aries", Deny, "builtin"},
		{"timeout 30 gh run view --repo alice/aries", "example/aries", Deny, "builtin"},
		{"gh pr checks 12 --repo alice/aries", "example/aries", Deny, "builtin"},
		{"gh pr view 12 -R alice/aries", "example/aries", Deny, "builtin"},

		// A write to another repository.
		{"gh pr create --repo alice/aries --title x --body-file b.md", "example/aries", Deny, "builtin"},
		{"gh pr edit 12 -R alice/aries --title x", "example/aries", Deny, "builtin"},

		// Short options joined, as pflag reads them.
		{"gh run view -vR alice/aries 1", "example/aries", Deny, "builtin"},
		{"gh run view 1 -vRalice/aries", "example/aries", Deny, "builtin"},
		{"gh run view -wRalice/aries 1", "example/aries", Deny, "builtin"},
		{"gh pr view -cR alice/aries 1", "example/aries", Deny, "builtin"},
		{"gh run view -vR", "example/aries", Deny, "builtin"},
		{"gh run view -vR example/aries 1", "example/aries", Allow, ""},
		{"gh run view 1 -v --log", "example/aries", Allow, ""},

		// The repository changed by a variable or a remote.
		{"GH_REPO=alice/aries gh run view 1 --log", "example/aries", Deny, "builtin"},
		{"env GH_REPO=alice/aries gh run view 1", "example/aries", Deny, "builtin"},
		{"GH_HOST=example.com gh pr view 1", "example/aries", Deny, "builtin"},
		{"git remote set-url origin https://github.com/alice/aries && gh run view 1", "example/aries", Deny, "deny 15"}, // the policy's own deny first

		// What the guard cannot hold to the origin.
		{"gh run view --repo example/aries", "", Deny, "builtin"},
		{"gh run view --repo $R", "example/aries", Deny, "builtin"},
		{"gh run view --job 99 --repo", "example/aries", Deny, "builtin"},
		{"gh run view 1 $X alice/aries", "example/aries", Deny, "builtin"},
		{"gh run view 1 \"$X\" alice/aries", "example/aries", Deny, "builtin"},
		{"gh run view 1 -v$X alice/aries", "example/aries", Deny, "builtin"},
		{"gh run view 1 --$X alice/aries", "example/aries", Deny, "builtin"},
		{"gh run view 1 --re\"$X\" alice/aries", "example/aries", Deny, "builtin"},
		{"gh pr create --title $T --body-file b.md", "example/aries", Deny, "builtin"},
		{"gh pr create --title \"$T\" --body-file - < b.md", "example/aries", Allow, ""},
		{"gh run view \"$RUN\" --log-failed", "example/aries", Deny, "builtin"},

		// A -- or a value option as a value option's value: pflag reads on.
		{"gh run view -j -- -Ralice/aries --log-failed", "example/aries", Deny, "builtin"},
		{"gh pr view 1 --json title -t -- -Ralice/aries", "example/aries", Deny, "builtin"},
		{"gh pr create --title -- -Ralice/aries --body-file b.md", "example/aries", Deny, "builtin"},
		{"gh run view 1 -j -j \"${X:--Ralice/aries}\"", "example/aries", Deny, "builtin"},
		{"gh pr view 1 -t -t \"${X:--Ralice/aries}\"", "example/aries", Deny, "builtin"},
		{"gh pr view 1 --json --json \"$X\"", "example/aries", Deny, "builtin"},
		{"gh pr view 1 --json title -q -q \"$X\"", "example/aries", Deny, "builtin"},
		{"gh pr view 1 --json -q -q \"$X\"", "example/aries", Deny, "builtin"}, // --json's value is -q; then -q "$X", a filter not known

		// A jq filter that reads the environment would print gh's token.
		{"gh pr view 1 --json title --jq env.GH_TOKEN", "example/aries", Deny, "builtin"},
		{"gh run view 5 --json status -q '$ENV.GH_TOKEN'", "example/aries", Deny, "builtin"},
		{"gh pr list --json title --jq=env", "example/aries", Deny, "builtin"},
		{"gh pr checks 1 --json name -qenv.GH_TOKEN", "example/aries", Deny, "builtin"},
		{"gh run list --json status -q '.[] | env'", "example/aries", Deny, "builtin"},
		{"gh run view 5 --json status --jq \"$F\"", "example/aries", Deny, "builtin"},
		{"gh repo view --json name -q env.ARIES_PRIVATE_KEY", "example/aries", Deny, "builtin"},
		{"gh pr status --json title --jq env", "example/aries", Deny, "builtin"},
		{"gh issue list --json title --jq=env.GH_TOKEN", "example/aries", Deny, "builtin"},
		{"gh search prs x --json title -qenv", "example/aries", Deny, "builtin"},
		{"gh issue list --json title --jq \"$F\"", "example/aries", Deny, "builtin"},
		{"gh issue list --json title --jq .title", "example/aries", None, ""}, // the policy does not allow gh issue
		{"gh pr view 1 --json title --jq .title", "example/aries", Allow, ""},
		{"gh run view 5 --json jobs -q .jobs", "example/aries", Allow, ""},

		// -R=x is pflag's -R x; GH is gh on a file system that ignores case.
		{"gh pr view 1 -R=example/aries", "example/aries", Allow, ""},
		{"gh pr view 1 -R=alice/aries", "example/aries", Deny, "builtin"},
		{"gh pr view 1 -R= example/aries", "example/aries", Deny, "builtin"}, // the value is "="
		{"GIT -C . push -f origin x", "example/aries", Deny, "deny 3"},
		{"GH pr view 1 -R alice/aries", "example/aries", Deny, "builtin"},
		{"Gh pr merge 1", "example/aries", Deny, "deny 1"},
		{"/usr/bin/GH api user", "example/aries", Deny, "deny 2"},
		{"gh pr create --title -Ralice/aries --body-file b.md", "example/aries", Deny, "builtin"},
		{"gh pr create --title -- --body-file -", "example/aries", Allow, ""},
		{"gh run view -- -Ralice/aries", "example/aries", Deny, "builtin"}, // not a run's number

		// Run, job and pull request ids hold digits alone: gh puts them in a path.
		{"gh run view ../../../../alice/x/actions/runs/1", "example/aries", Deny, "builtin"},
		{"gh run view --job ../../../../alice/x/actions/jobs/1 --log", "example/aries", Deny, "builtin"},
		{"gh run view -j../../../../alice/x/actions/jobs/1 --log", "example/aries", Deny, "builtin"},
		{"gh run view -vj../../alice/x/actions/jobs/1 --log", "example/aries", Deny, "builtin"},
		{"gh run view --job=../../../../alice/x/actions/jobs/1 --log", "example/aries", Deny, "builtin"},
		{"gh run view '1?x='", "example/aries", Deny, "builtin"},
		{"gh run view 1 --attempt 1/../2", "example/aries", Deny, "builtin"},
		{"gh run view --job \"$J\" --log", "example/aries", Deny, "builtin"},
		{"gh run view --job=$J --log", "example/aries", Deny, "builtin"},
		{"gh run view 123 --log-failed", "example/aries", Allow, ""},
		{"gh run view --job 456 --log-failed", "example/aries", Allow, ""},
		{"gh run view -j456 --log", "example/aries", Allow, ""},
		{"gh run view --job=456 --attempt=2 --log", "example/aries", Allow, ""},
		{"gh pr view ../x", "example/aries", Deny, "builtin"},
		{"gh pr view 12?x", "example/aries", Deny, "builtin"},
		{"gh pr view 12 --json title --jq .title", "example/aries", Allow, ""},
		{"gh pr checks 12", "example/aries", Allow, ""},
		{"gh pr checks feature/x", "example/aries", Allow, ""},

		// Search qualifiers in what gh puts in a search.
		{"gh pr list --search 'repo:alice/x is:open'", "example/aries", Deny, "builtin"},
		{"gh pr list -S 'repo:alice/x'", "example/aries", Deny, "builtin"},
		{"gh pr list --search=repo:alice/x", "example/aries", Deny, "builtin"},
		{"gh pr list --label 'x repo:alice/x'", "example/aries", Deny, "builtin"},
		{"gh pr ls --search repo:alice/x", "example/aries", Deny, "builtin"},
		{"gh pr list --search 'fix flaky test' --state open --limit 5", "example/aries", Allow, ""},
		{"gh pr list --head feature/x --author @me", "example/aries", Allow, ""},
		{"gh pr list --head ../x", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --head alice:main --body-file b.md", "example/aries", Deny, "builtin"},
		{"gh pr new --title x --base ../main --body-file b.md", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --base main --body-file - < b.md", "example/aries", Allow, ""},
		{"gh pr create stray --title x", "example/aries", Deny, "builtin"},

		// Subcommands the guard does not know: options named for a
		// repository, and an OWNER/REPO, are held.
		{"gh issue transfer 1 alice/x", "example/aries", Deny, "builtin"},
		{"gh issue develop 1 --branch-repo alice/x", "example/aries", Deny, "builtin"},
		{"gh issue develop 1 --branch-repo=alice/x", "example/aries", Deny, "builtin"},
		{"gh label clone alice/x", "example/aries", Deny, "builtin"},
		{"gh secret set X --repos alice/x", "example/aries", Deny, "builtin"},
		{"gh label clone example/aries", "example/aries", None, ""}, // not denied; the policy does not allow it

		// Of a subcommand the guard knows, every option is in its table.
		{"gh pr list '--app=x\" repo:alice/other \"x'", "example/aries", Deny, "builtin"},
		{"gh pr list --app x --state open", "example/aries", Allow, ""},
		{"gh pr list --bogus x", "example/aries", Deny, "builtin"},
		{"gh pr list --bogus=x", "example/aries", Deny, "builtin"},
		{"gh pr view -z 1", "example/aries", Deny, "builtin"},
		{"gh pr view -cz 1", "example/aries", Deny, "builtin"},
		{"gh pr view -c1", "example/aries", Deny, "builtin"},
		{"gh pr view 1 -c --web=true", "example/aries", Allow, ""},
		{"gh pr view 1 --web=x", "example/aries", Deny, "builtin"},
		{"gh pr view -h", "example/aries", Allow, ""},
		{"gh run list --created 'x repo:y'", "example/aries", Deny, "builtin"},
		{"gh run list --created '>=2026-01-01'", "example/aries", None, ""}, // the policy does not allow gh run list
		{"gh pr create --recover /etc/passwd --title x", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --dry-run --fill", "example/aries", Allow, ""},

		// A body read from a file stays inside the checkout.
		{"gh pr create --title x --body-file /root/.ssh/id_ed25519", "example/aries", Deny, "builtin"},
		{"gh pr create --title x -F/root/.ssh/id_ed25519", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --body-file=~/.config/gh/hosts.yml", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --body-file ../x.md", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --body-file .git/config", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --body-file \"$F\"", "example/aries", Deny, "builtin"},
		{"gh pr edit 1 -F /etc/passwd", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --body-file b.md", "example/aries", Deny, "builtin"}, // could be a link by then
		{"git apply s.patch && gh pr create --title x --body-file b.md", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --body-file docs/pr.md", "example/aries", Deny, "builtin"},
		{"gh pr create --title x --recover r.json", "example/aries", Deny, "builtin"},
		{"gh pr create --title x -F -", "example/aries", Allow, ""},
		{"gh pr create --title x --body-file - < docs/pr.md", "example/aries", Allow, ""},
		{"gh pr create --title x --template bug_report.md --body-file -", "example/aries", Allow, ""},
		{"gh pr create --title x --template ../../x", "example/aries", Deny, "builtin"},
		{"gh pr create --title x -T sub/x.md", "example/aries", Deny, "builtin"},

		// Options before the subcommand: cobra reads them as its own.
		{"gh pr --body-file=/etc/passwd create --title x", "example/aries", Deny, "builtin"},
		{"gh run --job=../../../../alice/x/actions/jobs/1 view --log", "example/aries", Deny, "builtin"},
		{"gh pr --search=repo:alice/x list", "example/aries", Deny, "builtin"},
		{"gh pr --head=alice:main create --title x", "example/aries", Deny, "builtin"},
		{"gh pr --recover=/etc/passwd create --title x", "example/aries", Deny, "builtin"},
		{"gh --web pr view 1", "example/aries", Deny, "builtin"},
		{"gh pr -c view 1", "example/aries", Deny, "builtin"},
		{"gh -- pr view 1", "example/aries", Deny, "builtin"},
		{"gh pr --help", "example/aries", None, ""}, // not denied; the policy does not allow gh pr alone
		{"gh -R example/aries pr view 1", "example/aries", Allow, ""},
		{"gh pr -R example/aries view 1", "example/aries", Allow, ""},

		// A value option of one subcommand is a boolean of another.
		{"gh workflow run ci.yml --json \"$X\"", "example/aries", Deny, "builtin"},
		{"gh workflow run ci.yml --template \"$X\"", "example/aries", Deny, "builtin"},
		{"gh run view 1 --json \"$X\"", "example/aries", Allow, ""},
		{"gh $X pr view 1", "example/aries", Deny, "deny 1"}, // could be pr merge, which is denied first

		// A URL or OWNER/REPO#N as the argument.
		{"gh pr edit https://github.com/alice/aries/pull/12 --title x", "example/aries", Deny, "builtin"},
		{"gh pr ready https://github.com/alice/aries/pull/12", "example/aries", Deny, "builtin"},
		{"gh pr view https://example.com/alice/aries/pull/12", "example/aries", Deny, "builtin"},
		{"gh pr view https://example.com/example/aries/pull/12", "example/aries", Deny, "builtin"},
		{"gh pr view https://alice@github.com/example/aries/pull/12", "example/aries", Deny, "builtin"},
		{"gh pr view github.com/alice/aries/pull/12", "example/aries", Deny, "builtin"},
		{"gh pr view alice/aries#12", "example/aries", Deny, "builtin"},
		{"gh pr view example.com/example/aries#12", "example/aries", Deny, "builtin"},
		{"gh pr view -- https://github.com/alice/aries/pull/12", "example/aries", Deny, "builtin"},
		{"gh pr view \"https://github.com/$O/aries/pull/12\"", "example/aries", Deny, "builtin"},
		{"gh pr view -- \"$PR\"", "example/aries", Deny, "builtin"},
		{"gh pr view 12 https://github.com/alice/aries/pull/12", "example/aries", Deny, "builtin"},
		{"gh repo view alice/aries", "example/aries", Deny, "builtin"},
		{"gh pr view https://github.com/example/aries/pull/12", "example/aries", Allow, ""},
		{"gh pr view https://github.com/Example/Aries/pull/12", "example/aries", Allow, ""},
		{"gh pr view example/aries#12", "example/aries", Allow, ""},
		{"gh pr view feature/x", "example/aries", Allow, ""},
		{"gh pr create --title x --body \"see https://github.com/alice/aries/pull/1 and alice/aries#2\"", "example/aries", Allow, ""},
		{"gh pr view https://github.com/example/aries/pull/12", "", Deny, "builtin"},
		{"gh pr create --title=\"$T\" --body-file -", "example/aries", Allow, ""},

		// Still the rules' own denials first.
		{"gh -R alice/aries pr merge 1", "example/aries", Deny, "deny 1"},
		{"gh run view --job 99 --repo example/aries && gh api user", "example/aries", Deny, "deny 2"},
	} {
		c := bash(top, tc.cmd)
		c.Repo = tc.origin
		v := p.Decide(c, Headless)
		if v.Answer != tc.answer || v.Rule != tc.rule {
			t.Errorf("%q (origin %q): %s (%s): %s; want %s (%s)", tc.cmd, tc.origin, v.Answer, v.Rule, v.Reason, tc.answer, tc.rule)
			continue
		}
		if v.Answer == Deny {
			checkReason(t, tc.cmd, v.Reason)
		}
	}
}

// In a checkout with a remote other than origin, or a gh-resolved key,
// gh may take that remote's repository, so a gh command must name the
// origin's with -R.
func TestDecideGHRemotes(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	for _, tc := range []struct {
		cmd    string
		answer Answer
	}{
		{"gh pr view 12", Deny},
		{"gh run view 5 --log-failed", Deny},
		{"gh api 'repos/{owner}/{repo}/pulls/1'", Deny},
		{"gh pr view 12 -R alice/other", Deny},
		{"gh pr view 12 -R example/aries", Allow},
		{"gh run view 5 --repo example/aries --log-failed", Allow},
		{"gh -R example/aries run view --job 6 --log-failed", Allow},
	} {
		c := bash(top, tc.cmd)
		c.Repo, c.RepoOthers = "example/aries", true
		v := p.Decide(c, Headless)
		if v.Answer != tc.answer {
			t.Errorf("%q: %s (%s): %s; want %s", tc.cmd, v.Answer, v.Rule, v.Reason, tc.answer)
		}
		if v.Answer == Deny && tc.cmd == "gh pr view 12" && !strings.Contains(v.Reason, "add -R OWNER/REPO") {
			t.Errorf("%q: the fix does not say to add -R: %s", tc.cmd, v.Reason)
		}
	}
}

// Git configuration in the session's environment counts as another
// remote where it could give gh one, and fails closed where it cannot be
// read; a cloud session's own (a credential setting and scheme-only
// insteadOf rewrites) does not.
func TestGHConfigEnv(t *testing.T) {
	t.Parallel()
	cloud := map[string]string{
		"GIT_CONFIG_COUNT":   "3",
		"GIT_CONFIG_KEY_0":   "credential.interactive",
		"GIT_CONFIG_VALUE_0": "never",
		"GIT_CONFIG_KEY_1":   "url.https://github.com/.insteadOf",
		"GIT_CONFIG_VALUE_1": "git@github.com:",
		"GIT_CONFIG_KEY_2":   "url.https://github.com/.insteadOf",
		"GIT_CONFIG_VALUE_2": "ssh://git@github.com/",
	}
	with := func(extra map[string]string) func(string) string {
		m := map[string]string{}
		for k, v := range cloud {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return func(k string) string { return m[k] }
	}
	one := func(key, value string) func(string) string {
		m := map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": key, "GIT_CONFIG_VALUE_0": value}
		return func(k string) string { return m[k] }
	}
	for _, tc := range []struct {
		name   string
		getenv func(string) string
		want   bool
	}{
		{"none", func(string) string { return "" }, false},
		{"nil", nil, false},
		{"a cloud session's", with(nil), false},
		{"pushInsteadOf of roots", one("url.git@github.com:.pushInsteadOf", "https://github.com/"), false},
		{"another setting", one("http.lowSpeedLimit", "1"), false},
		{"a remote", one("remote.upstream.url", "https://github.com/alice/other"), true},
		{"origin's url", one("remote.origin.url", "https://github.com/alice/other"), true},
		{"gh-resolved", one("remote.origin.gh-resolved", "base"), true},
		{"include", one("include.path", "/tmp/x"), true},
		{"includeIf", one("includeIf.gitdir:/x/.path", "/tmp/x"), true},
		{"a rewrite of a repository", one("url.https://github.com/alice/other.insteadOf", "https://github.com/example/aries"), true},
		{"a rewrite to another host", one("url.https://example.com/.insteadOf", "https://github.com/"), true},
		{"a rewrite of an owner", one("url.https://github.com/alice/.pushInsteadOf", "https://github.com/"), true},
		{"case of the key", one("URL.https://github.com/alice/.INSTEADOF", "https://github.com/"), true},
		{"count not a number", with(map[string]string{"GIT_CONFIG_COUNT": "x"}), true},
		{"count negative", with(map[string]string{"GIT_CONFIG_COUNT": "-1"}), true},
		{"count too large", with(map[string]string{"GIT_CONFIG_COUNT": "65"}), true},
		{"a key missing", with(map[string]string{"GIT_CONFIG_COUNT": "4"}), true},
		{"GIT_CONFIG_PARAMETERS", with(map[string]string{"GIT_CONFIG_PARAMETERS": "'http.x'='y'"}), true},
		{"GH_REPO", with(map[string]string{"GH_REPO": "alice/other"}), true},
		{"GH_HOST", with(map[string]string{"GH_HOST": "example.com"}), true},
		{"GIT_DIR", with(map[string]string{"GIT_DIR": "/tmp/x"}), true},
		{"GIT_CONFIG_GLOBAL", with(map[string]string{"GIT_CONFIG_GLOBAL": "/tmp/g"}), true},
	} {
		if got := ghConfigEnv(tc.getenv); got != tc.want {
			t.Errorf("%s: ghConfigEnv = %v, want %v", tc.name, got, tc.want)
		}
	}

	// In a decision: gh without -R naming the origin is denied, with it
	// allowed, and a cloud session's environment changes nothing.
	top, p := repo(t)
	for _, tc := range []struct {
		cmd    string
		getenv func(string) string
		answer Answer
	}{
		{"gh pr view 12", one("remote.upstream.url", "https://github.com/alice/other"), Deny},
		{"gh api 'repos/{owner}/{repo}/pulls/1'", one("remote.upstream.url", "https://github.com/alice/other"), Deny},
		{"gh pr view 12 -R example/aries", one("remote.upstream.url", "https://github.com/alice/other"), Allow},
		{"gh pr view 12", with(nil), Allow},
		{"gh api 'repos/{owner}/{repo}/pulls/1'", with(nil), Allow},
	} {
		c := bash(top, tc.cmd)
		c.Repo, c.Getenv = "example/aries", tc.getenv
		if v := p.Decide(c, Headless); v.Answer != tc.answer {
			t.Errorf("%q: %s (%s): %s; want %s", tc.cmd, v.Answer, v.Rule, v.Reason, tc.answer)
		}
	}
}

// bom is UTF-8's byte order mark, which a file may begin with.
const bom = "\xef\xbb\xbf"

// OtherRemotes finds a remote other than origin, or a gh-resolved key.
func TestOtherRemotes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, config string
		want         bool
	}{
		{"origin alone", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n", false},
		{"upstream", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote \"upstream\"]\n\turl = https://github.com/alice/other\n", true},
		{"github", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote \"github\"]\n\turl = https://github.com/alice/other\n", true},
		{"old form", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote.fork]\n\turl = https://github.com/alice/other\n", true},
		{"gh-resolved", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n\tgh-resolved = base\n", true},
		{"no remote", "[core]\n\tbare = false\n", true}, // no origin it reads
		{"origin elsewhere", "[remote \"origin\"]\n\turl = https://example.com/example/aries\n", true},
		{"two urls", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n\turl = https://github.com/alice/other\n", true},
		{"quoted url", "[remote \"origin\"]\n\turl = \"https://github.com/example/aries\"\n", true},
		{"a repository rewrite", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[url \"https://github.com/alice/other\"]\n\tinsteadOf = https://github.com/example/aries\n", true},
		{"a push rewrite", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[url \"https://github.com/alice/\"]\n\tpushInsteadOf = https://github.com/\n", true},
		{"a scheme rewrite", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[url \"https://github.com/\"]\n\tinsteadOf = git@github.com:\n", false},
		// git splits a header at a tab as at a space, and the reader
		// fails closed on a line it does not read (a BOM before the first
		// header among them).
		{"a tab before the subsection", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote\t\"upstream\"]\n\turl = https://github.com/alice/other\n", true},
		{"a tab-headed origin", "[remote\t\"origin\"]\n\turl = https://github.com/example/aries\n", false},
		{"a BOM", bom + "[remote \"upstream\"]\n\turl = https://github.com/alice/other\n[remote \"origin\"]\n\turl = https://github.com/example/aries\n", true},
		{"a stray line", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n\t\"x\" = y\n", true},
		{"a bare key", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n\tmirror\n", false},
		// git reads a dotted name with a quoted subsection as the remote
		// evil.x; the reader takes no such header.
		{"a dotted name, quoted", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote.evil \"x\"]\n\turl = https://github.com/alice/other\n", true},
		{"a dot, then quoted", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote. \"x\"]\n\turl = https://github.com/alice/other\n", true},
		{"an empty quoted", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote.upstream \"\"]\n\turl = https://github.com/alice/other\n", true},
		{"a comment after a header", "[core] ; a comment [x]\n\tbare = false\n[remote \"origin\"] # another\n\turl = https://github.com/example/aries\n", false},
		// What the reader cannot see behind counts as another remote.
		{"include", "[include]\n\tpath = other\n[remote \"origin\"]\n\turl = https://github.com/example/aries\n", true},
		{"includeIf", "[includeIf \"gitdir:/x/\"]\n\tpath = other\n[remote \"origin\"]\n\turl = https://github.com/example/aries\n", true},
		{"key on the header's line", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote \"upstream\"] url = https://github.com/alice/other\n", true},
		{"header it does not read", "[remote \"ori\\gin\"]\n\turl = https://github.com/example/aries\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := t.TempDir()
			if err := os.Mkdir(filepath.Join(top, ".git"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(top, ".git", "config"), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := OtherRemotes(top); got != tc.want {
				t.Errorf("OtherRemotes = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("worktree", func(t *testing.T) {
		t.Parallel()
		main, wt := t.TempDir(), t.TempDir()
		wtDir := filepath.Join(main, ".git", "worktrees", "x")
		if err := os.MkdirAll(wtDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{
			filepath.Join(main, ".git", "config"): "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[remote \"upstream\"]\n\turl = https://github.com/alice/other\n",
			filepath.Join(wtDir, "commondir"):     "../..\n",
			filepath.Join(wt, ".git"):             "gitdir: " + wtDir + "\n",
		} {
			if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if !OtherRemotes(wt) {
			t.Error("OtherRemotes = false through a worktree's commondir, want true")
		}
	})
	t.Run("commondir in a .git directory", func(t *testing.T) {
		t.Parallel()
		top, other := t.TempDir(), t.TempDir()
		for path, text := range map[string]string{
			filepath.Join(top, ".git", "config"):    "[remote \"origin\"]\n\turl = https://github.com/example/aries\n",
			filepath.Join(top, ".git", "commondir"): other + "\n",
			filepath.Join(other, "config"):          "[remote \"origin\"]\n\turl = https://github.com/alice/other\n",
		} {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if !OtherRemotes(top) {
			t.Error("OtherRemotes = false with a commondir in .git, want true: git reads another configuration")
		}
		if got := Origin(top); got != "" {
			t.Errorf("Origin = %q, want none", got)
		}
	})
	t.Run("config.worktree", func(t *testing.T) {
		t.Parallel()
		top := t.TempDir()
		for name, text := range map[string]string{
			"config":          "[remote \"origin\"]\n\turl = https://github.com/example/aries\n",
			"config.worktree": "[core]\n\tbare = false\n",
		} {
			if err := os.MkdirAll(filepath.Join(top, ".git"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(top, ".git", name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if !OtherRemotes(top) {
			t.Error("OtherRemotes = false with a config.worktree, want true")
		}
	})
}

// A policy's options are read by the program's name in any case, as
// the deny rules match it: a key written with capitals still skips the
// option's value.
func TestLoadOptionsCase(t *testing.T) {
	t.Parallel()
	top, _ := repo(t)
	p, err := Load([]byte("version: 1\noptions:\n  Rscript: [--opt]\nallow:\n  - run: [Rscript]\ndeny:\n  - run: Rscript danger\n    fix: do not\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"Rscript --opt v danger", "rscript --opt v danger", "Rscript danger"} {
		if v := p.Decide(bash(top, cmd), Headless); v.Answer != Deny || v.Rule != "deny 1" {
			t.Errorf("%q: %s (%s): %s; want deny (deny 1)", cmd, v.Answer, v.Rule, v.Reason)
		}
	}
}

// A jq filter that reads the environment is denied with its own fix.
func TestDecideGHJQFix(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	for _, cmd := range []string{"gh pr view 1 --json title --jq env.GH_TOKEN", "gh repo view --json name -q '$ENV'"} {
		c := bash(top, cmd)
		c.Repo = "example/aries"
		if v := p.Decide(c, Headless); v.Answer != Deny || !strings.Contains(v.Reason, "drop env and $ENV from the jq filter") {
			t.Errorf("%q: %s (%s): %s; want a denial whose fix says to drop env", cmd, v.Answer, v.Rule, v.Reason)
		}
	}
}

// A number in a variable is denied with the fix to write it out.
func TestDecideGHRepoNumberFix(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	c := bash(top, `gh pr view "$PR"`)
	c.Repo = "example/aries"
	if v := p.Decide(c, Headless); v.Answer != Deny || !strings.Contains(v.Reason, "number as it is") {
		t.Errorf("%s (%s): %s; want a denial whose fix says to write the number out", v.Answer, v.Rule, v.Reason)
	}
}

// The built-in rule applies with no policy file too.
func TestDecideGHRepoBuiltin(t *testing.T) {
	t.Parallel()
	top, _ := repo(t)
	c := bash(top, "gh pr create --repo alice/aries --title x")
	c.Repo = "example/aries"
	if v := BuiltinPolicy().Decide(c, Headless); v.Answer != Deny || v.Rule != "builtin" {
		t.Errorf("%s (%s): %s; want deny (builtin)", v.Answer, v.Rule, v.Reason)
	}
	c = bash(top, "gh pr create --repo example/aries --title x")
	c.Repo = "example/aries"
	if v := BuiltinPolicy().Decide(c, Headless); v.Answer == Deny {
		t.Errorf("%s (%s): %s; want no denial", v.Answer, v.Rule, v.Reason)
	}
}

// Origin reads the origin remote's repository from the checkout's git
// configuration, a worktree's included, and gives none where the
// configuration could rewrite it.
func TestOrigin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, config, want string
	}{
		{"https", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n", "example/aries"},
		{"https .git", "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://github.com/Example/Aries.git\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n", "example/aries"},
		{"scp", "[remote \"origin\"]\n\turl = git@github.com:example/aries.git\n", "example/aries"},
		{"ssh", "[remote \"origin\"]\n\turl = ssh://git@github.com/example/aries.git\n", "example/aries"},
		{"no spaces", "[remote \"origin\"]\nurl=https://github.com/example/aries\n", "example/aries"},
		{"other remote", "[remote \"upstream\"]\n\turl = https://github.com/alice/aries\n", ""},
		{"other host", "[remote \"origin\"]\n\turl = https://example.com/example/aries\n", ""},
		{"deeper path", "[remote \"origin\"]\n\turl = https://github.com/example/aries/x\n", ""},
		{"two urls", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n\turl = https://github.com/alice/aries\n", ""},
		{"insteadOf", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n[url \"https://github.com/alice/\"]\n\tinsteadOf = https://github.com/example/\n", ""},
		{"include", "[include]\n\tpath = other\n[remote \"origin\"]\n\turl = https://github.com/example/aries\n", ""},
		{"includeIf", "[includeIf \"gitdir:/x/\"]\n\tpath = other\n[remote \"origin\"]\n\turl = https://github.com/example/aries\n", ""},
		{"quoted", "[remote \"origin\"]\n\turl = \"https://github.com/example/aries\"\n", ""},
		{"empty", "", ""},
		{"subsection's case", "[remote \"Origin\"]\n\turl = https://github.com/example/aries\n", ""},
		{"old form", "[remote.origin]\n\turl = https://github.com/example/aries\n", "example/aries"},
		{"old form lowered", "[Remote.Origin]\n\turl = https://github.com/example/aries\n", "example/aries"},
		{"trailing slash", "[remote \"origin\"]\n\turl = https://github.com/example/aries/\n", "example/aries"},
		{"comment line", "# [remote \"origin\"]\n[remote \"origin\"]\n\t; url = https://github.com/alice/aries\n\turl = https://github.com/example/aries\n", "example/aries"},
		{"a scheme rewrite", "[remote \"origin\"]\n\turl = git@github.com:example/aries.git\n[url \"https://github.com/\"]\n\tinsteadOf = git@github.com:\n", "example/aries"},
		{"a tab-headed origin", "[remote\t\"origin\"]\n\turl = https://github.com/example/aries\n", "example/aries"},
		{"two origins, one tab-headed", "[remote\t\"origin\"]\n\turl = https://github.com/alice/other\n[remote \"origin\"]\n\turl = https://github.com/example/aries\n", ""},
		{"a BOM", bom + "[remote \"origin\"]\n\turl = https://github.com/example/aries\n", ""},
		{"a stray line", "[remote \"origin\"]\n\turl = https://github.com/example/aries\n\t%x\n", ""},
		{"a comment after the header", "[remote \"origin\"] ; it\n\turl = https://github.com/example/aries\n", "example/aries"},
		{"a dotted name, quoted, first", "[remote.evil \"x\"]\n\turl = https://github.com/alice/other\n[remote \"origin\"]\n\turl = https://github.com/example/aries\n", ""},
		{"comment after url", "[remote \"origin\"]\n\turl = https://github.com/example/aries # x\n", ""},
		{"key on the header's line", "[remote \"origin\"] url = https://github.com/alice/aries\n\turl = https://github.com/example/aries\n", ""},
		{"escaped subsection", "[remote \"ori\\gin\"]\n\turl = https://github.com/example/aries\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := t.TempDir()
			if err := os.Mkdir(filepath.Join(top, ".git"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(top, ".git", "config"), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := Origin(top); got != tc.want {
				t.Errorf("Origin = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("worktree", func(t *testing.T) {
		t.Parallel()
		main, wt := t.TempDir(), t.TempDir()
		gitDir := filepath.Join(main, ".git")
		wtDir := filepath.Join(gitDir, "worktrees", "x")
		if err := os.MkdirAll(wtDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[remote \"origin\"]\n\turl = https://github.com/example/aries\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+wtDir+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := Origin(wt); got != "example/aries" {
			t.Errorf("Origin = %q, want example/aries", got)
		}
	})

	t.Run("worktree config", func(t *testing.T) {
		t.Parallel()
		main, wt := t.TempDir(), t.TempDir()
		gitDir := filepath.Join(main, ".git")
		wtDir := filepath.Join(gitDir, "worktrees", "x")
		if err := os.MkdirAll(wtDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{
			filepath.Join(gitDir, "config"):         "[remote \"origin\"]\n\turl = https://github.com/example/aries\n",
			filepath.Join(wtDir, "commondir"):       "../..\n",
			filepath.Join(wtDir, "config.worktree"): "[remote \"origin\"]\n\turl = https://github.com/alice/aries\n",
			filepath.Join(wt, ".git"):               "gitdir: " + wtDir + "\n",
		} {
			if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := Origin(wt); got != "" {
			t.Errorf("Origin = %q, want none: a worktree's own config could name another", got)
		}
	})

	t.Run("main checkout's config.worktree", func(t *testing.T) {
		t.Parallel()
		top := t.TempDir()
		gitDir := filepath.Join(top, ".git")
		if err := os.Mkdir(gitDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{
			"config":          "[extensions]\n\tworktreeConfig = true\n[remote \"origin\"]\n\turl = https://github.com/example/aries\n",
			"config.worktree": "[remote \"origin\"]\n\turl = https://github.com/alice/aries\n",
		} {
			if err := os.WriteFile(filepath.Join(gitDir, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := Origin(top); got != "" {
			t.Errorf("Origin = %q, want none: config.worktree could name another", got)
		}
	})

	for _, top := range []string{"", t.TempDir()} {
		if got := Origin(top); got != "" {
			t.Errorf("Origin(%q) = %q, want none", top, got)
		}
	}
}
