package guard

import (
	"bufio"
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// gh -R and --repo (docs/design/guard.md, As built: gh -R). gh acts on
// the repository its -R or --repo names instead of the checkout's, so
// an allowed gh command (gh pr create, gh pr view, gh run view) would
// act on any repository the session's token reaches. The guard holds
// that option to the checkout's own repository, the origin's
// (Call.Repo): `gh run view --job N --log-failed --repo OWNER/REPO` is
// allowed when OWNER/REPO is the origin's, and denied otherwise,
// whatever the policy says, as is any -R or --repo when the origin is
// not known. The origin is read for each call, so a policy that allows
// git remote or git config of remote.* lets an agent move it first; the
// policy's denies, not this rule, keep it where it is.
//
// gh's options are pflag's: short ones join into one word (-vR, -vRx),
// and a short option that takes a value takes the rest of the word or
// the next one. So a single-dash word whose letters hold an R is read as
// -R, whatever comes before it (failing closed: -qR could be -q's value).
// A word not known before the command runs is denied as unsure where it
// could become the option: one that begins as the option does (-R…,
// --r…, a cluster of letters before an expansion), and one that begins
// with an expansion or a glob (`$X`, `"$X"`, `*`), unless it is the
// value of an option that takes one in that subcommand (ghValueOpts:
// `gh pr create --title "$T"`) and cannot split into words.
//
// gh also acts on the repository a pull request's or an issue's URL
// names (`gh pr edit https://github.com/OWNER/REPO/pull/12`), and on an
// OWNER/REPO#N: such an argument is held to the origin the same way
// (ghRepoRef), and one not known that could be one, with a / : or #
// in what is written of it, is denied as unsure.
//
// That is a list of what is denied, and each review found another form,
// so for the subcommands a worker runs (ghKnown: gh pr create, edit,
// view, list, checks and ready, gh run view and list, with gh's aliases)
// the guard allows instead only the shapes it reads: every positional
// and every option's value must be of the shape the option takes there
// (ghOptKind, ghPosKind), a number of digits for a run, a job or a pull
// request, a branch's name with no .., a search with no qualifier,
// free text for a title, a body or a jq filter. gh builds paths and
// searches of them, so `gh run view ../../OWNER/REPO/actions/runs/1` or
// `--search repo:OWNER/REPO` would reach another repository. Of a
// subcommand it does not know, it denies an option named for a
// repository (--branch-repo, --repos) and holds an OWNER/REPO to the
// origin; what else such a subcommand reaches (gh issue transfer, gh
// secret set) is the policy's to allow or not.

// ghRepoRule is the built-in rule of a gh command that names a
// repository other than the origin's.
var ghRepoRule = Rule{Fix: ghRepoFix}

const ghRepoFix = "name no other repository: drop -R and --repo, and give a pull request or an issue by its number, not a URL or OWNER/REPO#N; gh reads the checkout's own repository from its origin, and acts on no other"

// ghShapeRule is the built-in rule of an argument of a gh subcommand the
// guard knows that is not of the shape it allows there.
var ghShapeRule = Rule{Fix: "give gh's arguments plainly: a run, job or pull request by its number, a branch by its name, and no repo:, org: or other qualifier in a search; gh then acts on the checkout's own repository"}

// ghJQRule is the built-in rule of a jq filter, of any gh subcommand,
// that reads the environment, where gh's token and the session's key
// (ARIES_PRIVATE_KEY) are.
var ghJQRule = Rule{Fix: "drop env and $ENV from the jq filter; select fields of the JSON instead"}

// A ghKind is the shape an argument of a gh subcommand the guard knows
// may take (ghOptKind, ghPosKind).
type ghKind uint8

const (
	ghNone     ghKind = iota // not an option that takes a value
	ghFree                   // any text: a title, a body, a jq filter
	ghDigits                 // a number: a run's, a job's, a pull request's
	ghBranch                 // a branch's name
	ghWord                   // a lower-case word: a state, an event
	ghLogin                  // a user's login, or @me
	ghHex                    // a commit's hash
	ghWorkflow               // a workflow's name or file name, with no /
	ghNoQual                 // text with no search qualifier (no :)
	ghPR                     // a pull request: a number or a branch
	ghNothing                // no positional argument at all
	ghBool                   // an option that takes no value (=true or =false)
	ghFile                   // a file read: - (standard input) alone
	ghTemplate               // a pull request template's name, with no / or ..
	ghJQ                     // a jq filter that does not read the environment (gh's token, ARIES_PRIVATE_KEY)
	ghDate                   // a date or a range of dates: >=2026-01-01
	ghUnknown                // an option the guard does not know for the subcommand
)

// ghCanon is a gh subcommand's canonical name, gh's own aliases read.
func ghCanon(group string) string {
	switch group {
	case "pr ls":
		return "pr list"
	case "pr new":
		return "pr create"
	case "pr co":
		return "pr checkout"
	case "run ls":
		return "run list"
	}
	return group
}

// ghKnown reports whether the guard knows a gh subcommand's arguments,
// and so allows each only in a shape it reads (ghOptKind, ghPosKind):
// the reads and pull request commands a worker runs. Of others it holds
// -R, --repo, any option named for a repository and an OWNER/REPO, and
// what else they reach is the policy's to allow.
func ghKnown(group string) bool {
	switch group {
	case "pr create", "pr edit", "pr view", "pr list", "pr checks", "pr ready", "run view", "run list":
		return true
	}
	return false
}

// ghOptKind is the shape of the value an option of a gh subcommand
// takes. Of a subcommand the guard knows (ghKnown), the table is gh's
// whole (2.89), booleans as ghBool, and any other option is ghUnknown,
// which is denied: an option missing from it could take a value no
// shape holds (`gh pr list --app=…` goes into the search). Of another
// subcommand, an option not listed is ghNone, read as taking no value.
// An option is given a value kind only for a subcommand where it takes
// one: one given one where it is a boolean would fail open (`gh
// workflow run`'s --json is one). gh api's are its own (ghapi.go), all
// free text here. A switch, so that nothing is built as aries starts
// (cmd/aries's TestInitAllocations).
func ghOptKind(group, opt string) ghKind {
	if !ghKnown(group) {
		// gh registers -q as --jq on every command that takes --json
		// (AddJSONFlags), so a filter that reads the environment is held
		// on every subcommand, not only those the guard knows.
		switch opt {
		case "--jq", "-q":
			return ghJQ
		}
		if group == "api" {
			switch opt {
			case "--json", "--template", "-t", "-f", "--raw-field", "-F", "--field", "-H", "--header",
				"-X", "--method", "--input", "--hostname", "--cache", "-p", "--preview":
				return ghFree
			}
		}
		return ghNone
	}
	switch opt {
	case "--help", "-h":
		return ghBool
	case "--jq", "-q":
		switch group {
		case "pr view", "pr list", "pr checks", "run view", "run list":
			return ghJQ
		}
	}
	switch group {
	case "pr create":
		switch opt {
		case "--title", "-t", "--body", "-b", "--label", "-l",
			"--reviewer", "-r", "--assignee", "-a", "--milestone", "-m", "--project", "-p":
			return ghFree
		case "--template", "-T":
			return ghTemplate
		case "--body-file", "-F", "--recover":
			return ghFile
		case "--base", "-B", "--head", "-H":
			return ghBranch
		case "--draft", "-d", "--dry-run", "--editor", "-e", "--fill", "-f", "--fill-first", "--fill-verbose",
			"--no-maintainer-edit", "--web", "-w":
			return ghBool
		}
	case "pr edit":
		switch opt {
		case "--title", "-t", "--body", "-b", "--add-label", "--remove-label",
			"--add-reviewer", "--remove-reviewer", "--add-assignee", "--remove-assignee",
			"--add-project", "--remove-project", "--milestone", "-m":
			return ghFree
		case "--body-file", "-F":
			return ghFile
		case "--base", "-B":
			return ghBranch
		case "--remove-milestone":
			return ghBool
		}
	case "pr view":
		switch opt {
		case "--json", "--jq", "-q", "--template", "-t":
			return ghFree
		case "--comments", "-c", "--web", "-w":
			return ghBool
		}
	case "pr list":
		switch opt {
		case "--json", "--jq", "-q", "--template", "-t":
			return ghFree
		case "--state", "-s":
			return ghWord
		case "--base", "-B", "--head", "-H":
			return ghBranch
		case "--limit", "-L":
			return ghDigits
		case "--label", "-l", "--search", "-S":
			return ghNoQual
		case "--author", "-A", "--assignee", "-a", "--app":
			return ghLogin
		case "--draft", "-d", "--web", "-w":
			return ghBool
		}
	case "pr checks":
		switch opt {
		case "--json", "--jq", "-q", "--template", "-t":
			return ghFree
		case "--interval", "-i":
			return ghDigits
		case "--fail-fast", "--required", "--watch", "--web", "-w":
			return ghBool
		}
	case "pr ready":
		switch opt {
		case "--undo":
			return ghBool
		}
	case "run view":
		switch opt {
		case "--json", "--jq", "-q", "--template", "-t":
			return ghFree
		case "--job", "-j", "--attempt", "-a":
			return ghDigits
		case "--exit-status", "--log", "--log-failed", "--verbose", "-v", "--web", "-w":
			return ghBool
		}
	case "run list":
		switch opt {
		case "--json", "--jq", "-q", "--template", "-t":
			return ghFree
		case "--limit", "-L":
			return ghDigits
		case "--workflow", "-w":
			return ghWorkflow
		case "--branch", "-b":
			return ghBranch
		case "--event", "-e", "--status", "-s":
			return ghWord
		case "--commit", "-c":
			return ghHex
		case "--user", "-u":
			return ghLogin
		case "--created":
			return ghDate
		case "--all", "-a":
			return ghBool
		}
	}
	return ghUnknown
}

// ghPosKind is the shape of a positional argument of a gh subcommand
// the guard knows.
func ghPosKind(group string) ghKind {
	switch group {
	case "pr view", "pr edit", "pr ready", "pr checks":
		return ghPR
	case "run view":
		return ghDigits
	}
	return ghNothing
}

// ghShape reports whether v is of shape k.
func ghShape(k ghKind, v string) bool {
	switch k {
	case ghFree:
		return true
	case ghBool:
		return v == "true" || v == "false"
	case ghFile:
		// A body read from the key or gh's own configuration would go
		// into a pull request on the origin, which may be public, and a
		// path checked here can become a link outside the checkout in
		// the same command (git checkout, git apply) before gh reads it:
		// standard input alone, which the command's own redirection
		// gives (--body-file - < pr.md).
		return v == "-"
	case ghJQ:
		// jq's env and $ENV read the environment: gh's token and the
		// session's key (ARIES_PRIVATE_KEY) are in it.
		return ghAPIFilter(v)
	case ghTemplate:
		// gh pr create --template names one of the repository's
		// templates; a name with no / or .. cannot leave their folder.
		return ghShape(ghWorkflow, v)
	case ghDate:
		return len(v) > 0 && len(v) <= 64 && strings.Trim(v, "0123456789-:<>=.*TZ+") == ""
	case ghDigits:
		return len(v) > 0 && len(v) < 20 && strings.Trim(v, "0123456789") == ""
	case ghBranch:
		return ghBranchName(v)
	case ghWord:
		return len(v) > 0 && len(v) <= 32 && strings.Trim(v, "abcdefghijklmnopqrstuvwxyz_") == ""
	case ghLogin:
		l := strings.TrimSuffix(strings.TrimPrefix(v, "@"), "[bot]")
		return v == "@me" || len(l) > 0 && len(l) <= 39 && l[0] != '-' && ghOnly(l, "-")
	case ghHex:
		return len(v) >= 4 && len(v) <= 40 && strings.Trim(strings.ToLower(v), "0123456789abcdef") == ""
	case ghWorkflow:
		return len(v) > 0 && len(v) <= 255 && v[0] != '.' && v[0] != '-' && !strings.Contains(v, "..") && ghOnly(v, " ._-")
	case ghNoQual:
		return !strings.Contains(v, ":")
	case ghPR:
		return ghShape(ghDigits, v) || ghBranchName(v)
	}
	return false
}

// ghOnly reports whether s holds only ASCII letters, digits and the
// characters of extra.
func ghOnly(s, extra string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !asciiLetter(c) && (c < '0' || c > '9') && !strings.ContainsRune(extra, rune(c)) {
			return false
		}
	}
	return true
}

