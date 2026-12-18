package guard

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

// What a program does to a file its arguments name (docs/design/guard.md
// §14, As built for file arguments). A denial says which.
const (
	verbWrite  = "writing"
	verbRemove = "removing"
	verbMove   = "moving"
	verbLink   = "linking"
	verbMode   = "changing the mode or owner of"
)

// fileSpec is how a program's arguments name the files it changes: the
// short options that take a value (written apart or attached), the long
// ones that take one (after = or apart, abbreviated as getopt_long
// takes them), and short ones whose value is attached alone and is the
// rest of the cluster (sed -i.bak).
type fileSpec struct {
	short    string
	long     []string
	attached string
}

// filePrograms are the programs whose file arguments the guard reads,
// with GNU coreutils' and sed's options, and BSD sed's -I. An option
// that BSD's tools have and GNU's do not is not read. Every other
// program's arguments are not read as files, which leaves a read of a
// protected path (cat, diff, grep) alone.
//
// It is an array, not a map, so that it costs nothing as aries starts
// (cmd/aries's TestInitAllocations); fileProgram looks a name up in it.
var filePrograms = [...]struct {
	name string
	spec fileSpec
}{
	{"cp", fileSpec{short: "St", long: []string{"--suffix", "--target-directory", "--sparse", "--no-preserve"}}},
	{"mv", fileSpec{short: "St", long: []string{"--suffix", "--target-directory"}}},
	{"install", fileSpec{short: "gmoSt", long: []string{"--group", "--mode", "--owner", "--suffix", "--target-directory", "--strip-program"}}},
	{"ln", fileSpec{short: "St", long: []string{"--suffix", "--target-directory"}}},
	{"rm", fileSpec{}},
	{"rmdir", fileSpec{}},
	{"unlink", fileSpec{}},
	{"shred", fileSpec{short: "ns", long: []string{"--iterations", "--size", "--random-source"}}},
	{"touch", fileSpec{short: "drt", long: []string{"--date", "--reference", "--time"}}},
	{"truncate", fileSpec{short: "rs", long: []string{"--reference", "--size"}}},
	{"tee", fileSpec{}},
	{"chmod", fileSpec{long: []string{"--reference"}}},
	{"chown", fileSpec{long: []string{"--reference", "--from"}}},
	{"chgrp", fileSpec{long: []string{"--reference"}}},
	{"sed", fileSpec{short: "efl", long: []string{"--expression", "--file", "--line-length"}, attached: "iI"}},
	{"mkdir", fileSpec{short: "m", long: []string{"--mode"}}},
}

// fileProgram is name's entry in filePrograms.
func fileProgram(name string) (fileSpec, bool) {
	for _, p := range filePrograms {
		if p.name == name {
			return p.spec, true
		}
	}
	return fileSpec{}, false
}

// fileArgs is a program's arguments as fileSpec reads them.
type fileArgs struct {
	opts     []opt
	operands []Word
	// unknown says a word was not known: it could be an option that
	// moves the target (-t DIR) as well as a file.
	unknown bool
}

// has reports whether an option was given: a short one by its letter
// (-r), a long one written out or abbreviated.
func (a fileArgs) has(names ...string) bool {
	_, ok := a.value(names...)
	return ok
}

// value is the value of the last of the options given.
func (a fileArgs) value(names ...string) (Word, bool) {
	var w Word
	found := false
	for _, o := range a.opts {
		for _, n := range names {
			if o.name == n || strings.HasPrefix(n, "--") && abbreviates(o.name, n) {
				w, found = o.value, true
			}
		}
	}
	return w, found
}

