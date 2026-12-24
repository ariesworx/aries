package guard

import "strings"

// Claude Code's own permission rules hold a coarse copy of the policy
// (docs/design/guard.md §8, decision 5): the dispatcher's --allowedTools
// and --disallowedTools, and the permissions.deny `aries setup
// claude-code` writes. Claude Code matches a rule against the command's
// text, `*` standing for any text and a trailing ` *` also matching the
// bare command, and a deny rule matches past a leading VAR=value. The
// guard is the exact check; this copy is a second layer, and not a
// complete one: a rule matches from the command's start, so a wrapper
// in front (command, env, timeout, xargs, sh -c) hides a denied command
// from every rule. The guard's hook therefore fails closed where the
// guard cannot run (internal/agentsetup's guardHook, ar-fpg7aoum). The
// copy errs toward denying, never toward allowing.

// Coarse is the deny rules of p as Claude Code's rules, secretCoarse
// first and then the built-in word rules. A run: rule of words alone is
// Bash(words *); one with
// flags as the words followed by each flag, right after them or later in
// the command; one with refs as a push whose last refspec, or its
// destination after `:`, is the ref; one with config as `git -c KEY`,
// and the built-in git config rule as nothing, since a prefix cannot
// tell git config's writes from its reads; a path: rule as Edit(path),
// which Claude Code also applies to the Write tool. A rule of gh api
// alone is ghAPICoarse, since the guard lets some gh api calls through
// it. The built-in identity rule's variables (identityVar) have no copy
// either: Claude Code reads a deny rule past a leading VAR=value. Each
// rule appears once, in order.
func Coarse(p *Policy) []string {
	var out []string
	seen := map[string]bool{}
	add := func(rule string) {
		if !seen[rule] {
			seen[rule] = true
			out = append(out, rule)
		}
	}
	for _, rule := range secretCoarse {
		add(rule)
	}
	for _, r := range append(append([]Rule(nil), builtinDeny...), p.Deny...) {
		for _, rule := range coarseRule(r) {
			add(rule)
		}
	}
	return out
}

// secretCoarse is the coarse copy of the session-key path denies
// (secrets.go). Claude Code matches a Read rule against Read, Grep and
// Glob, and // is an absolute path, so these keep ~/.ssh and a
// process's environ out of those tools wherever the directory sits. The
// Edit rule, which Claude Code also applies to Write, keeps those tools
// out of ~/.ssh, and out of popt's alias files (a .popt, /etc/popt and
// /etc/popt.d, with macOS's /private/etc, popt.go) and gh's
// configuration directory by its place (~/.config/gh in any home, and
// Windows's GitHub CLI, ghconfig.go; a directory a variable names has
// no copy), where the hook is not run. A Bash rule cannot name the
// same denies: a prefix cannot tell printenv PATH from printenv of the
// key, or set -e from set. They lead Coarse, ahead of the policy's
// rules.
var secretCoarse = []string{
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
}

// coarseRule is one deny rule's Claude Code rules.
func coarseRule(r Rule) []string {
	var out []string
	for _, path := range r.Paths {
		out = append(out, "Edit("+path+")")
	}
	if len(r.Words) == 0 {
		return out
	}
	words := strings.Join(r.Words, " ")
	if ghAPIRule(r) {
		return append(out, ghAPICoarse...)
	}
	if len(r.Flags)+len(r.Refs)+len(r.Config) == 0 {
		return append(out, "Bash("+words+" *)")
	}
	for _, f := range r.Flags {
		out = append(out, "Bash("+words+" "+f+"*)", "Bash("+words+" * "+f+"*)")
		if f == "--force" && words == "git push" {
			out = append(out, "Bash(git push * +*)") // a +refspec forces too
		}
	}
	for _, ref := range r.Refs {
		out = append(out, "Bash("+words+" * "+ref+")", "Bash("+words+" * "+ref+" *)",
			"Bash("+words+" *:"+ref+")", "Bash("+words+" *:"+ref+" *)",
			"Bash("+words+" *:refs/heads/"+ref+")", "Bash("+words+" *:refs/heads/"+ref+" *)")
	}
	// A git config rule (the built-in identity rule) has no copy: a
	// prefix rule cannot tell git config's writes from its reads.
	for _, key := range r.Config {
		if words != "git" {
			break
		}
		key = strings.TrimRight(key, "*")
		out = append(out, "Bash("+words+" -c "+key+"*)", "Bash("+words+" * -c "+key+"*)")
	}
	return out
}