// ghBranchName reports whether v is a branch's name the guard allows: a
// ref's letters, digits and . _ / -, with no .., //, @{, a leading -, /
// or ., or a trailing / . or .lock: nothing that reads as a path out of
// the endpoint gh builds, a query or another repository.
func ghBranchName(v string) bool {
	return len(v) > 0 && len(v) <= 255 && ghOnly(v, "._/-") &&
		!strings.Contains(v, "..") && !strings.Contains(v, "//") &&
		!strings.ContainsAny(v[:1], "-/.") && !strings.HasSuffix(v, "/") &&
		!strings.HasSuffix(v, ".") && !strings.HasSuffix(v, ".lock")
}

// ghRepoUnsureRule is ghRepoRule's for a word not known before the
// command runs: most often a number in a variable.
var ghRepoUnsureRule = Rule{Fix: "write a run's or a pull request's number as it is, not as \"$RUN\"; " + ghRepoFix}

// ghRepoFlag checks a gh command's -R and --repo, and the repository a
// positional argument names, against the origin.
//
// It reads the words as pflag does: a word after a value option of the
// subcommand (ghOptKind) written in an option's place is that option's
// value, and only that, so it never makes the next word a value too, and
// a -- there does not end the options (`-t -- -Rx` is -t's value, then
// -R). A known value is still read for an R, failing closed. A -- in an
// option's place ends the options; what follows is positional. Of a
// subcommand the guard knows (ghKnown), every positional and value must
// be of the shape it allows there; of another, an option named for a
// repository (--branch-repo, --repos) is denied, and an OWNER/REPO held
// to the origin.
func (ch *checker) ghRepoFlag(args []Word) {
	unsure := func() { ch.deny(denial(ch.p, ghRepoUnsureRule, "a repository gh may act on", true)) }
	other := func(what string) {
		ch.deny(denial(ch.p, ghRepoRule, what+" naming a repository other than the origin's", false))
	}
	shape := func() {
		ch.deny(denial(ch.p, ghShapeRule, "a gh argument not of a shape the guard reads as this repository's", false))
	}
	// bad denies a value not of its option's shape, a jq filter that
	// reads the environment by its own rule.
	bad := func(k ghKind) {
		if k == ghJQ {
			ch.deny(denial(ch.p, ghJQRule, "a jq filter that reads the environment", false))
			return
		}
		shape()
	}
	var cmd []string // the subcommand's words, gh's first two positional ones (api's one)
	collecting := func() bool { return len(cmd) == 0 || len(cmd) == 1 && cmd[0] != "api" }
	group := func() string { return ghCanon(strings.Join(cmd, " ")) }
	known := func() bool { return !collecting() && ghKnown(group()) }
	valueKind, endOpts, ownR := ghNone, false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		vk := valueKind
		valueKind = ghNone
		isValue := vk != ghNone
		var value Word
		switch {
		case !a.Known:
			p := a.pattern
			if p == "" {
				p = a.Text
			}
			name, _, attached := strings.Cut(p, "=")
			switch {
			case a.Split:
				unsure()
				return
			case isValue:
				if vk != ghFree {
					unsure() // its shape is not known
					return
				}
			case !endOpts && attached && strings.HasPrefix(name, "--") && !strings.Contains(name, "\x00"):
				// --opt=$X: the value of a named option.
				if strings.Contains(name, "repo") || ghOptKind(group(), name) != ghFree && (known() || group() == "api") {
					unsure()
					return
				}
			case ghCouldBeRepo(a) && !endOpts || ghCouldBeRef(a):
				unsure()
				return
			case !endOpts && collecting():
				unsure() // the subcommand itself, whose options are not known
				return
			case known():
				unsure() // a positional whose shape is not known
				return
			}
			continue
		case isValue:
			// A value, but still read for an R, failing closed.
			if ghShortR(a.Text) < 0 && a.Text != "--repo" && !strings.HasPrefix(a.Text, "--repo=") {
				if !ghShape(vk, a.Text) {
					bad(vk)
					return
				}
				continue
			}
		case endOpts || !strings.HasPrefix(a.Text, "-") || a.Text == "-":
			if collecting() && !endOpts {
				cmd = append(cmd, a.Text)
				continue
			}
			ref, isRef := ghRepoRef(a.Text, !known() && group() != "api")
			switch {
			case isRef && !ch.ownRepo(ref):
				other("a gh argument")
				return
			case isRef && known() && ghPosKind(group()) != ghPR:
				shape()
				return
			case !isRef && known() && !ghShape(ghPosKind(group()), a.Text):
				shape()
				return
			}
			continue
		case a.Text == "--":
			if collecting() {
				shape() // no subcommand to read the rest against
				return
			}
			endOpts = true
			continue
		}
		switch {
		case a.Text == "--repo":
			if i+1 >= len(args) {
				ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo` with no repository", false))
				return
			}
			i++
			value = args[i]
		case strings.HasPrefix(a.Text, "--repo="):
			value = Word{Text: strings.TrimPrefix(a.Text, "--repo="), Known: true}
		case ghShortR(a.Text) >= 0:
			// pflag reads -R=x as -R x, and a bare -R= as the value "=".
			rest := a.Text[ghShortR(a.Text)+1:]
			if len(rest) > 1 && rest[0] == '=' {
				rest = rest[1:]
			}
			if rest != "" {
				value = Word{Text: rest, Known: true}
				break
			}
			if i+1 >= len(args) {
				ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo` with no repository", false))
				return
			}
			i++
			value = args[i]
		case collecting() && !endOpts && !ghGlobalOpt(a.Text):
			// cobra reads `gh pr --opt=V create` as `gh pr create
			// --opt=V`: an option before the subcommand is known would
			// be read against no table.
			shape()
			return
		case strings.HasPrefix(a.Text, "--"):
			name, v, attached := strings.Cut(a.Text, "=")
			if strings.Contains(name, "repo") {
				other("an option") // --branch-repo, --repos
				return
			}
			k := ghOptKind(group(), name)
			switch {
			case k == ghUnknown:
				shape()
				return
			case attached && k != ghNone && !ghShape(k, v):
				bad(k)
				return
			case !attached && k != ghBool:
				valueKind = k
			}
			continue
		default:
			// Short options joined: each a boolean until one takes a
			// value, which takes the rest of the word, or the next word.
			for j := 1; j < len(a.Text); j++ {
				if !asciiLetter(a.Text[j]) {
					if known() {
						shape()
						return
					}
					break
				}
				k := ghOptKind(group(), "-"+a.Text[j:j+1])
				if k == ghUnknown {
					shape()
					return
				}
				if k == ghNone || k == ghBool {
					continue
				}
				if rest := a.Text[j+1:]; rest == "" {
					valueKind = k
				} else if !ghShape(k, rest) {
					bad(k)
					return
				}
				break
			}
			continue
		}
		if !value.Known {
			unsure()
			return
		}
		if !ch.ownRepo(value.Text) {
			ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo` naming a repository other than the origin's", false))
			return
		}
		ownR = true
	}
	if (ch.c.RepoOthers || ghConfigEnv(ch.c.Getenv)) && !ownR {
		ch.deny(denial(ch.p, ghRemotesRule, "gh in a checkout with a remote other than origin, or a gh-resolved default, and no `-R` naming the origin", false))
	}
}

// ghName is a program's name, with gh in any case read as gh: a file
// system that ignores case runs GH or Gh as gh, so its rules apply.
func ghName(name string) string {
	if strings.EqualFold(name, "gh") {
		return "gh"
	}
	return name
}

// ghConfigMax bounds the GIT_CONFIG_COUNT the guard reads; a larger one
// fails closed.
const ghConfigMax = 64

// ghConfigEnv reports whether git configuration carried in the session's
// environment could give gh a remote other than origin: a
// GIT_CONFIG_KEY_n that sets remote.*, include* or a gh-resolved key, or
// a url.<base>.insteadOf or pushInsteadOf that rewrites anything but a
// GitHub host root to a GitHub host root (a scheme rewrite, which
// changes no owner or repository). It fails closed: a GIT_CONFIG_COUNT
// that is not a number, is negative or above ghConfigMax, a key missing,
// and GIT_CONFIG_PARAMETERS, GIT_CONFIG_GLOBAL, GIT_CONFIG_SYSTEM,
// GIT_DIR or GIT_COMMON_DIR set at all, count too, as do GH_REPO and
// GH_HOST, which gh reads in place of the checkout's repository.
// It reads the values to compare them and never prints, logs or returns
// one.
func ghConfigEnv(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	for _, name := range [...]string{"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_DIR", "GIT_COMMON_DIR", "GH_REPO", "GH_HOST"} {
		if getenv(name) != "" {
			return true // another configuration, or another repository's or host's
		}
	}
	count := getenv("GIT_CONFIG_COUNT")
	if count == "" {
		return false
	}
	n, err := strconv.Atoi(count)
	if err != nil || n < 0 || n > ghConfigMax {
		return true
	}
	for i := range n {
		key := strings.ToLower(getenv("GIT_CONFIG_KEY_" + strconv.Itoa(i)))
		switch {
		case key == "":
			return true
		case strings.HasPrefix(key, "remote."), strings.HasPrefix(key, "include"), strings.Contains(key, "gh-resolved"):
			return true
		case strings.HasPrefix(key, "url."):
			base, ok := strings.CutSuffix(key[len("url."):], ".insteadof")
			if !ok {
				base, ok = strings.CutSuffix(key[len("url."):], ".pushinsteadof")
			}
			if ok && (!ghHostRoot(base) || !ghHostRoot(getenv("GIT_CONFIG_VALUE_"+strconv.Itoa(i)))) {
				return true
			}
		}
	}
	return false
}

// ghHostRoot reports whether a URL prefix is GitHub's host and nothing
// more, so that rewriting one to another changes no owner or repository.
func ghHostRoot(s string) bool {
	switch strings.ToLower(s) {
	case "https://github.com/", "ssh://git@github.com/", "git@github.com:", "git://github.com/":
		return true
	}
	return false
}

// ghGlobalOpt reports whether an option may come before gh's
// subcommand: help and the version (-R and --repo are read before it).
func ghGlobalOpt(t string) bool {
	switch t {
	case "--help", "-h", "--version":
		return true
	}
	return false
}

// ghRemotesRule is the built-in rule of a gh command in a checkout whose
// remotes gh may read another repository from: gh prefers an upstream or
// github remote, or the remote a gh-resolved key marks, over origin.
var ghRemotesRule = Rule{Fix: "add -R OWNER/REPO naming the origin's repository (git remote get-url origin), since gh would otherwise pick another remote's; gh api takes no -R, so read with gh pr view or gh run view -R OWNER/REPO instead"}

// ghShortR is the index of R in a word of joined short options (-R,
// -vR, -vRx), and -1 for any other word: R among the letters that lead
// it after one dash.
func ghShortR(t string) int {
	if len(t) < 2 || t[0] != '-' || t[1] == '-' {
		return -1
	}
	for i := 1; i < len(t); i++ {
		c := t[i]
		switch {
		case c == 'R':
			return i
		case asciiLetter(c):
		default:
			return -1
		}
	}
	return -1
}

func asciiLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// ghCouldBeRepo reports whether a word not known before the command runs
// could become gh's -R or --repo: one the shell could split into words;
// one that begins with an expansion or a glob; or one whose written start
// is --repo, a start of it (--, --re), or a dash and letters that hold an
// R or run into the expansion.
func ghCouldBeRepo(w Word) bool {
	if w.Split {
		return true
	}
	p := w.pattern
	if p == "" {
		p = w.Text
	}
	lit := p
	if i := strings.IndexAny(p, "\x00*?["); i >= 0 {
		lit = p[:i]
	}
	switch {
	case lit == "":
		return true
	case strings.HasPrefix(lit, "--"):
		return strings.HasPrefix("--repo", lit) || strings.HasPrefix(lit, "--repo")
	case lit[0] == '-':
		for i := 1; i < len(lit); i++ {
			c := lit[i]
			if c == 'R' {
				return true
			}
			if !asciiLetter(c) {
				return false
			}
		}
		return true // -, or -v and then the expansion
	}
	return false
}

// ghCouldBeRef reports whether a word not known before the command runs
// could name a repository as a positional argument: one that could
// split, that begins with an expansion or a glob, or whose written part
// holds a / : or # (`https://github.com/$X/pull/1`, `$O/$R#1`).
func ghCouldBeRef(w Word) bool {
	if w.Split {
		return true
	}
	p := w.pattern
	if p == "" {
		p = w.Text
	}
	if p == "" || strings.ContainsRune("\x00*?[", rune(p[0])) {
		return true
	}
	return strings.ContainsAny(strings.ReplaceAll(p, "\x00", ""), "/:#")
}

// ghRefNumber is OWNER/REPO#N, or HOST/OWNER/REPO#N.
var ghRefNumber = lazyregexp.New(`^([^/\s#]+/)?[^/\s#]+/[^/\s#]+#[0-9]+$`)

// ghRepoSlug is OWNER/REPO, or HOST/OWNER/REPO, as gh repo takes it.
var ghRepoSlug = lazyregexp.New(`^([^/\s#]+/)?[^/\s#]+/[^/\s#]+$`)

// ghRepoRef reads a positional argument of gh as a repository it names:
// a URL's host and first two path segments, github.com/OWNER/REPO/…, an
// OWNER/REPO#N, and with slug (a subcommand the guard does not know) an
// OWNER/REPO or HOST/OWNER/REPO. It reports
// false for an argument that names none; a URL it cannot read names
// "?", which is no repository's.
func ghRepoRef(t string, slug bool) (string, bool) {
	lower := strings.ToLower(t)
	switch {
	case strings.Contains(t, "://"):
		u, err := url.Parse(t)
		if err != nil || u.Host == "" {
			return "?", true
		}
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) < 2 || u.User != nil {
			return "?", true
		}
		return strings.ToLower(u.Host) + "/" + segs[0] + "/" + segs[1], true
	case strings.HasPrefix(lower, "github.com/"):
		segs := strings.Split(strings.Trim(t, "/"), "/")
		if len(segs) < 3 {
			return "?", true
		}
		return strings.Join(segs[:3], "/"), true
	case ghRefNumber.MatchString(t):
		return t[:strings.IndexByte(t, '#')], true
	case slug && ghRepoSlug.MatchString(t):
		return t, true
	}
	return "", false
}

// ownRepo reports whether a -R value names the origin's repository:
// OWNER/REPO or github.com/OWNER/REPO, in any case.
func (ch *checker) ownRepo(v string) bool {
	if ch.c.Repo == "" {
		return false
	}
	v = strings.ToLower(v)
	v = strings.TrimPrefix(v, "github.com/")
	return v == strings.ToLower(ch.c.Repo)
}

// Origin is the repository of the origin remote of the checkout whose
// top is top, as OWNER/REPO in lower case, when it is on github.com; ""
// when it is not, or when the configuration could make it another: an
// include, a url.*.insteadOf, a worktree's own configuration, a second
// url, or a value the reader does not take (quoted, or continued). It
// reads the configuration's files and runs nothing.
func Origin(top string) string {
	b := gitConfig(top)
	if b == nil {
		return ""
	}
	url, ok := originURL(b)
	if !ok {
		return ""
	}
	return githubRepo(url)
}

// OtherRemotes reports whether the checkout whose top is top has a
// remote other than origin, or a gh-resolved key, from either of which
// gh may take its repository in origin's place: it prefers an upstream
// or github remote, and the one gh repo set-default marked. It fails
// closed: a configuration that could bring in a remote this reader does
// not see (a config.worktree, an include or includeIf, a header it does
// not read, such as one with a key on its line) counts as one, and so
// does a url.*.insteadOf or pushInsteadOf that rewrites anything but a
// GitHub host root (`git config url.https://github.com/OWNER/OTHER.insteadOf
// https://github.com/OWNER/REPO` would send gh elsewhere), and an origin
// Origin does not read (two urls, one quoted). A checkout with no
// configuration at all gives false. Configuration in the session's
// environment is ghConfigEnv's; ~/.gitconfig is not read.
func OtherRemotes(top string) bool {
	b, worktree := gitConfigFile(top)
	if worktree {
		return true
	}
	if b == nil {
		return false
	}
	if url, ok := originURL(b); !ok || githubRepo(url) == "" {
		return true
	}
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			s, ok := gitSectionHeader(line)
			if !ok || strings.HasPrefix(s, "include") ||
				strings.HasPrefix(s, "remote\x00") && s != "remote\x00origin" {
				return true
			}
			section = s
			continue
		}
		key, value, ok := gitKeyLine(line)
		if !ok || key == "gh-resolved" {
			return true
		}
		if base, ok := strings.CutPrefix(section, "url\x00"); ok && (key == "insteadof" || key == "pushinsteadof") &&
			(!ghHostRoot(base) || !ghHostRoot(value)) {
			return true
		}
	}
	return false
}

