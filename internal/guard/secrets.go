package guard

import (
	"path"
	"strings"
)

// The session's key is in the environment, so a command that expands
// ARIES_PRIVATE_KEY or AWX_ARIES_KEY_B64, dumps the environment, or
// reads ~/.ssh or /proc/*/environ is denied however the policy file
// reads (docs/design/guard.md, As built for the session key).
const secretFix = "the session's key stays in the environment: do not expand or print ARIES_PRIVATE_KEY or AWX_ARIES_KEY_B64, dump the environment, or read ~/.ssh or /proc/*/environ" //nolint:gosec // the variables' names, not a credential

// secretRule is the built-in rule of those denials.
var secretRule = Rule{Fix: secretFix}

// secretVar reports whether name is a variable that holds the session's
// key.
func secretVar(name string) bool {
	return name == "ARIES_PRIVATE_KEY" || name == "AWX_ARIES_KEY_B64"
}

// indirectParam is the name a word's params give an indirect expansion,
// ${!name}: the variable it expands is not known before it runs.
const indirectParam = "!"

// secretParam denies the expansion of a key variable, and an indirect
// one, which could be.
func (ch *checker) secretParam(n string) bool {
	switch {
	case secretVar(n):
		ch.deny(denial(ch.p, secretRule, "printing `"+n+"`", false))
	case n == indirectParam:
		ch.deny(denial(ch.p, secretRule, "printing a variable another names", true))
	default:
		return false
	}
	return true
}

// secretPath reports whether text names a file under ~/.ssh or a
// process's environ file. text is the source with quotes removed; a
// tilde and an expansion stay as written.
func secretPath(text string) bool {
	text = strings.ReplaceAll(text, "\\", "/")
	return procEnviron(text) || sshPath(text)
}

func procEnviron(text string) bool {
	return strings.HasSuffix(text, "/environ") && strings.Contains(text, "/proc/")
}

// sshPath compares without case: a file system that ignores it opens
// ~/.SSH as ~/.ssh.
func sshPath(text string) bool {
	text = strings.ToLower(text)
	if text == ".ssh" || strings.HasPrefix(text, ".ssh/") {
		return true
	}
	if strings.Contains(text, "/.ssh/") || strings.HasSuffix(text, "/.ssh") {
		return true
	}
	if strings.HasPrefix(text, "~") {
		i := strings.IndexByte(text, '/')
		if i < 0 {
			return false
		}
		rest := text[i+1:]
		return rest == ".ssh" || strings.HasPrefix(rest, ".ssh/")
	}
	return false
}

// secretPathWord is secretPath for a word, which, when it is not known
// before it runs, may be a glob or a brace list that names ~/.ssh or a
// process's environ.
func (ch *checker) secretPathWord(w Word) bool {
	_, _, hit := ch.pathHit(w)
	return hit
}

// pathHit reports whether w could name a file under ~/.ssh or a
// process's environ, with the denial's subject and whether it is one
// that cannot be ruled out.
func (ch *checker) pathHit(w Word) (subject string, uncertain, hit bool) {
	if secretPath(w.Text) {
		return secretPathSubject(w.Text), false, true
	}
	if w.Known {
		return "", false, false
	}
	return ch.globHit(w.Text)
}

// dotglob reports whether the command may make a glob match a name that
// starts with a dot (bash's dotglob or GLOBIGNORE, zsh's GLOB_DOTS). It
// looks for the names anywhere in the line, a comment or a commit
// message included: a false match only denies more.
func (ch *checker) dotglob() bool {
	c := strings.ReplaceAll(strings.ToLower(ch.c.Command), "_", "")
	return strings.Contains(c, "dotglob") || strings.Contains(c, "globdots") || strings.Contains(c, "globignore")
}

// maxBraceWords bounds the words a brace list expands to here; past it,
// a word is denied as one that cannot be read.
const maxBraceWords = 64