// split reads args by the spec. A cluster of short options is read
// letter by letter, a letter that takes a value ending it. chmod's mode
// may look like an option (-w); modeFlags, when set, are the letters of
// its options, and a word with any other letter is an operand.
func (s fileSpec) split(args []Word, modeFlags string) fileArgs {
	var a fileArgs
	for i := 0; i < len(args); i++ {
		w := args[i]
		if !w.Known {
			a.unknown = true
			a.operands = append(a.operands, w)
			continue
		}
		t := w.Text
		switch {
		case t == "--":
			for _, r := range args[i+1:] {
				if !r.Known {
					a.unknown = true
				}
			}
			a.operands = append(a.operands, args[i+1:]...)
			return a
		case strings.HasPrefix(t, "--"):
			name, val, eq := strings.Cut(t, "=")
			o := opt{name: name, value: Word{Text: val, Known: true}}
			takes := false
			for _, l := range s.long {
				if abbreviates(name, l) {
					takes = true
				}
			}
			if takes && !eq {
				if i+1 < len(args) {
					i++
					o.value = args[i]
				} else {
					o.value = Word{}
				}
			}
			a.opts = append(a.opts, o)
		case len(t) > 1 && t[0] == '-' && (modeFlags == "" || strings.Trim(t[1:], modeFlags) == ""):
			for j := 1; j < len(t); j++ {
				c := t[j : j+1]
				if strings.Contains(s.attached, c) {
					a.opts = append(a.opts, opt{name: "-" + c, value: Word{Text: t[j+1:], Known: true}})
					break
				}
				if strings.Contains(s.short, c) {
					o := opt{name: "-" + c, value: Word{Text: t[j+1:], Known: true}}
					if j == len(t)-1 {
						o.value = Word{}
						if i+1 < len(args) {
							i++
							o.value = args[i]
						}
					}
					a.opts = append(a.opts, o)
					break
				}
				a.opts = append(a.opts, opt{name: "-" + c})
			}
		default:
			a.operands = append(a.operands, w)
		}
	}
	return a
}

// fileTarget is one file a command changes, and how: holds says a
// directory that holds a protected path is changed with it (a removal,
// a move, a recursive copy into it).
type fileTarget struct {
	w     Word
	verb  string
	holds bool
	// intoDir says a directory that exists and holds files is changed
	// only under it: the destination of cp, mv or ln, which a tree
	// replaces only when it is new (or empty).
	intoDir bool
	// names says a directory receives names not known before the command
	// runs (an archive's, a source's contents): it is denied where a path
	// rule denies a name in it, and where it is a home or holds popt's
	// alias files (writers.go). A directory that only holds a protected
	// path deeper down (the repository's top, which holds .git) is not.
	names bool
}

// fileTargets are the files a program's arguments say it changes. why
// is set when the program changes files the guard cannot name: its
// arguments come later (xargs, find -exec) or are not known.
func fileTargets(name string, args []Word, tail bool) (ts []fileTarget, why string) {
	if name == "dd" {
		for _, a := range args {
			switch {
			case !a.Known:
				why = "a file it writes is not known before it runs"
			case strings.HasPrefix(a.Text, "of="):
				ts = append(ts, fileTarget{w: Word{Text: strings.TrimPrefix(a.Text, "of="), Known: true}, verb: verbWrite})
			}
		}
		if tail {
			why = "the files it writes are not known before it runs"
		}
		return ts, why
	}
	if name == "find" {
		return findTargets(args), ""
	}
	if ts, why, ok := writerTargets(name, args, tail); ok {
		return ts, why
	}
	spec, ok := fileProgram(name)
	if !ok {
		return nil, ""
	}
	modeFlags := ""
	if name == "chmod" {
		modeFlags = "cfvR"
	}
	a := spec.split(args, modeFlags)
	if a.unknown {
		why = "a file it changes is not known before it runs"
	}
	if tail {
		why = "the files it changes are not known before it runs"
	}
	ops := a.operands
	each := func(verb string, holds bool, ws []Word) {
		for _, w := range ws {
			ts = append(ts, fileTarget{w: w, verb: verb, holds: holds})
		}
	}
	switch name {
	case "rm", "rmdir", "unlink", "shred":
		each(verbRemove, true, ops)
	case "touch", "truncate", "tee":
		each(verbWrite, false, ops)
	case "chmod", "chown", "chgrp":
		if !a.has("--reference") && len(ops) > 0 {
			ops = ops[1:] // the mode, or the owner
		}
		each(verbMode, true, ops)
	case "sed":
		why = sedWhy(a, tail)
		if !a.has("-i", "-I", "--in-place") {
			return nil, why
		}
		if !a.has("-e", "-f", "--expression", "--file") && len(ops) > 0 {
			ops = ops[1:] // the script
		}
		each(verbWrite, false, ops)
	case "install":
		if a.has("-d", "--directory") {
			each(verbWrite, false, ops)
			break
		}
		ts = append(ts, copyTargets(a, verbWrite, "", false, false)...)
	case "cp":
		srcVerb := ""
		if a.has("-l", "-s", "--link", "--symbolic-link") {
			srcVerb = verbLink
		}
		ts = append(ts, copyTargets(a, verbWrite, srcVerb, a.has("-r", "-R", "-a", "--recursive", "--archive"), a.has("-s", "--symbolic-link"))...)
	case "mv":
		ts = append(ts, copyTargets(a, verbMove, verbMove, true, false)...)
	case "ln":
		ts = append(ts, copyTargets(a, verbWrite, verbLink, false, a.has("-s", "--symbolic"))...)
	case "mkdir":
		// Only a directory with a .git in its path: a .git made where
		// it is refused (gitUnderRule). Any other is not read. A word
		// not known is not read either, as before mkdir was read at
		// all, unless it could name a .git: one the shell may split (a
		// brace list, a glob, an unquoted expansion), one holding a
		// command substitution, or one that says git. Operands that come
		// later (xargs) keep tail's reason.
		if !tail {
			why = ""
		}
		for _, w := range ops {
			switch {
			case w.Known:
				if gitPath.MatchString(strings.ToLower(w.Text)) {
					ts = append(ts, fileTarget{w: w, verb: verbWrite})
				}
			case mayNameGit(w):
				why = "a directory it makes is not known before it runs, and could be a .git"
			}
		}
	}
	return ts, why
}

