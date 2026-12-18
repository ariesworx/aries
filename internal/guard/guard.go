package guard

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// Mode is the kind of session a call comes from.
type Mode int

const (
	// Desktop is a session a person can see: a command the guard cannot
	// read is asked of them, and a guard that cannot read its policy
	// fails open.
	Desktop Mode = iota
	// Headless is a run nobody watches (aries dispatch): an unreadable
	// command is denied, and so is every call when the policy cannot be
	// read.
	Headless
)

func (m Mode) String() string {
	if m == Headless {
		return "headless"
	}
	return "desktop"
}

// Answer is the guard's decision on a call: Claude Code's
// permissionDecision, or None for no decision.
type Answer string

// The answers (docs/design/guard.md §3).
const (
	None  Answer = ""
	Allow Answer = "allow"
	Deny  Answer = "deny"
	Ask   Answer = "ask"
)

// Verdict is a decision with what it rests on. Rule is the rule's ID,
// "env NAME", or "unreadable"; Reason is what the agent reads, which
// names the rule and never the command's arguments.
type Verdict struct {
	Answer Answer
	Rule   string
	Reason string
}

// Call is one tool call to decide.
type Call struct {
	// Tool is Claude Code's tool name: Bash, Edit, Write, MultiEdit or
	// NotebookEdit. Any other is no decision.
	Tool string
	// Command is Bash's command; FilePath the file tools' absolute path.
	Command  string
	FilePath string
	// Cwd is the session's directory, and Top the top of the repository
	// it is in, both absolute, Top with its symlinks resolved.
	Cwd, Top string
	// ProjectTop is the top of the session's project when the call is
	// made from another repository and the project uses the guard; ""
	// otherwise. The path rules and the policy file's rule deny a write
	// to a file in it, or the removal of a directory holding one, as in
	// Top, after Top's own test and never in its place; a path in Top
	// when Top is a real linked worktree of the project under its top
	// meets only the policy file's rule (projectExempt). It only adds
	// denials: what the call is allowed is Top's.
	ProjectTop string
	// Repo is the repository of Top's origin remote, OWNER/REPO (Origin),
	// which gh's -R and --repo may name; "" when it is not known.
	Repo string
	// RepoOthers says the checkout has a remote other than origin or a
	// gh-resolved key (OtherRemotes), so gh may act on another
	// repository unless -R names the origin's.
	RepoOthers bool
	// GitLab is the project of Top's origin remote as glab names it,
	// HOST/GROUP/…/PROJECT (GitLabOrigin), which glab's -R and --repo may
	// name; "" when it is not known.
	GitLab string
	// Push is the url a git push to origin from Top goes to, and ""
	// when its configuration could send it elsewhere; PushDefault says
	// a push naming no repository goes to origin (SessionPushOrigin).
	Push        string
	PushDefault bool
	// Getenv reads the session's environment, for the env: rules.
	Getenv func(string) string
	// Protected are directories nothing may write to: the guard's
	// snapshots.
	Protected []string
}

// The last line of every denial (docs/design/guard.md §7). A refusal is
// final for the command in this session: it says so, so that an agent
// does not read it as leave to get past the rule another way
// (docs/design/setup.md §3.4). The fix above it is the way the rule
// allows, such as plain commands, the gh command written out or a push
// without force, and the line says to follow it.
const refusedOnly = "This command is refused for this session: do not try to get past this rule another way; follow the fix if it applies, otherwise tell the user and carry on."

// unreadableFix is the fix of a command the guard cannot read.
const unreadableFix = "write it as plain commands, one program each"

// Decide answers a call under the policy; a nil policy is the built-in
// rules alone. It runs nothing and reads only the file system's links.
func (p *Policy) Decide(c Call, m Mode) Verdict {
	if p == nil {
		p = BuiltinPolicy()
	}
	switch c.Tool {
	case "Bash":
		return p.decideBash(c, m)
	case "Read", "Edit", "Write", "MultiEdit", "NotebookEdit":
		// A write under ~/.ssh is sshWriteRule's, a read the secret
		// rule's.
		if c.Tool != "Read" && sshPath(strings.ReplaceAll(c.FilePath, "\\", "/")) {
			return denial(p, sshWriteRule, sshWriteSubject(verbWrite), false)
		}
		if c.Tool != "Read" && poptFile(c.FilePath) {
			return denial(p, poptRule, poptSubject(verbWrite), false)
		}
		if c.Tool != "Read" && (&checker{p: p, c: c}).ghConfigFile(c.FilePath) {
			return denial(p, ghConfigRule, ghConfigSubject(verbWrite), false)
		}
		if secretPath(c.FilePath) {
			return denial(p, secretRule, secretPathSubject(c.FilePath), false)
		}
		if c.Tool == "Read" {
			return Verdict{}
		}
		ch := &checker{p: p, c: c}
		if r, pat, ok := ch.pathRule(c.FilePath); ok {
			return denial(p, r, pathSubject("writing", pat), false)
		}
	}
	return Verdict{}
}

func (p *Policy) decideBash(c Call, m Mode) Verdict {
	s := Parse(c.Command)
	ch := &checker{p: p, c: c, dirs: []string{c.Cwd}, stdin: s.Stdin,
		alone: len(s.Commands) == 1 && !s.Background}
	ch.namerefs(s.Commands)
	ch.secretParams(s.Params)
	ch.secretLoop(s.LoopWords)
	ch.loops(s.LoopNames)
	ch.defaults(s.Defaults)
	allowed := len(s.Commands) > 0
	for i, cmd := range s.Commands {
		ch.later = i > 0
		if !ch.command(cmd) {
			allowed = false
		}
	}
	if s.Unreadable != "" {
		ch.unread(s.Unreadable)
	}
	if ch.sshWord && ch.xargsReads {
		ch.deny(denial(p, secretRule, "reading `~/.ssh`", true))
	}
	switch {
	case ch.denied != nil:
		return *ch.denied
	case ch.push && ch.ghEnv:
		return denial(p, pushEnvRule, "`git push` in a command that may change where it goes (a remote, set -a, or a GIT_, GH_, HOME, XDG_CONFIG_HOME, PATH, proxy, CA or library variable)", false)
	case (ch.ghAPI || ch.gh) && ch.ghEnv:
		return denial(p, ghEnvRule, "`gh` in a command that may change the repository it acts on (a remote, gh's default, set -a, or a GH_, GIT_, HOME, XDG_CONFIG_HOME, PATH, proxy, CA or library variable)", false)
	case ch.glab && (ch.ghEnv || ch.glabEnv):
		return denial(p, glabEnvRule, "`glab` in a command that may change the project, host or token it acts with (a remote, set -a, or a GITLAB_, GL_, GLAB_, CI_, OAUTH_TOKEN, GIT_, HOME, XDG_CONFIG_HOME, PATH, proxy, CA or library variable)", false)
	case p.Source == Builtin:
		return Verdict{}
	case ch.unreadable != "":
		reason := "aries guard: this command cannot be read: " + ch.unreadable + " (unreadable).\nfix: " + unreadableFix + ".\n"
		if m == Headless {
			return Verdict{Answer: Deny, Rule: "unreadable", Reason: reason + refusedOnly}
		}
		return Verdict{Answer: Ask, Rule: "unreadable", Reason: reason + "Allow it only once you have read all of it."}
	case allowed && !ch.undecided && (!ch.loopSubst || !ch.readerRan):
		return Verdict{Answer: Allow}
	}
	return Verdict{}
}