// gitConfig is the configuration file of the checkout whose top is top,
// a worktree's through its commondir; nil where there is none, or where
// a config.worktree could override it.
func gitConfig(top string) []byte {
	b, worktree := gitConfigFile(top)
	if worktree {
		return nil
	}
	return b
}

// gitConfigFile is gitConfig's file, and whether git could read another
// configuration in its place (then the file is nil): a config.worktree in
// either git directory, or a commondir in a .git directory, which git
// follows there too and which a checkout of its own does not have.
func gitConfigFile(top string) ([]byte, bool) {
	if top == "" {
		return nil, false
	}
	dir := filepath.Join(top, ".git")
	fi, err := os.Stat(dir)
	if err != nil {
		return nil, false
	}
	common := dir
	if fi.IsDir() {
		if _, err := os.Lstat(filepath.Join(dir, "commondir")); err == nil { //nolint:gosec // the checkout's own git directory, only stat'ed
			return nil, true
		}
	} else {
		b, err := os.ReadFile(dir) //nolint:gosec // the checkout's own .git file
		if err != nil {
			return nil, false
		}
		gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if !ok {
			return nil, false
		}
		if !filepath.IsAbs(gitdir) {
			gitdir = filepath.Join(top, gitdir)
		}
		if worktreeConfig(gitdir) {
			return nil, true
		}
		common = gitdir
		if b, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil { //nolint:gosec // the worktree's own git directory
			c := strings.TrimSpace(string(b))
			if !filepath.IsAbs(c) {
				c = filepath.Join(gitdir, c)
			}
			common = c
		}
	}
	if worktreeConfig(common) {
		return nil, true
	}
	b, err := os.ReadFile(filepath.Join(common, "config")) //nolint:gosec // the checkout's own configuration
	if err != nil {
		return nil, false
	}
	return b, false
}