// mayNameGit reports whether a word not known before the command runs
// could name a .git, by its path components after brace expansion: a
// component that is .git; a glob whose text says git (a glob matches
// names that exist, or stays as written); or an expansion fused with
// text in one component that could make .git (.g$(echo it), .${E}git).
// A component that is an expansion alone ($OUT/bin, build/$NAME) is not
// read, as a quoted parameter is not: its whole value is not known.
func mayNameGit(w Word) bool {
	s := w.pattern
	if s == "" {
		s = w.Text
	}
	alts := braceAlts(strings.ToLower(s), 64)
	if alts == nil {
		return true // too many to read
	}
	for _, a := range alts {
		for _, c := range strings.Split(filepath.ToSlash(a), "/") {
			if componentMayBeGit(c) {
				return true
			}
		}
	}
	return false
}

// componentMayBeGit reports whether one lowercase path component, with
// a NUL where each expansion is, could be .git (mayNameGit).
func componentMayBeGit(c string) bool {
	switch {
	case c == "":
		return false
	case strings.Trim(c, "\x00") == "":
		return false // an expansion alone
	case strings.IndexByte(c, 0) >= 0:
		var b strings.Builder
		for i := 0; i < len(c); i++ {
			switch c[i] {
			case 0:
				b.WriteByte('*')
			case '*', '?', '[', '\\':
				b.WriteByte('\\')
				b.WriteByte(c[i])
			default:
				b.WriteByte(c[i])
			}
		}
		ok, err := path.Match(b.String(), ".git")
		return ok || err != nil
	case strings.ContainsAny(c, "*?["):
		return strings.Contains(c, "git")
	}
	return c == ".git"
}

// braceAlts is s with its brace lists expanded ({a,b}), at most limit
// words; nil when there would be more. A brace with no comma at its top
// level is text.
func braceAlts(s string, limit int) []string {
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		depth, commas := 0, []int(nil)
		for j := i; j < len(s); j++ {
			switch s[j] {
			case '{':
				depth++
			case ',':
				if depth == 1 {
					commas = append(commas, j)
				}
			case '}':
				depth--
			}
			if depth == 0 {
				if len(commas) > 0 {
					var out []string
					parts := append(append([]int{i}, commas...), j)
					for k := 0; k+1 < len(parts); k++ {
						alt := s[:i] + s[parts[k]+1:parts[k+1]] + s[j+1:]
						more := braceAlts(alt, limit-len(out))
						if more == nil {
							return nil
						}
						out = append(out, more...)
						if len(out) > limit {
							return nil
						}
					}
					return out
				}
				break
			}
		}
	}
	return []string{s}
}

