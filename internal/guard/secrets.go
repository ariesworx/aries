package guard

import "strings"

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

func sshPath(text string) bool {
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
		if secretVar(n) {
			ch.deny(denial(ch.p, secretRule, "printing `"+n+"`", false))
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
	for _, n := range w.params {
		if secretVar(n) {
			ch.deny(denial(ch.p, secretRule, "printing `"+n+"`", false))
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
	if cwd && len(files) == 0 {
		ch.secretFile(Word{Known: true}, true)
	}
	for _, f := range files {
		ch.secretFile(f, false)
	}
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
		return
	}
	if secretPath(dir.Text) {
		ch.inSSH = true
		return
	}
	if dir.Known {
		ch.inSSH = false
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
	}
	if !readsFiles(name) {
		return nil, false
	}
	return ch.fileWords(args), name == "ls" || name == "dir" || name == "vdir"
}

// readsFiles reports whether name prints or copies a file it is given.
func readsFiles(name string) bool {
	switch name {
	case "cat", "tac", "nl", "head", "tail", "less", "more", "bat",
		"od", "xxd", "hexdump", "hd", "strings", "base64",
		"md5sum", "sha1sum", "sha256sum", "sha512sum", "cksum", "wc",
		"file", "stat", "rev", "fold", "fmt", "pr", "expand", "unexpand",
		"column", "sort", "uniq", "cut", "paste",
		"cp", "mv", "ln", "ls", "dir", "vdir":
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
			if secretPath(a.Text) || !strings.HasPrefix(a.Text, "-") {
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
			if a.Text != "" && !strings.HasPrefix(a.Text, "-") {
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
	if secretPath(w.Text) {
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