// denial is a deny verdict on rule r, whose subject is what the reason
// says was not allowed. uncertain says the command matched the rule's
// words but an argument the rule reads is not known.
func denial(p *Policy, r Rule, subject string, uncertain bool) Verdict {
	where := Builtin
	if r.N > 0 {
		where = p.Source + ", " + r.ID()
	}
	fix := strings.TrimSuffix(r.Fix, ".")
	text := subject + " is not allowed here"
	if uncertain {
		text = subject + " cannot be ruled out: an argument is not known before the command runs"
		fix = "write the arguments out in the command; " + fix
	}
	return Verdict{Answer: Deny, Rule: r.ID(),
		Reason: "aries guard: " + text + " (" + where + ").\nfix: " + fix + ".\n" + refusedOnly}
}

// checker checks a script's simple commands, keeping the first denial
// and the first reason a part could not be read.
type checker struct {
	p          *Policy
	c          Call
	denied     *Verdict
	unreadable string
	// dirChanged says a cd came before: a relative path no longer names
	// what it did from the session's directory.
	dirChanged bool
	// ghAPI says a gh api call passed a deny rule as the porcelain it
	// stands for (ghapi.go); ghEnv that the command sets, exports or
	// reads into a GH_ or GIT_ variable, which could name another
	// repository or host for {owner}/{repo}.
	ghAPI, ghEnv bool
	// gh says the command runs gh, whose repository GH_REPO, GH_HOST and
	// the remotes change as they change gh api's {owner}/{repo}.
	gh bool
	// glab says the command runs glab, and glabEnv that it sets,
	// exports or reads into a variable that moves glab to another
	// host, project or token (glabVar).
	glab, glabEnv bool
	// push says the command runs git push, whose remote GIT_ variables
	// and a remote's change move as they move gh's (push.go).
	push bool
	// inSSH says a cd or pushd entered ~/.ssh, so a later relative
	// read is a read of that directory.
	inSSH bool
	// dirs are the directories the command may be in, for a recursive
	// read (aboveSSH) and a relative glob: the call's, and each a cd may
	// go to; "" is one not known.
	dirs []string
	// undecided says a reader was given a command substitution, and
	// loopSubst and readerRan that a for loop ran over one in a line
	// with a reader: what is read comes from a program's output, which
	// the guard does not see, so the policy gives no decision.
	undecided, loopSubst, readerRan bool
	// sshWord says a word names ~/.ssh or a process's environ, and
	// xargsReads that xargs runs a program that reads what it is given:
	// together, xargs may read that path from its input.
	sshWord, xargsReads bool
	// later says the command being checked is not the first of its
	// line: one before it may have changed the names its paths go
	// through (laterDotDot).
	later bool
	// stdin says the line, or one a shell it runs was given, may feed
	// a command's standard input (Script.Stdin).
	stdin bool
	// alone says the command being checked is the line's only one,
	// with its wrappers and the shells they run, in the foreground: no
	// other command of the line runs before, beside or after it.
	alone bool
	// gitPathList are gitPaths, once gitPathsRead.
	gitPathList  []string
	gitPathsRead bool
	// gitEnvDirs are the values of GIT_DIR and GIT_WORK_TREE set for the
	// command being checked, in front of it or by env, which a git init
	// or clone makes its repository in; gitEnvSet says an earlier command
	// in the line exported or set one, whose value the guard does not
	// follow (gitWrites).
	gitEnvDirs []Word
	gitEnvSet  bool
	// gitPathEnv says GIT_ICASE_PATHSPECS is set for the command being
	// checked, or earlier in the line: git's pathspecs then ignore case,
	// so the paths git rm or checkout change are not read (gitWorkPaths).
	gitPathEnv bool
	// refs are the variables each name a declare -n in the line may make
	// a nameref to; one not known has Known false (nameref.go).
	refs map[string][]ref
}

// gitEnvVar reports whether name is one of the variables that move
// where git init and clone make a repository.
func gitEnvVar(name string) bool {
	return name == "GIT_DIR" || name == "GIT_WORK_TREE"
}

// gitPathspecVar reports whether name is the variable that has git's
// pathspecs ignore case.
func gitPathspecVar(name string) bool {
	return name == "GIT_ICASE_PATHSPECS"
}

func (ch *checker) deny(v Verdict) {
	if ch.denied == nil {
		ch.denied = &v
	}
}

func (ch *checker) unread(why string) {
	if ch.unreadable == "" {
		ch.unreadable = why
	}
}

// command checks one simple command and reports whether every part of
// it is allowed.
func (ch *checker) command(cmd Command) bool {
	ch.secretArgs(cmd)
	ok := true
	for _, r := range cmd.Redirs {
		if r.Write && !ch.writes(r.Target) {
			ok = false
		}
	}
	for _, a := range cmd.Assigns {
		if !ch.assign(a) {
			ok = false
		}
	}
	// GIT_DIR or GIT_WORK_TREE in front of a command is the command's
	// (gitWrites reads it, through wrappers); with no command, it is the
	// shell's for the rest of the line.
	saved, savedPath := ch.gitEnvDirs, ch.gitPathEnv
	defer func() { ch.gitEnvDirs = saved }()
	for _, a := range cmd.Assigns {
		if gitPathspecVar(a.Name) {
			ch.gitPathEnv = true
			if len(cmd.Words) > 0 {
				defer func() { ch.gitPathEnv = savedPath }()
			}
		}
		if gitEnvVar(a.Name) {
			if len(cmd.Words) == 0 {
				ch.gitEnvSet = true
			}
			ch.gitEnvDirs = append(slices.Clip(ch.gitEnvDirs), a.Value)
		}
	}
	return ch.words(cmd.Words, false, 0) && ok
}

// assign checks NAME=value against the policy's env: rules.
func (ch *checker) assign(a Assign) bool {
	ch.repoVar(a.Name)
	if ch.identity(a.Name, &a.Value, false) {
		return false
	}
	e, listed := ch.p.Env[a.Name]
	switch {
	case !listed:
		return false
	case e.Any:
		return true
	case a.Value.Known && ch.c.Getenv != nil && a.Value.Text == ch.c.Getenv(a.Name):
		return true
	}
	ch.deny(Verdict{Answer: Deny, Rule: "env " + a.Name,
		Reason: "aries guard: setting `" + a.Name + "=…` in front of a command is not allowed here (" + ch.p.Source + ", env " + a.Name + ").\nfix: " +
			strings.TrimSuffix(e.Fix, ".") + ".\n" + refusedOnly})
	return false
}

// writes checks a file a command writes, and reports whether writing it
// is allowed: a file in the repository no rule denies, or a device that
// is not a file.
func (ch *checker) writes(target Word) bool {
	if ch.sshWrite(target, verbWrite) || ch.poptWrite(target, verbWrite) || ch.ghConfigWrite(target, verbWrite, false) {
		return false
	}
	if !target.Known {
		ch.unread("a file it writes is not known before it runs")
		return false
	}
	t := target.Text
	switch t {
	case "/dev/null", "/dev/stdout", "/dev/stderr":
		return true
	}
	if !filepath.IsAbs(t) && ch.dirChanged {
		ch.unread("it writes to a relative path after cd")
		return false
	}
	if ch.laterDotDot(t) {
		return false
	}
	abs := t
	if !filepath.IsAbs(abs) {
		abs = joinRaw(ch.c.Cwd, abs)
	}
	if r, pat, ok := ch.pathRule(abs); ok {
		ch.deny(denial(ch.p, r, pathSubject("writing", pat), false))
		return false
	}
	rel, inside := relTo(ch.c.Top, resolve(abs, 0))
	if inside && gitDir(rel) {
		ch.ghEnv = true // the remotes gh api's {owner}/{repo} reads
	}
	return inside
}

// The built-in path rules.
var (
	policyRule   = Rule{Paths: []string{File}, Fix: "the policy is the maintainer's: say what it needs in your handoff"}
	snapshotRule = Rule{Fix: "the guard's snapshot of the policy is not to be changed: say what it needs in your handoff"}
)