// copyTargets are what cp, mv, install and ln change: the destination,
// a source's path under it, and, for srcVerb, the sources themselves
// (a move removes them; a link makes another name for them, which a
// later write reaches). tree says a source's tree lands under its path
// in the destination, so that path holding a protected one is denied.
// symbolic says the links are symbolic: a relative source is read from
// the link's directory, the destination or the directory it is in.
func copyTargets(a fileArgs, verb, srcVerb string, tree, symbolic bool) []fileTarget {
	var ts []fileTarget
	ops := a.operands
	var dest Word
	srcs := ops
	dir, targetDir := a.value("-t", "--target-directory")
	switch {
	case targetDir:
		dest = dir
	case len(ops) >= 2:
		dest, srcs = ops[len(ops)-1], ops[:len(ops)-1]
	case len(ops) == 1:
		// ln x: a link named as x's last element, here.
		dest = Word{Text: ".", Known: true}
	default:
		return nil
	}
	// A tree, a move or a symbolic link becomes the destination when it
	// is not a directory already holding files (or with -T, whatever it
	// is), so a destination that holds a protected path's place is
	// denied: mv x .aries, with no .aries yet.
	tree = tree || symbolic
	ts = append(ts, fileTarget{w: dest, verb: verb, holds: tree && !targetDir,
		intoDir: !a.has("-T", "--no-target-directory")})
	for _, s := range srcs {
		if srcVerb != "" {
			ts = append(ts, fileTarget{w: s, verb: srcVerb, holds: true})
		}
		if symbolic && s.Known && dest.Known && !filepath.IsAbs(s.Text) {
			for _, d := range []string{dest.Text, filepath.Dir(dest.Text)} {
				ts = append(ts, fileTarget{w: Word{Text: filepath.Join(d, s.Text), Known: true}, verb: verbLink, holds: true})
			}
		}
		under := Word{}
		switch {
		case s.Known && dest.Known:
			under = Word{Text: filepath.Join(dest.Text, filepath.Base(s.Text)), Known: true}
		case s.Known:
			// A destination not known before it runs (~, "$HOME"): the
			// source's name under it is still known, which a rule on a
			// name reads (popt's .popt); the word stays not known.
			under = underWord(dest, filepath.Base(s.Text))
		}
		ts = append(ts, fileTarget{w: under, verb: verb, holds: tree})
	}
	return ts
}

// underWord is the word for base under dir, a word not known before
// the command runs: its text and pattern with /base after them, and its
// expansions.
func underWord(dir Word, base string) Word {
	pattern := dir.pattern
	if pattern == "" {
		pattern = dir.Text
	}
	return Word{
		Text:    strings.TrimSuffix(dir.Text, "/") + "/" + base,
		pattern: strings.TrimSuffix(pattern, "/") + "/" + base,
		Split:   dir.Split,
		param:   dir.param,
		params:  dir.params,
		uses:    dir.uses,
	}
}

// findTargets are what find's -delete removes, its starting points and
// all under them, and the files -fprint, -fprint0, -fprintf and -fls
// write. -exec and the like are read as commands of their own.
func findTargets(args []Word) []fileTarget {
	var starts, ts []fileTarget
	exprs := false
	del := false
	i := 0
	// The options before the starting points: -H, -L, -P, -D LIST, -OLEVEL.
	for ; i < len(args) && args[i].Known; i++ {
		t := args[i].Text
		if t == "-D" {
			i++
			continue
		}
		if t != "-H" && t != "-L" && t != "-P" && (!strings.HasPrefix(t, "-O") || len(t) <= 2) {
			break
		}
	}
	for ; i < len(args); i++ {
		a := args[i]
		t := a.Text
		if !exprs && a.Known && (strings.HasPrefix(t, "-") && t != "-" || t == "(" || t == "!") {
			exprs = true
		}
		if !exprs {
			starts = append(starts, fileTarget{w: a, verb: verbRemove, holds: true})
			continue
		}
		if !a.Known {
			continue
		}
		switch t {
		case "-delete":
			del = true
		case "-fprint", "-fprint0", "-fprintf", "-fls":
			if i+1 < len(args) {
				ts = append(ts, fileTarget{w: args[i+1], verb: verbWrite})
				i++
			}
		}
	}
	if del {
		if len(starts) == 0 {
			starts = append(starts, fileTarget{w: Word{Text: ".", Known: true}, verb: verbRemove, holds: true})
		}
		ts = append(ts, starts...)
	}
	return ts
}

