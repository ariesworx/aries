package guard

import (
	"net/url"
	"strings"
)

// glab's built-in denies (docs/design/gitlab.md §7; docs/design/guard.md,
// As built: glab). The word rules are builtinDeny's: glab mr merge (and
// its alias mr accept), mr approve, api, alias, and repo create and fork
// (and their alias project). The rest is here, as gh's is in ghrepo.go:
// glab acts on the project its -R or --repo names, and mr create on the
// one its --head or --target-project names, in place of the checkout's,
// and on the project a merge request's URL names, so each of those is
// held to the origin's project, read from the checkout's origin by host
// and full path (GitLab's projects nest: group/sub/project). A variable
// that moves glab to another host, project or token (GITLAB_HOST,
// GL_HOST, GITLAB_REPO, a token's), set in the same command, denies it
// as ghEnvRule denies gh; GITLAB_REPO in the session's environment
// needs a -R naming the origin's project. Of glab's subcommands the
// guard reads no argument's shape (no twin of ghKnown): what it cannot
// hold to the origin it denies.

// glabRepoRule is the built-in rule of a glab command that names a
// project other than the origin's.
var glabRepoRule = Rule{Fix: glabRepoFix}

const glabRepoFix = "name no other project: drop -R, --repo and mr create's --head, or give the origin's project as its full URL (git remote get-url origin), and give a merge request by its number, not another project's URL; glab reads the checkout's own project from its origin, and acts on no other"

// glabRepoUnsureRule is glabRepoRule's for a word not known before the
// command runs.
var glabRepoUnsureRule = Rule{Fix: "write a merge request's number as it is, not as \"$MR\"; " + glabRepoFix}

// glabEnvRule denies a glab command when the same command sets a
// variable that moves it to another host, project or token, or one of
// those that move gh (ghRepoVar), or changes a remote.
var glabEnvRule = Rule{Words: []string{"glab"}, Fix: "run glab in a command of its own, from the checkout's directory, setting no variable"}

// glabRepoEnvRule is the built-in rule of a glab command with no -R
// naming the origin's project while GITLAB_REPO, which glab reads in
// its place, is set in the session's environment.
var glabRepoEnvRule = Rule{Fix: "add -R with the origin's project as its full URL (git remote get-url origin), since GITLAB_REPO would otherwise name the project glab acts on"}

// The fixes of glab's word rules (builtinDeny).
const (
	glabMergeFix   = "merges are the coordinator's: hand off with the merge request's link"
	glabApproveFix = "approval is a person's: hand off with the merge request's link"
	glabAPIFix     = "read with glab mr view, glab ci status or glab ci trace; glab api is not allowed"
	glabAliasFix   = "write the glab command out; aliases are not read"
)

// glabName is a program's name, with glab in any case read as glab, as
// ghName reads gh.
func glabName(name string) string {
	if strings.EqualFold(name, "glab") {
		return "glab"
	}
	return name
}

// glabVar reports whether setting a variable of this name in front of
// glab could move it to another host, project or token: GitLab's and
// glab's own (GITLAB_HOST, GITLAB_REPO, GITLAB_TOKEN, GL_HOST,
// GLAB_CONFIG_DIR, GLAB_ENABLE_CI_AUTOLOGIN), a CI job's (CI_JOB_TOKEN,
// CI_SERVER_URL), and OAUTH_TOKEN.
func glabVar(name string) bool {
	return name == "OAUTH_TOKEN" || strings.HasPrefix(name, "GITLAB_") || strings.HasPrefix(name, "GL_") ||
		strings.HasPrefix(name, "GLAB_") || strings.HasPrefix(name, "CI_")
}

// GitLabOrigin is the project of the origin remote of the checkout whose
// top is top, as HOST/GROUP/…/PROJECT in lower case, the host without a
// port, whatever the host; "" when the configuration could make it
// another (as Origin), or the url is not https, ssh or scp-like with a
// path of two segments or more. It reads the configuration's files and
// runs nothing.
func GitLabOrigin(top string) string {
	b := gitConfig(top)
	if b == nil {
		return ""
	}
	u, ok := originURL(b)
	if !ok || strings.Contains(u, "?") {
		return ""
	}
	host, path, ok := glabURL(u)
	if !ok {
		return ""
	}
	return host + "/" + path
}