// pathRule finds the deny rule, if any, for writing the file at abs, and
// the pattern it matched.
func (ch *checker) pathRule(abs string) (Rule, string, bool) {
	if abs == "" {
		return Rule{}, "", false
	}
	// Resolved as the kernel does, never cleaned as text first: lnk/..
	// is wherever the link led, up one (physical).
	file, known := ch.physicalPath(abs)
	if !known {
		return unknownPath(file)
	}
	for _, d := range ch.c.Protected {
		d = resolve(filepath.Clean(d), 0)
		if within(d, file) {
			return snapshotRule, "the guard's snapshots", true
		}
	}
	if r, pat, ok := ch.topPathRule(ch.c.Top, file, true); ok {
		return r, pat, true
	}
	// The project's, from another repository: its rules are tested too,
	// never in place of Top's, except where the file is in a real linked
	// worktree of the project (projectExempt), whose own files the
	// project's anchored rules would otherwise all match. The policy file
	// is the project's whatever the nearer top.
	if pt := ch.projectTop(); pt != "" {
		if r, pat, ok := ch.topPathRule(pt, file, !ch.projectExempt(file)); ok {
			return r, pat, true
		}
	}
	// Built in, inside the checkout or out: git's configuration and the
	// git directories (push.go), ~/.ssh (sshwrite.go), popt's alias
	// files (popt.go) and gh's configuration directory (ghconfig.go).
	if ch.gitPathHit(file, false) {
		return gitPathRule, gitPathLabel, true
	}
	if sshFile(file) {
		return sshWriteRule, sshWriteLabel, true
	}
	if poptFile(file) {
		return poptRule, poptLabel, true
	}
	if ch.ghConfigFile(file) {
		return ghConfigRule, ghConfigLabel, true
	}
	return ch.gitUnderRule(file)
}

// gitUnderLabel names, in a denial, a .git made where it is refused.
const gitUnderLabel = "a .git in a directory that is, or holds, a denied path"

// gitUnderRule finds the rule, if any, that refuses a .git, a directory
// or a file, at or above file (its symlinks resolved): one whose
// directory a path rule denies or holds a denied path (holdsRule). A
// directory with a .git is a top of its own (Top), so a .git made in
// one would let a call from it be decided against that top; the
// project's rules still apply there (pathRule), but it is refused where
// it is made, whichever repository the call is in (ar-62hcgmxu).
func (ch *checker) gitUnderRule(file string) (Rule, string, bool) {
	for p := file; ; {
		d := filepath.Dir(p)
		if d == p {
			return Rule{}, "", false
		}
		if strings.EqualFold(filepath.Base(p), ".git") {
			r, _, ok := ch.pathRule(d)
			if !ok {
				r, _, ok = ch.holdsRule(d)
			}
			if ok {
				r.Fix = "make a repository only where its files may be written; " + r.Fix
				return r, gitUnderLabel, true
			}
		}
		p = d
	}
}

// topPathRule is pathRule's of the policy's path rules (when rules is
// true) and the policy file, for a file in the repository whose top is
// top, with the file's case ignored where the file system ignores it.
func (ch *checker) topPathRule(top, file string, rules bool) (Rule, string, bool) {
	rel, in := relTo(top, file)
	if !in && foldCase {
		rel = relFold(top, file)
		in = rel != ""
	}
	if !in {
		return Rule{}, "", false
	}
	if rules {
		for _, r := range ch.p.Deny {
			for _, pat := range r.Paths {
				if matchPath(pat, rel) || foldCase && matchPath(strings.ToLower(pat), strings.ToLower(rel)) {
					return r, pat, true
				}
			}
		}
	}
	if rel == File || foldCase && strings.EqualFold(rel, File) {
		return policyRule, File, true
	}
	return Rule{}, "", false
}

// projectTop is the call's ProjectTop when it is another top than Top's.
func (ch *checker) projectTop() string {
	if pt := ch.c.ProjectTop; pt != "" && pt != ch.c.Top {
		return pt
	}
	return ""
}

// projectExempt reports whether a path is the call's own repository's
// alone and not also the project's: it is in Top, Top is in the
// project's top, and Top is a real linked worktree of the project
// (linkedWorktree). Any other nested .git, a directory or a file, is no
// exemption: it is only a name a command could make.
func (ch *checker) projectExempt(p string) bool {
	pt := ch.projectTop()
	return pt != "" && ch.c.Top != "" && within(ch.c.Top, p) && within(pt, ch.c.Top) && linkedWorktree(pt, ch.c.Top)
}

// linkedWorktree reports whether wt is a linked worktree of the
// repository whose top is top, as `git worktree add` makes one: wt/.git
// is a file whose gitdir is top's common git directory's
// worktrees/NAME, and that entry's gitdir file names wt/.git back.
// Paths are compared by the files they reach (os.SameFile), never by
// their text, so links and case do not matter.
func linkedWorktree(top, wt string) bool {
	g, ok := pathIn(filepath.Join(wt, ".git"), "gitdir:")
	if !ok {
		return false
	}
	common, ok := commonDir(top)
	if !ok || !sameFile(filepath.Dir(g), filepath.Join(common, "worktrees")) {
		return false
	}
	back, ok := pathIn(filepath.Join(g, "gitdir"), "")
	return ok && sameFile(back, filepath.Join(wt, ".git"))
}

// pathIn reads the path a git file holds after prefix ("gitdir:" for a
// .git file, "" for a git directory's gitdir or commondir), relative to
// the file's directory where it is not absolute; false when f is not a
// regular file or does not start with prefix.
func pathIn(f, prefix string) (string, bool) {
	fi, err := os.Lstat(f)
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	b, err := os.ReadFile(f) //nolint:gosec // a git file, read, never run
	if err != nil {
		return "", false
	}
	d, ok := strings.CutPrefix(strings.TrimSpace(string(b)), prefix)
	d = strings.TrimSpace(d)
	if !ok || d == "" {
		return "", false
	}
	if !filepath.IsAbs(d) {
		d = filepath.Join(filepath.Dir(f), d)
	}
	return filepath.Clean(d), true
}

// commonDir is the common git directory of the repository whose top is
// top: its .git directory, or for a linked worktree the directory its
// git directory's commondir names.
func commonDir(top string) (string, bool) {
	dot := filepath.Join(top, ".git")
	fi, err := os.Lstat(dot)
	switch {
	case err != nil:
		return "", false
	case fi.IsDir():
		return dot, true
	}
	g, ok := pathIn(dot, "gitdir:")
	if !ok {
		return "", false
	}
	if c, ok := pathIn(filepath.Join(g, "commondir"), ""); ok {
		return c, true
	}
	return g, true
}

// sameFile reports whether two paths reach the same file.
func sameFile(a, b string) bool {
	fa, err := os.Stat(a) //nolint:gosec // only compared, never opened
	if err != nil {
		return false
	}
	fb, err := os.Stat(b) //nolint:gosec // only compared, never opened
	return err == nil && os.SameFile(fa, fb)
}

// ghRepoVar reports whether a variable's name could change the
// repository gh api's {owner}/{repo} names: GH_ and GIT_ variables, and
// those that move gh's and git's configuration or the programs found.
func ghRepoVar(name string) bool {
	switch name {
	case "HOME", "XDG_CONFIG_HOME", "PATH",
		// A proxy or a CA between git or gh and the forge (push.go).
		"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "CURL_CA_BUNDLE",
		// A library loaded into git or gh, or OpenSSL's configuration.
		"LD_PRELOAD", "LD_LIBRARY_PATH", "LD_AUDIT", "DYLD_INSERT_LIBRARIES", "DYLD_LIBRARY_PATH",
		"DYLD_FRAMEWORK_PATH", "OPENSSL_CONF", "OPENSSL_MODULES", "OPENSSL_ENGINES", "GCONV_PATH":
		return true
	}
	return strings.HasPrefix(name, "GH_") || strings.HasPrefix(name, "GIT_")
}