// fileArgsOK checks the files a command's arguments change, and reports
// whether changing them is allowed, as writes does for a redirection.
func (ch *checker) fileArgsOK(name string, args []Word, tail bool) bool {
	ts, why := fileTargets(name, args, tail)
	ok := why == ""
	for _, t := range ts {
		if !ch.changes(t) {
			ok = false
		}
	}
	if why != "" {
		ch.unread(why)
	}
	return ok
}

// changes checks one file a command changes: denied when it is, is
// under, or (holds) is a directory holding a protected path; unreadable
// when it is not known, or relative after a cd; and allowed when it is
// in the repository, outside .git.
func (ch *checker) changes(t fileTarget) bool {
	if ch.sshWrite(t.w, t.verb) || ch.poptWrite(t.w, t.verb) || ch.ghConfigWrite(t.w, t.verb, t.holds) {
		return false
	}
	if (t.holds || t.names) && ch.sshHomeWord(t.w) {
		r := sshWriteRule
		r.Fix = "name the other files in it instead; " + r.Fix
		ch.deny(denial(ch.p, r, t.verb+" a directory that holds `"+sshWriteLabel+"`", true))
		return false
	}
	if !t.w.Known {
		ch.unread("a file it changes is not known before it runs")
		return false
	}
	p := t.w.Text
	switch p {
	case "/dev/null", "/dev/stdout", "/dev/stderr":
		if t.verb == verbWrite {
			return true
		}
	}
	if !filepath.IsAbs(p) && ch.dirChanged {
		ch.unread("it changes a relative path after cd")
		return false
	}
	if ch.laterDotDot(p) {
		return false
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = joinRaw(ch.c.Cwd, abs)
	}
	if r, pat, ok := ch.pathRule(abs); ok {
		ch.deny(denial(ch.p, r, pathSubject(t.verb, pat), false))
		return false
	}
	if t.names && !ch.receives(t, abs) {
		return false
	}
	if t.holds && (!t.intoDir || !filledDir(abs)) {
		if r, pat, ok := ch.holdsRule(abs); ok {
			r.Fix = "name the other files in it instead; " + r.Fix
			ch.deny(denial(ch.p, r, t.verb+" a directory that holds `"+pat+"`", false))
			return false
		}
	}
	if t.names {
		abs = joinRaw(abs, "x") // the names land in it: the top's are inside
	}
	rel, inside := relTo(ch.c.Top, resolve(abs, 0))
	if inside && gitDir(rel) {
		ch.ghEnv = true // the remotes gh api's {owner}/{repo} reads
	}
	return inside
}

// receives checks a directory, abs, that receives names not known
// before the command runs, and reports whether it may: not where a path
// rule denies a name in it (~/.ssh, /etc/popt.d, a policy's
// `.claude/**`), nor one below the top that holds a path a rule names
// (.aries), nor a home, which holds ~/.ssh and ~/.popt, nor a directory
// that holds /etc/popt (/, /etc).
func (ch *checker) receives(t fileTarget, abs string) bool {
	if r, pat, ok := ch.pathRule(joinRaw(abs, "x")); ok {
		ch.deny(denial(ch.p, r, pathSubject(t.verb, pat), false))
		return false
	}
	dir, known := ch.physicalPath(abs)
	if !known {
		return true // pathRule above has said why
	}
	// A directory below the top that holds a path a rule names, by its
	// leading words (.aries, which holds .aries/guard.yaml). The top
	// itself, which holds them all, is not refused (fileTarget.names).
	if _, below := relTo(ch.c.Top, dir); below {
		if r, pat, ok := ch.holdsPolicyRule(ch.c.Top, dir, true); ok {
			ch.deny(denial(ch.p, r, t.verb+" names not known into a directory that holds `"+pat+"`", false))
			return false
		}
	}
	switch {
	case ch.sshHome(dir):
		r := sshWriteRule
		r.Fix = "extract or copy into another directory; " + r.Fix
		ch.deny(denial(ch.p, r, t.verb+" names not known into a directory that holds `"+sshWriteLabel+"`", false))
		return false
	case poptFile(dir) || poptHolds(dir):
		r := poptRule
		r.Fix = "extract or copy into another directory; " + r.Fix
		ch.deny(denial(ch.p, r, t.verb+" names not known into a directory that holds "+poptLabel, false))
		return false
	}
	return true
}