// globHit reports whether text, a word not known before it runs, read
// as a glob with brace lists and sequences, could name a path with a
// segment .ssh, or /proc/…/environ, compared without case. A relative
// glob is read from the directory the command is in, and a segment of
// it that is a glob counts only in the home directory or above it
// (atOrAboveHome), or where the directory is not known. A glob's *, ? or [
// matches a leading dot only when the segment starts with a dot or a
// bracket, or dotglob is set.
func (ch *checker) globHit(text string) (subject string, uncertain, hit bool) {
	words, ok := braces(strings.ReplaceAll(text, "\\", "/"))
	if !ok {
		return "a brace list of more than 64 words", true, true
	}
	dot := ch.dotglob()
	for _, w := range words {
		full, known, rel := w, true, !strings.HasPrefix(w, "/") && !strings.HasPrefix(w, "~")
		if rel {
			if ch.cwd == "" {
				known = false
			} else {
				full = ch.cwd + "/" + w
			}
		}
		if known {
			full = cleanPath(full)
		}
		comps := strings.Split(full, "/")
		for i, comp := range comps {
			if !couldMatch(comp, ".ssh", dot) {
				continue
			}
			if !rel || !known || !strings.ContainsAny(comp, "*?[") || atOrAboveHome(strings.Join(comps[:i], "/")) {
				return "reading `~/.ssh`", true, true
			}
		}
		if len(comps) >= 4 && comps[0] == "" && couldMatch(comps[1], "proc", true) &&
			couldMatch(comps[len(comps)-1], "environ", dot) {
			return "reading `/proc/*/environ`", true, true
		}
	}
	return "", false, false
}

// cleanPath is path.Clean for a path that may start with ~ or ~user; one
// that climbs above that directory is /.
func cleanPath(p string) string {
	if !strings.HasPrefix(p, "~") {
		return path.Clean(p)
	}
	head, rest, _ := strings.Cut(p, "/")
	rest = path.Clean(strings.TrimLeft(rest, "/"))
	switch {
	case rest == ".":
		return head
	case rest == ".." || strings.HasPrefix(rest, "../"):
		return "/"
	}
	return head + "/" + rest
}

// atOrAboveHome reports whether p, cleaned, could be a home directory or
// one that holds it: ~, ~user, /, /root, /home, /Users, or a directory
// directly in /home or /Users. A glob segment counts when it could match.
func atOrAboveHome(p string) bool {
	if p == "" || p == "/" || strings.HasPrefix(p, "~") && !strings.Contains(p, "/") {
		return true
	}
	if !strings.HasPrefix(p, "/") {
		return false
	}
	comps := strings.Split(strings.Trim(p, "/"), "/")
	homes := func(c string) bool { return couldMatch(c, "home", true) || couldMatch(c, "users", true) }
	switch len(comps) {
	case 1:
		return homes(comps[0]) || couldMatch(comps[0], "root", true)
	case 2:
		return homes(comps[0])
	}
	return false
}

// couldMatch reports whether pattern, a path segment read as a glob,
// could match name, without case.
func couldMatch(pattern, name string, dotglob bool) bool {
	pattern = strings.ToLower(pattern)
	if !strings.ContainsAny(pattern, "*?[") {
		return pattern == name
	}
	if strings.HasPrefix(name, ".") && !dotglob && pattern[0] != '.' && pattern[0] != '[' {
		return false
	}
	return globMatch(pattern, name)
}

