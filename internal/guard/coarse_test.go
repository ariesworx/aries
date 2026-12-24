package guard

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The coarse copy holds the built-in denies first, then the file's, each
// rule once, in Claude Code's form; a path rule is an Edit rule alone.
func TestCoarse(t *testing.T) {
	t.Parallel()
	p, err := Load([]byte(`version: 1
deny:
  - run: gh pr merge
    fix: "hand off"
  - run: find
    flags: [-exec]
    fix: "list, then act"
  - run: git
    config: [alias.*]
    fix: "write it out"
  - path: [.mcp.json, .claude/**]
    fix: "the maintainer's"
`))
	if err != nil {
		t.Fatal(err)
	}
	got := Coarse(p)
	want := []string{
		"Read(//**/.ssh/**)",
		"Edit(//**/.ssh/**)",
		"Edit(//**/.popt)",
		"Edit(//etc/popt)",
		"Edit(//etc/popt.d/**)",
		"Edit(//private/etc/popt)",
		"Edit(//private/etc/popt.d/**)",
		"Edit(//**/.config/gh/**)",
		"Edit(//**/GitHub CLI/**)",
		"Read(//proc/**/environ)",
		"Bash(gh pr merge *)",
		"Bash(gh api -*)", "Bash(gh api graphql*)",
		"Bash(gh api * -X*)", "Bash(gh api * --method*)",
		"Bash(gh api * -f*)", "Bash(gh api * -F*)",
		"Bash(gh api * --field*)", "Bash(gh api * --raw-field*)",
		"Bash(gh api * -H*)", "Bash(gh api * --header*)",
		"Bash(gh api * --input*)", "Bash(gh api * --hostname*)",
		"Bash(gh api * -i*)", "Bash(gh api * --include*)",
		"Bash(gh api *$*)", "Bash(gh api *`*)",
		"Bash(gh api *,*)", "Bash(gh api *..*)",
		"Bash(gh api * *?*)", "Bash(gh api * *[*)",
		"Bash(gh api * *'*)", `Bash(gh api *"*)`, `Bash(gh api *\*)`,
		"Bash(gh api '-*)", "Bash(gh api ''*)",
		"Bash(gh api *\t*)", "Bash(gh api\t*)", "Bash(gh\t*)",
		`Bash(gh \*)`, `Bash(gh\*)`, `Bash(gh api\*)`, "Bash(gh  *)", "Bash(gh alias\t*)",
		"Bash(gh alias *)",
		"Bash(git push --force*)", "Bash(git push * --force*)", "Bash(git push * +*)",
		"Bash(git push -f*)", "Bash(git push * -f*)",
		"Bash(git push --force-with-lease*)", "Bash(git push * --force-with-lease*)",
		"Bash(git push --force-if-includes*)", "Bash(git push * --force-if-includes*)",
		"Bash(git push --mirror*)", "Bash(git push * --mirror*)",
		"Bash(git push --delete*)", "Bash(git push * --delete*)",
		"Bash(git push -d*)", "Bash(git push * -d*)",
		"Bash(git push * main)", "Bash(git push * main *)", "Bash(git push *:main)", "Bash(git push *:main *)",
		"Bash(git push *:refs/heads/main)", "Bash(git push *:refs/heads/main *)",
		"Bash(git -c user.*)", "Bash(git * -c user.*)",
		"Bash(git -c author.*)", "Bash(git * -c author.*)",
		"Bash(git -c committer.*)", "Bash(git * -c committer.*)",
		"Bash(git -c gpg.*)", "Bash(git * -c gpg.*)",
		"Bash(git -c commit.gpgsign*)", "Bash(git * -c commit.gpgsign*)",
		"Bash(git -c include*)", "Bash(git * -c include*)",
		"Bash(git -c alias.*)", "Bash(git * -c alias.*)",
		"Bash(git commit --author*)", "Bash(git commit * --author*)",
		"Bash(git commit --gpg-sign*)", "Bash(git commit * --gpg-sign*)",
		"Bash(git commit --no-gpg-sign*)", "Bash(git commit * --no-gpg-sign*)",
		"Bash(git commit -S*)", "Bash(git commit * -S*)",
		"Bash(git send-pack *)", "Bash(git http-push *)", "Bash(git subtree push *)",
		"Bash(gh repo create *)", "Bash(gh repo fork *)",
		"Bash(gh auth login *)", "Bash(gh auth token *)", "Bash(gh config set *)",
		"Bash(glab mr merge *)", "Bash(glab mr accept *)", "Bash(glab mr approve *)",
		"Bash(glab api *)", "Bash(glab alias *)",
		"Bash(glab repo create *)", "Bash(glab repo fork *)",
		"Bash(glab project create *)", "Bash(glab project fork *)",
		"Bash(find -exec*)", "Bash(find * -exec*)",
		"Edit(.mcp.json)", "Edit(.claude/**)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Coarse =\n%q\nwant\n%q", got, want)
	}
	if b := Coarse(BuiltinPolicy()); !slices.Equal(b, want[:105]) {
		t.Errorf("Coarse(builtin) = %q; want the built-in rules alone", b)
	}
}

