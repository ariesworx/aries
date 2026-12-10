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
// before it runs, may be a glob or a brace list that names ~/.ssh.
func (ch *checker) secretPathWord(w Word) bool {
	return secretPath(w.Text) || !w.Known && sshGlob(w.Text, ch.dotglob())
}

// dotglob reports whether the command may make a glob match a name that
// starts with a dot (bash's dotglob or GLOBIGNORE, zsh's GLOB_DOTS).
func (ch *checker) dotglob() bool {
	c := strings.ReplaceAll(strings.ToLower(ch.c.Command), "_", "")
	return strings.Contains(c, "dotglob") || strings.Contains(c, "globdots") || strings.Contains(c, "globignore")
}

// maxBraceWords bounds the words a brace list expands to here; past it,
// a word is taken to name ~/.ssh.
const maxBraceWords = 64

// sshGlob reports whether text, read as a glob with brace lists, could
// match a path with a component .ssh, compared without case. A glob's
// *, ? or [ matches a leading dot only when the pattern starts with a
// dot or a bracket, or dotglob is set.
func sshGlob(text string, dotglob bool) bool {
	words, ok := braces(strings.ReplaceAll(text, "\\", "/"))
	if !ok {
		return true
	}
	for _, w := range words {
		for _, comp := range strings.Split(w, "/") {
			comp = strings.ToLower(comp)
			if comp == ".ssh" {
				return true
			}
			if comp == "" || !strings.ContainsAny(comp, "*?[") {
				continue
			}
			if !dotglob && comp[0] != '.' && comp[0] != '[' {
				continue
			}
			if m, err := path.Match(comp, ".ssh"); m || err != nil {
				return true
			}
		}
	}
	return false
}

// braces expands text's brace lists ({a,b}), and reports false when
// they make more than maxBraceWords words. A brace with no comma at its
// level is literal.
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
// comma at its level, and returns both positions and the list's items;
// open is -1 when there is none.
func braceList(w string) (open, end int, alts []string) {
	for open = 0; open < len(w); open++ {
		if w[open] != '{' {
			continue
		}
		depth, last := 0, open+1
		alts = alts[:0]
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
					j = len(w) // no comma: literal
					continue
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

// secretParams denies a here-document that expands a key variable.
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
// ~/.ssh make a later relative read the same denial.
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

// recursiveRead reports whether a reader descends into the directories
// it is given: rg always, and grep, diff and cp with their options for
// it.
func recursiveRead(name string, args []Word) bool {
	var long []string
	var short, stop string
	switch name {
	case "rg":
		return true
	case "grep", "egrep", "fgrep":
		long, short, stop = []string{"--recursive", "--dereference-recursive", "--directories=recurse"}, "rR", "eABCmf"
	case "diff":
		long, short, stop = []string{"--recursive"}, "r", "UCIxXSFLD"
	case "cp":
		long, short, stop = []string{"--recursive", "--archive"}, "rRa", "tS"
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
		if t == "--regexp" || t == "--file" {
			i++
			continue
		}
		if strings.HasPrefix(t, "--") {
			for _, l := range long {
				if t == l {
					return true
				}
			}
			if t == "--directories" && i+1 < len(args) && args[i+1].Text == "recurse" && name != "diff" && name != "cp" {
				return true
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
			if c == 'd' && (name == "grep" || name == "egrep" || name == "fgrep") {
				v := t[j+1:]
				if v == "" && i+1 < len(args) {
					v = args[i+1].Text
				}
				return v == "recurse"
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
// ~/.ssh or a process's environ: the home directory or one above it, a
// directory in /home or /Users, the root, or /proc. A word whose text is
// only an expansion ($HOME) could be any of them.
func (ch *checker) aboveSSH(w Word) bool {
	t := strings.ReplaceAll(w.Text, "\\", "/")
	if !w.Known && len(w.params) > 0 {
		// The parameters' values are not known: $HOME is the home
		// directory, and another could be anything, which is left to
		// the ordinary rules rather than refuse every "$dir".
		home := false
		for _, n := range w.params {
			home = home || n == "HOME" || n == indirectParam
		}
		if !home {
			return false
		}
		t = "~" + t
	} else if !w.Known && t == "" {
		return true // a command substitution
	}
	if !strings.HasPrefix(t, "/") && !strings.HasPrefix(t, "~") {
		if ch.cwd == "" {
			return false
		}
		t = ch.cwd + "/" + t
	}
	if strings.HasPrefix(t, "~") {
		i := strings.IndexByte(t, '/')
		if i < 0 {
			return true
		}
		rest := path.Clean(t[i+1:])
		return rest == "." || rest == ".." || strings.HasPrefix(rest, "../")
	}
	t = strings.ToLower(path.Clean(t))
	if t == "/proc" || strings.HasPrefix(t, "/proc/") {
		return true
	}
	comps := strings.Split(strings.Trim(t, "/"), "/")
	switch {
	case t == "/" || len(comps) == 1:
		return true
	case len(comps) == 2:
		return comps[0] == "home" || comps[0] == "users"
	}
	return false
}

// secretCd notes a cd or pushd into ~/.ssh, and leaves it when the next
// directory is known to be somewhere else.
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
	if dir == nil || dir.Text == "-" {
		ch.cwd = ""
		return
	}
	ch.chdir(*dir)
	if ch.secretPathWord(*dir) {
		ch.inSSH = true
		return
	}
	if dir.Known {
		ch.inSSH = false
	}
}

// chdir follows a cd for aboveSSH: the directory is known when it is
// written out, or starts with ~ or /; otherwise it is not.
func (ch *checker) chdir(dir Word) {
	t := dir.Text
	switch {
	case strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~"):
		ch.cwd = t
	case dir.Known && ch.cwd != "" && t != "":
		ch.cwd = ch.cwd + "/" + t
	default:
		ch.cwd = ""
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
		// git diff --no-index compares two files outside a repository.
		for _, a := range args {
			if a.Known && a.Text == "--no-index" {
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
	if ch.secretPathWord(w) {
		ch.deny(denial(ch.p, secretRule, secretPathSubject(w.Text), false))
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