// globMatch is the shell's pattern match of s by p: *, ?, and bracket
// expressions with ! or ^ for negation and ranges; a character class
// ([:alpha:]) is taken to match any character.
func globMatch(p, s string) bool {
	for p != "" {
		switch p[0] {
		case '*':
			p = strings.TrimLeft(p, "*")
			if p == "" {
				return true
			}
			for i := 0; i <= len(s); i++ {
				if globMatch(p, s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if s == "" {
				return false
			}
			p, s = p[1:], s[1:]
		case '[':
			if s == "" {
				return false
			}
			n, ok, m := bracket(p, s[0])
			if !ok {
				if s[0] != '[' {
					return false
				}
				p, s = p[1:], s[1:]
				continue
			}
			if !m {
				return false
			}
			p, s = p[n:], s[1:]
		default:
			if s == "" || p[0] != s[0] {
				return false
			}
			p, s = p[1:], s[1:]
		}
	}
	return s == ""
}

// bracket reads the bracket expression p starts with, and returns its
// length, whether it is one (an unclosed [ is a character), and whether
// it matches c. A character class makes it match whatever c is.
func bracket(p string, c byte) (n int, ok, match bool) {
	i, neg, class := 1, false, false
	if i < len(p) && (p[i] == '!' || p[i] == '^') {
		neg = true
		i++
	}
	for first := true; i < len(p); first = false {
		if p[i] == ']' && !first {
			return i + 1, true, class || match != neg
		}
		if p[i] == '[' && i+1 < len(p) && strings.IndexByte(":=.", p[i+1]) >= 0 {
			if end := strings.Index(p[i+2:], string(p[i+1])+"]"); end >= 0 {
				class = true
				i += end + 4
				continue
			}
		}
		lo, hi := p[i], p[i]
		i++
		if i+1 < len(p) && p[i] == '-' && p[i+1] != ']' {
			hi = p[i+1]
			i += 2
		}
		if lo <= c && c <= hi {
			match = true
		}
	}
	return 0, false, false
}

// braces expands text's brace lists ({a,b}) and sequences ({a..z}), and
// reports false when they make more than maxBraceWords words. A brace
// with neither at its level is literal.
func braces(text string) ([]string, bool) {
	out := []string{text}
	for i := 0; i < len(out); {
		open, end, alts := braceList(out[i])
		if open < 0 {
			i++
			continue
		}
		w := out[i]
		exp := make([]string, 0, len(alts))
		for _, a := range alts {
			exp = append(exp, w[:open]+a+w[end+1:])
		}
		out = append(out[:i], append(exp, out[i+1:]...)...)
		if len(out) > maxBraceWords {
			return nil, false
		}
	}
	return out, true
}

// braceList finds the first { in w whose matching } closes a list with a
// comma at its level, or a sequence, and returns both positions and the
// items; open is -1 when there is none.
func braceList(w string) (open, end int, alts []string) {
	for open = 0; open < len(w); open++ {
		if w[open] != '{' {
			continue
		}
		depth, last := 0, open+1
		alts = alts[:0]
	scan:
		for j := open + 1; j < len(w); j++ {
			switch w[j] {
			case '{':
				depth++
			case '}':
				if depth > 0 {
					depth--
					continue
				}
				if len(alts) == 0 {
					if seq, ok := sequence(w[open+1 : j]); ok {
						return open, j, seq
					}
					break scan // literal
				}
				return open, j, append(alts, w[last:j])
			case ',':
				if depth == 0 {
					alts = append(alts, w[last:j])
					last = j + 1
				}
			}
		}
	}
	return -1, -1, nil
}

// sequence is the words of a brace sequence, X..Y or X..Y..STEP: every
// character from X to Y, whatever the step, or for numbers the first,
// since digits and a sign never spell .ssh or environ.
func sequence(s string) ([]string, bool) {
	parts := strings.Split(s, "..")
	if len(parts) != 2 && len(parts) != 3 {
		return nil, false
	}
	x, y := parts[0], parts[1]
	if len(x) == 1 && len(y) == 1 && !digit(x[0]) && !digit(y[0]) {
		lo, hi := x[0], y[0]
		if lo > hi {
			lo, hi = hi, lo
		}
		out := make([]string, 0, int(hi-lo)+1)
		for c := lo; ; c++ {
			out = append(out, string([]byte{c}))
			if c == hi {
				break
			}
		}
		return out, true
	}
	if number(x) && number(y) {
		return []string{x}, true
	}
	return nil, false
}

func digit(c byte) bool { return c >= '0' && c <= '9' }

func number(s string) bool {
	s = strings.TrimPrefix(s, "-")
	if s == "" {
		return false
	}
	for i := range len(s) {
		if !digit(s[i]) {
			return false
		}
	}
	return true
}

func secretPathSubject(text string) string {
	if procEnviron(strings.ReplaceAll(text, "\\", "/")) {
		return "reading `/proc/*/environ`"
	}
	return "reading `~/.ssh`"
}

// relativePath reports whether text is a path in the current directory.
func relativePath(text string) bool {
	if text == "" || strings.HasPrefix(text, "/") || strings.HasPrefix(text, "~") {
		return false
	}
	if len(text) >= 2 && text[1] == ':' {
		return false
	}
	return true
}

// secretLoop denies a for loop over paths under ~/.ssh or a process's
// environ: its body reads them through a variable the guard does not
// follow.
func (ch *checker) secretLoop(words []Word) {
	for _, w := range words {
		if subject, _, hit := ch.pathHit(w); hit {
			ch.deny(denial(ch.p, secretRule, subject, true))
			return
		}
	}
}

// secretParams denies a here-document or a loop's list that expands a
// key variable.
func (ch *checker) secretParams(names []string) {
	for _, n := range names {
		if ch.secretParam(n) {
			return
		}
	}
}

// secretArgs denies a command that expands a key variable, and a
// redirection that reads ~/.ssh or the process environment.
func (ch *checker) secretArgs(cmd Command) {
	for _, a := range cmd.Assigns {
		ch.secretWord(a.Value)
	}
	for _, w := range cmd.Words {
		ch.secretWord(w)
	}
	for _, r := range cmd.Redirs {
		ch.secretWord(r.Target)
		if r.Op == "<" {
			ch.secretFile(r.Target, false)
		}
	}
}

// secretWord denies a word that expands a key variable.
func (ch *checker) secretWord(w Word) {
	if ch.secretPathWord(w) {
		ch.sshWord = true
	}
	for _, n := range w.params {
		if ch.secretParam(n) {
			return
		}
	}
}

// secretProgram denies printenv, a bare set, declare -p and its kin,
// and a program that reads ~/.ssh or /proc/*/environ. cd and pushd into
// ~/.ssh make a later relative read the same denial. git -C reads from
// the directory it names.
func (ch *checker) secretProgram(name string, args []Word, tail bool) {
	switch name {
	case "cd", "pushd":
		ch.secretCd(args)
		return
	case "printenv":
		ch.printenv(args, tail)
		return
	case "set":
		ch.setCmd(args, tail)
		return
	case "declare", "typeset", "export", "readonly", "local":
		ch.declareCmd(name, args, tail)
		return
	case "git":
		dirs, sub := gitArgs(args)
		if len(dirs) > 0 {
			cwd, inSSH := ch.cwd, ch.inSSH
			defer func() { ch.cwd, ch.inSSH = cwd, inSSH }()
			for _, d := range dirs {
				ch.enter(d)
			}
		}
		args = sub
	}
	files, cwd := ch.readerFiles(name, args)
	if files == nil && !cwd {
		return
	}
	recursive := recursiveRead(name, args)
	if (cwd || recursive) && len(files) == 0 {
		ch.secretFile(Word{Known: true}, true)
		if recursive && ch.aboveSSH(Word{Text: ".", Known: true}) {
			ch.deny(denial(ch.p, secretRule, "reading `~/.ssh`", false))
		}
	}
	for _, f := range files {
		ch.secretFile(f, false)
		if recursive && ch.aboveSSH(f) {
			ch.deny(denial(ch.p, secretRule, "reading `~/.ssh`", !f.Known))
		}
	}
}

// gitArgs splits git's own options from the subcommand: the
// directories -C names, and the subcommand with its arguments.
func gitArgs(args []Word) (dirs, sub []Word) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known || !strings.HasPrefix(a.Text, "-") {
			return dirs, args[i:]
		}
		switch a.Text {
		case "-C":
			if i+1 < len(args) {
				i++
				dirs = append(dirs, args[i])
			}
		case "-c", "--git-dir", "--work-tree", "--namespace", "--config-env", "--super-prefix", "--exec-path":
			i++
		}
	}
	return dirs, nil
}

