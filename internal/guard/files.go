package guard

import (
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
// GNU coreutils' and sed's options; BSD's are a subset for what is read
// here. Every other program's arguments are not read as files, which
// leaves a read of a protected path (cat, diff, grep) alone.
var filePrograms = map[string]fileSpec{
	"cp":       {short: "St", long: []string{"--suffix", "--target-directory", "--sparse", "--no-preserve"}},
	"mv":       {short: "St", long: []string{"--suffix", "--target-directory"}},
	"install":  {short: "gmoSt", long: []string{"--group", "--mode", "--owner", "--suffix", "--target-directory", "--strip-program"}},
	"ln":       {short: "St", long: []string{"--suffix", "--target-directory"}},
	"rm":       {},
	"rmdir":    {},
	"unlink":   {},
	"shred":    {short: "ns", long: []string{"--iterations", "--size", "--random-source"}},
	"touch":    {short: "drt", long: []string{"--date", "--reference", "--time"}},
	"truncate": {short: "rs", long: []string{"--reference", "--size"}},
	"tee":      {},
	"chmod":    {long: []string{"--reference"}},
	"chown":    {long: []string{"--reference", "--from"}},
	"chgrp":    {long: []string{"--reference"}},
	"sed":      {short: "efl", long: []string{"--expression", "--file", "--line-length"}, attached: "i"},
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
	spec, ok := filePrograms[name]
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
		if !a.has("-i", "--in-place") {
			return nil, ""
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
	}
	return ts, why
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
	dir, intoDir := a.value("-t", "--target-directory")
	switch {
	case intoDir:
		dest = dir
	case len(ops) >= 2:
		dest, srcs = ops[len(ops)-1], ops[:len(ops)-1]
	case len(ops) == 1:
		// ln x: a link named as x's last element, here.
		dest = Word{Text: ".", Known: true}
	default:
		return nil
	}
	ts = append(ts, fileTarget{w: dest, verb: verb, holds: tree && a.has("-T", "--no-target-directory")})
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
		if s.Known && dest.Known {
			under = Word{Text: filepath.Join(dest.Text, filepath.Base(s.Text)), Known: true}
		}
		ts = append(ts, fileTarget{w: under, verb: verb, holds: tree})
	}
	return ts
}

// findTargets are what find's -delete removes, its starting points and
// all under them, and the files -fprint, -fprint0, -fprintf and -fls
// write. -exec and the like are read as commands of their own.
func findTargets(args []Word) []fileTarget {
	var starts, ts []fileTarget
	exprs := false
	del := false
	for i := 0; i < len(args); i++ {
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
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(ch.c.Cwd, abs)
	}
	if r, pat, ok := ch.pathRule(abs); ok {
		ch.deny(denial(ch.p, r, t.verb+" a file that matches `"+pat+"`", false))
		return false
	}
	if t.holds {
		if r, pat, ok := ch.holdsRule(abs); ok {
			r.Fix = "name the other files in it instead; " + r.Fix
			ch.deny(denial(ch.p, r, t.verb+" a directory that holds `"+pat+"`", false))
			return false
		}
	}
	rel, inside := relTo(ch.c.Top, resolve(abs, 0))
	if inside && gitDir(rel) {
		ch.ghEnv = true // the remotes gh api's {owner}/{repo} reads
	}
	return inside
}

// holdsRule finds the rule, if any, that protects a path under the
// directory abs: a protected directory or file, the policy file, or a
// path rule anchored at the repository's top, by its leading words
// without a wildcard. A rule that is not anchored (`.mcp.json`) can
// match under any directory, and is held to the path itself alone.
func (ch *checker) holdsRule(abs string) (Rule, string, bool) {
	dir := resolve(filepath.Clean(abs), 0)
	for _, d := range ch.c.Protected {
		d = resolve(filepath.Clean(d), 0)
		if _, in := relTo(dir, d); in {
			return snapshotRule, "the guard's snapshots", true
		}
	}
	if ch.c.Top == "" {
		return Rule{}, "", false
	}
	rel, in := relTo(ch.c.Top, dir)
	if !in {
		// The top itself, or a directory above it, holds every path.
		if dir != ch.c.Top {
			if _, above := relTo(dir, ch.c.Top); !above {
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