// glabURL reads a project's URL as host and path, both in lower case,
// the host without a user or a port, the path without a leading or
// trailing / or a .git: https://HOST/PATH, http, ssh://[USER@]HOST/PATH,
// and the scp-like [USER@]HOST:PATH. It reports false for any other, and
// for a path that is not glabPath's.
func glabURL(s string) (host, path string, ok bool) {
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Opaque != "" || u.RawPath != "" {
			return "", "", false
		}
		switch strings.ToLower(u.Scheme) {
		case "https", "http", "ssh":
		default:
			return "", "", false
		}
		host, path = u.Hostname(), u.Path
	} else {
		h, p, cut := strings.Cut(s, ":")
		if !cut || h == "" || strings.Contains(h, "/") || strings.HasPrefix(p, "/") {
			return "", "", false
		}
		if i := strings.LastIndexByte(h, '@'); i >= 0 {
			h = h[i+1:]
		}
		host, path = h, p
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || !glabPath(path) {
		return "", "", false
	}
	return strings.ToLower(host), strings.ToLower(path), true
}

// glabPath reports whether p is a project's path: two segments or more,
// each of letters, digits and . _ -, not beginning with - and not . or
// ...
func glabPath(p string) bool {
	segs := strings.Split(p, "/")
	if len(segs) < 2 {
		return false
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." || s[0] == '-' || !ghOnly(s, "._-") {
			return false
		}
	}
	return true
}

// glabURLish reports whether an argument of glab is read as a URL: one
// word with no space that begins with a scheme, or is scp-like, a user
// before a colon (git@host:group/project), or a host with a dot and a
// path after it (host.example:group/project). Text with a URL inside it
// (`glab mr create --description "see https://…"`) is not one, nor is a
// job's name with a colon (`glab ci trace build.linux:amd64`).
func glabURLish(t string) bool {
	if strings.ContainsAny(t, " \t\n") {
		return false
	}
	if scheme, _, ok := strings.Cut(t, "://"); ok {
		return scheme != "" && asciiLetter(scheme[0]) && ghOnly(scheme, "+.-")
	}
	h, p, cut := strings.Cut(t, ":")
	return cut && !strings.Contains(h, "/") &&
		(strings.Contains(h, "@") || strings.Contains(h, ".") && strings.Contains(p, "/"))
}

// glabNoProject reports whether a glab command reads no project, so
// that GITLAB_REPO in the session's environment does not move it: glab
// auth, version, config, completion, check-update and help, and glab
// with no command.
func glabNoProject(cmd []string) bool {
	if len(cmd) == 0 {
		return true
	}
	switch cmd[0] {
	case "auth", "version", "config", "completion", "check-update", "help":
		return true
	}
	return false
}

// glabHeadEnvRule is glabRepoEnvRule's for GITLAB_HEAD_REPO, which glab
// mr create reads in place of --head.
var glabHeadEnvRule = Rule{Fix: "add --head with the origin's project as its full URL (git remote get-url origin), since GITLAB_HEAD_REPO would otherwise name the merge request's source project"}

// glabDefaultHost is the host glab reads a project's path against, as
// far as the guard knows it: GITLAB_HOST, GITLAB_URI or GL_HOST in the
// session's environment, a bare host in lower case, and "" when they
// differ; else origin, the origin's host. In a checkout glab's factory
// sets its default host to the base remote's (cmdutils/factory.go), and
// the base remote is origin where origin is the only one; a checkout
// with several, where glab may take another, is a known gap (guard.md,
// As built: glab).
func (ch *checker) glabDefaultHost(origin string) string {
	if ch.c.Getenv == nil {
		return origin
	}
	host := ""
	for _, name := range [...]string{"GITLAB_HOST", "GITLAB_URI", "GL_HOST"} {
		v := glabHostOf(ch.c.Getenv(name))
		switch {
		case v == "":
		case host == "":
			host = v
		case host != v:
			return ""
		}
	}
	if host == "" {
		return origin
	}
	return host
}

// glabHostOf is the host a GITLAB_HOST-like value names, in lower case,
// without a scheme, a path or a port; "" for an empty value.
func glabHostOf(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return ""
	}
	if strings.Contains(v, "://") {
		u, err := url.Parse(v)
		if err != nil || u.Hostname() == "" {
			return "?"
		}
		return u.Hostname()
	}
	v, _, _ = strings.Cut(v, "/")
	v, _, _ = strings.Cut(v, ":")
	return v
}