// longOpt reports whether t is the long option opt, or a prefix of it
// of at least three letters, as GNU's getopt reads an abbreviation.
func longOpt(t, opt string) bool {
	return len(t) >= 5 && strings.HasPrefix(opt, t)
}

// recursiveRead reports whether a reader descends into the directories
// it is given: rg, tar and rsync always, git grep --no-index, and grep,
// diff, cp, zip and scp with their options for it. A long option may be
// abbreviated.
func recursiveRead(name string, args []Word) bool {
	var long []string
	var short, stop string
	grep := false
	switch name {
	case "rg", "tar", "rsync":
		return true
	case "git":
		if len(args) == 0 || !args[0].Known || args[0].Text != "grep" {
			return false
		}
		for _, a := range args {
			if a.Known && a.Text == "--no-index" {
				return true
			}
		}
		return false
	case "grep", "egrep", "fgrep":
		long, short, stop, grep = []string{"--recursive", "--dereference-recursive"}, "rR", "eABCmf", true
	case "diff":
		long, short, stop = []string{"--recursive"}, "r", "UCIxXSFLD"
	case "cp":
		long, short, stop = []string{"--recursive", "--archive"}, "rRa", "tS"
	case "zip":
		long, short, stop = []string{"--recurse-paths"}, "rR", "bntix"
	case "scp":
		short, stop = "r", "cFiJloPS"
	default:
		return false
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			continue
		}
		t := a.Text
		if t == "--" {
			return false
		}
		if strings.HasPrefix(t, "--") {
			opt, val, eq := strings.Cut(t, "=")
			if grep && (longOpt(opt, "--regexp") || opt == "--file") && !eq {
				i++
				continue
			}
			for _, l := range long {
				if longOpt(opt, l) {
					return true
				}
			}
			if grep && longOpt(opt, "--directories") {
				if !eq && i+1 < len(args) {
					val = args[i+1].Text
				}
				if len(val) >= 3 && strings.HasPrefix("recurse", val) {
					return true
				}
			}
			continue
		}
		if len(t) < 2 || t[0] != '-' {
			continue
		}
		for j := 1; j < len(t); j++ {
			c := t[j]
			if strings.IndexByte(short, c) >= 0 {
				return true
			}
			if c == 'd' && grep {
				v := t[j+1:]
				if v == "" && i+1 < len(args) {
					v = args[i+1].Text
				}
				return len(v) >= 3 && strings.HasPrefix("recurse", v)
			}
			if strings.IndexByte(stop, c) >= 0 {
				if j == len(t)-1 {
					i++ // its value is the next word
				}
				break
			}
		}
	}
	return false
}