// The coarse Edit rules on popt's alias files match a home's .popt and
// the absolute /etc paths, and not files beside them, matched as Claude
// Code documents its path rules: // is the root, ** any directories
// (none included), * any text within one (ar-mglq7eid); and gh's
// configuration directory by its place (ar-qeuzucwc).
func TestCoarsePopt(t *testing.T) {
	t.Parallel()
	toRegexp := func(rule string) *regexp.Regexp {
		body := strings.TrimSuffix(strings.TrimPrefix(rule, "Edit(/"), ")")
		var b strings.Builder
		for i := 0; i < len(body); i++ {
			switch {
			case strings.HasPrefix(body[i:], "**/"):
				b.WriteString("(?:.*/)?")
				i += 2
			case strings.HasPrefix(body[i:], "**"):
				b.WriteString(".*")
				i++
			case body[i] == '*':
				b.WriteString("[^/]*")
			default:
				b.WriteString(regexp.QuoteMeta(body[i : i+1]))
			}
		}
		return regexp.MustCompile("^" + b.String() + "$")
	}
	var rules []*regexp.Regexp
	for _, r := range Coarse(BuiltinPolicy()) {
		if strings.HasPrefix(r, "Edit(") {
			rules = append(rules, toRegexp(r))
		}
	}
	denied := func(p string) bool {
		for _, re := range rules {
			if re.MatchString(p) {
				return true
			}
		}
		return false
	}
	for _, p := range []string{
		"/home/alice/.popt", "/root/.popt", "/Users/alice/.popt",
		"/etc/popt", "/etc/popt.d/rsync", "/etc/popt.d/a/b",
		"/private/etc/popt", "/private/etc/popt.d/rsync",
		"/home/alice/.config/gh/hosts.yml", "/root/.config/gh/config.yml",
		"/C:/Users/alice/AppData/Roaming/GitHub CLI/hosts.yml",
	} {
		if !denied(p) {
			t.Errorf("%s: no coarse Edit rule denies it", p)
		}
	}
	for _, p := range []string{
		"/home/alice/.popt.bak", "/home/alice/popt", "/etc/poptx",
		"/etc/popt.dx/rsync", "/home/alice/repo/notes.txt",
		"/home/alice/.config/ghx/hosts.yml", "/home/alice/.config/ghostty/config", "/home/alice/.config/git/config", "/home/alice/repo/gh/hosts.yml",
	} {
		if denied(p) {
			t.Errorf("%s: a coarse Edit rule denies it", p)
		}
	}
}

