package guard

import (
	"bufio"
	"bytes"
	"errors"
	"os"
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
// it, and from the user's and the system's as git finds them
// (userConfigs); writing any of them, or the checkout's git directory,
// is a built-in deny (gitPaths), and so is git config of a setting that
// could move a push. An alias in them is not read: the built-in denies
// keep an agent from writing one (git config alias.*).

// pushRule is the built-in rule of a push to anything but origin.
var pushRule = Rule{Fix: pushFix}

const pushFix = "push only to the checkout's origin, from the checkout itself: git push -u origin HEAD; name no other remote, URL or path, and no --repo, -C, --git-dir or --work-tree"

// pushOriginRule is the built-in rule of a push while the checkout's
// configuration could send a push to origin somewhere else.
var pushOriginRule = Rule{Fix: "the git configuration, the checkout's or the user's, could send this push somewhere other than origin's url (a pushurl, an insteadOf or pushInsteadOf, an include, a worktree's own configuration, an ssh command, pushed submodules, or a pushRemote, pushDefault or branch remote other than origin), or origin's url changed since the session started: do not push; say in your handoff that the configuration needs a person"}

// pushEnvRule is the built-in rule of a push in a command that sets a
// variable or changes a remote that could move it.
var pushEnvRule = Rule{Fix: "push in a command of its own, with no variable set in front of it and no git remote or git config beside it: git push -u origin HEAD"}

// pushConfigRule is the built-in rule of setting a key pushConfigKey
// names, with git -c or --config-env before a push, or with git config
// in any scope.
var pushConfigRule = Rule{Fix: "change no git setting that could send a push elsewhere (a remote, a URL rewrite, a branch's remote, an include, ssh, or pushing submodules), in any scope or file: push to origin as it is, and say in your handoff if a setting needs changing"}

// pushConfigKey reports whether a git config key could send a push
// elsewhere whatever its value: a remote's, a rewrite of URLs, a
// branch's remote, an include, a protocol's, the programs git reaches a
// remote through, and the settings that push submodules to their own
// remotes. Of the last, pushConfigSet allows the values that do not.
func pushConfigKey(k string) bool {
	k = strings.ToLower(k)
	switch k {
	case "push.recursesubmodules", "submodule.recurse", "core.sshcommand", "core.gitproxy":
		return true
	}
	for _, p := range [...]string{"remote.", "url.", "branch.", "include", "protocol."} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(k, "http."); ok {
		// http.KEY and http.URL.KEY: a proxy, a resolver or a CA.
		name := rest[strings.LastIndexByte(rest, '.')+1:]
		return name == "proxy" || name == "curloptresolve" || name == "sslcainfo" || name == "sslcapath" || name == "sslverify"
	}
	return false
}

// pushConfigSet reports whether setting key k to v could send a push
// elsewhere: a key pushConfigKey names, but submodules not pushed
// (push.recurseSubmodules no or check, submodule.recurse false).
func pushConfigSet(k, v string) bool {
	switch strings.ToLower(k) {
	case "push.recursesubmodules":
		return !submodulesKept(v)
	case "submodule.recurse":
		return !gitFalse(v)
	}
	if lk := strings.ToLower(k); strings.HasPrefix(lk, "http.") && strings.HasSuffix(lk, ".sslverify") {
		return gitFalse(v) // checking the certificate is the default
	}
	return pushConfigKey(k)
}

// submodulesKept reports whether a push.recurseSubmodules value pushes
// no submodule.
func submodulesKept(v string) bool {
	return slices.Contains([]string{"no", "check", "false"}, strings.ToLower(v))
}

// pushConfigSection reports whether a section's name, renamed to or
// removed, could hold a key pushConfigKey names.
func pushConfigSection(s string) bool {
	name, _, _ := strings.Cut(strings.ToLower(s), ".")
	return slices.Contains([]string{"remote", "url", "branch", "push", "submodule", "protocol", "core", "http"}, name) ||
		strings.HasPrefix(name, "include")
}

// gitPushConfig denies git config writes, in any scope or file, of a
// key pushConfigKey names: the user's configuration is read as the
// checkout's is (PushOrigin), so that is where a push could be moved.
func (ch *checker) gitPushConfig(args []Word, tail bool) {
	m, rest := ch.matchWords("git", []string{"config"}, args, tail)
	if m == matched {
		m = configWriteFunc(pushConfigKey, pushConfigSection, rest, tail)
	}
	if m != noMatch {
		ch.deny(denial(ch.p, pushConfigRule, "git config of a setting that could send a push, or gh, to another repository", m == unsure))
	}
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
			// --config-env's value is a variable's, not known here.
			k, val, _ := strings.Cut(v.Text, "=")
			if !v.Known || name == "--config-env" && pushConfigKey(k) || name == "-c" && pushConfigSet(k, val) {
				ch.pushCandidate(args[i+1:], func() {
					ch.deny(denial(ch.p, pushConfigRule, "git -c or --config-env of a setting that could send a push elsewhere", !v.Known))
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
	if ch.p.Pinned && url != ch.p.Origin && url != "" {
		// The origin moved since the session started (a git config of
		// another section renamed to remote.origin, in an earlier call).
		why := "`git push` after origin's url changed since the session started"
		if ch.p.Origin == "" {
			why = "`git push` in a session whose origin was not trusted when it started"
		}
		ch.deny(denial(ch.p, pushOriginRule, why, false))
		return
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
		ch.deny(denial(ch.p, pushOriginRule, "`git push` while the git configuration may send it elsewhere", false))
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
	u, def := PushOrigin(top, ch.c.Getenv)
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
// top goes to, "" where the git configuration could send it elsewhere:
// where Origin's reader finds none it trusts in the checkout's (an
// include, a rewrite of a URL other than one GitHub host root to
// another, a worktree's own configuration, a second or quoted url), or
// where the checkout's, the user's or the system's sets what pushScan
// names (userConfigs, from getenv; nil reads the checkout's alone). def
// says a push naming no repository goes to origin too: no
// remote.pushDefault, branch.*.pushRemote or branch.*.remote names
// another. It reads the configuration's files and runs nothing.
func PushOrigin(top string, getenv func(string) string) (url string, def bool) {
	url, def, _ = pushOrigin(top, getenv)
	return url, def
}

// ReadOrigin is the url a session's start reads origin's policy from
// (gitx.ReadRemoteFile), the one PushOrigin trusts, or "" and why not,
// naming the file and the setting for a person to repair. A setting
// that only breaks the read is not judged here: the start tells it from
// an origin that is away by reading again with no configuration
// (gitx.ReachesRemote; docs/design/guard.md, As built: the snapshot read
// from origin).
func ReadOrigin(top string, getenv func(string) string) (url, why string) {
	url, _, why = pushOrigin(top, getenv)
	return url, why
}

// pushOrigin is PushOrigin, with why it found no url.
func pushOrigin(top string, getenv func(string) string) (url string, def bool, why string) {
	b, worktree := gitConfigFile(top)
	switch {
	case worktree:
		return "", false, "a worktree's own configuration (config.worktree or commondir)"
	case b == nil:
		return "", false, "the checkout's configuration, which cannot be read"
	}
	url, why = originURLWhy(b)
	switch {
	case why == "" && url == "":
		why = "remote.origin.url, which is empty"
	case why == "" && !strings.ContainsAny(url, "/:"):
		// A url with neither is a word git could take as a remote's name,
		// which pushScan could not tell from one named for it.
		why = "remote.origin.url, which has no / or : and could name another remote"
	}
	if why != "" {
		return "", false, "the checkout's configuration: " + why
	}
	bad, other := pushScan(b, false)
	if bad != "" {
		return "", false, "the checkout's configuration: " + bad
	}
	for _, path := range userConfigs(getenv) {
		g, err := os.ReadFile(path) //nolint:gosec // git's own configuration files, read as git reads them
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", false, path + ", which cannot be read"
		}
		gbad, gother := pushScan(g, true)
		if gbad != "" {
			return "", false, path + ": " + gbad
		}
		other = other || gother
	}
	return url, !other, ""
}

// pushScan reads a git configuration file for what could send a push to
// origin elsewhere (bad) or make a push that names no repository go to
// another remote (other). bad: a header or line it does not read, an
// include, origin's pushurl, vcs, receivepack or proxy (and, in the
// user's or the system's file, its url, which git adds to the
// checkout's), core.sshCommand or core.gitProxy, a rewrite of a URL
// other than of one GitHub host root to another, and submodules pushed
// to their own remotes. other: a remote.pushDefault, branch.*.pushRemote
// or branch.*.remote naming anything but origin. bad names what it
// refused, "" for none.
func pushScan(b []byte, user bool) (bad string, other bool) {
	section := ""
	if user {
		// git takes a UTF-8 byte order mark at the start of a file
		// (the checkout's is read by originURL, which does not).
		b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			var ok bool
			if section, ok = gitSectionHeader(line); !ok {
				return "a section header the guard does not read", other
			}
			if strings.HasPrefix(section, "include") {
				return "an include of another file", other
			}
			continue
		}
		key, value, ok := gitKeyLine(line)
		if !ok {
			return "a line the guard does not read in " + sectionName(section), other
		}
		name := sectionName(section) + "." + key
		if strings.HasSuffix(value, "\\") {
			// A value that ends in \ goes on in the next line, which
			// git reads as part of it: a line read apart from it could
			// hide a key in this section under another header.
			return name + ", whose value ends in \\", other
		}
		base, isURL := strings.CutPrefix(section, "url\x00")
		remote, isRemote := strings.CutPrefix(section, "remote\x00")
		switch {
		case isRemote && strings.ContainsAny(remote, "/:"):
			// git takes a url it is given as a remote's name first: a
			// remote named for origin's url gives a read or push of that
			// url its own url, upload-pack, receive-pack and proxy (the
			// fourth review of PR 516). Every url has a / or a :
			// (pushOrigin refuses one that has neither).
			return name, other
		case section == "remote\x00origin" && (key == "pushurl" || key == "vcs" || key == "receivepack" || key == "proxy" ||
			key == "push" || key == "mirror" || user && key == "url"):
			// Another URL, a remote helper, a program run on the other
			// side, a proxy in between, or refspecs a push takes
			// without the guard reading them (main, a mirror's deletes).
			return name, other
		case (section == "http" || strings.HasPrefix(section, "http\x00")) && httpPushKey(key, value):
			return name, other // a proxy, a resolver or a CA in between
		case section == "core" && (key == "sshcommand" || key == "gitproxy"):
			return name, other // a program that could connect anywhere
		case isURL && strings.HasSuffix(key, "insteadof") && (!ghHostRoot(base) || !ghHostRoot(value)):
			return name, other
		case section == "push" && key == "recursesubmodules" && !submodulesKept(value),
			section == "submodule" && key == "recurse" && !gitFalse(value):
			return name, other // a push of each submodule to its own remote
		case section == "remote" && key == "pushdefault",
			strings.HasPrefix(section, "branch\x00") && (key == "pushremote" || key == "remote"):
			if value != "origin" {
				other = true
			}
		}
	}
	if sc.Err() != nil {
		return "a line too long to read", other
	}
	return "", other
}

// gitPathRule is the built-in rule of a write to a git configuration
// file PushOrigin reads, or to the checkout's git directory and the
// one it shares with its main checkout: a pushurl, a refspec or a hook
// written there moves a push without a git config the guard reads.
var gitPathRule = Rule{Fix: "change git's configuration through git commands the guard reads, never by writing its files or a git directory; say in your handoff if a setting needs changing"}

// gitPathLabel is what a denial says such a write wrote to; the path
// itself, from the environment, is not printed.
const gitPathLabel = "git's configuration or a git directory"

// gitPaths are the files and directories gitPathRule protects: the
// user's and the system's configuration (userConfigs), the directories
// of the user's ($XDG_CONFIG_HOME/git, ~/.config/git), and the
// checkout's .git, its git directory and its common directory, with
// their symlinks resolved. Computed once for a call.
func (ch *checker) gitPaths() []string {
	if ch.gitPathsRead {
		return ch.gitPathList
	}
	ch.gitPathsRead = true
	out := userConfigs(ch.c.Getenv)
	if g := ch.c.Getenv; g != nil {
		if xdg := g("XDG_CONFIG_HOME"); xdg != "" {
			out = append(out, filepath.Join(xdg, "git"))
		}
		if home := g("HOME"); home != "" {
			out = append(out, filepath.Join(home, ".config", "git"))
		}
	}
	out = append(out, gitDirs(ch.c.Top)...)
	// The project's too, from another repository (Call.ProjectTop): its
	// git directory is what makes a linked worktree of it real
	// (projectExempt), and its configuration moves its pushes.
	out = append(out, gitDirs(ch.projectTop())...)
	for i, p := range out {
		out[i] = resolve(filepath.Clean(p), 0)
	}
	ch.gitPathList = out
	return out
}

// gitPathHit reports whether file is, or is under, one of gitPaths;
// holds that a directory holds one.
func (ch *checker) gitPathHit(file string, holds bool) bool {
	for _, p := range ch.gitPaths() {
		if within(p, file) || holds && within(file, p) {
			return true
		}
	}
	return false
}

// gitDirOptRule is the built-in rule of git's --git-dir and --work-tree,
// which point any git command at another repository or write its files
// into another directory (git --work-tree=.git/hooks checkout).
var gitDirOptRule = Rule{Fix: "run git in the checkout itself, with no --git-dir or --work-tree; git -C DIR names another directory"}

// gitPrefixRule is the built-in rule of git checkout-index --prefix,
// which writes the index's files under any directory.
var gitPrefixRule = Rule{Fix: "check files out into the worktree, with no --prefix: git checkout -- FILE"}

// gitWrites checks the files and directories a git command writes that
// its arguments name, as a redirection's or cp's are (changes): git
// archive -o, git bundle create, git format-patch -o, --output of the
// diff family, git clone's, git init's and git worktree add's
// directories, and git config --file; and the paths of the subcommands
// that change the work tree where they are told (gitWorkPaths). It denies
// --git-dir and --work-tree before any subcommand, and checkout-index
// --prefix. tail says more arguments may follow that are not known.
func (ch *checker) gitWrites(args []Word, tail bool) {
	i := 0
	var cdirs []Word // -C's values, one after another
	var g gitPathOpts
	for ; i < len(args); i++ {
		a := args[i]
		if !a.Known || !strings.HasPrefix(a.Text, "-") {
			break
		}
		name, _, eq := strings.Cut(a.Text, "=")
		if name == "--git-dir" || name == "--work-tree" {
			ch.deny(denial(ch.p, gitDirOptRule, "git --git-dir or --work-tree", false))
			return
		}
		switch a.Text {
		case "--literal-pathspecs", "--noglob-pathspecs":
			g.literal = true
		case "--icase-pathspecs":
			g.why = "git reads its pathspecs without case"
		}
		if !eq && slices.Contains(gitGlobalValue, a.Text) {
			switch {
			case i+1 >= len(args):
			case a.Text == "-C":
				cdirs = append(cdirs, args[i+1])
			case a.Text == "-c" && (!args[i+1].Known || strings.HasPrefix(strings.ToLower(args[i+1].Text), "core.ignorecase")):
				g.why = "git reads its pathspecs without case"
			}
			i++
		}
	}
	if len(ch.gitEnvDirs) > 0 || ch.gitEnvSet || ch.gitPathEnv {
		g.why = "a GIT_ variable set for it moves or widens the paths git changes"
	}
	if i >= len(args) || !args[i].Known {
		return
	}
	sub, rest := args[i].Text, args[i+1:]
	// at is a path git is given, from the directory -C's values lead to:
	// a relative one is relative to it, not to the session's directory.
	at := func(w Word) Word {
		if !w.Known || filepath.IsAbs(w.Text) {
			return w
		}
		dir := ""
		for _, d := range cdirs {
			switch {
			case !d.Known || d.Text == "":
				return Word{}
			case filepath.IsAbs(d.Text) || dir == "":
				dir = d.Text
			default:
				dir = joinRaw(dir, d.Text)
			}
		}
		if dir == "" {
			return w
		}
		return Word{Text: joinRaw(dir, w.Text), Known: true}
	}
	write := func(w Word, holds bool) {
		ch.changes(fileTarget{w: at(w), verb: verbWrite, holds: holds})
	}
	// made checks the .git git makes in a directory (madeGit): one in a
	// directory a path rule denies, or that holds a denied path, is
	// refused (gitUnderRule).
	made := func(w Word) {
		if w = at(w); w.Known {
			ch.madeGit(w.Text)
		} else {
			ch.unread("it makes a repository in a directory that is not known before it runs")
		}
	}
	// repo writes a directory git makes a repository of, as a directory
	// that may hold a protected path, and checks the .git it makes.
	repo := func(w Word) {
		write(w, true)
		made(w)
	}
	// values writes the value of each option opts names: apart, after
	// =, or joined to a short one (-oFILE).
	values := func(holds bool, opts ...string) {
		for j := 0; j < len(rest); j++ {
			a := rest[j]
			if !a.Known {
				continue
			}
			for _, o := range opts {
				switch {
				case a.Text == o && j+1 < len(rest):
					j++
					write(rest[j], holds)
				case strings.HasPrefix(a.Text, o+"=") && strings.HasPrefix(o, "--"):
					write(Word{Text: a.Text[len(o)+1:], Known: true}, holds)
				case len(o) == 2 && len(a.Text) > 2 && strings.HasPrefix(a.Text, o) && !strings.HasPrefix(a.Text, "--"):
					write(Word{Text: a.Text[2:], Known: true}, holds)
				}
			}
		}
	}
	// positionals are rest's words that are not options; an option's
	// value may be among them, which can only check one path more.
	positionals := func() []Word {
		var out []Word
		for _, a := range rest {
			if !a.Known || !strings.HasPrefix(a.Text, "-") {
				out = append(out, a)
			}
		}
		return out
	}
	// GIT_DIR and GIT_WORK_TREE move where init and clone make the
	// repository: the values set for this command are checked as the
	// directories it writes, and one an earlier command exported or set
	// is not followed, so the command is not read.
	if sub == "init" || sub == "clone" {
		for _, w := range ch.gitEnvDirs {
			ch.changes(fileTarget{w: w, verb: verbWrite, holds: true})
		}
		if ch.gitEnvSet {
			ch.unread("GIT_DIR or GIT_WORK_TREE is set earlier in the line, where git " + sub + " makes its repository")
		}
	}
	ch.gitWorkPaths(sub, rest, g, at, tail)
	switch sub {
	case "submodule--helper":
		ch.unread("git submodule--helper makes repositories at paths the guard does not read")
	case "checkout-index":
		for _, a := range rest {
			if !a.Known || strings.HasPrefix(a.Text, "--prefix") {
				ch.deny(denial(ch.p, gitPrefixRule, "git checkout-index --prefix", !a.Known))
				return
			}
		}
	case "archive":
		values(false, "-o", "--output")
	case "format-patch":
		values(true, "-o", "--output-directory")
		values(false, "--output")
	case "diff", "log", "show", "range-diff", "diff-tree", "diff-index", "diff-files", "whatchanged", "annotate", "blame":
		values(false, "--output")
	case "bundle":
		if ps := positionals(); len(ps) >= 2 && ps[0].Known && ps[0].Text == "create" {
			write(ps[1], false)
		}
	case "clone":
		// git clone [options] URL [DIR]; with no DIR, the repository
		// is made in the directory git runs in, named for the URL. An
		// option's value given apart may stand where URL or DIR is, so
		// unless the words are sure, every one is checked as either.
		ps, sure := dirArgs(rest, cloneFlags)
		if sure && len(ps) >= 2 {
			repo(ps[1])
		} else {
			for j, w := range ps {
				if j > 0 {
					repo(w)
				}
				if !w.Known {
					continue
				}
				if n := humanish(w.Text); n != "" {
					repo(Word{Text: n, Known: true})
				}
			}
		}
		values(true, "--separate-git-dir")
	case "init":
		// git init [options] [DIR]; with no DIR, the directory git runs
		// in. An option's value given apart (-b main) may stand where
		// DIR is, so unless the words are sure, that directory too.
		ps, sure := dirArgs(rest, initFlags)
		for _, w := range ps {
			repo(w)
		}
		if !sure || len(ps) == 0 {
			made(Word{Text: ".", Known: true})
		}
		values(true, "--separate-git-dir")
	case "worktree":
		// Every word after add that is not an option: the path is one,
		// and the value of -b, -B or --reason, given apart, would
		// otherwise stand in its place (add -b z DIR). A branch or a
		// commit checked as a path only checks one path more.
		if ps := positionals(); len(ps) >= 2 && ps[0].Known && ps[0].Text == "add" {
			for _, w := range ps[1:] {
				repo(w)
			}
		}
	case "submodule":
		// git submodule [--quiet] add [options] URL [PATH] makes a
		// repository at PATH, or with none at the one URL names, as
		// clone does. update --init (or --recursive) clones into the
		// paths .gitmodules names, which the guard does not read.
		j := slices.IndexFunc(rest, func(w Word) bool { return !w.Known || !strings.HasPrefix(w.Text, "-") })
		if j < 0 || !rest[j].Known {
			break
		}
		switch rest[j].Text {
		case "add":
			ps, sure := dirArgs(rest[j+1:], submoduleAddFlags)
			if sure && len(ps) >= 2 {
				repo(ps[1])
				break
			}
			for k, w := range ps {
				if k > 0 {
					repo(w)
				}
				if w.Known {
					if n := humanish(w.Text); n != "" {
						repo(Word{Text: n, Known: true})
					}
				}
			}
		case "update":
			for _, w := range rest[j+1:] {
				if !w.Known || w.Text == "--init" || w.Text == "--recursive" {
					ch.unread("git submodule update --init makes repositories in paths .gitmodules names, which are not read")
					break
				}
			}
		}
	case "config":
		values(false, "-f", "--file")
	case "apply", "am":
		// --unsafe-paths lets a patch write outside the worktree, and
		// --directory puts its paths under a directory of the
		// repository's (from its top, not the session's directory).
		for j := 0; j < len(rest); j++ {
			a := rest[j]
			if !a.Known {
				continue
			}
			name, val, eq := strings.Cut(a.Text, "=")
			switch {
			case len(name) > 4 && abbreviates(name, "--unsafe-paths"):
				ch.deny(denial(ch.p, gitPatchRule, "git "+sub+" --unsafe-paths", false))
				return
			case len(name) > 4 && abbreviates(name, "--directory"):
				w := Word{Text: val, Known: true}
				if !eq {
					if j+1 >= len(rest) {
						continue
					}
					j++
					w = rest[j]
				}
				if w.Known && !filepath.IsAbs(w.Text) && ch.c.Top != "" {
					w.Text = joinRaw(ch.c.Top, w.Text)
				}
				write(w, true)
			}
		}
	}
}

// gitFlags are a git command's options: those that take no value, and
// those that take one given apart (-b main). dirArgs reads any other
// option's next word as maybe its value. Slices, not maps, so that they
// cost nothing as aries starts (cmd/aries's TestInitAllocations).
type gitFlags struct{ bare, valued []string }

var (
	initFlags = gitFlags{
		bare:   []string{"-q", "--quiet", "--bare", "--shared", "--no-template"},
		valued: []string{"-b", "--initial-branch", "--template", "--separate-git-dir", "--object-format", "--ref-format"},
	}
	cloneFlags = gitFlags{
		bare: []string{"-l", "--local", "--no-local", "--no-hardlinks", "-s", "--shared",
			"-q", "--quiet", "-v", "--verbose", "--progress", "--no-progress",
			"-n", "--no-checkout", "--bare", "--mirror", "--dissociate",
			"--recurse-submodules", "--recursive", "--single-branch", "--no-single-branch",
			"--tags", "--no-tags", "--shallow-submodules", "--no-shallow-submodules",
			"--remote-submodules", "--no-remote-submodules", "--sparse",
			"--reject-shallow", "--no-reject-shallow", "--also-filter-submodules"},
		valued: []string{"-b", "--branch", "-o", "--origin", "--depth", "-c", "--config",
			"--reference", "--reference-if-able", "-u", "--upload-pack", "--template",
			"--separate-git-dir", "-j", "--jobs", "--filter", "--bundle-uri",
			"--shallow-since", "--shallow-exclude", "--server-option", "--revision", "--ref-format"},
	}
	submoduleAddFlags = gitFlags{
		bare:   []string{"-f", "--force", "-q", "--quiet", "--dissociate"},
		valued: []string{"-b", "--branch", "--name", "--reference", "--depth"},
	}
)

// dirArgs are a git init's or clone's words that are not options, with
// flags its options (initFlags): an option's value given apart is left
// out where flags says it takes one, and kept where the option is not
// in flags, since it may be a value or a word of the command's. sure
// says no word kept may be an option's value.
func dirArgs(rest []Word, flags gitFlags) (out []Word, sure bool) {
	sure = true
	for j := 0; j < len(rest); j++ {
		a := rest[j]
		if !a.Known || !strings.HasPrefix(a.Text, "-") || a.Text == "-" {
			out = append(out, a)
			continue
		}
		if a.Text == "--" {
			return append(out, rest[j+1:]...), sure
		}
		if strings.Contains(a.Text, "=") {
			continue
		}
		switch {
		case slices.Contains(flags.valued, a.Text):
			j++
		case !slices.Contains(flags.bare, a.Text):
			sure = false
		}
	}
	return out, sure
}

// humanish is the directory git clone makes for a repository with no
// directory named: the url's or path's last part, without a trailing
// /.git, .git or .bundle; "" where there is none.
func humanish(u string) string {
	u = strings.TrimRight(u, "/")
	// A url with a host and no path: the host, without its port.
	if _, rest, ok := strings.Cut(u, "://"); ok && !strings.Contains(rest, "/") {
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			rest = rest[at+1:]
		}
		host, _, _ := strings.Cut(rest, ":")
		return host
	}
	u = strings.TrimSuffix(u, "/.git")
	u = strings.TrimRight(u, "/")
	if k := strings.LastIndexAny(u, "/:"); k >= 0 {
		u = u[k+1:]
	}
	u = strings.TrimSuffix(strings.TrimSuffix(u, ".git"), ".bundle")
	if u == "" || u == "." || u == ".." {
		return ""
	}
	return u
}

// madeGit checks the .git git makes in dir: refused where its path is
// (pathRule, which tests the directory it is in). A relative dir after
// a cd is tested from each directory the command may be in (ch.dirs),
// and is not read where one of those is not known.
func (ch *checker) madeGit(dir string) {
	var bases []string
	switch {
	case filepath.IsAbs(dir):
		bases = []string{""}
	case !ch.dirChanged:
		bases = []string{ch.c.Cwd}
	default:
		bases = ch.dirs
	}
	for _, b := range bases {
		d := dir
		if b != "" {
			if strings.HasPrefix(b, "~") {
				home := ""
				if ch.c.Getenv != nil {
					home = ch.c.Getenv("HOME")
				}
				if home == "" {
					ch.unread("it makes a repository in a directory that is not known before it runs")
					return
				}
				b = home + b[1:]
			}
			d = joinRaw(b, dir)
		}
		if !filepath.IsAbs(d) {
			ch.unread("it makes a repository in a directory that is not known before it runs")
			return
		}
		d = joinRaw(strings.TrimSuffix(d, string(filepath.Separator)+"."), ".git")
		if _, err := os.Lstat(d); err == nil {
			continue // there already: git init there makes none
		}
		if r, pat, ok := ch.pathRule(d); ok {
			ch.deny(denial(ch.p, r, pathSubject("making", pat), false))
			return
		}
	}
}

// gitPatchRule is the built-in rule of git apply --unsafe-paths, which
// writes a patch's files outside the worktree.
var gitPatchRule = Rule{Fix: "apply the patch inside the worktree, with no --unsafe-paths"}

// gitDirs are the checkout's .git, and, where it is a file (a
// worktree's), the git directory it names; and the common directory a
// commondir names: the main checkout's .git, which a worktree's
// configuration and hooks are.
func gitDirs(top string) []string {
	if top == "" {
		return nil
	}
	dot := filepath.Join(top, ".git")
	out := []string{dot}
	fi, err := os.Lstat(dot)
	if err != nil {
		return out
	}
	gitdir := dot
	if !fi.IsDir() {
		b, err := os.ReadFile(dot) //nolint:gosec // the checkout's own .git file
		if err != nil {
			return out
		}
		g, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if !ok {
			return out
		}
		if !filepath.IsAbs(g) {
			g = filepath.Join(top, g)
		}
		gitdir = g
		out = append(out, g)
	}
	if b, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil { //nolint:gosec // the checkout's own git directory
		c := strings.TrimSpace(string(b))
		if !filepath.IsAbs(c) {
			c = filepath.Join(gitdir, c)
		}
		out = append(out, c)
	}
	return out
}

// httpPushKey reports whether an http.* or http.URL.* key, in lower
// case, set to value, could put something between a push and origin: a
// proxy, a resolver, another CA, or no check of the certificate.
func httpPushKey(key, value string) bool {
	switch key {
	case "proxy", "curloptresolve", "sslcainfo", "sslcapath":
		return true
	case "sslverify":
		// Anything but a plain true is refused: git reads an empty
		// value, a quoted false and "false # comment" as false, which the
		// guard's reader, keeping the value as written, would not
		// (the review of PR 516).
		return !gitTrue(value)
	}
	return false
}

// gitTrue reports whether a configuration value, as gitKeyLine keeps it,
// is plainly one git reads as true: true, yes, on or 1, unquoted, with
// no comment after it. A key with no value (empty here) is not, since
// "key =" is false to git and gitKeyLine does not tell the two apart.
func gitTrue(v string) bool {
	switch strings.ToLower(v) {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}

// systemConfigs are where git builds keep their system configuration:
// Linux's packages, Homebrew's and Apple's. Reading one git does not
// read can only refuse a push.
var systemConfigs = []string{"/etc/gitconfig", "/usr/local/etc/gitconfig", "/opt/homebrew/etc/gitconfig",
	"/Library/Developer/CommandLineTools/usr/share/git-core/gitconfig",
	"/Applications/Xcode.app/Contents/Developer/usr/share/git-core/gitconfig"}

// userConfigs are the user's and the system's git configuration files,
// as git finds them from the environment: GIT_CONFIG_GLOBAL or
// ~/.gitconfig and $XDG_CONFIG_HOME/git/config (~/.config/git/config),
// and, unless GIT_CONFIG_NOSYSTEM is set, GIT_CONFIG_SYSTEM or the
// system's. None without an environment (getenv nil): a test's
// checkout alone.
func userConfigs(getenv func(string) string) []string {
	if getenv == nil {
		return nil
	}
	var out []string
	home := getenv("HOME")
	switch g := getenv("GIT_CONFIG_GLOBAL"); {
	case g != "":
		out = append(out, g)
	case home != "":
		out = append(out, filepath.Join(home, ".gitconfig"))
	}
	switch xdg := getenv("XDG_CONFIG_HOME"); {
	case xdg != "":
		out = append(out, filepath.Join(xdg, "git", "config"))
	case home != "":
		out = append(out, filepath.Join(home, ".config", "git", "config"))
	}
	if getenv("GIT_CONFIG_NOSYSTEM") == "" {
		if s := getenv("GIT_CONFIG_SYSTEM"); s != "" {
			out = append(out, s)
		} else {
			out = append(out, systemConfigs...)
		}
	}
	return out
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
func SessionPushOrigin(top, project string, getenv func(string) string) (string, bool) {
	url, def := PushOrigin(top, getenv)
	if url == "" || project == "" || project == top {
		return url, def
	}
	if p, _ := PushOrigin(project, getenv); p != url {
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
		value := getenv("GIT_CONFIG_VALUE_" + strconv.Itoa(i))
		if key == "" || pushConfigSet(key, value) && !pushHostRootRewrite(key, value) {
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