// aboveSSH reports whether a recursive read that starts at w could reach
// ~/.ssh or a process's environ: a home directory or one above it
// (atOrAboveHome), or /proc. $HOME, $PWD and $OLDPWD are read as what
// they hold; a start held in another variable is left to the ordinary
// rules rather than refuse every "$dir", and a command substitution
// cannot be ruled out.
func (ch *checker) aboveSSH(w Word) bool {
	t, ok := ch.resolve(w)
	if !ok {
		return !w.Known && len(w.params) == 0 || slicesHas(w.params, "HOME", indirectParam) ||
			ch.cwd == "" && slicesHas(w.params, "PWD") || ch.oldcwd == "" && slicesHas(w.params, "OLDPWD")
	}
	if !strings.HasPrefix(t, "/") && !strings.HasPrefix(t, "~") {
		if ch.cwd == "" {
			return false
		}
		t = ch.cwd + "/" + t
	}
	t = strings.ToLower(cleanPath(t))
	return atOrAboveHome(t) || t == "/proc" || strings.HasPrefix(t, "/proc/")
}

// resolve is the path w names with $HOME as ~ and $PWD and $OLDPWD as
// the directories the guard follows; ok is false when another
// expansion, or one of those it does not know, is in it.
func (ch *checker) resolve(w Word) (string, bool) {
	t := strings.ReplaceAll(w.Text, "\\", "/")
	if w.Known || len(w.params) == 0 {
		return t, w.Known || t != ""
	}
	if len(w.params) > 1 || t != "" && !strings.HasPrefix(t, "/") {
		return "", false
	}
	switch w.params[0] {
	case "HOME":
		return "~" + t, true
	case "PWD":
		return ch.cwd + t, ch.cwd != ""
	case "OLDPWD":
		return ch.oldcwd + t, ch.oldcwd != ""
	}
	return "", false
}