// The allow list is the tools, then each run: rule as a Bash rule.
func TestAllowed(t *testing.T) {
	t.Parallel()
	p, err := Load([]byte("version: 1\nallow:\n  - tools: [Read, mcp__aries]\n  - run: [git, gh pr view, scripts/gate.sh]\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Read", "mcp__aries", "Bash(git *)", "Bash(gh pr view *)", "Bash(scripts/gate.sh *)"}
	if got := Allowed(p); !slices.Equal(got, want) {
		t.Errorf("Allowed = %q; want %q", got, want)
	}
}

// A gh api rule's coarse copy denies a write however the shell would
// spell it, by expansion or quoting, and none of the reads the guide
// gives (docs/agents.md, gh api), matched as Claude Code matches a deny
// rule: * for any text.
func TestCoarseGHAPI(t *testing.T) {
	t.Parallel()
	matches := func(rule, cmd string) bool {
		body := strings.TrimSuffix(strings.TrimPrefix(rule, "Bash("), ")")
		re := "(?s)^" + strings.ReplaceAll(regexp.QuoteMeta(body), `\*`, ".*") + "$"
		return regexp.MustCompile(re).MatchString(cmd)
	}
	denied := func(cmd string) bool {
		for _, r := range ghAPICoarse {
			if matches(r, cmd) {
				return true
			}
		}
		return false
	}
	for _, cmd := range []string{
		"gh api -X PUT 'repos/{owner}/{repo}/pulls/1/merge'",
		"gh api 'repos/{owner}/{repo}/pulls/1/merge' -X PUT",
		"gh api 'repos/{owner}/{repo}/pulls/1/merge' -XPUT",
		"gh api 'repos/{owner}/{repo}/pulls/1' --method=PATCH -f state=closed",
		"gh api 'repos/{owner}/{repo}/pulls/12/reviews' -f event=APPROVE",
		"gh api 'repos/{owner}/{repo}/pulls/12/reviews' -fevent=APPROVE",
		"gh api 'repos/{owner}/{repo}/pulls' -f title=x -F 'head={branch}'",
		"gh api 'repos/{owner}/{repo}/pulls/12/reviews' --raw-field event=APPROVE",
		"gh api graphql -f query=x",
		"gh api 'repos/{owner}/{repo}/pulls/12/reviews' {-fevent=APPROVE,}",
		"gh api 'repos/{owner}/{repo}/pulls/12/reviews' {,-fevent=APPROVE}",
		"gh api 'repos/o/r/pulls/1/merge' {-XPUT,}",
		"gh api 'repos/o/r/pulls/1/merge' -{X,}PUT",
		"gh api 'repos/o/r/pulls/1/merge' {-X..-X}PUT",
		"gh api X --jq {.,-fevent=APPROVE}",
		"gh api X $M",
		"gh api X ${M}",
		"gh api X $(printf -- -XPUT)",
		"gh api X `printf -- -XPUT`",
		`gh api X "-XPUT"`,
		`gh api X "-X" PUT`,
		"gh api X '-XPUT'",
		"gh api X -''XPUT",
		"gh api X --meth''od=PUT",
		`gh api X -\XPUT`,
		`gh api X \-XPUT`,
		"gh api '-XPUT' X",
		"gh api ''-XPUT X",
		`gh api "-XPUT" X`,
		"gh api repos/o/r/pulls/1/merge -''XPUT",
		"gh api X -q ?event=APPROVE",
		"gh api X -q [-]fevent=APPROVE",
		"gh api X --input body.json",
		"gh api X -H 'X-HTTP-Method-Override: PUT'",
		"gh api X -iXPUT",
		"gh api 'repos/{owner}/{repo}/pulls/12/reviews'\t-fevent=APPROVE",
		"gh api 'repos/{owner}/{repo}/pulls/1/merge'\t-XPUT",
		"gh api\t-XPUT 'repos/{owner}/{repo}/pulls/1/merge'",
		"gh\tapi 'repos/{owner}/{repo}/pulls/1/merge' -XPUT",
		"gh \\\napi 'repos/o/r/pulls/1/merge' -XPUT",
		"gh\\\n api 'repos/o/r/pulls/1/merge' -XPUT",
		"gh api\\\n -XPUT X",
		"gh api\\\n X -XPUT",
		"gh  api X -XPUT",
		"gh  alias set ap x",
		"gh alias\tset ap x",
	} {
		if !denied(cmd) {
			t.Errorf("%q: no coarse rule denies it", cmd)
		}
	}
	// The reads, which pass under either reading of Claude Code's rules
	// (claudeReadings): the endpoint unquoted, a filter a path written
	// out.
	for _, cmd := range ghAPIReads {
		for _, reading := range claudeReadings {
			if r := coarseMatch(ghAPICoarse, cmd, reading); r != "" {
				t.Errorf("%q: the coarse rule %q denies a read (%s reading)", cmd, r, reading)
			}
		}
	}
}

// ghAPIReads are the gh api reads docs/agents.md gives (The guard, gh api
// and Reading CI), with others of the same form: the endpoint unquoted,
// which bash and zsh leave as it is ({owner} is no brace list, having no
// comma or ..), and a --jq filter a path written out.
var ghAPIReads = []string{
	"gh run view --job 99 --log-failed",
	"gh run view 123 --log-failed",
	"gh api repos/{owner}/{repo}/commits/0123abc/check-runs --jq .total_count",
	"gh api repos/{owner}/{repo}/actions/runs/123/jobs --jq .jobs",
	"gh api repos/{owner}/{repo}/pulls/12 --jq .head.sha",
	"gh api repos/{owner}/{repo}/commits/{branch}/check-runs",
	"gh api repos/{owner}/{repo}/rules/branches/main",
	"gh api repos/{owner}/{repo}/actions/jobs/99/logs",
	"gh api repos/{owner}/{repo}/actions/jobs/456/logs",
	"gh api repos/{owner}/{repo}/pulls/12/files --paginate --slurp",
	"gh api repos/{owner}/{repo}/actions/runs/1/jobs -q .jobs --silent",
}

// The quoted reads docs/agents.md gave before ar-rsml2u5f, which a cloud
// worker's Claude Code (2.1.358) refused by a permission rule. Claude
// Code's documentation (code.claude.com/docs/en/permissions) says a *
// matches any text and a trailing " *" also matches the bare command
// when it is the rule's only wildcard; it says nothing of a " *" before
// another *. Read literally, as that page reads, no coarse rule matches
// them, so Claude Code does what the page does not say; the reading
// that fits both the page and the refusal is that "* *" acts as "*",
// and under it the rule that matches is Bash(gh api * *'*), which then
// denies a single quote anywhere. Each coarse rule is held against each
// of them under each reading: that one rule, under the collapsed
// reading alone, and Bash(gh api * *?*) besides for a query, which
// docs/agents.md names a known casualty.
func TestCoarseGHAPIQuotedReads(t *testing.T) {
	t.Parallel()
	const quote, query = "Bash(gh api * *'*)", "Bash(gh api * *?*)"
	for _, tc := range []struct {
		cmd       string
		collapsed []string // the rules that match it under the collapsed reading
	}{
		{"gh api 'repos/{owner}/{repo}/rules/branches/main'", []string{quote}},
		{"gh api 'repos/{owner}/{repo}/commits/SHA/check-runs' --jq .check_runs", []string{quote}},
		{"gh api 'repos/{owner}/{repo}/commits/{branch}/check-runs'", []string{quote}},
		{"gh api 'repos/{owner}/{repo}/actions/runs/123/jobs' --jq .jobs", []string{quote}},
		{"gh api 'repos/{owner}/{repo}/actions/jobs/456/logs'", []string{quote}},
		{"gh api 'repos/{owner}/{repo}/pulls/12' --jq .head.sha", []string{quote}},
		{"gh api 'repos/{owner}/{repo}/pulls?head={owner}:feature/x'", []string{query, quote}},
		{"gh api repos/{owner}/{repo}/pulls?head={owner}:feature/x", []string{query}},
	} {
		for _, reading := range claudeReadings {
			var got []string
			for _, r := range ghAPICoarse {
				if claudeMatchesAs(r, tc.cmd, reading) {
					got = append(got, r)
				}
			}
			want := []string(nil)
			if reading == collapsedReading {
				want = tc.collapsed
			}
			if !slices.Equal(got, want) {
				t.Errorf("%q, %s reading: matched by %q; want %q", tc.cmd, reading, got, want)
			}
		}
	}
}

// The two readings of Claude Code's Bash rules the tests hold the
// coarse copy to (TestCoarseGHAPIQuotedReads): literalReading, as its
// documentation describes it, and collapsedReading, the same with "* *"
// read as "*", which is what a refusal in Claude Code 2.1.358 shows.
const (
	literalReading   = "literal"
	collapsedReading = "collapsed"
)

var claudeReadings = []string{literalReading, collapsedReading}

// claudeMatchesAs models Claude Code's matching of a Bash rule against a
// command under a reading of claudeReadings: * stands for any text, and
// a trailing " *" also matches the bare command. It is a model for these
// tests, not Claude Code's matcher, which also splits compound commands
// and reads past some prefixes. The collapsed reading matches whatever
// the literal one does, and more,
// so a command that must be denied is held to the literal reading and
// one that must pass to both.
func claudeMatchesAs(rule, cmd, reading string) bool {
	body, ok := strings.CutPrefix(rule, "Bash(")
	if !ok {
		return false
	}
	body = strings.TrimSuffix(body, ")")
	if reading == collapsedReading {
		for strings.Contains(body, "* *") {
			body = strings.ReplaceAll(body, "* *", "*")
		}
	}
	if strings.HasSuffix(body, " *") && cmd == strings.TrimSuffix(body, " *") {
		return true
	}
	re := "(?s)^" + strings.ReplaceAll(regexp.QuoteMeta(body), `\*`, ".*") + "$"
	return regexp.MustCompile(re).MatchString(cmd)
}

// unquoteEndpoint is cmd with the quotes of its first 'repos/…' word
// taken off, both of them, or cmd as it is.
func unquoteEndpoint(cmd string) string {
	before, rest, ok := strings.Cut(cmd, "'repos/")
	if !ok {
		return cmd
	}
	word, after, ok := strings.Cut(rest, "'")
	if !ok {
		return cmd
	}
	return before + "repos/" + word + after
}

// coarseMatch is the first of rules that matches cmd under reading, or
// "".
func coarseMatch(rules []string, cmd, reading string) string {
	for _, r := range rules {
		if claudeMatchesAs(r, cmd, reading) {
			return r
		}
	}
	return ""
}

// The CI reads a session's settings allow (CIReads) let through the
// commands a worker reads its CI with, which the guard and the coarse
// denies allow too; and every write, other repository or endpoint they
// would match is denied by the coarse copy or the guard, which run
// first (ar-s44dcoz5).
func TestCIReads(t *testing.T) {
	t.Parallel()
	top, p := repo(t)
	coarse := Coarse(p)
	allowedBy := func(rules []string, cmd string) string {
		return coarseMatch(rules, cmd, literalReading)
	}
	decide := func(cmd string) Verdict {
		c := bash(top, cmd)
		c.Repo = "example/aries"
		return p.Decide(c, Headless)
	}
	for _, cmd := range []string{
		"gh run view 123",
		"gh run view 123 --log-failed",
		"gh run view --job 99 --log-failed",
		"gh run view --job 99 --log",
		"gh run view 123 --log-failed --repo example/aries",
		"gh api repos/{owner}/{repo}/actions/runs/123",
		"gh api repos/{owner}/{repo}/actions/runs/123/jobs",
		"gh api repos/{owner}/{repo}/actions/runs/123/jobs --jq .jobs",
		"gh api repos/{owner}/{repo}/actions/jobs/99",
		"gh api repos/{owner}/{repo}/actions/jobs/99/logs",
		"gh api repos/{owner}/{repo}/commits/0123abc/check-runs",
		"gh api repos/{owner}/{repo}/commits/{branch}/check-runs",
		"gh api repos/{owner}/{repo}/commits/{branch}/check-runs --jq .total_count",
		"gh api repos/{owner}/{repo}/commits/0123abc/status",
		"gh api repos/{owner}/{repo}/rules/branches/main",
	} {
		if allowedBy(CIReads, cmd) == "" {
			t.Errorf("%q: no CI read allows it", cmd)
		}
		for _, reading := range claudeReadings {
			if r := coarseMatch(coarse, cmd, reading); r != "" {
				t.Errorf("%q: the coarse rule %q denies it (%s reading)", cmd, r, reading)
			}
		}
		if v := decide(cmd); v.Answer != Allow {
			t.Errorf("%q: guard %s (%s): %s; want allow", cmd, v.Answer, v.Rule, v.Reason)
		}
	}
	for _, cmd := range []string{
		// A write.
		"gh api 'repos/{owner}/{repo}/actions/runs/123/rerun' -X POST",
		"gh api 'repos/{owner}/{repo}/actions/runs/123/rerun-failed-jobs' --method POST",
		"gh api 'repos/{owner}/{repo}/actions/runs/123' -X DELETE",
		"gh api 'repos/{owner}/{repo}/actions/runs/123/cancel' -f x=y",
		"gh api 'repos/{owner}/{repo}/actions/jobs/99/rerun' -F x=1",
		"gh api 'repos/{owner}/{repo}/commits/0123abc/check-runs' --input run.json",
		"gh api 'repos/{owner}/{repo}/commits/0123abc/statuses' -f state=success",
		"gh api 'repos/{owner}/{repo}/commits/0123abc/comments' -f body=x",
		"gh api 'repos/{owner}/{repo}/actions/runs/1' -H 'X-HTTP-Method-Override: DELETE'",
		"gh api 'repos/{owner}/{repo}/actions/runs/123/rerun'",
		// Another repository or endpoint.
		"gh api 'repos/{owner}/{repo}/actions/runs/1/../../../../alice/aries/pulls'",
		"gh api 'repos/{owner}/{repo}/actions/runs/1' 'repos/alice/aries/pulls/1'",
		"gh api 'repos/{owner}/{repo}/actions/runs/1' repos/alice/aries/pulls/1",
		"gh api 'repos/{owner}/{repo}/commits/main/check-runs'",
		"gh api 'repos/{owner}/{repo}/actions/runs/1' --hostname example.com",
		"gh run view 123 --repo alice/aries",
		"gh run view 123 -R alice/aries --log-failed",
		"gh run view --job 99 --repo=example/other --log",
		"gh run view -vR alice/aries 1",
		"gh run view 1 -wRalice/aries --log",
		"gh run view -cR alice/aries 1",
		"gh run view 1 $X alice/aries",
		"gh run view -j -- -Ralice/aries --log-failed",
		"gh run view https://github.com/alice/aries/actions/runs/1",
		"gh run view ../../../../alice/x/actions/runs/1",
		"gh run view --job ../../../../alice/x/actions/jobs/1 --log",
		"gh run view --job=../../alice/x/actions/jobs/1 --log",
		"gh api 'repos/{owner}/{repo}/actions/runs/1/../../../../../alice/x/pulls'",
		"gh run view 1 -j -j \"${X:--Ralice/aries}\"",
		"GH_REPO=alice/aries gh run view 1 --log",
	} {
		// Each as written, and with its endpoint unquoted, the form the
		// CI reads allow.
		for _, cmd := range []string{cmd, unquoteEndpoint(cmd)} {
			if allowedBy(CIReads, cmd) == "" {
				continue // the classifier, not these rules, decides it
			}
			if allowedBy(coarse, cmd) != "" {
				continue
			}
			if v := decide(cmd); v.Answer != Deny {
				t.Errorf("%q: a CI read allows it, and neither the coarse copy nor the guard denies it (guard: %s)", cmd, v.Answer)
			}
		}
	}
}
