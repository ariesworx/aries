package guard

import (
	"bufio"
	"bytes"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// git push to the origin alone (docs/design/guard.md, As built: push
// to the origin). An agent pushes to the repository it works in and to
// no other, whatever the policy says: so git push is allowed only to
// the remote origin, named or taken by default, and only while the
// checkout's configuration sends a push to origin to its url and
// nowhere else (PushOrigin). A URL, a path or another remote's name,
// as the repository or as --repo's value, is denied, and so is a push
// from another checkout (git -C DIR, --git-dir, --work-tree, a cd in
// the same command) unless its origin's url is this checkout's.
// git send-pack, git http-push, git remote-HELPER and git subtree push,
// which push to a repository they name, are denied, and gh repo create
// and gh repo fork, which make one to push to, are built-in denies.
//
// The configuration is read from the checkout's files, as Origin reads
// it; ~/.gitconfig and the system's are not, and are the person's. An
// alias in them is not read either: the built-in denies keep an agent
// from writing one (git config alias.*).

// pushRule is the built-in rule of a push to anything but origin.
var pushRule = Rule{Fix: pushFix}

const pushFix = "push only to the checkout's origin, from the checkout itself: git push -u origin HEAD; name no other remote, URL or path, and no --repo, -C, --git-dir or --work-tree"

// pushOriginRule is the built-in rule of a push while the checkout's
// configuration could send a push to origin somewhere else.
var pushOriginRule = Rule{Fix: "the checkout's git configuration could send this push somewhere other than origin's url (a pushurl, an insteadOf or pushInsteadOf, an include, a worktree's own configuration, or a pushRemote, pushDefault or branch remote other than origin): do not push; say in your handoff that the configuration needs a person"}

// pushEnvRule is the built-in rule of a push in a command that sets a
// variable or changes a remote that could move it.
var pushEnvRule = Rule{Fix: "push in a command of its own, with no variable set in front of it and no git remote or git config beside it: git push -u origin HEAD"}

// pushConfigKey reports whether a git config key, as git -c or
// --config-env sets it, could send a push elsewhere: a remote's, a
// rewrite of URLs, a branch's remote, an include, and the programs git
// reaches a remote through.
func pushConfigKey(k string) bool {
	k = strings.ToLower(k)
	for _, p := range [...]string{"remote.", "url.", "branch.", "include", "core.sshcommand", "core.gitproxy", "protocol.", "push.", "submodule."} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// gitGlobalValue are git's options before the subcommand that take the
// next word as their value (git 2.47); gitGlobalFlags those that take
// none. Any other option there is one the guard does not read, whose
// value could be taken for the subcommand (`git --attr-source HEAD push
// URL`), so a command that may push past one is denied.
var (
	gitGlobalValue = []string{"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env", "--attr-source", "--super-prefix", "--list-cmds"}
	gitGlobalFlags = []string{"-p", "--paginate", "-P", "--no-pager", "--no-replace-objects", "--literal-pathspecs",
		"--glob-pathspecs", "--noglob-pathspecs", "--icase-pathspecs", "--no-optional-locks", "--no-advice",
		"--no-lazy-fetch", "--bare", "--exec-path", "-v", "--version", "-h", "--help", "--html-path", "--man-path", "--info-path"}
)

// gitPush checks a git command that pushes, git push and the commands
// that push to a repository they name, against the origin. tail says
// more arguments may follow that are not known (xargs).
func (ch *checker) gitPush(args []Word, tail bool) {
	var dirs []Word
	moved := false // --git-dir, --work-tree, --bare or --exec-path
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			return // the subcommand is not known: the git push deny rules read it as unsure
		}
		t := a.Text
		if !strings.HasPrefix(t, "-") {
			break
		}
		// git takes -C and -c apart from their values, and its long
		// options after = or as the next word.
		name, value, eq := strings.Cut(t, "=")
		if !slices.Contains(gitGlobalValue, name) && (eq || !slices.Contains(gitGlobalFlags, t)) && name != "--exec-path" {
			ch.pushCandidate(args[i+1:], func() {
				ch.deny(denial(ch.p, pushRule, "a git option the guard does not read before a push", true))
			})
			return
		}
		v := Word{Text: value, Known: true}
		if !eq && slices.Contains(gitGlobalValue, t) {
			v = Word{}
			if i+1 < len(args) {
				i++
				v = args[i]
			}
		}
		switch name {
		case "-C":
			dirs = append(dirs, v)
		case "-c", "--config-env":
			k, _, _ := strings.Cut(v.Text, "=")
			if !v.Known || pushConfigKey(k) {
				ch.pushCandidate(args[i+1:], func() {
					ch.deny(denial(ch.p, pushRule, "git -c or --config-env of a remote, a URL rewrite or a branch's remote", !v.Known))
				})
			}
		case "--git-dir", "--work-tree", "--bare", "--exec-path":
			moved = true
		}
	}
	if i >= len(args) {
		return
	}
	sub, rest := args[i].Text, args[i+1:]
	switch {
	case sub == "push":
	case sub == "send-pack" || sub == "http-push" || strings.HasPrefix(sub, "remote-"):
		ch.deny(denial(ch.p, pushRule, "`git "+sub+"`, which pushes to a repository it names,", false))
		return
	case sub == "subtree":
		for _, a := range rest {
			if !a.Known || a.Text == "push" {
				ch.deny(denial(ch.p, pushRule, "`git subtree push`", !a.Known))
				return
			}
		}
		return
	default:
		return
	}
	ch.push = true
	repo, given, why, unsure := pushRepo(rest)
	switch {
	case why != "":
		ch.deny(denial(ch.p, pushRule, why, false))
		return
	case unsure || tail:
		ch.deny(denial(ch.p, pushRule, "a push's repository", true))
		return
	case given && repo != "origin":
		ch.deny(denial(ch.p, pushRule, "`git push` to a repository other than origin (a URL, a path or another remote)", false))
		return
	case moved:
		ch.deny(denial(ch.p, pushRule, "`git push` with --git-dir, --work-tree, --bare or --exec-path", false))
		return
	}
	url, def := ch.c.Push, ch.c.PushDefault
	if ch.p.Pinned && url != ch.p.Origin {
		// The origin moved since the session started (a git config of
		// another section renamed to remote.origin, in an earlier call).
		url, def = "", false
	}
	if len(dirs) > 0 || ch.dirChanged {
		u, d, ok := ch.pushFrom(dirs)
		switch {
		case !ok && ch.dirChanged:
			ch.deny(denial(ch.p, pushRule, "`git push` after a cd in the same command", false))
			return
		case !ok:
			ch.deny(denial(ch.p, pushRule, "`git push` from a directory not known before the command runs", true))
			return
		}
		if u != url {
			ch.deny(denial(ch.p, pushRule, "`git push` from a checkout whose origin is not this checkout's", false))
			return
		}
		def = def && d
	}
	if url == "" || !given && !def || pushConfigEnv(ch.c.Getenv) {
		ch.deny(denial(ch.p, pushOriginRule, "`git push` while the checkout's configuration may send it elsewhere", false))
	}
}