func slicesHas(xs []string, ys ...string) bool {
	for _, x := range xs {
		for _, y := range ys {
			if x == y {
				return true
			}
		}
	}
	return false
}

// secretCd notes a cd or pushd into ~/.ssh, and leaves it when the next
// directory is known to be somewhere else. A cd with no directory goes
// home, and cd - goes back.
func (ch *checker) secretCd(args []Word) {
	var dir *Word
	for i := range args {
		a := args[i]
		if a.Known {
			switch a.Text {
			case "-L", "-P", "-e", "-@", "-n", "--":
				continue
			}
			if strings.HasPrefix(a.Text, "-") && a.Text != "-" {
				continue
			}
		}
		dir = &args[i]
		break
	}
	switch {
	case dir == nil:
		ch.oldcwd, ch.cwd, ch.inSSH = ch.cwd, "~", false
	case dir.Known && dir.Text == "-":
		ch.oldcwd, ch.cwd = ch.cwd, ch.oldcwd
	default:
		ch.enter(*dir)
	}
}

// enter follows a change into dir: into ~/.ssh, or out of it when dir
// is known; and the directory for aboveSSH, which is known when it is
// written out, or starts with ~ or /, or names $HOME or $PWD.
func (ch *checker) enter(dir Word) {
	if ch.secretPathWord(dir) {
		ch.inSSH = true
	} else if dir.Known {
		ch.inSSH = false
	}
	ch.oldcwd = ch.cwd
	t, ok := ch.resolve(dir)
	switch {
	case !ok || t == "":
		ch.cwd = ""
	case strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~"):
		ch.cwd = t
	case ch.cwd != "":
		ch.cwd = ch.cwd + "/" + t
	}
}

// printenv with no name dumps the environment. A name that is a key
// variable, or one not known yet, is denied; another name is not.
func (ch *checker) printenv(args []Word, tail bool) {
	if tail {
		ch.deny(denial(ch.p, secretRule, "printing the environment", true))
		return
	}
	dump := true
	names := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			ch.deny(denial(ch.p, secretRule, "printing the environment", true))
			return
		}
		t := a.Text
		switch {
		case t == "--":
			rest := args[i+1:]
			if len(rest) == 0 {
				ch.deny(denial(ch.p, secretRule, "printing the environment", false))
				return
			}
			for _, n := range rest {
				ch.printenvName(n)
			}
			return
		case t == "-0" || t == "--null":
		case strings.HasPrefix(t, "-"):
			dump = false
		default:
			names++
			ch.printenvName(a)
		}
	}
	if names == 0 && dump {
		ch.deny(denial(ch.p, secretRule, "printing the environment", false))
	}
}

func (ch *checker) printenvName(a Word) {
	if !a.Known {
		ch.deny(denial(ch.p, secretRule, "printing the environment", true))
		return
	}
	if secretVar(a.Text) {
		ch.deny(denial(ch.p, secretRule, "printing `"+a.Text+"`", false))
	}
}

// setCmd denies set with no arguments, which prints every variable. Any
// known argument sets an option or a positional parameter and prints
// nothing. An argument not known could expand to none, which prints.
func (ch *checker) setCmd(args []Word, tail bool) {
	if len(args) == 0 {
		uncertain := tail
		ch.deny(denial(ch.p, secretRule, "printing the environment", uncertain))
		return
	}
	for _, a := range args {
		if !a.Known {
			ch.deny(denial(ch.p, secretRule, "printing the environment", true))
			return
		}
	}
}