// holdsRule finds the rule, if any, that protects a path under the
// directory abs: a protected directory or file, the policy file, or a
// path rule anchored at the repository's top, by its leading words
// without a wildcard. A rule that is not anchored (`.mcp.json`) can
// match under any directory, and is held to the path itself alone.
func (ch *checker) holdsRule(abs string) (Rule, string, bool) {
	dir, known := ch.physicalPath(abs)
	if !known {
		return unknownPath(dir)
	}
	for _, d := range ch.c.Protected {
		d = resolve(filepath.Clean(d), 0)
		if d != dir && within(dir, d) {
			return snapshotRule, "the guard's snapshots", true
		}
	}
	if r, pat, ok := ch.holdsPolicyRule(ch.c.Top, dir, true); ok {
		return r, pat, true
	}
	// The project's too, from another repository, as pathRule tests
	// them: not for a directory in a real linked worktree of the
	// project, but for its policy file.
	if pt := ch.projectTop(); pt != "" {
		if r, pat, ok := ch.holdsPolicyRule(pt, dir, !ch.projectExempt(dir)); ok {
			return r, pat, true
		}
	}
	// Built in, after the policy's rules so that theirs name a denial
	// first: git's configuration and the git directories (push.go).
	if ch.gitPathHit(dir, true) {
		return gitPathRule, gitPathLabel, true
	}
	if sshFile(dir) || ch.sshHome(dir) {
		return sshWriteRule, sshWriteLabel, true
	}
	if poptFile(dir) || poptHolds(dir) {
		return poptRule, poptLabel, true
	}
	if ch.ghConfigFile(dir) || ch.ghConfigHolds(dir) {
		return ghConfigRule, ghConfigLabel, true
	}
	return Rule{}, "", false
}

// holdsPolicyRule is holdsRule's of the policy's path rules and the
// policy file, for a directory dir with its symlinks resolved, in the
// repository whose top is top; the policy's path rules only when rules
// is true.
func (ch *checker) holdsPolicyRule(top, dir string, rules bool) (Rule, string, bool) {
	if top == "" {
		return Rule{}, "", false
	}
	rel, in := relTo(top, dir)
	if !in {
		// The top itself, or a directory above it, holds every path.
		if dir != top {
			if _, above := relTo(dir, top); !above {
				return Rule{}, "", false
			}
		}
		rel = ""
	}
	under := func(pat string) bool {
		pre, ok := anchoredPrefix(pat)
		return ok && (rel == "" || pre == rel || strings.HasPrefix(pre, rel+"/"))
	}
	for _, r := range ch.p.Deny {
		if !rules {
			break
		}
		for _, pat := range r.Paths {
			if under(pat) {
				return r, pat, true
			}
		}
	}
	if under(File) {
		return policyRule, File, true
	}
	return Rule{}, "", false
}