// pushCandidate runs deny when the git command whose arguments from a
// -c option on are args pushes.
func (ch *checker) pushCandidate(args []Word, deny func()) {
	for _, a := range args {
		if !a.Known {
			deny()
			return
		}
		switch a.Text {
		case "push", "send-pack", "http-push", "subtree":
			deny()
			return
		}
		if strings.HasPrefix(a.Text, "remote-") {
			deny()
			return
		}
	}
}

// pushFrom is the url and default of a push to origin from the
// directory git -C's values name, one after another from the session's
// directory, and false where that directory is not known: a value not
// known, or a relative one after a cd.
func (ch *checker) pushFrom(dirs []Word) (string, bool, bool) {
	if ch.dirChanged {
		if len(dirs) == 0 || !dirs[0].Known || !filepath.IsAbs(dirs[0].Text) {
			return "", false, false
		}
	}
	dir := ch.c.Cwd
	for _, d := range dirs {
		if !d.Known || d.Text == "" {
			return "", false, false
		}
		if filepath.IsAbs(d.Text) {
			dir = d.Text
		} else {
			dir = filepath.Join(dir, d.Text)
		}
	}
	if dir == "" || !filepath.IsAbs(dir) {
		return "", false, false
	}
	top := Top(dir)
	if top == "" {
		return "", false, false
	}
	u, def := PushOrigin(top)
	return u, def, true
}

// pushRepo reads git push's arguments: the repository it names (the
// first positional argument, else --repo's value) and whether one is
// named. why names an option that pushes elsewhere or runs a program,
// and unsure says a word is not known before the command runs.
//
// git push's options are parse-options': a long one may be abbreviated
// and take its value after = or as the next word, short ones join, and
// options may follow the positional arguments.
func pushRepo(rest []Word) (repo string, given bool, why string, unsure bool) {
	positional, flagRepo, hasFlag := "", "", false
	n := 0
	endOpts := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.Known {
			return "", false, "", true
		}
		t := a.Text
		if endOpts || !strings.HasPrefix(t, "-") || t == "-" {
			if n == 0 {
				positional = t
			}
			n++
			continue
		}
		if t == "--" {
			endOpts = true
			continue
		}
		next := func() (string, bool) {
			if i+1 >= len(rest) || !rest[i+1].Known {
				return "", false
			}
			i++
			return rest[i].Text, true
		}
		if strings.HasPrefix(t, "--") {
			name, value, eq := strings.Cut(t, "=")
			switch {
			case name == "--":
			case abbreviates(name, "--receive-pack") || abbreviates(name, "--exec"):
				return "", false, "`git push` with --receive-pack or --exec", false
			case abbreviates(name, "--recurse-submodules"):
				if !eq {
					var ok bool
					if value, ok = next(); !ok {
						return "", false, "", true
					}
				}
				if value != "check" && value != "no" {
					return "", false, "`git push` that pushes submodules to their own remotes", false
				}
			case abbreviates(name, "--repo"):
				if !eq {
					var ok bool
					if value, ok = next(); !ok {
						return "", false, "", true
					}
				}
				flagRepo, hasFlag = value, true
			case abbreviates(name, "--push-option"):
				if !eq {
					if _, ok := next(); !ok {
						return "", false, "", true
					}
				}
			}
			continue
		}
		// Short options joined: -o takes the rest of the word or the
		// next word; the others take nothing.
		if j := strings.IndexByte(t, 'o'); j > 0 && j == len(t)-1 {
			if _, ok := next(); !ok {
				return "", false, "", true
			}
		}
	}
	switch {
	case n > 0:
		return positional, true, "", false
	case hasFlag:
		return flagRepo, true, "", false
	}
	return "", false, "", false
}