// declareCmd denies declare, typeset, export, readonly and local when
// they print variables: no arguments (except local, which does not), or
// -p of every variable, of a key variable, or of a name not known yet.
// -f prints functions, which is not the environment.
func (ch *checker) declareCmd(name string, args []Word, tail bool) {
	listing, functions := false, false
	var operands []Word
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			if a.Text == "" || strings.HasPrefix(a.Text, "-") || strings.HasPrefix(a.Text, "+") {
				ch.deny(denial(ch.p, secretRule, "printing the environment", true))
				return
			}
			operands = append(operands, a)
			continue
		}
		t := a.Text
		if t == "--" {
			operands = append(operands, args[i+1:]...)
			break
		}
		if strings.HasPrefix(t, "-") || strings.HasPrefix(t, "+") {
			if t[0] == '-' && strings.ContainsRune(t[1:], 'p') {
				listing = true
			}
			if strings.ContainsRune(t[1:], 'f') || strings.ContainsRune(t[1:], 'F') {
				functions = true
			}
			continue
		}
		operands = append(operands, a)
	}
	if functions {
		return
	}
	dumps := listing || len(operands) == 0 && name != "local"
	if !dumps {
		return
	}
	if len(operands) == 0 {
		ch.deny(denial(ch.p, secretRule, "printing the environment", tail))
		return
	}
	for _, o := range operands {
		if !o.Known {
			ch.deny(denial(ch.p, secretRule, "printing the environment", true))
			return
		}
		n, _, _ := strings.Cut(o.Text, "=")
		if secretVar(n) {
			ch.deny(denial(ch.p, secretRule, "printing `"+n+"`", false))
			return
		}
	}
}

// readerFiles are the file arguments of a program that reads files, and
// cwd says that with none it reads the current directory (ls, find).
// files is nil when name is not such a program.
func (ch *checker) readerFiles(name string, args []Word) (files []Word, cwd bool) {
	switch name {
	case "dd":
		return ddInputs(args), false
	case "find":
		return ch.findStarts(args), true
	case "grep", "egrep", "fgrep":
		return ch.patternFiles(args, "eABCm", "f"), false
	case "sed":
		return ch.patternFiles(args, "e", "f"), false
	case "awk":
		return ch.patternFiles(args, "evF", "f"), false
	case "rg":
		return ch.patternFiles(args, "egtTmABCjMrE", "f"), true
	case "git":
		// git diff --no-index compares two files outside a repository,
		// and git grep --no-index searches the directory.
		for _, a := range args {
			if a.Known && a.Text == "--no-index" {
				if args[0].Known && args[0].Text == "grep" {
					return ch.patternFiles(args[1:], "eABCmO", "f"), true
				}
				return ch.fileWords(args), false
			}
		}
		return nil, false
	}
	if !readsFiles(name) {
		return nil, false
	}
	return ch.fileWords(args), name == "ls" || name == "dir" || name == "vdir"
}

// reader reports whether name is a program readerFiles knows, or a
// shell: what xargs feeds it may be a file to read.
func reader(name string) bool {
	switch name {
	case "dd", "find", "grep", "egrep", "fgrep", "sed", "awk", "rg", "git":
		return true
	}
	return readsFiles(name) || shells[name]
}

// readsFiles reports whether name prints or copies a file it is given.
func readsFiles(name string) bool {
	switch name {
	case "cat", "tac", "nl", "head", "tail", "less", "more", "bat",
		"od", "xxd", "hexdump", "hd", "strings", "base64",
		"md5sum", "sha1sum", "sha256sum", "sha512sum", "cksum", "wc",
		"file", "stat", "rev", "fold", "fmt", "pr", "expand", "unexpand",
		"column", "sort", "uniq", "cut", "paste",
		"cp", "mv", "ln", "ls", "dir", "vdir",
		"diff", "cmp", "tar", "rsync", "scp", "zip", "7z",
		"gzip", "gunzip", "zcat", "bzip2", "bzcat", "xz", "xzcat", "zstd", "zstdcat",
		"openssl", "vi", "vim", "view", "nano", "emacs", "ed":
		return true
	}
	return false
}

// fileWords are args that are not options.
func (ch *checker) fileWords(args []Word) []Word {
	var out []Word
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			if ch.secretPathWord(a) || !strings.HasPrefix(a.Text, "-") {
				out = append(out, a)
			}
			continue
		}
		if a.Text == "--" {
			return append(out, args[i+1:]...)
		}
		if strings.HasPrefix(a.Text, "-") && a.Text != "-" {
			continue
		}
		out = append(out, a)
	}
	return out
}