// worktreeConfig reports whether a git directory holds config.worktree,
// which git reads over config when extensions.worktreeConfig is set.
func worktreeConfig(gitDir string) bool {
	_, err := os.Stat(filepath.Join(gitDir, "config.worktree")) //nolint:gosec // the checkout's own git directory, only stat'ed
	return err == nil
}

// originURL finds remote.origin.url in a git configuration file, and
// reports false where the file could make the origin another.
func originURL(b []byte) (string, bool) {
	url, why := originURLWhy(b)
	return url, why == ""
}

// originURLWhy is originURL with what made it find none: "" when it
// found the url, else the setting or line, named for a person to repair.
func originURLWhy(b []byte) (url, why string) {
	n := 0
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			var ok bool
			if section, ok = gitSectionHeader(line); !ok {
				return "", "a section header the guard does not read"
			}
			if strings.HasPrefix(section, "include") {
				return "", "an include of another file"
			}
			continue
		}
		key, value, ok := gitKeyLine(line)
		if !ok {
			return "", "a line the guard does not read in " + sectionName(section)
		}
		if strings.HasSuffix(value, "\\") {
			return "", sectionName(section) + "." + key + ", whose value ends in \\"
		}
		// A rewrite of one GitHub host root to another changes only the
		// scheme; any other could make the origin another repository.
		if base, isURL := strings.CutPrefix(section, "url\x00"); strings.HasSuffix(key, "insteadof") &&
			(!isURL || !ghHostRoot(base) || !ghHostRoot(value)) {
			return "", sectionName(section) + "." + key
		}
		if section == "remote\x00origin" && key == "url" {
			url = value
			n++
		}
	}
	switch {
	case sc.Err() != nil:
		return "", "a line too long to read"
	case n == 0:
		return "", "no remote.origin.url"
	case n > 1:
		return "", "more than one remote.origin.url"
	case strings.ContainsAny(url, "\"#;"):
		return "", "remote.origin.url, which holds a quote, # or ;"
	}
	return url, ""
}