// anchoredPrefix is a path rule's leading words up to its first
// wildcard, when the rule is anchored at the repository's top, as
// matchPath reads one.
func anchoredPrefix(pat string) (string, bool) {
	if !strings.Contains(strings.TrimSuffix(pat, "/"), "/") {
		return "", false
	}
	var pre []string
	for _, seg := range strings.Split(strings.Trim(pat, "/"), "/") {
		if strings.ContainsAny(seg, `*?[\`) {
			break
		}
		pre = append(pre, seg)
	}
	return path.Join(pre...), true
}

// filledDir reports whether p is a directory with something in it,
// following links.
func filledDir(p string) bool {
	f, err := os.Open(p) //nolint:gosec // lists one name of a directory the command names; reads no file
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	names, _ := f.Readdirnames(1)
	return len(names) > 0
}

// sedWhy is why a sed command cannot be read, or "": a word it is given
// is not known (it could be -i, or a script), its script is read from a
// file, or a script may write a file or run a command (sedWrites).
// --sandbox, under which GNU sed refuses w, e and r, reads as safe.
func sedWhy(a fileArgs, tail bool) string {
	switch {
	case a.unknown || tail:
		return "a word sed is given is not known before it runs"
	case a.has("--sandbox"):
		return ""
	case a.has("-f", "--file"):
		return "sed reads its script from a file, which could write a file or run a command"
	}
	var scripts []Word
	for _, o := range a.opts {
		if o.name == "-e" || strings.HasPrefix(o.name, "--") && abbreviates(o.name, "--expression") {
			scripts = append(scripts, o.value)
		}
	}
	if len(scripts) == 0 && len(a.operands) > 0 {
		scripts = a.operands[:1]
	}
	for _, s := range scripts {
		if !s.Known || sedWrites(s.Text) {
			return "a sed script may write a file or run a command (w, W, e, or s with w or e)"
		}
	}
	return ""
}

// sedWrites reports whether a sed script may write a file or run a
// command: a w, W or e command, or an s command with the w or e flag.
// It reads the script's commands as GNU sed does, each after its
// addresses, skipping regular expressions, replacements, labels, text
// and the file r reads; anything it does not read as one of sed's
// commands counts as writing.
func sedWrites(s string) bool {
	i, n := 0, len(s)
	digits := func() {
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	blanks := func() {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
	}
	toEOL := func(stop string) {
		for i < n && s[i] != '\n' && !strings.ContainsRune(stop, rune(s[i])) {
			i++
		}
	}
	// delimited moves past text up to an unescaped d, and reports
	// whether it found one.
	delimited := func(d byte) bool {
		for i < n {
			switch s[i] {
			case '\\':
				i += 2
				continue
			case d:
				i++
				return true
			}
			i++
		}
		return false
	}
	addr := func() bool {
		switch {
		case i >= n:
		case s[i] >= '0' && s[i] <= '9':
			digits()
			if i < n && s[i] == '~' {
				i++
				digits()
			}
		case s[i] == '$':
			i++
		case s[i] == '/':
			i++
			if !delimited('/') {
				return false
			}
			for i < n && (s[i] == 'I' || s[i] == 'M') {
				i++
			}
		case s[i] == '\\':
			if i+1 >= n {
				return false
			}
			d := s[i+1]
			i += 2
			if !delimited(d) {
				return false
			}
			for i < n && (s[i] == 'I' || s[i] == 'M') {
				i++
			}
		}
		return true
	}
	for {
		for i < n && strings.ContainsRune(" \t\n;", rune(s[i])) {
			i++
		}
		if i >= n {
			return false
		}
		switch s[i] {
		case '#':
			toEOL("")
			continue
		case '}':
			i++
			continue
		}
		if !addr() {
			return true
		}
		blanks()
		if i < n && s[i] == ',' {
			i++
			blanks()
			if i < n && (s[i] == '+' || s[i] == '~') {
				i++
				digits()
			} else if !addr() {
				return true
			}
		}
		blanks()
		for i < n && s[i] == '!' {
			i++
			blanks()
		}
		if i >= n {
			return true
		}
		c := s[i]
		i++
		switch c {
		case '{':
			continue
		case 's', 'y':
			if i >= n || s[i] == '\\' || s[i] == '\n' {
				return true
			}
			d := s[i]
			i++
			for range 2 { // the regular expression, then the replacement
				if !delimited(d) {
					return true
				}
			}
			for c == 's' && i < n && !strings.ContainsRune(";\n}#", rune(s[i])) {
				switch {
				case strings.ContainsRune("gpiImM \t", rune(s[i])), s[i] >= '0' && s[i] <= '9':
					i++
				default:
					return true // w, e, or one it does not know
				}
			}
		case 'a', 'i', 'c':
			// Text to the end of the line; a backslash escapes a newline.
			for i < n && s[i] != '\n' {
				if s[i] == '\\' {
					i++
				}
				i++
			}
		case ':', 'b', 't', 'T', 'v':
			toEOL(";")
		case 'r', 'R':
			toEOL("")
		case 'q', 'Q', 'l', 'L':
			blanks()
			digits()
		case '=', 'd', 'D', 'g', 'G', 'h', 'H', 'n', 'N', 'p', 'P', 'x', 'z', 'F':
		default:
			return true // w, W, e, or a command it does not know
		}
		blanks()
		if i < n && !strings.ContainsRune(";\n}#", rune(s[i])) {
			return true
		}
	}
}
