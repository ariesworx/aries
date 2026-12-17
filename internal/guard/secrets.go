package guard

import (
	"path"
	"strings"
)

// The session's key is in the environment, so a command that expands
// ARIES_PRIVATE_KEY or AWX_ARIES_KEY_B64, dumps the environment, or
// reads ~/.ssh or /proc/*/environ is denied however the policy file
// reads (docs/design/guard.md, As built for the session key). An
// expansion that only asks whether the variable is set or empty is
// not a print (presenceOperand).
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
// before it runs, may be a glob, a brace list or an expansion that
// names ~/.ssh or a process's environ.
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
	pattern := w.pattern
	if pattern == "" {
		pattern = w.Text
	}
	return ch.globHit(pattern)
}

// dotglob reports whether the command may make a glob match a name that
// starts with a dot (bash's dotglob or GLOBIGNORE, zsh's GLOB_DOTS). It
// looks for the names anywhere in the line, a comment or a commit
// message included: a false match only denies more.
func (ch *checker) dotglob() bool {
	c := strings.ReplaceAll(strings.ToLower(ch.c.Command), "_", "")
	return strings.Contains(c, "dotglob") || strings.Contains(c, "globdots") || strings.Contains(c, "globignore")
}

// maxBraceWords bounds the words a brace list expands to here, and
// maxBraces the braces a word may hold for it to be read at all; past
// either, a word is denied as one that cannot be read.
const (
	maxBraceWords = 64
	maxBraces     = 64
)

// expansion is the byte a Word's pattern holds where an expansion was:
// it matches any text, a leading dot included.
const expansion = 0

// globHit reports whether pattern, a word not known before it runs,
// read as a glob with brace lists and sequences, and with each
// expansion matching any text, could name a path with a segment .ssh,
// or /proc/…/environ, compared without case.
//
// A relative pattern is read from each directory the command may be in
// (ch.dirs). A segment that is a glob counts in an absolute path, and
// in a relative one only in a home directory or above one, or where
// the directory is not known. A segment that is only expansions ($f)
// counts only in a home directory or above one, so `cat /tmp/$f` is not
// refused for what $f might hold. A pattern that starts with an
// expansion is read from a directory not known. A glob's *, ? or [
// matches a leading dot only when the segment starts with a dot or a
// bracket, or dotglob is set.
func (ch *checker) globHit(pattern string) (subject string, uncertain, hit bool) {
	words, ok := braces(strings.ReplaceAll(pattern, "\\", "/"))
	if !ok {
		return "a brace list of more than 64 words", true, true
	}
	dot := ch.dotglob()
	for _, w := range words {
		for _, cand := range ch.candidates(w) {
			if s, hit := segmentsHit(cand, dot); hit {
				return s, true, true
			}
		}
	}
	return "", false, false
}

// candidate is a path a pattern may name: its segments, whether the
// directory they start from is known, and whether the pattern was
// relative to it.
type candidate struct {
	comps      []string
	known, rel bool
}

// candidates are the paths w may name from each directory the command
// may be in.
func (ch *checker) candidates(w string) []candidate {
	if strings.HasPrefix(w, "/") || strings.HasPrefix(w, "~") {
		return []candidate{{comps: strings.Split(cleanPath(w), "/"), known: true}}
	}
	if w != "" && w[0] == expansion {
		return []candidate{{comps: strings.Split(w, "/"), rel: true}}
	}
	var out []candidate
	for _, d := range ch.dirs {
		if d == "" {
			out = append(out, candidate{comps: strings.Split(w, "/"), rel: true})
			continue
		}
		out = append(out, candidate{comps: strings.Split(cleanPath(d+"/"+w), "/"), known: true, rel: true})
	}
	return out
}

// segmentsHit reports whether a candidate path could name ~/.ssh or a
// process's environ, by globHit's rules, and which.
func segmentsHit(c candidate, dot bool) (string, bool) {
	comps := c.comps
	for i, comp := range comps {
		if !couldMatch(comp, ".ssh", dot) {
			continue
		}
		parent := strings.Join(comps[:i], "/")
		home := c.known && atOrAboveHome(parent)
		switch {
		case strings.Trim(comp, "\x00") == "":
			if home {
				return "reading `~/.ssh`", true
			}
		case !strings.ContainsAny(comp, "*?[\x00"):
			return "reading `~/.ssh`", true // .ssh itself
		case !c.rel || !c.known || home:
			return "reading `~/.ssh`", true
		}
	}
	if len(comps) >= 4 && comps[0] == "" && couldMatch(comps[1], "proc", true) &&
		couldMatch(comps[len(comps)-1], "environ", dot) {
		return "reading `/proc/*/environ`", true
	}
	return "", false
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
	if !strings.ContainsAny(pattern, "*?[\x00") {
		return pattern == name
	}
	if strings.HasPrefix(name, ".") && !dotglob && pattern[0] != '.' && pattern[0] != '[' && pattern[0] != expansion {
		return false
	}
	return globMatch(pattern, name)
}