// sectionName is a section as git's configuration names it: "remote.origin"
// for the parsed "remote\x00origin".
func sectionName(section string) string {
	if section == "" {
		return "no section"
	}
	return strings.ReplaceAll(section, "\x00", ".")
}

// gitSectionHeader reads a section's header as git does: its name in
// lower case, then a NUL and its subsection, kept in its case when
// quoted ([remote "origin"]) and lowered in the old form
// ([remote.origin]). It reports false for a header it does not take: one
// with text after it but a comment, or a quoted subsection with an
// escape.
func gitSectionHeader(line string) (string, bool) {
	inner, ok := strings.CutPrefix(line, "[")
	if !ok {
		return "", false
	}
	// The header ends at the first ], or, with a quoted subsection,
	// right after its closing quote: a comment may follow, and may hold
	// a ] of its own.
	end := strings.IndexByte(inner, ']')
	if q := strings.IndexByte(inner, '"'); q >= 0 && (end < 0 || q < end) {
		q2 := strings.IndexByte(inner[q+1:], '"')
		if q2 < 0 {
			return "", false
		}
		end = q + 1 + q2 + 1
		if end >= len(inner) || inner[end] != ']' {
			return "", false
		}
	}
	if end < 0 {
		return "", false
	}
	if rest := strings.TrimLeft(inner[end+1:], gitSpace); rest != "" && rest[0] != ';' && rest[0] != '#' {
		return "", false
	}
	inner = inner[:end]
	// git splits the name from a quoted subsection at any of its isspace
	// characters, a tab as a space.
	if i := strings.IndexAny(inner, gitSpace); i >= 0 {
		name, sub := inner[:i], strings.Trim(inner[i:], gitSpace)
		// A quoted subsection follows a name with no dot: git reads
		// [remote.x "y"] as the remote x.y, which no other form here is.
		if !gitName(name, "-") || len(sub) < 2 || sub[0] != '"' || sub[len(sub)-1] != '"' ||
			strings.ContainsAny(sub[1:len(sub)-1], "\"\\") {
			return "", false
		}
		return strings.ToLower(name) + "\x00" + sub[1:len(sub)-1], true
	}
	if !gitName(inner, "-.") {
		return "", false
	}
	name, sub, dotted := strings.Cut(inner, ".")
	if dotted {
		return strings.ToLower(name) + "\x00" + strings.ToLower(sub), true
	}
	return strings.ToLower(inner), true
}