// repoVar notes a variable set, exported or read into that could move
// gh (ghRepoVar) or glab (glabVar) to another repository, host or token.
func (ch *checker) repoVar(name string) {
	if ghRepoVar(name) {
		ch.ghEnv = true
	}
	if glabVar(name) {
		ch.glabEnv = true
	}
}

// identityOf denies setting a variable that would override the git
// identity (identityVar), or that names a program git runs
// (gitProgram) or rsync runs (rsyncShellSet), built in whatever the
// policy says, and reports whether it did. value is what the variable
// is set to, nil where not known. uncertain says the command may not
// set the variable at all. identity (nameref.go) also follows a
// nameref.
func (ch *checker) identityOf(name string, value *Word, uncertain bool) bool {
	if ch.gitProgram(name, value) || ch.rsyncShellSet(name, value) {
		return true
	}
	n := strings.TrimSuffix(name, "+")
	if !identityVar(n) {
		return false
	}
	r := identityRule
	if strings.HasPrefix(n, "GIT_CONFIG") {
		r = gitConfigVarRule // configuration that could set any key
	}
	ch.deny(denial(ch.p, r, "setting `"+n+"`", uncertain))
	return true
}

// loops notes a for loop over a name that could change gh api's
// repository, and denies one over a name that would override the git
// identity.
func (ch *checker) loops(names []string) {
	for _, n := range names {
		ch.repoVar(n)
		ch.identity(n, nil, false)
	}
}

// ghRepoCommand notes a command that changes, in the same command line,
// the repository gh api's {owner}/{repo} names, or whose variables the
// guard does not follow: git remote; git config of remote.*, url.* or
// include*, or with an unknown key; git -c or --config-env of those;
// gh repo set-default; set -a (allexport); and a nameref (declare -n).
func (ch *checker) ghRepoCommand(name string, args []Word) {
	repoKey := func(w Word) bool {
		if !w.Known {
			return true
		}
		k := strings.ToLower(w.Text)
		return strings.HasPrefix(k, "remote.") || strings.HasPrefix(k, "url.") || strings.HasPrefix(k, "include")
	}
	switch name {
	case "git":
		withValue := ch.p.Options["git"]
		i := 0
		for ; i < len(args); i++ {
			a := args[i]
			if !a.Known {
				ch.ghEnv = true
				return
			}
			t := a.Text
			if !strings.HasPrefix(t, "-") {
				break
			}
			switch {
			case (t == "-c" || t == "--config-env") && i+1 < len(args):
				if repoKey(args[i+1]) {
					ch.ghEnv = true
				}
				i++
			case strings.HasPrefix(t, "-c") && len(t) > 2:
				if repoKey(Word{Text: t[2:], Known: true}) {
					ch.ghEnv = true
				}
			case strings.HasPrefix(t, "--config-env="):
				if repoKey(Word{Text: strings.TrimPrefix(t, "--config-env="), Known: true}) {
					ch.ghEnv = true
				}
			case takesValue(withValue, t):
				i++
			}
		}
		if i >= len(args) {
			return
		}
		switch args[i].Text {
		case "remote":
			ch.ghEnv = true
		case "config":
			// Any word may be the key: options take values (--file,
			// --default, --comment, --blob), and git 2.46 puts a verb
			// (set, unset) before it.
			for _, a := range args[i+1:] {
				if repoKey(a) {
					ch.ghEnv = true
				}
			}
		}
	case "gh":
		if len(args) >= 2 && args[0].Known && args[0].Text == "repo" && (!args[1].Known || args[1].Text == "set-default") {
			ch.ghEnv = true
		}
	case "set":
		for _, a := range args {
			t := a.Text
			if !a.Known || t == "allexport" || len(t) > 1 && (t[0] == '-' || t[0] == '+') && t[1] != '-' && strings.ContainsRune(t[1:], 'a') {
				ch.ghEnv = true
			}
		}
	case "declare", "typeset", "local":
		for _, a := range args {
			if a.Known && len(a.Text) > 1 && a.Text[0] == '-' && strings.ContainsRune(a.Text[1:], 'n') {
				ch.ghEnv = true
			}
		}
	}
}

// gitPath finds a .git path segment anywhere in an argument, after an
// = (dd of=) included: .git, x/.git, .git/config.
var gitPath = lazyregexp.New(`(^|[/=])\.git(/|$)`)

// gitDir reports whether a path from the repository's top is its .git
// or under it: the repository's configuration, which can hold a token
// (http.extraheader) and names its remotes.
func gitDir(rel string) bool {
	// In any case: macOS and Windows file systems ignore it, so .GIT is
	// the same directory.
	return strings.EqualFold(rel, ".git") || len(rel) > 4 && strings.EqualFold(rel[:5], ".git/")
}