// glabOwn reports whether a -R, --repo or --head value names the
// origin's project: its URL (glabURL), its host and path where glab
// surely reads the first segment as the host, or its path where glab
// reads it against the origin's host (glabDefaultHost). glab reads
// HOST/GROUP/PROJECT as a group's project on the default host unless
// HOST is gitlab.com, the default host or one its config.yml lists, so a
// path whose first segment could be a host (one with a dot or a colon)
// is taken for the origin's only as its host, and a host only when it is
// gitlab.com or the default.
func (ch *checker) glabOwn(v string) bool {
	oh, op, ok := strings.Cut(ch.c.GitLab, "/")
	if !ok {
		return false
	}
	if glabURLish(v) {
		h, p, ok := glabURL(v)
		return ok && h == oh && p == op
	}
	v = strings.ToLower(v)
	if !glabPath(v) {
		return false
	}
	def := ch.glabDefaultHost(oh)
	segs := strings.Split(v, "/")
	if first := segs[0]; len(segs) >= 3 && (first == "gitlab.com" || first == def || strings.ContainsAny(first, ".:")) {
		return (first == "gitlab.com" || first == def) && first == oh && strings.Join(segs[1:], "/") == op
	}
	return def == oh && v == op
}

// glabOwnRef reports whether a URL given to glab as an argument names
// the origin's project: the project's own, or a page of it, such as a
// merge request's (/-/merge_requests/N, or the older /merge_requests/N).
func (ch *checker) glabOwnRef(t string) bool {
	oh, op, ok := strings.Cut(ch.c.GitLab, "/")
	if !ok || !strings.Contains(t, "://") {
		// scp-like: a project's, held as a whole.
		return ch.glabOwn(t)
	}
	u, err := url.Parse(t)
	if err != nil || u.RawPath != "" || !strings.EqualFold(u.Hostname(), oh) {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http":
	default:
		return false
	}
	p := strings.ToLower(strings.Trim(u.Path, "/"))
	rest, found := strings.CutPrefix(p, op)
	return found && (rest == "" || rest == ".git" || rest == "/-" ||
		strings.HasPrefix(rest, "/-/") || strings.HasPrefix(rest, "/merge_requests/"))
}

// glabShort is the index of letter c in a word of joined short options
// (-R, -yR, -yRx), and -1 for any other word, as ghShortR.
func glabShort(t string, c byte) int {
	if len(t) < 2 || t[0] != '-' || t[1] == '-' {
		return -1
	}
	for i := 1; i < len(t); i++ {
		switch {
		case t[i] == c:
			return i
		case asciiLetter(t[i]):
		default:
			return -1
		}
	}
	return -1
}

// glabCouldBeOpt reports whether a word not known before the command
// runs is written as one of the options that name a project: longs, by
// a written start that is one of them or a start of one (--, --re), and
// shorts, by a dash and letters that hold one or run into the
// expansion. A word that begins with an expansion (`"$TITLE"`) is not
// read as one: the guard is a net for an agent's mistakes, and a
// variable that holds `-R` is built to get past it (guard.md, As built:
// glab, Known gaps).
func glabCouldBeOpt(w Word, longs []string, shorts string) bool {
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
		return false
	case strings.HasPrefix(lit, "--"):
		for _, l := range longs {
			if strings.HasPrefix(l, lit) || strings.HasPrefix(lit, l) {
				return true
			}
		}
		return false
	case lit[0] == '-':
		for i := 1; i < len(lit); i++ {
			if strings.IndexByte(shorts, lit[i]) >= 0 {
				return true
			}
			if !asciiLetter(lit[i]) {
				return false
			}
		}
		return true
	}
	return false
}