// gitSpace are the characters git's isspace accepts between a section's
// name and its subsection, and around a key, less the newline that ends
// a line (git's sane_ctype: space, tab, CR, LF).
const gitSpace = " \t\r"

// gitName reports whether s is a name git takes: a letter, then letters,
// digits and the characters of extra.
func gitName(s, extra string) bool {
	return s != "" && asciiLetter(s[0]) && ghOnly(s, extra)
}

// gitKeyLine reads a configuration line that is not a header as git
// does: a key of a letter, then letters, digits and -, then = and a
// value or nothing. It reports false for any other line, a BOM before
// the first header among them, so that a reader fails closed on what it
// does not read.
func gitKeyLine(line string) (key, value string, ok bool) {
	k, v, eq := strings.Cut(line, "=")
	k = strings.TrimRight(k, gitSpace)
	if !gitName(k, "-") {
		return "", "", false
	}
	if !eq {
		v = ""
	}
	return strings.ToLower(k), strings.Trim(v, gitSpace), true
}

// githubRepo is OWNER/REPO, in lower case, of a github.com remote's
// URL, https, ssh or scp-like; "" for any other.
func githubRepo(url string) string {
	var path string
	for _, prefix := range []string{"https://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if p, ok := strings.CutPrefix(url, prefix); ok {
			path = p
			break
		}
	}
	path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || !ghAPIBranch.MatchString(parts[0]) || !ghAPIBranch.MatchString(parts[1]) {
		return ""
	}
	return strings.ToLower(path)
}