// relTo is p's slash-separated path from top, when it is inside top.
func relTo(top, p string) (string, bool) {
	if top == "" {
		return "", false
	}
	rel, err := filepath.Rel(top, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// resolve is p with its symlinks resolved, as far as the file system
// holds them: a file not yet written is resolved through its directory.
func resolve(p string, depth int) string {
	if runtime.GOOS != "windows" && depth == 0 {
		r, _ := physical(p)
		return r
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	if depth > 40 {
		return p
	}
	if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if t, err := os.Readlink(p); err == nil {
			if !filepath.IsAbs(t) {
				t = filepath.Join(filepath.Dir(p), t)
			}
			return resolve(filepath.Clean(t), depth+1)
		}
	}
	dir := filepath.Dir(p)
	if dir == p {
		return p
	}
	return filepath.Join(resolve(dir, depth+1), filepath.Base(p))
}

// physical is the absolute path p as the kernel resolves it, one name
// at a time: a symlink is followed where it stands, and a .. after it
// goes up from where the link led, not from the link's own directory
// (`lnk/..` is not `.`, so p is never cleaned as text first). A name
// that does not exist is taken as it is written. known is false where
// the path passes through /proc or /dev/fd, which name the guard's own
// process rather than the shell's (/proc/self/cwd), where a .. follows
// a name that does not exist yet (an earlier command in the line could
// make it a link), or where it follows more than 40 links. Not used on
// Windows, whose paths resolve applies filepath.EvalSymlinks to.
func physical(p string) (string, bool) {
	if !filepath.IsAbs(p) {
		return filepath.Clean(p), true
	}
	rest := strings.Split(p, "/")
	cur := "/"
	links := 0
	missing := false // a name before this one does not exist yet
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			if missing {
				// What the name will be when the command runs (a link
				// an earlier command makes: ln -s /run q && cp x q/..)
				// is not known, so neither is where .. goes.
				return p, false
			}
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		if procPath(next) {
			return filepath.Join(append([]string{next}, rest...)...), false
		}
		fi, err := os.Lstat(next)
		if err != nil {
			missing = true
		}
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		if links++; links > 40 {
			return p, false
		}
		t, err := os.Readlink(next)
		if err != nil {
			return p, false
		}
		if filepath.IsAbs(t) {
			cur = "/"
		}
		rest = append(strings.Split(t, "/"), rest...)
	}
	return cur, true
}

// joinRaw joins a relative path to a directory without cleaning it:
// filepath.Join would take `lnk/..` out as text, which the kernel does
// not (physical).
func joinRaw(dir, rel string) string {
	return strings.TrimSuffix(dir, string(filepath.Separator)) + string(filepath.Separator) + rel
}

// pathSubject is what a denial of a path rule says was done: verb a
// file that matches the rule's pattern, or, for the built-in rules of
// git's files and /proc, what they protect.
func pathSubject(verb, pat string) string {
	if pat == sshWriteLabel {
		return sshWriteSubject(verb)
	}
	if pat == poptLabel {
		return poptSubject(verb)
	}
	if pat == ghConfigLabel {
		return ghConfigSubject(verb)
	}
	if pat == gitPathLabel || pat == procLabel || pat == dotdotLabel || pat == gitUnderLabel {
		return verb + " " + pat
	}
	return verb + " a file that matches `" + pat + "`"
}

// physicalPath is physical on Unix, and resolve's on Windows, where
// every path is known.
func (ch *checker) physicalPath(abs string) (string, bool) {
	if runtime.GOOS == "windows" {
		return resolve(filepath.Clean(abs), 1), true
	}
	return physical(abs)
}

// procRule is the built-in rule of a path written through /proc or
// /dev/fd, which name the guard's process, not the command's.
var procRule = Rule{Fix: "write to the file by its own path, not through /proc or /dev/fd"}

// procLabel is what such a denial says was written.
const procLabel = "a path through /proc or /dev/fd"

// dotdotRule is the built-in rule of a path physical cannot follow: a
// .. after a name that does not exist yet, which an earlier command in
// the line could make a link to anywhere, or more than 40 links.
var dotdotRule = Rule{Fix: "write the path without .. after a directory the command makes, or make the directory in a command of its own first"}

// dotdotLabel is what such a denial says was written.
const dotdotLabel = "a path with .. after a name that does not exist yet"

// laterDotDot denies a written path with a .. after a name it gives
// (d/.., not a leading ../) in a command that is not the first of its
// line, and reports whether it did: an earlier command could have
// made d a link since the guard looked (rm -r d && ln -s /run d && cp x
// d/../…), so where the .. goes is not known.
func (ch *checker) laterDotDot(p string) bool {
	if !ch.later {
		return false
	}
	named := false
	for _, name := range strings.Split(filepath.ToSlash(p), "/") {
		switch name {
		case "", ".":
		case "..":
			if named {
				ch.deny(denial(ch.p, dotdotRule, "writing "+dotdotLaterLabel, false))
				return true
			}
		default:
			named = true
		}
	}
	return false
}

// dotdotLaterLabel is what laterDotDot's denial says was written.
const dotdotLaterLabel = "a path with .. after a name, after another command in the same line"

// unknownPath is the rule and label of a path physical reported as not
// known, file being what it returned.
func unknownPath(file string) (Rule, string, bool) {
	if procPath(file) {
		return procRule, procLabel, true
	}
	return dotdotRule, dotdotLabel, true
}

// foldCase says the file system ignores case, as macOS's and Windows's
// do by default: .GIT/config is .git/config there.
var foldCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// within reports whether file is base or under it, in any case where
// the file system ignores it.
func within(base, file string) bool {
	if base == file {
		return true
	}
	if _, in := relTo(base, file); in {
		return true
	}
	return foldCase && relFold(base, file) != ""
}

// relFold is file's path from base compared without case, "" when it
// is not under base: relTo for a file system that ignores case.
func relFold(base, file string) string {
	if base == "" {
		return ""
	}
	b := strings.ToLower(filepath.Clean(base)) + string(filepath.Separator)
	if !strings.HasPrefix(strings.ToLower(file), b) {
		return ""
	}
	return filepath.ToSlash(file[len(b):])
}

// setsNothing reads a variable builtin's leading options. printOnly:
// declare, typeset or local with -p prints its names and sets none,
// even one written NAME=VALUE. unexport: export -n takes the export
// from its names, and sets only those written NAME=VALUE, which it does
// not export. An unknown word among the options says neither.
// (readonly -p still sets NAME=VALUE.)
func setsNothing(builtin string, args []Word) (printOnly, unexport bool) {
	for _, a := range args {
		if !a.Known {
			return false, false
		}
		if a.Text == "--" || len(a.Text) < 2 || a.Text[0] != '-' {
			break
		}
		switch builtin {
		case "declare", "typeset", "local":
			printOnly = printOnly || strings.Contains(a.Text[1:], "p")
		case "export":
			unexport = unexport || strings.Contains(a.Text[1:], "n")
		}
	}
	return printOnly, unexport
}

// printfVar reports whether printf's argument i names the variable it
// sets, or is the -v before it: -v is printf's one option, and only
// before its format (printf -- -v X and printf FMT -v X print -v). An
// unknown first word may be -v, so the word after it may be the name.
func printfVar(args []Word, i int) bool {
	if len(args) == 0 {
		return false
	}
	switch first := args[0].Text; {
	case !args[0].Known, first == "-v":
		return i <= 1
	case strings.HasPrefix(first, "-v"):
		return i == 0
	}
	return false
}

// procPath reports whether an absolute path is /proc's or /dev/fd's.
func procPath(p string) bool {
	return p == "/proc" || strings.HasPrefix(p, "/proc/") || p == "/dev/fd" || strings.HasPrefix(p, "/dev/fd/")
}

// words checks a command's words, the program first: the deny rules,
// then what a wrapper runs, then the allow rules. tail says unknown
// arguments follow the words (xargs, find -exec). It reports whether the
// command is allowed.
func (ch *checker) words(ws []Word, tail bool, depth int) bool {
	if len(ws) == 0 {
		return true
	}
	if depth > maxDepth {
		ch.unread("it is wrapped more than eight deep")
		return false
	}
	prog := ws[0]
	if !prog.Known {
		ch.unread("its program is named by a variable or a pattern")
		return false
	}
	name := glabName(ghName(path.Base(filepath.ToSlash(prog.Text))))
	args := ws[1:]
	switch name {
	case "eval", "source", ".":
		ch.secretProgram(name, args, tail) // the file source reads
		ch.unread(name + " runs text the guard cannot see")
		return false
	case "cd", "pushd", "popd":
		defer func() { ch.dirChanged = true }()
	case "export", "declare", "typeset", "readonly", "local", "read", "printf", "mapfile", "readarray", "getopts", "let":
		builtin := name
		printOnly, unexport := setsNothing(builtin, args)
		// declare -n NAME=VAR sets NAME to name VAR, and VAR not at all:
		// NAME is checked as itself, not followed (nameref.go).
		var mayRef, ref bool
		if builtin == "declare" || builtin == "typeset" || builtin == "local" {
			mayRef, ref = refFlags(args)
		}
		for i, a := range args {
			// printf -vNAME and read's -a NAME name the variable too.
			name, _, eq := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a.Text, "-v"), "-a"), "=")
			if !a.Known {
				ch.ghEnv = true
			}
			ch.repoVar(name)
			if printOnly || unexport && a.Known && !eq {
				continue
			}
			if builtin != "printf" || printfVar(args, i) {
				if !a.Known || gitEnvVar(name) {
					ch.gitEnvSet = true // a later git init or clone may make its repository there
				}
				if gitPathspecVar(name) {
					ch.gitPathEnv = true
				}
				// export NAME=VALUE gives its value; read, printf and the
				// rest set one not known here.
				var value *Word
				if _, v, eq := strings.Cut(a.Text, "="); eq && a.Known && builtin != "read" && builtin != "printf" && builtin != "let" {
					value = &Word{Text: v, Known: true}
				}
				// printf with an unknown first word sets the name only if
				// that word is -v.
				switch {
				case ref:
					ch.identityOf(name, nil, false)
				case mayRef:
					ch.identityOf(name, value, false)
				default:
					ch.identity(name, value, builtin == "printf" && !args[0].Known)
				}
			}
		}
	}
	ch.ghRepoCommand(name, args)
	ch.secretProgram(name, args, tail)
	for _, a := range args {
		if a.Known && gitPath.MatchString(a.Text) {
			ch.ghEnv = true // a program may write there: the remotes gh api reads
		}
	}
	var api ghAPICall
	if name == "gh" {
		api = ghAPI(args, tail)
		if api.ok() && ch.dirChanged {
			api.why = "after the directory changed in the same command"
		}
	}
	ch.denyRules(prog.Text, args, tail, api)
	// After the deny rules, so that a policy's own rule of a push (its
	// force, its refs) is the one a denial names.
	switch g := strings.TrimSuffix(strings.ToLower(name), ".exe"); {
	case g == "git":
		ch.gitPush(args, tail)
		ch.gitPrograms(args, tail)
		ch.gitPushConfig(args, tail)
		ch.gitWrites(args, tail)
	case g == "git-push" || g == "git-send-pack" || g == "git-http-push" || g == "git-subtree" || strings.HasPrefix(g, "git-remote-"):
		// git's own programs, run by their names (/usr/lib/git-core).
		ch.deny(denial(ch.p, pushRule, "`"+g+"`, run by its own name,", false))
	case strings.HasPrefix(g, "git-credential"):
		ch.deny(denial(ch.p, gitCredentialRule, "`"+g+"`", false))
	case g == "ssh" || g == "scp" || g == "sftp":
		ch.sshProgCommands(g, args, tail)
		ch.sshProgPrograms(g, args)
		ch.sshProgWrites(g, args)
		if g == "sftp" {
			ch.sftpBatch(args)
		}
	case g == "ssh-keygen":
		ch.sshKeygenWrites(args)
	case g == "rsync":
		ch.rsyncProg(args, tail)
	}
	if name == "gh" {
		ch.gh = true
		ch.ghRepoFlag(args)
	}
	if name == "glab" {
		ch.glab = true
		ch.glabRepoFlag(args)
	}
	files := ch.fileArgsOK(name, args, tail)
	if w, ok := ch.wrapper(name, prog.Text, args, tail, depth); ok {
		return w
	}
	ok := files && (ch.allowRules(prog.Text, args) || api.ok() && ch.allowRules(prog.Text, api.porcelain))
	if name == "find" {
		for _, inner := range findActions(args) {
			// -execdir and -okdir run in each file's directory: a
			// relative path in them names no file the guard knows.
			was := ch.dirChanged
			ch.dirChanged = was || inner.dir
			if !ch.words(inner.cmd, false, depth+1) {
				ok = false
			}
			ch.dirChanged = was
		}
	}
	return ok
}