// glabRepoFlag checks a glab command's -R and --repo, mr create's --head
// (-H) and --target-project, and the project a URL among its arguments
// names, against the origin's. It reads the words as pflag does, as
// ghRepoFlag, but knows no option's value: a word after an option is
// read as an argument, failing closed. A -- ends the options; what
// follows is positional, and a URL there is still held. An OWNER/REPO
// is held to the origin as an argument of glab repo (project) alone,
// where it names a project; elsewhere it is a branch's name.
func (ch *checker) glabRepoFlag(args []Word) {
	unsure := func() { ch.deny(denial(ch.p, glabRepoUnsureRule, "a project glab may act on", true)) }
	other := func(what string) {
		ch.deny(denial(ch.p, glabRepoRule, what+" naming a project other than the origin's", false))
	}
	var cmd []string // glab's first two positional words: the command
	mrCreate := func() bool { return len(cmd) == 2 && cmd[0] == "mr" && (cmd[1] == "create" || cmd[1] == "new") }
	repoCmd := func() bool { return len(cmd) >= 1 && (cmd[0] == "repo" || cmd[0] == "project") }
	longs := func() []string {
		if mrCreate() || len(cmd) < 2 {
			return []string{"--repo", "--head", "--target-project"}
		}
		return []string{"--repo"}
	}
	shorts := func() string {
		if mrCreate() || len(cmd) < 2 {
			return "RH"
		}
		return "R"
	}
	endOpts, ownR, ownHead, repoArg := false, false, false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			p := a.pattern
			if p == "" {
				p = a.Text
			}
			// Written as an option that names a project (-R"$X", --re$X),
			// or as a URL with a part not known.
			if !endOpts && glabCouldBeOpt(a, longs(), shorts()) || strings.Contains(strings.ReplaceAll(p, "\x00", ""), "://") {
				unsure()
				return
			}
			if name, _, attached := strings.Cut(p, "="); !endOpts && attached && strings.HasPrefix(name, "--") {
				for _, l := range longs() {
					if name == l {
						unsure()
						return
					}
				}
			}
			continue
		}
		t := a.Text
		if endOpts || !strings.HasPrefix(t, "-") || t == "-" {
			if len(cmd) < 2 && !endOpts && !glabURLish(t) {
				cmd = append(cmd, t)
				continue
			}
			switch {
			case glabURLish(t):
				if !ch.glabOwnRef(t) {
					other("a glab argument")
					return
				}
			case repoCmd() && !repoArg:
				// glab repo view P, clone P: the first argument after the
				// subcommand names a project.
				repoArg = true
				if strings.Contains(t, "/") && !ch.glabOwn(t) {
					other("a glab argument")
					return
				}
			}
			continue
		}
		if t == "--" {
			endOpts = true
			continue
		}
		var name, value string
		hasValue := false
		for _, l := range longs() {
			if v, ok := strings.CutPrefix(t, l+"="); ok {
				name, value, hasValue = l, v, true
				break
			}
			if t == l {
				name = l
				break
			}
		}
		if name == "" {
			for _, c := range []byte(shorts()) {
				j := glabShort(t, c)
				if j < 0 {
					continue
				}
				name = "-" + string(c)
				// pflag reads -R=x as -R x, and a bare -R= as the value "=".
				rest := t[j+1:]
				if len(rest) > 1 && rest[0] == '=' {
					rest = rest[1:]
				}
				if rest != "" {
					value, hasValue = rest, true
				}
				break
			}
		}
		if name == "" {
			// glab repo view -b BRANCH: a branch's name, not a project.
			if repoCmd() && (t == "-b" || t == "--branch") && i+1 < len(args) {
				i++
			}
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				ch.deny(denial(ch.p, glabRepoRule, "glab's `"+name+"` with no project", false))
				return
			}
			i++
			if !args[i].Known {
				unsure()
				return
			}
			value = args[i].Text
		}
		if !ch.glabOwn(value) {
			other("glab's `" + name + "`")
			return
		}
		switch name {
		case "--repo", "-R":
			ownR = true
		case "--head", "-H":
			ownHead = true
		}
	}
	if ch.c.Getenv == nil {
		return
	}
	switch {
	case ch.c.Getenv("GITLAB_REPO") != "" && !ownR && !glabNoProject(cmd):
		ch.deny(denial(ch.p, glabRepoEnvRule, "glab with GITLAB_REPO set in the session's environment and no `-R` naming the origin's project", false))
	case ch.c.Getenv("GITLAB_HEAD_REPO") != "" && !ownHead && mrCreate():
		ch.deny(denial(ch.p, glabHeadEnvRule, "glab mr create with GITLAB_HEAD_REPO set in the session's environment and no `--head` naming the origin's project", false))
	}
}
