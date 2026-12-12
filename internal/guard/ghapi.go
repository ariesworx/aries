package guard

import (
	"slices"
	"strings"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// gh api, read (docs/design/guard.md §14, As built: gh api). A cloud session reaches
// GitHub through REST alone, so `gh pr create`, `gh pr view` and `gh pr
// checks` fail there; their REST equivalents are what the guard lets
// through a `gh api` deny rule, and nothing else. Each call it reads
// stands for the porcelain command that does the same, and is allowed
// and denied as that command is: the policy that allows `gh pr create`
// allows opening a pull request through `gh api`, and one that denies
// it denies both.
//
// The form is narrow, so that it can be checked and so that Claude
// Code's coarse copy (coarse.go) can deny what never passes:
//
//   - the endpoint first, under repos/{owner}/{repo}/, whose
//     placeholders gh fills from the repository of the session's
//     directory, so the call names no other repository unless that
//     repository's remote, gh's default or the session's directory was
//     changed before the command, which the guard cannot see (one
//     changed in the same command is denied: guard.go's ghRepoCommand);
//   - no -X or --method: gh reads with no fields and posts with them, so
//     the fields alone say the method, and the one post is opening a
//     pull request, whose head is -F head={branch}, the branch gh finds
//     checked out;
//   - of the options, only --jq (-q), --paginate, --slurp and --silent,
//     the fields, and --input - to open a pull request; a field or a
//     body read from a file reads standard input alone (body=@-,
//     --input -), since a path checked first could be made a link to a
//     key in the same command.

// ghAPICall is a gh api call as the guard reads it: the porcelain
// command it stands for, or why it is not one the guard reads.
type ghAPICall struct {
	// api says the command is gh api, with no option before api.
	api bool
	// porcelain is the gh command the call does the same as, from its
	// first word after gh: [pr create].
	porcelain []Word
	// why says why the call is not one of those, in words that name no
	// argument; unsure says an argument it reads is not known.
	why    string
	unsure bool
}

// ok reports whether the call is one the guard reads as a porcelain
// command.
func (a ghAPICall) ok() bool { return a.api && a.why == "" && !a.unsure }

// ghAPIFix is the fix of the built-in rule that denies gh api.
const ghAPIFix = "gh api may only read a pull request, its checks and its runs, or open your own: " +
	"gh api 'repos/{owner}/{repo}/pulls/N' to read one, " +
	"gh api 'repos/{owner}/{repo}/pulls' -f title=T -f base=main -F 'head={branch}' -F body=@- < FILE to open one"

// ghEnvRule denies a gh command, gh api or another, when the same
// command sets a GH_ or GIT_ variable (GH_REPO, GH_HOST, GIT_DIR,
// GIT_WORK_TREE, GIT_CONFIG_*) or changes a remote, any of which changes
// the repository gh acts on and {owner}/{repo} names.
var ghEnvRule = Rule{Words: []string{"gh"}, Fix: "run gh in a command of its own, from the checkout's directory, setting no variable"}

// ghAPIRule reports whether r is a rule that denies gh api: its words
// alone, with nothing narrowing them.
func ghAPIRule(r Rule) bool {
	return len(r.Words) == 2 && r.Words[0] == "gh" && r.Words[1] == "api" &&
		len(r.Flags)+len(r.Refs)+len(r.Config) == 0
}

// The endpoints a call may name after repos/{owner}/{repo}/, each with
// the porcelain command a read (GET) or a post (POST) of it stands for.
// In a pattern, # is a number, @ a commit (7 to 40 hex digits, or
// {branch}) and $ a branch's name of one segment.
var ghAPIEndpoints = []struct {
	segs      []string
	get, post string
}{
	{[]string{"pulls"}, "pr list", "pr create"},
	{[]string{"pulls", "#"}, "pr view", ""},
	{[]string{"pulls", "#", "commits"}, "pr view", ""},
	{[]string{"pulls", "#", "files"}, "pr view", ""},
	{[]string{"pulls", "#", "comments"}, "pr view", ""},
	{[]string{"pulls", "#", "reviews"}, "pr view", ""},
	{[]string{"issues", "#", "comments"}, "pr view", ""},
	{[]string{"commits", "@", "check-runs"}, "pr checks", ""},
	{[]string{"commits", "@", "check-suites"}, "pr checks", ""},
	{[]string{"commits", "@", "status"}, "pr checks", ""},
	{[]string{"commits", "@", "statuses"}, "pr checks", ""},
	{[]string{"rules", "branches", "$"}, "pr checks", ""},
	{[]string{"actions", "runs", "#"}, "run view", ""},
	{[]string{"actions", "runs", "#", "jobs"}, "run view", ""},
	{[]string{"actions", "jobs", "#"}, "run view", ""},
	{[]string{"actions", "jobs", "#", "logs"}, "run view", ""},
}

// The fields opening a pull request may set (REST: "Create a pull
// request"), less issue, which turns an issue into one.
var ghAPIPullFields = []string{"title", "body", "head", "base", "draft", "maintainer_can_modify"}

var (
	ghAPINumber = lazyregexp.New(`^[1-9][0-9]{0,18}$`)
	ghAPICommit = lazyregexp.New(`^([0-9a-f]{7,40}|\{branch\})$`)
	ghAPIBranch = lazyregexp.New(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,254}$`)
	ghAPIQuery  = lazyregexp.New(`^[A-Za-z0-9_.,:;=&%+/{}-]*$`)
)

// ghAPI reads a gh command's arguments, those after the program, as a
// gh api call. tail says unknown arguments follow (xargs).
func ghAPI(args []Word, tail bool) ghAPICall {
	if len(args) == 0 || !args[0].Known || args[0].Text != "api" {
		return ghAPICall{}
	}
	c := ghAPICall{api: true}
	if tail {
		c.unsure = true
		return c
	}
	args = args[1:]
	switch {
	case len(args) == 0:
		c.why = "with no endpoint"
		return c
	case !args[0].Known:
		c.unsure = true
		return c
	}
	endpoint := args[0].Text
	if strings.HasPrefix(endpoint, "-") {
		c.why = "with an option before its endpoint"
		return c
	}
	type field struct {
		key, value string
		typed      bool
	}
	var fields []field
	input := false // --input -: the body from standard input
	addField := func(w Word, typed bool) bool {
		if !w.Known {
			c.unsure = true
			return false
		}
		k, v, ok := strings.Cut(w.Text, "=")
		if !ok {
			c.why = "with a field that is not key=value"
			return false
		}
		fields = append(fields, field{k, v, typed})
		return true
	}
	for i := 1; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			c.unsure = true
			return c
		}
		t := a.Text
		name, _, eq := strings.Cut(t, "=")
		switch {
		case t == "--paginate" || t == "--slurp" || t == "--silent":
		case t == "--jq" || t == "-q":
			i++ // the filter, which jq runs on what was read
			switch {
			case i >= len(args):
				c.why = "with --jq and no filter"
				return c
			case !args[i].Known:
				c.unsure = true
				return c
			case !ghAPIFilter(args[i].Text):
				c.why = "with a jq filter that reads the environment"
				return c
			}
		case eq && name == "--jq":
			if !ghAPIFilter(strings.TrimPrefix(t, "--jq=")) {
				c.why = "with a jq filter that reads the environment"
				return c
			}
		case strings.HasPrefix(t, "-q") && len(t) > 2:
			if !ghAPIFilter(t[2:]) {
				c.why = "with a jq filter that reads the environment"
				return c
			}
		case t == "-f" || t == "--raw-field" || t == "-F" || t == "--field":
			i++
			if i >= len(args) {
				c.why = "with a field option and no field"
				return c
			}
			if !addField(args[i], t == "-F" || t == "--field") {
				return c
			}
		case eq && (name == "--raw-field" || name == "--field"):
			if !addField(Word{Text: strings.TrimPrefix(t, name+"="), Known: true}, name == "--field") {
				return c
			}
		case len(t) > 2 && (strings.HasPrefix(t, "-f") || strings.HasPrefix(t, "-F")):
			if !addField(Word{Text: t[2:], Known: true}, t[1] == 'F') {
				return c
			}
		case t == "-X" || t == "--method" || strings.HasPrefix(t, "-X") || name == "--method":
			c.why = "with -X or --method (fields alone make it a post)"
			return c
		case t == "--input" || eq && name == "--input":
			// The request's body, which makes it a post. Standard input
			// alone: a path checked first could become a link to a key.
			v := strings.TrimPrefix(t, "--input=")
			if !eq {
				i++
				if i >= len(args) {
					c.why = "with --input and no file"
					return c
				}
				if !args[i].Known {
					c.unsure = true
					return c
				}
				v = args[i].Text
			}
			if v != "-" {
				c.why = "with --input other than standard input (--input -)"
				return c
			}
			input = true
		case strings.HasPrefix(t, "-"):
			c.why = "with an option the guard does not read"
			return c
		default:
			c.why = "with a second endpoint"
			return c
		}
	}

	path, query, hasQuery := strings.Cut(strings.TrimPrefix(endpoint, "/"), "?")
	segs := strings.Split(path, "/")
	if len(segs) < 4 || segs[0] != "repos" || segs[1] != "{owner}" || segs[2] != "{repo}" {
		c.why = "outside repos/{owner}/{repo}/"
		return c
	}
	var get, post string
	for _, e := range ghAPIEndpoints {
		if ghAPISegsMatch(e.segs, segs[3:]) {
			get, post = e.get, e.post
			break
		}
	}
	if get == "" {
		c.why = "on an endpoint other than a pull request's, its checks' or its runs'"
		return c
	}
	if input {
		// gh sends fields given with --input as a query, and the body's
		// own fields, a pull request's head among them, are not read
		// here: the post is opening a pull request, and no other.
		switch {
		case len(fields) > 0:
			c.why = "with --input and fields"
		case post == "":
			c.why = "posting a body, other than to open a pull request"
		case hasQuery:
			c.why = "posting with a query"
		default:
			c.porcelain = ghWords(post)
		}
		return c
	}
	if len(fields) == 0 {
		if hasQuery && !ghAPIQuery.MatchString(query) {
			c.why = "with a query the guard does not read"
			return c
		}
		c.porcelain = ghWords(get)
		return c
	}
	if post == "" {
		c.why = "posting fields, other than to open a pull request"
		return c
	}
	if hasQuery {
		c.why = "posting with a query"
		return c
	}
	head := false
	seen := map[string]bool{}
	for _, f := range fields {
		switch {
		case !slices.Contains(ghAPIPullFields, f.key):
			c.why = "opening a pull request with a field other than " + strings.Join(ghAPIPullFields, ", ")
			return c
		case seen[f.key]:
			c.why = "opening a pull request with a field given twice"
			return c
		case f.key == "head" && (!f.typed || f.value != "{branch}"):
			c.why = "opening a pull request from a head other than -F 'head={branch}'"
			return c
		case f.typed && strings.HasPrefix(f.value, "@") && f.key != "body":
			c.why = "opening a pull request with a field other than body read from a file"
			return c
		// A path would be checked before the command runs, and a git
		// checkout or git apply earlier in the same command could make
		// it a link to a key: standard input alone (-F body=@- < pr.md).
		case f.typed && strings.HasPrefix(f.value, "@") && f.value != "@-":
			c.why = "reading the body from a file rather than standard input (-F body=@-)"
			return c
		}
		seen[f.key] = true
		head = head || f.key == "head"
	}
	if !head {
		c.why = "opening a pull request without -F 'head={branch}'"
		return c
	}
	c.porcelain = ghWords(post)
	return c
}

// ghAPIEnv finds env and $ENV in a jq filter: gh's jq reads the
// environment through them, and the environment holds gh's token.
var ghAPIEnv = lazyregexp.New(`(^|[^A-Za-z0-9_])\$?(env|ENV)([^A-Za-z0-9_]|$)`)

// ghAPIFilter reports whether a jq filter is one the guard lets run: one
// that does not read the environment.
func ghAPIFilter(f string) bool { return !ghAPIEnv.MatchString(f) }

// ghAPISegsMatch reports whether an endpoint's segments match a
// pattern's.
func ghAPISegsMatch(pat, segs []string) bool {
	if len(pat) != len(segs) {
		return false
	}
	for i, p := range pat {
		s := segs[i]
		var ok bool
		switch p {
		case "#":
			ok = ghAPINumber.MatchString(s)
		case "@":
			ok = ghAPICommit.MatchString(s)
		case "$":
			ok = ghAPIBranch.MatchString(s) && !strings.Contains(s, "..")
		default:
			ok = s == p
		}
		if !ok {
			return false
		}
	}
	return true
}

func ghWords(s string) []Word {
	var ws []Word
	for _, f := range strings.Fields(s) {
		ws = append(ws, Word{Text: f, Known: true})
	}
	return ws
}