// script checks a string a wrapper runs as a shell command.
func (ch *checker) script(src Word, depth int) bool {
	if !src.Known {
		ch.unread("the command a shell runs is not known before it runs")
		return false
	}
	if depth > maxDepth {
		ch.unread("it is wrapped more than eight deep")
		return false
	}
	s := Parse(src.Text)
	ch.secretParams(s.Params)
	ch.secretLoop(s.LoopWords)
	ch.loops(s.LoopNames)
	if s.Unreadable != "" {
		ch.unread(s.Unreadable)
	}
	ok := len(s.Commands) > 0 && s.Unreadable == ""
	outer, outerStdin, outerAlone := ch.later, ch.stdin, ch.alone
	ch.stdin = outerStdin || s.Stdin
	ch.alone = outerAlone && len(s.Commands) == 1 && !s.Background
	defer func() { ch.later, ch.stdin, ch.alone = outer, outerStdin, outerAlone }()
	for i, cmd := range s.Commands {
		ch.later = outer || i > 0
		ch.secretArgs(cmd)
		for _, r := range cmd.Redirs {
			if r.Write && !ch.writes(r.Target) {
				ok = false
			}
		}
		for _, a := range cmd.Assigns {
			if !ch.assign(a) {
				ok = false
			}
		}
		if !ch.words(cmd.Words, false, depth+1) {
			ok = false
		}
	}
	return ok
}

// progMatches reports whether a rule's program, rule, names the
// command's program, prog. For a deny rule (loose) a name matches any
// path ending in it, so /usr/bin/gh is gh; for an allow rule only the
// bare name does. A rule that names a path matches the program's path
// from the repository's top.
func (ch *checker) progMatches(rule, prog string, loose bool) bool {
	if strings.Contains(rule, "/") {
		if !strings.Contains(prog, "/") || (!loose && ch.dirChanged && !filepath.IsAbs(prog)) {
			return false
		}
		abs := prog
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(ch.c.Cwd, abs)
		}
		rel, ok := relTo(ch.c.Top, filepath.Clean(abs))
		if loose && path.Base(rule) == path.Base(filepath.ToSlash(prog)) {
			return true
		}
		return ok && rel == path.Clean(rule)
	}
	if loose {
		// In any case: a file system that ignores it runs GH as gh.
		return strings.EqualFold(path.Base(filepath.ToSlash(prog)), rule)
	}
	return prog == rule
}

// match is how a rule's words met a command's.
type match int

const (
	noMatch match = iota
	matched
	unsure // an argument the rule reads is not known
)

// matchWords matches a rule's words after the program against args,
// skipping the program's options (those in the policy's options: with
// their values) before each word that is not itself an option. It
// returns the arguments after the words.
func (ch *checker) matchWords(prog string, rule []string, args []Word, tail bool) (match, []Word) {
	// Options are listed by the program's name in lower case: a file
	// system that ignores case runs GIT as git, so `GIT -C . push -f` is
	// read as git's push.
	key := strings.ToLower(prog)
	withValue := ch.p.Options[key]
	if withValue == nil {
		withValue = builtinOptions[key]
	}
	i := 0
	for _, rw := range rule {
		if !strings.HasPrefix(rw, "-") {
			for i < len(args) && args[i].Known && strings.HasPrefix(args[i].Text, "-") && args[i].Text != "-" {
				// The built-in options too: a policy's list may lack one
				// (git --attr-source).
				if takesValue(withValue, args[i].Text) || takesValue(builtinOptions[key], args[i].Text) {
					i++
				}
				i++
			}
		}
		if i >= len(args) {
			if tail {
				return unsure, nil
			}
			return noMatch, nil
		}
		if !args[i].Known {
			return unsure, nil
		}
		if args[i].Text != rw {
			return noMatch, nil
		}
		i++
	}
	return matched, args[i:]
}

// takesValue reports whether opt is one of withValue written apart from
// its value: `-C dir`, not `-Cdir` or `--git-dir=x`.
func takesValue(withValue []string, opt string) bool {
	return slices.Contains(withValue, opt)
}

// denyRules checks a command against the deny rules. api is the command
// read as a gh api call: one the guard reads as a porcelain command
// passes a rule that denies gh api, and is checked as that command.
func (ch *checker) denyRules(prog string, args []Word, tail bool, api ghAPICall) {
	name := ghName(path.Base(filepath.ToSlash(prog)))
	if api.ok() {
		ch.ghAPI = true
		ch.denyRules(prog, api.porcelain, false, ghAPICall{})
	}
	for _, rules := range [][]Rule{ch.p.Deny, builtinDeny, builtinRuns} {
		for _, r := range rules {
			if len(r.Words) == 0 || !ch.progMatches(r.Words[0], prog, true) {
				continue
			}
			m, rest := ch.matchWords(name, r.Words[1:], args, tail)
			if m == matched && api.api && ghAPIRule(r) {
				if api.ok() {
					continue
				}
				subject := "`gh api` " + api.why
				if api.why == "" {
					subject = "`gh api`"
				}
				ch.deny(denial(ch.p, r, subject, api.unsure))
				return
			}
			if m == matched {
				switch {
				case len(r.Flags) > 0:
					m = flagsMatch(r, rest, tail)
				case len(r.Refs) > 0:
					m = refsMatch(r, rest, tail)
				case len(r.Config) > 0 && len(r.Words) == 1:
					m = ch.configMatch(r, args)
				case len(r.Config) > 0:
					m = configWriteMatch(r, rest, tail)
				}
			}
			if m != noMatch {
				ch.deny(denial(ch.p, r, ruleSubject(r), m == unsure))
				return
			}
		}
	}
}