// globMatch is the shell's pattern match of s by p: *, ?, and bracket
// expressions with ! or ^ for negation and ranges; a character class
// ([:alpha:]) is taken to match any character, and an expansion any
// text, as * does.
func globMatch(p, s string) bool {
	for p != "" {
		switch p[0] {
		case '*', expansion:
			p = strings.TrimLeft(p, "*\x00")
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
	if strings.Count(text, "{") > maxBraces {
		return nil, false
	}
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
// follow. A loop over a command substitution's words is noted: with a
// reader in the line, the policy gives it no decision, as for xargs.
func (ch *checker) secretLoop(words []Word) {
	for _, w := range words {
		if w.subst {
			ch.loopSubst = true
		}
	}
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
// redirection that reads ~/.ssh or the process environment. The one
// expansion it allows is the operand of a presence test.
func (ch *checker) secretArgs(cmd Command) {
	allow := presenceOperand(cmd)
	for _, a := range cmd.Assigns {
		ch.secretWord(a.Value, false)
	}
	for i, w := range cmd.Words {
		ch.secretWord(w, i == allow)
	}
	for _, r := range cmd.Redirs {
		ch.secretWord(r.Target, false)
		if r.Op == "<" {
			ch.secretFile(r.Target, false)
		}
	}
}

// presenceOperand is the index in cmd.Words of the one word that may
// expand a session-key variable. That word is the sole operand of -n
// or -z in [, [[ or test: the test asks whether the value is empty and
// does not print it. It is also the sole operand of such a test when
// every expansion of the key is ${name:+word} or ${name+word}, which
// substitutes another word or nothing and never the value. -v with the
// bare name expands nothing, so it needs no index. A leading ! is the
// test's own. The index is -1 when the command is not that test, and
// an expansion anywhere else, a comparison included, stays denied.
func presenceOperand(cmd Command) int {
	ws := cmd.Words
	if len(ws) == 0 || !ws[0].Known {
		return -1
	}
	prog := path.Base(ws[0].Text)
	if prog != "[" && prog != "test" && prog != "[[" {
		return -1
	}
	end := len(ws)
	if prog == "[" || prog == "[[" {
		clos := "]"
		if prog == "[[" {
			clos = "]]"
		}
		if end < 2 || !ws[end-1].Known || ws[end-1].Text != clos {
			return -1
		}
		end--
	}
	i := 1
	for i < end && ws[i].Known && ws[i].Text == "!" {
		i++
	}
	if i >= end {
		return -1
	}
	if i+1 == end-1 && ws[i].Known && (ws[i].Text == "-n" || ws[i].Text == "-z") {
		return i + 1
	}
	if i == end-1 && altSecret(ws[i]) {
		return i
	}
	return -1
}

// altSecret reports whether w expands a session-key variable and every
// such expansion substitutes another word or nothing, not the value.
func altSecret(w Word) bool {
	saw := false
	for _, u := range w.uses {
		if !secretVar(u.name) {
			continue
		}
		if u.kind != "alt" {
			return false
		}
		saw = true
	}
	return saw
}

// secretWord denies a word that expands a key variable. presence says
// the word is the operand of a presence test, so an expansion that
// substitutes the value, or another word in its place, is not a print.
// A length, a substring, a pattern or an indirect expansion still is.
func (ch *checker) secretWord(w Word, presence bool) {
	if ch.secretPathWord(w) {
		ch.sshWord = true
	}
	for _, u := range w.uses {
		if presence && secretVar(u.name) && (u.kind == "value" || u.kind == "alt") {
			continue
		}
		if ch.secretParam(u.name) {
			return
		}
	}
}

// secretProgram denies printenv, a bare set, declare -p and its kin,
// and a program that reads ~/.ssh or /proc/*/environ. cd and pushd into
// ~/.ssh make a later relative read the same denial. git -C and
// --work-tree read from the directory they name. A reader given a
// command substitution reads what it prints, which the guard does not
// see: the policy gives it no decision.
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
	case "source", ".":
		ch.secretSource(args)
		return
	case "git":
		dirs, sub := gitArgs(args)
		if len(dirs) > 0 {
			saved, inSSH := ch.dirs, ch.inSSH
			defer func() { ch.dirs, ch.inSSH = saved, inSSH }()
			for _, d := range dirs {
				if ch.secretPathWord(d) {
					ch.inSSH = true
				}
				ch.dirs = ch.moved(ch.dirs, d)
			}
		}
		args = sub
	}
	if shells[name] {
		ch.secretShell(args)
		return
	}
	files, cwd := ch.readerFiles(name, args)
	if files == nil && !cwd {
		return
	}
	ch.readerRan = true
	for _, a := range args {
		if a.subst {
			ch.undecided = true
		}
	}
	recursive := recursiveRead(name, args)
	if (cwd || recursive) && len(files) == 0 {
		ch.secretFile(Word{Known: true}, true)
		if recursive {
			if subject, hit := ch.aboveSSH(Word{Text: ".", Known: true}); hit {
				ch.deny(denial(ch.p, secretRule, subject, false))
			}
		}
	}
	for _, f := range files {
		ch.secretFile(f, false)
		if !recursive {
			continue
		}
		if subject, hit := ch.aboveSSH(f); hit {
			ch.deny(denial(ch.p, secretRule, subject, !f.Known))
		}
	}
}

// secretShell checks the files a shell reads as its commands: the
// script it runs and the files --rcfile and --init-file name. A shell
// run on a private key prints its lines in "command not found" errors.
// The -c string is checked as the command it is (shell), and its
// operands are only $0 and the positional parameters.
func (ch *checker) secretShell(args []Word) {
	s := readShellArgs(args)
	for _, rc := range s.rc {
		ch.secretFile(rc, false)
	}
	if f, ok := s.script(args); ok {
		ch.secretFile(f, false)
	}
}

// secretSource checks the file source and . run in the shell: the first
// operand, after an optional --. Without a slash the shell looks for it
// in PATH and then in the current directory, so after a cd into ~/.ssh
// it is denied as a relative path is.
func (ch *checker) secretSource(args []Word) {
	if len(args) > 0 && args[0].Known && args[0].Text == "--" {
		args = args[1:]
	}
	if len(args) > 0 {
		ch.secretFile(args[0], false)
	}
}

// gitArgs splits git's own options from the subcommand: the
// directories -C and --work-tree name, and the subcommand with its
// arguments.
func gitArgs(args []Word) (dirs, sub []Word) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known || !strings.HasPrefix(a.Text, "-") {
			return dirs, args[i:]
		}
		if v, ok := strings.CutPrefix(a.Text, "--work-tree="); ok {
			dirs = append(dirs, Word{Text: v, Known: a.Known})
			continue
		}
		switch a.Text {
		case "-C", "--work-tree":
			if i+1 < len(args) {
				i++
				dirs = append(dirs, args[i])
			}
		case "-c", "--git-dir", "--namespace", "--config-env", "--super-prefix", "--exec-path":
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
// it is given: rg, tar and rsync always, git grep --no-index and git
// add, and grep, diff, cp, zip and scp with their options for it. A
// long option may be abbreviated.
func recursiveRead(name string, args []Word) bool {
	var long []string
	var short, stop string
	grep := false
	switch name {
	case "rg", "tar", "rsync":
		return true
	case "git":
		if len(args) == 0 || !args[0].Known {
			return false
		}
		switch args[0].Text {
		case "add":
			return true
		case "grep":
			for _, a := range args {
				if a.Known && a.Text == "--no-index" {
					return true
				}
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
// ~/.ssh or a process's environ, from any directory the command may be
// in: a home directory or one above it (atOrAboveHome), or /proc, with
// the denial's subject. $HOME is read as ~ and $PWD as each of those
// directories. A start held in another variable is left to the
// ordinary rules rather than refuse every "$dir"; a command
// substitution, $OLDPWD and an indirect expansion cannot be ruled out.
func (ch *checker) aboveSSH(w Word) (string, bool) {
	const ssh, environ = "reading `~/.ssh`", "reading `/proc/*/environ`"
	t := strings.ReplaceAll(w.Text, "\\", "/")
	pwd := false
	if !w.Known {
		switch {
		case len(w.params) == 0:
			// A command substitution; a word xargs fills from its input
			// alone is read as the arguments it appends are.
			if t == "" && (w.subst || !w.line) {
				return ssh, true
			}
		case len(w.params) > 1 || t != "" && !strings.HasPrefix(t, "/"):
			return "", false
		case w.params[0] == "HOME":
			t = "~" + t
		case w.params[0] == "PWD":
			t, pwd = "."+t, true
		case w.params[0] == "OLDPWD" || w.params[0] == indirectParam:
			return ssh, true
		default:
			return "", false
		}
	}
	check := func(p string) (string, bool) {
		p = strings.ToLower(cleanPath(p))
		switch {
		case p == "/proc" || strings.HasPrefix(p, "/proc/"):
			return environ, true
		case atOrAboveHome(p):
			return ssh, true
		}
		return "", false
	}
	if strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~") {
		return check(t)
	}
	for _, d := range ch.dirs {
		if d == "" {
			if pwd {
				return ssh, true
			}
			continue
		}
		if s, hit := check(d + "/" + t); hit {
			return s, true
		}
	}
	return "", false
}

// secretCd notes a cd or pushd into ~/.ssh, and adds the directory it
// goes to to those the command may be in. The guard does not know
// whether a cd takes effect: it may fail, or run in a subshell, so each
// one adds a directory and none takes one away, and once in ~/.ssh a
// command stays there. A cd with no directory goes home; cd - goes back
// to one already counted.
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
		ch.dirs = union(ch.dirs, []string{"~"})
	case dir.Known && dir.Text == "-":
	default:
		if ch.secretPathWord(*dir) {
			ch.inSSH = true
		}
		ch.dirs = union(ch.dirs, ch.moved(ch.dirs, *dir))
	}
}

// moved is where a change into dir leads from each of dirs: a directory
// written out or starting with ~ or /, $HOME's, or $PWD's; "" where it
// is not known.
func (ch *checker) moved(dirs []string, dir Word) []string {
	t := strings.ReplaceAll(dir.Text, "\\", "/")
	if !dir.Known && len(dir.params) > 0 {
		switch {
		case len(dir.params) > 1 || t != "" && !strings.HasPrefix(t, "/"):
			return []string{""}
		case dir.params[0] == "HOME":
			t = "~" + t
		case dir.params[0] == "PWD":
			t = "." + t
		default:
			return []string{""}
		}
	} else if !dir.Known && (t == "" || dir.pattern != "") {
		return []string{""}
	}
	if strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~") {
		return []string{t}
	}
	var out []string
	for _, d := range dirs {
		if d == "" {
			out = union(out, []string{""})
			continue
		}
		out = union(out, []string{d + "/" + t})
	}
	return out
}

// union is a with those of b it lacks.
func union(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, x := range b {
		if !slicesHas(out, x) {
			out = append(out, x)
		}
	}
	return out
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
		// git hash-object and add read their files, and commit, tag and
		// notes read a message from -F.
		if len(args) > 0 && args[0].Known {
			switch args[0].Text {
			case "hash-object", "add":
				return ch.fileWords(args[1:]), true
			case "commit", "tag", "notes", "merge":
				ch.gitMessageFile(args[1:])
			}
		}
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

// gitMessageFile checks the file -F or --file names, which git reads as
// a message.
func (ch *checker) gitMessageFile(args []Word) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			continue
		}
		t := a.Text
		if t == "--" {
			return
		}
		if v, ok := strings.CutPrefix(t, "--file="); ok {
			ch.secretFile(Word{Text: v, Known: true}, false)
			continue
		}
		if t == "--file" || t == "-F" || len(t) > 1 && t[0] == '-' && t[1] != '-' && strings.HasSuffix(t, "F") {
			if i+1 < len(args) {
				i++
				ch.secretFile(args[i], false)
			}
			continue
		}
		if len(t) > 2 && t[0] == '-' && t[1] != '-' {
			if j := strings.IndexByte(t, 'F'); j > 0 {
				ch.secretFile(Word{Text: t[j+1:], Known: true}, false)
			}
		}
	}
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
// after a cd into ~/.ssh, a relative path or one not known before the
// command runs ("$PWD/id_ed25519", ~+/id_ed25519: fromSSHDir).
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
	if ch.fromSSHDir(w) {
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
