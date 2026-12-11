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
		"Bash(find -exec*)", "Bash(find * -exec*)",
		"Edit(.mcp.json)", "Edit(.claude/**)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Coarse =\n%q\nwant\n%q", got, want)
	}
	if b := Coarse(BuiltinPolicy()); !slices.Equal(b, want[:78]) {
		t.Errorf("Coarse(builtin) = %q; want the built-in rules alone", b)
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
	for _, cmd := range []string{
		"gh api 'repos/{owner}/{repo}/pulls/12' --jq .head.sha",
		"gh api 'repos/{owner}/{repo}/pulls?head={owner}:feature/x'",
		"gh api 'repos/{owner}/{repo}/commits/{branch}/check-runs'",
		"gh api 'repos/{owner}/{repo}/rules/branches/main'",
		"gh api 'repos/{owner}/{repo}/actions/jobs/99/logs'",
		"gh api 'repos/{owner}/{repo}/pulls/12/files' --paginate --slurp",
		"gh api 'repos/{owner}/{repo}/actions/runs/1/jobs' -q .jobs --silent",
	} {
		if denied(cmd) {
			t.Errorf("%q: a coarse rule denies a read", cmd)
		}
	}
}