// ruleSubject is what a denial says the rule refuses, in the rule's own
// words.
func ruleSubject(r Rule) string {
	s := "`" + strings.Join(r.Words, " ") + "`"
	switch {
	case len(r.Flags) > 0:
		s += " with " + strings.Join(r.Flags, ", ")
	case len(r.Refs) > 0:
		s += " to " + strings.Join(r.Refs, ", ")
	case len(r.Config) > 0 && len(r.Words) > 1:
		s += " of " + strings.Join(r.Config, ", ")
	case len(r.Config) > 0:
		s += " with -c " + strings.Join(r.Config, ", ")
	}
	return s
}

// flagValues are, per rule's words, the options whose value flagsMatch
// skips, so that a message is not read as a flag, nor an unknown one
// (git commit -m "$(cat <<'EOF' …)") as one that could be.
var flagValues = map[string][]string{
	"git commit": {"-m", "--message", "-F", "--file", "-c", "-C", "--reuse-message", "--reedit-message",
		"--fixup", "--squash", "--date", "--cleanup", "-t", "--template", "--trailer", "--pathspec-from-file"},
}

// flagOptional are, per rule's words, the short options whose value is
// optional: each takes the rest of its cluster as its value and never
// the next word, so it ends the cluster (in git commit -uno, no is -u's
// value).
var flagOptional = map[string][]string{
	"git commit": {"-u", "-S"},
}

// abbreviates reports whether name, a long option as written (before any
// =), is opt or an abbreviation of it as git's option parser and
// getopt_long take one: a prefix of at least one letter after the
// dashes. An ambiguous one, which the program refuses, matches each.
func abbreviates(name, opt string) bool {
	return name == opt || len(name) > 2 && strings.HasPrefix(name, "--") && strings.HasPrefix(opt, name)
}

// option reads one argument, t, against a rule's flags and the options
// that take a value apart from it. hit says t holds one of flags:
// exactly, as --flag=value, by an abbreviation (--auth, --no-ver,
// --mirr), or as a short flag in a cluster before the first letter
// that takes a value (-nm MSG holds -n; in -mn, n is -m's value) or
// may take one (optional: in -uno, no is -u's value). next says the
// word after t is a value: t is one of values, abbreviated or not, or a
// cluster whose last letter is the first that takes one.
func option(flags, values, optional []string, t string) (hit, next bool) {
	if slices.Contains(flags, t) {
		return true, false
	}
	if strings.HasPrefix(t, "--") {
		name, _, eq := strings.Cut(t, "=")
		for _, f := range flags {
			if strings.HasPrefix(f, "--") && abbreviates(name, f) {
				return true, false
			}
		}
		return false, !eq && slices.ContainsFunc(values, func(v string) bool { return strings.HasPrefix(v, "--") && abbreviates(name, v) })
	}
	if len(t) < 2 || t[0] != '-' {
		return false, false
	}
	for j := 1; j < len(t); j++ {
		c := "-" + t[j:j+1]
		if slices.Contains(flags, c) {
			return true, false
		}
		if slices.Contains(values, c) {
			return false, j == len(t)-1
		}
		if slices.Contains(optional, c) {
			return false, false
		}
	}
	return false, false
}

// flagsMatch reports whether rest holds one of the rule's flags, as
// option reads them, skipping the values of the options that take one
// (flagValues, flagOptional). For git push, a +refspec is --force. For
// a program that ends its options at -- (endsAtDashDash), what follows
// one, a pathspec or arguments xargs adds, is read only for a push's
// +refspec; a -- that is an option's value is skipped as a value first.
func flagsMatch(r Rule, rest []Word, tail bool) match {
	words := strings.Join(r.Words, " ")
	push := words == "git push" && slices.Contains(r.Flags, "--force")
	dashDash := len(r.Words) > 0 && slices.Contains(endsAtDashDash, path.Base(r.Words[0]))
	// aries parses its flags with Go's flag package, which takes a long
	// flag after one dash as after two: -hook is --hook, -force=x
	// --force=x.
	goFlags := len(r.Words) > 0 && path.Base(r.Words[0]) == "aries"
	m := noMatch
	ended := false // past the -- that ends the options
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if ended && !push {
			break
		}
		if !a.Known {
			m = unsure
			continue
		}
		t := a.Text
		if ended {
			// Only a +refspec forces after --.
			if strings.HasPrefix(t, "+") {
				return matched
			}
			continue
		}
		if dashDash && t == "--" {
			ended = true
			continue
		}
		if goFlags && len(t) > 2 && t[0] == '-' && t[1] != '-' {
			t = "-" + t
		}
		if push && strings.HasPrefix(t, "+") {
			return matched
		}
		hit, next := option(r.Flags, flagValues[words], flagOptional[words], t)
		if hit {
			return matched
		}
		// A value the shell could split is not one word: its fields
		// could hold a flag, so it is read as any other argument.
		if next && i+1 < len(rest) && !rest[i+1].Split {
			i++
		}
	}
	if tail && (!ended || push) {
		return unsure
	}
	return m
}

// endsAtDashDash are the programs whose rules' flags flagsMatch stops
// reading at --, because the program takes no option after it (git's
// parse_options). Any other program's arguments are read to the end, a
// denial too many where it honors -- too, rather than one too few where
// it does not.
var endsAtDashDash = []string{"git"}

// pushValues are git push's options that take a value apart from it.
var pushValues = []string{"-o", "--push-option", "--receive-pack", "--exec", "--repo"}

// refsMatch reports whether git push's arguments push to one of the
// rule's refs: a refspec whose destination is the ref, with or without
// refs/heads/ and +, or a deletion of it.
func refsMatch(r Rule, rest []Word, tail bool) match {
	m := noMatch
	repoSet := false
	positional := 0
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.Known {
			m = unsure
			positional++
			continue
		}
		t := a.Text
		if strings.HasPrefix(t, "-") && t != "-" {
			if strings.HasPrefix(t, "--repo") {
				repoSet = true
			}
			if slices.Contains(pushValues, t) {
				i++
			}
			continue
		}
		positional++
		if positional == 1 && !repoSet {
			continue // the repository
		}
		dst := strings.TrimPrefix(t, "+")
		if _, after, ok := strings.Cut(dst, ":"); ok {
			dst = after
		}
		dst = strings.TrimPrefix(dst, "refs/heads/")
		if slices.Contains(r.Refs, dst) {
			return matched
		}
	}
	if tail {
		return unsure
	}
	return m
}

// configMatch reports whether git's options before its subcommand set a
// config key the rule names (git -c alias.x=…), keys compared as git
// does, without case.
func (ch *checker) configMatch(r Rule, args []Word) match {
	withValue := ch.p.Options["git"]
	keyOf := func(w Word) (string, bool) {
		if !w.Known {
			return "", false
		}
		k, _, _ := strings.Cut(w.Text, "=")
		return strings.ToLower(k), true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			return unsure
		}
		t := a.Text
		if !strings.HasPrefix(t, "-") {
			return noMatch // the subcommand
		}
		var key string
		switch {
		case t == "-c" || t == "--config-env":
			if i+1 >= len(args) {
				return noMatch
			}
			k, ok := keyOf(args[i+1])
			if !ok {
				return unsure
			}
			key = k
			i++
		case strings.HasPrefix(t, "-c"):
			key, _ = keyOf(Word{Text: t[2:], Known: true})
		case strings.HasPrefix(t, "--config-env="):
			key, _ = keyOf(Word{Text: strings.TrimPrefix(t, "--config-env="), Known: true})
		case takesValue(withValue, t):
			i++
			continue
		default:
			continue
		}
		if configKey(r.Config, key) {
			return matched
		}
	}
	return noMatch
}