// PushOrigin is the url a push to origin from the checkout whose top is
// top goes to, "" where the checkout's configuration could send it
// elsewhere: where Origin's reader finds none it trusts (an include, a
// rewrite of a URL other than one GitHub host root to another, a
// worktree's own configuration, a second or quoted url), or a pushurl
// of origin. def says a push naming no repository goes to origin too:
// no remote.pushDefault, branch.*.pushRemote or branch.*.remote names
// another. It reads the configuration's files and runs nothing.
func PushOrigin(top string) (url string, def bool) {
	b := gitConfig(top)
	if b == nil {
		return "", false
	}
	url, ok := originURL(b)
	if !ok || url == "" {
		return "", false
	}
	def = true
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			if section, ok = gitSectionHeader(line); !ok {
				return "", false
			}
			continue
		}
		key, value, ok := gitKeyLine(line)
		if !ok {
			return "", false
		}
		switch {
		case section == "remote\x00origin" && (key == "pushurl" || key == "vcs" || key == "receivepack" || key == "proxy"):
			// Another URL, a remote helper, a program run on the other
			// side, or a proxy in between.
			return "", false
		case section == "core" && (key == "sshcommand" || key == "gitproxy"):
			return "", false // a program that could connect anywhere
		case section == "push" && key == "recursesubmodules" && !slices.Contains([]string{"no", "check", "false"}, strings.ToLower(value)),
			section == "submodule" && key == "recurse" && !gitFalse(value):
			return "", false // a push of each submodule to its own remote
		case section == "remote" && key == "pushdefault",
			strings.HasPrefix(section, "branch\x00") && (key == "pushremote" || key == "remote"):
			if value != "origin" {
				def = false
			}
		}
	}
	if sc.Err() != nil {
		return "", false
	}
	return url, def
}

// gitFalse reports whether a configuration value is one git reads as
// false; a key with no value is true.
func gitFalse(v string) bool {
	switch strings.ToLower(v) {
	case "false", "no", "off", "0":
		return true
	}
	return false
}

// SessionPushOrigin is PushOrigin of the checkout a call is made in,
// held to the session's project's: a push from a checkout whose origin
// is not the project's (a clone of another repository the session went
// into) gets no url. project is the top of the harness's project
// directory, "" when there is none.
func SessionPushOrigin(top, project string) (string, bool) {
	url, def := PushOrigin(top)
	if url == "" || project == "" || project == top {
		return url, def
	}
	if p, _ := PushOrigin(project); p != url {
		return "", false
	}
	return url, def
}

// pushConfigEnv reports whether git configuration in the session's
// environment could send a push elsewhere: another file read, another
// git directory, or a key pushConfigKey names.
func pushConfigEnv(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	for _, name := range [...]string{"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG", "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE",
		"GIT_SSH", "GIT_SSH_COMMAND", "GIT_PROXY_COMMAND"} {
		if getenv(name) != "" {
			return true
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
		key := getenv("GIT_CONFIG_KEY_" + strconv.Itoa(i))
		if key == "" || pushConfigKey(key) && !pushHostRootRewrite(key, getenv("GIT_CONFIG_VALUE_"+strconv.Itoa(i))) {
			return true
		}
	}
	return false
}

// pushHostRootRewrite reports whether a url.BASE.insteadOf or
// pushInsteadOf key rewrites one GitHub host root to another, which
// changes only the scheme: a cloud session's own configuration.
func pushHostRootRewrite(key, value string) bool {
	k := strings.ToLower(key)
	rest, ok := strings.CutPrefix(k, "url.")
	if !ok {
		return false
	}
	base, ok := strings.CutSuffix(rest, ".insteadof")
	if !ok {
		base, ok = strings.CutSuffix(rest, ".pushinsteadof")
	}
	return ok && ghHostRoot(base) && ghHostRoot(value)
}