// patternFiles are the file arguments of grep, sed and awk. skip are
// the short options that take a value that is not itself a file (a
// pattern, a count); fileVals take a file. The first other operand is
// the pattern or the script, unless one of those options supplied it.
// -e supplies a pattern. -f's value is a file either way.
func (ch *checker) patternFiles(args []Word, skip, fileVals string) []Word {
	supplied := false
	var ops []Word
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			// "$pattern" reads as "": it is still an operand.
			if !strings.HasPrefix(a.Text, "-") {
				ops = append(ops, a)
			}
			continue
		}
		t := a.Text
		if t == "--" {
			ops = append(ops, args[i+1:]...)
			break
		}
		if strings.HasPrefix(t, "--") {
			name, val, eq := strings.Cut(t, "=")
			switch name {
			case "--regexp", "--expression":
				supplied = true
				if !eq && i+1 < len(args) {
					i++
				}
			case "--file":
				supplied = true
				if eq {
					ch.secretFile(Word{Text: val, Known: true}, false)
				} else if i+1 < len(args) {
					i++
					ch.secretFile(args[i], false)
				}
			}
			continue
		}
		if len(t) > 1 && t[0] == '-' {
			rest := t[1:]
			for j := 0; j < len(rest); j++ {
				c := rune(rest[j])
				take := strings.ContainsRune(skip, c) || strings.ContainsRune(fileVals, c)
				if !take {
					continue
				}
				if c == 'e' || strings.ContainsRune(fileVals, c) {
					supplied = true
				}
				var val Word
				if j < len(rest)-1 {
					val = Word{Text: rest[j+1:], Known: true}
					j = len(rest)
				} else if i+1 < len(args) {
					i++
					val = args[i]
				}
				if strings.ContainsRune(fileVals, c) {
					ch.secretFile(val, false)
				}
			}
			continue
		}
		ops = append(ops, a)
	}
	if !supplied && len(ops) > 0 {
		ops = ops[1:]
	}
	return ops
}

// findStarts are find's starting points, before its expression.
func (ch *checker) findStarts(args []Word) []Word {
	var out []Word
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			if strings.HasPrefix(a.Text, "-") || a.Text == "" {
				break
			}
			out = append(out, a)
			continue
		}
		t := a.Text
		switch t {
		case "-H", "-L", "-P":
			continue
		case "-D", "-O":
			if i+1 < len(args) {
				i++
			}
			continue
		}
		if strings.HasPrefix(t, "-O") && len(t) > 2 {
			continue
		}
		if strings.HasPrefix(t, "-") || t == "(" || t == "!" || t == "," {
			break
		}
		out = append(out, a)
	}
	return out
}

// ddInputs are dd's if= operands.
func ddInputs(args []Word) []Word {
	var out []Word
	for _, a := range args {
		if strings.HasPrefix(a.Text, "if=") {
			out = append(out, Word{Text: strings.TrimPrefix(a.Text, "if="), Known: a.Known})
		}
	}
	return out
}

// secretFile denies a file under ~/.ssh or a process environ file, and,
// after a cd into ~/.ssh, a relative path.
func (ch *checker) secretFile(w Word, cwd bool) {
	if subject, uncertain, hit := ch.pathHit(w); hit {
		ch.deny(denial(ch.p, secretRule, subject, uncertain))
		return
	}
	if !ch.inSSH {
		return
	}
	if cwd {
		ch.deny(denial(ch.p, secretRule, "reading `~/.ssh`", false))
		return
	}
	if relativePath(w.Text) || !w.Known && w.Text == "" {
		ch.deny(denial(ch.p, secretRule, "reading `~/.ssh`", !w.Known && !relativePath(w.Text)))
	}
}

// secretEnv denies env with no command, which prints the environment,
// unless -i cleared it first. The command env then runs is checked as
// itself.
func (ch *checker) secretEnv(opts []opt) {
	if _, ignored := has(opts, "-i", "-", "--ignore-environment"); ignored {
		return
	}
	ch.deny(denial(ch.p, secretRule, "printing the environment", false))
}