// ghAPICoarse is a gh api rule's coarse copy. The guard lets through a
// gh api call that reads a pull request, its checks or its runs
// (ghapi.go), so Bash(gh api *) would deny what it allows; Claude Code's
// rules cannot say "every endpoint but these", so the copy denies every
// form that can write, and the forms the guard never allows: an option
// first, graphql, a method, a field (which makes a post), a header, a
// body from a file, another host, and -i, which could hide -X after it
// (-iX). Claude Code matches the command's text before the shell expands
// it, so the copy also denies what could become an option once expanded
// or unquoted: a $ or a backquote, a brace list or range (a comma, ..),
// a glob (? or [) or a quote in a word after the first, a double quote,
// a backslash, a first word that opens with a quote and a dash, a tab,
// which separates words as a space does, and spellings of gh and api
// that no rule above names: a backslash right after gh or api (a
// backslash before a newline joins the lines), two spaces after gh,
// and a tab after alias. An unescaped newline needs no rule: Claude Code
// splits a command at one, and inside quotes it is no separator. The
// copy covers these forms, not every one: the guard is the exact check,
// and its hook fails closed (ar-fpg7aoum).
// Claude Code may read a " *" before another * as matching nothing, so
// that Bash(gh api * *'*) denies a quote anywhere and Bash(gh api *
// *?*) a ? anywhere (TestCoarseGHAPIQuotedReads): the reads
// docs/agents.md gives therefore quote nothing. They use none of
// these; a bare * glob in a later word, which could match a file
// named like an option, is the one
// form Claude Code's * cannot name, and the guard's to deny. Opening a
// pull request through gh api is denied here too, though the guard
// reads it: a hook's allow cannot loosen a deny rule.
var ghAPICoarse = []string{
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
}

// CIReads are the Claude Code allow rules, for a project's
// permissions.allow, that let a session read its own pull request's CI
// with no prompt (ar-s44dcoz5): gh run view, and gh api's reads of this
// repository's runs, jobs and their logs, a commit's check runs and
// statuses, and the default branch's rules, which name the required
// checks. Without them a cloud session's permission classifier decides
// each call, and refuses gh. They are not narrow on their own: `*`
// matches any text, so alone they would allow `-X DELETE`, a field,
// `-vR other/repo` or an endpoint such as commits/SHA. Each call they
// let through is a read of the checkout's repository only together with
// the rest: ghAPICoarse, which Claude Code applies before an allow rule,
// denies every gh api form that writes or could reach another
// repository (a method, a field, a header, .., a quote after the
// endpoint), and the guard's hook, which runs before both, holds the
// endpoint to ghAPIEndpoints and gh's -R and --repo to the origin's
// (ghrepo.go). The endpoint is unquoted (ar-rsml2u5f): Claude Code
// 2.1.358 refused the quoted form by the coarse rule Bash(gh api *
// *'*), reading its "* *" as "*" (coarse_test.go,
// TestCoarseGHAPIQuotedReads), and bash and zsh leave {owner} as
// written, since it holds neither a comma nor two dots. aries setup
// writes no allow rule, so a
// project that has the hook and the deny rules adds these by hand;
// scripts/guard_test.go holds the repository's settings to them.
var CIReads = []string{
	"Bash(gh run view *)",
	"Bash(gh api repos/{owner}/{repo}/actions/runs/*)",
	"Bash(gh api repos/{owner}/{repo}/actions/jobs/*)",
	"Bash(gh api repos/{owner}/{repo}/commits/*)",
	"Bash(gh api repos/{owner}/{repo}/rules/branches/main)",
}

// Allowed is the policy's allow list as Claude Code's rules, for the
// dispatcher's --allowedTools: the tools: names, then each run: rule as
// Bash(words *). Claude Code's own matching does not read past a
// variable assignment or a wrapper; the guard's allow covers those.
func Allowed(p *Policy) []string {
	out := append([]string(nil), p.Tools...)
	for _, words := range p.Allow {
		out = append(out, "Bash("+strings.Join(words, " ")+" *)")
	}
	return out
}