// configKey reports whether a git config key, in lower case, matches
// one of the patterns, compared without case: as path.Match does, or,
// for a pattern ending in * with no other wildcard, by its prefix, so
// that `include*` holds includeIf.gitdir:/x/.path, whose / path.Match's
// * does not cross.
func configKey(patterns []string, key string) bool {
	for _, pat := range patterns {
		pat = strings.ToLower(pat)
		if ok, _ := path.Match(pat, key); ok {
			return true
		}
		if pre, star := strings.CutSuffix(pat, "*"); star && !strings.ContainsAny(pre, `*?[\`) && strings.HasPrefix(key, pre) {
			return true
		}
	}
	return false
}

// git config's options, by what they make of the command: those that
// read, those that write, those that edit a file whole, those that take
// a value apart from it, and the rest, which change none of that (a
// scope, a type, the output's form). Its verbs (git 2.46) come first.
var (
	configReads  = []string{"--get", "--get-all", "--get-regexp", "--get-urlmatch", "--get-color", "--get-colorbool", "-l", "--list"}
	configWrites = []string{"--unset", "--unset-all", "--add", "--replace-all", "--rename-section", "--remove-section"}
	configEdits  = []string{"-e", "--edit"}
	configValues = []string{"-f", "--file", "--blob", "--default", "--comment", "--type", "--value", "--url"}
	configFlags  = []string{"--global", "--system", "--local", "--worktree", "--bool", "--int", "--bool-or-int",
		"--bool-or-str", "--path", "--expiry-date", "--no-type", "-z", "--null", "--name-only", "--show-names",
		"--show-origin", "--show-scope", "--includes", "--no-includes", "--fixed-value", "--all", "--regexp", "--append"}
	configVerbs = map[string]string{"get": "read", "list": "read", "set": "write", "unset": "write", "rename-section": "section", "remove-section": "section", "edit": "edit"}
)

// configOption is what a long option of git config, written out or
// abbreviated as git takes it, does: "edit", "write", "section" (a
// write of a section), "read", "value" (one that takes a value apart
// from it), "flag", or "" for one it does not know. An option written
// out is what it is; an abbreviation of several is taken as the one that
// writes the most, though git refuses it as ambiguous.
func configOption(t string) string {
	name, _, eq := strings.Cut(t, "=")
	kind := func(abbrev func(string) bool) string {
		switch {
		case slices.ContainsFunc(configEdits, abbrev):
			return "edit"
		case slices.ContainsFunc([]string{"--rename-section", "--remove-section"}, abbrev):
			return "section"
		case slices.ContainsFunc(configWrites, abbrev):
			return "write"
		case slices.ContainsFunc(configReads, abbrev):
			return "read"
		case slices.ContainsFunc(configValues, abbrev):
			if eq {
				return "flag" // its value is attached
			}
			return "value"
		case slices.ContainsFunc(configFlags, abbrev):
			return "flag"
		}
		return ""
	}
	if k := kind(func(o string) bool { return o == name }); k != "" {
		return k
	}
	if k := kind(func(o string) bool { return abbreviates(name, o) }); k != "" {
		return k
	}
	// --no-X, of an X that changes nothing (--no-show-names).
	if x, ok := strings.CutPrefix(name, "--no-"); ok && x != "" && configOption("--"+x) == "flag" {
		return "flag"
	}
	return ""
}

// configShort reads a cluster of git config's short options (-ze, -zl,
// -zf FILE): e edits, l reads, and f or t takes a value, the rest of
// the cluster or, as its last letter, the next word. It returns what
// configOption would, the most writing first, and next when the next
// word is a value.
func configShort(t string) (kind string, next bool) {
	for j := 1; j < len(t); j++ {
		switch t[j] {
		case 'e':
			return "edit", false
		case 'l':
			kind = "read"
		case 'f', 't':
			return kind, j == len(t)-1
		}
	}
	return kind, false
}

// configWriteMatch reports whether git config's arguments, rest, write a
// key the rule names: a set, an unset, an add, or a section renamed or
// removed (to or from the section of a key the rule names), in any scope
// or file. Reads (one key alone, --get, --list, the verbs get and list)
// do not match. Editing a file whole (--edit) matches, since what the
// editor writes is not known. An unknown word, or arguments xargs adds
// (tail), where a key or a write could be, is unsure.
func configWriteMatch(r Rule, rest []Word, tail bool) match {
	return configWriteFunc(func(k string) bool { return configKey(r.Config, k) },
		func(s string) bool { return configSection(r.Config, s) }, rest, tail)
}

// configWriteFunc is configWriteMatch with the keys and the sections
// written to matched by isKey and isSection.
func configWriteFunc(isKey, isSection func(string) bool, rest []Word, tail bool) match {
	var keys []Word
	read, write, section, unknown := false, false, false, tail
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.Known {
			unknown = true
			keys = append(keys, a)
			continue
		}
		t := a.Text
		if verb, ok := configVerbs[t]; ok && len(keys) == 0 && !read && !write {
			switch verb {
			case "read":
				read = true
			case "edit":
				return matched
			case "section":
				write, section = true, true
			default:
				write = true
			}
			continue
		}
		if t == "--" {
			keys = append(keys, rest[i+1:]...)
			break
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			keys = append(keys, a)
			continue
		}
		kind := configOption(t)
		if !strings.HasPrefix(t, "--") {
			var next bool
			kind, next = configShort(t)
			if next {
				kind = "value"
			} else if kind == "" {
				kind = "flag"
			}
		}
		switch kind {
		case "edit":
			return matched
		case "section":
			write, section = true, true
		case "write":
			write = true
		case "read":
			read = true
		case "value":
			i++
		case "flag":
		default:
			// An option it does not know could write; a short one is
			// taken to change nothing, as before.
			if strings.HasPrefix(t, "--") {
				unknown = true
			}
		}
	}
	if !write && (read || len(keys) < 2 && !unknown) {
		return noMatch
	}
	for _, k := range keys {
		if !k.Known {
			unknown = true
			continue
		}
		key := strings.ToLower(k.Text)
		if isKey(key) || section && isSection(key) {
			return matched
		}
	}
	if unknown {
		return unsure
	}
	return noMatch
}

// configSection reports whether a section's name holds keys a pattern
// names: user for user.*, commit for commit.gpgsign.
func configSection(patterns []string, section string) bool {
	for _, pat := range patterns {
		if s, _, _ := strings.Cut(strings.ToLower(pat), "."); s == section {
			return true
		}
	}
	return configKey(patterns, section+".x")
}

// allowRules reports whether an allow rule's words match the command.
func (ch *checker) allowRules(prog string, args []Word) bool {
	name := path.Base(filepath.ToSlash(prog))
	for _, r := range ch.p.Allow {
		if !ch.progMatches(r[0], prog, false) {
			continue
		}
		if m, _ := ch.matchWords(name, r[1:], args, false); m == matched {
			return true
		}
	}
	return false
}

// findAction is a command find's -exec, -execdir, -ok or -okdir runs;
// dir says it runs in each file's directory (-execdir, -okdir).
type findAction struct {
	cmd []Word
	dir bool
}

// findActions are the commands find runs, each up to its ; or +, with a
// word holding {} unknown, since GNU find puts the file's name there
// inside a word too ({}.bak).
func findActions(args []Word) []findAction {
	var out []findAction
	for i := 0; i < len(args); i++ {
		if !args[i].Known || !slices.Contains([]string{"-exec", "-execdir", "-ok", "-okdir"}, args[i].Text) {
			continue
		}
		a := findAction{dir: strings.HasSuffix(args[i].Text, "dir")}
		for i++; i < len(args); i++ {
			if args[i].Known && (args[i].Text == ";" || args[i].Text == "+") {
				break
			}
			if args[i].Known && strings.Contains(args[i].Text, "{}") {
				a.cmd = append(a.cmd, Word{Text: args[i].Text})
				continue
			}
			a.cmd = append(a.cmd, args[i])
		}
		out = append(out, a)
	}
	return out
}
