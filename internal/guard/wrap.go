package guard

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// optSpec is a wrapper's options: those that take no value, those that
// take one (written apart, attached to a short option, or after = for a
// long one), and how many operands come before the command it runs.
type optSpec struct {
	flags, values []string
	operands      int
	// numeric allows -N (nice -10).
	numeric bool
	// assigns says a NAME=value ends the options (env's), its value
	// known or not (envAssign).
	assigns bool
}

// wrappers are the programs that run the command after their options
// (docs/design/guard.md §5). The shells, env, find, watch, flock and
// xargs have rules of their own below. Built when the guard first reads a
// command, not as every aries process starts (TestInitAllocations).
var wrappers = sync.OnceValue(func() map[string]optSpec {
	return map[string]optSpec{
		"command": {flags: []string{"-p"}},
		"builtin": {},
		"exec":    {flags: []string{"-c", "-l"}, values: []string{"-a"}},
		"nohup":   {},
		"noglob":  {},
		"time":    {flags: []string{"-p", "-v", "--portability", "--verbose", "-a", "--append", "-q", "--quiet"}, values: []string{"-o", "-f", "--output", "--format"}},
		"timeout": {flags: []string{"--preserve-status", "--foreground", "-v", "--verbose"}, values: []string{"-s", "--signal", "-k", "--kill-after"}, operands: 1},
		"nice":    {values: []string{"-n", "--adjustment"}, numeric: true},
		"stdbuf":  {values: []string{"-i", "-o", "-e", "--input", "--output", "--error"}},
		"ionice":  {flags: []string{"-t", "--ignore"}, values: []string{"-c", "-n", "--class", "--classdata"}},
		"setsid":  {flags: []string{"-c", "-f", "-w", "--ctty", "--fork", "--wait"}},
		"flock": {flags: []string{"-s", "-x", "-u", "-n", "-o", "-F", "--shared", "--exclusive", "--unlock", "--nonblock", "--nb", "--close", "--verbose", "--no-fork"},
			values: []string{"-w", "-E", "--timeout", "--wait", "--conflict-exit-code"}, operands: 1},
		"watch": {flags: []string{"-d", "-t", "-b", "-e", "-g", "-c", "-x", "-p", "-r", "-w", "--differences", "--no-title", "--beep", "--errexit", "--chgexit", "--color", "--exec", "--precise", "--no-rerun", "--no-wrap"},
			values: []string{"-n", "-q", "--interval", "--equexit"}},
		"env": {flags: []string{"-i", "-", "-0", "-v", "--ignore-environment", "--null", "--debug"},
			values: []string{"-u", "-C", "-S", "--unset", "--chdir", "--split-string"}, assigns: true},
	}
})

// shells run the string after -c, or a script file.
var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true}

// opt is one option a wrapper was given, with its value if it takes one.
type opt struct {
	name  string
	value Word
}

// split reads a wrapper's options from args, and returns them, its
// operands and the command it runs. why says why they could not be read.
func (s optSpec) split(args []Word) (opts []opt, operands, rest []Word, why string) {
	contains := func(xs []string, x string) bool {
		for _, y := range xs {
			if y == x {
				return true
			}
		}
		return false
	}
	i := 0
	for i < len(args) {
		a := args[i]
		if !a.Known {
			if _, ok := envAssign(a); ok && s.assigns {
				break
			}
			return nil, nil, nil, "a wrapper's option is not known before it runs"
		}
		t := a.Text
		if t == "--" {
			i++
			break
		}
		if !strings.HasPrefix(t, "-") || t == "-" && !contains(s.flags, "-") {
			break
		}
		name, val, eq := strings.Cut(t, "=")
		switch {
		case contains(s.flags, t):
			opts = append(opts, opt{name: t})
			i++
		case contains(s.values, t):
			if i+1 >= len(args) {
				return nil, nil, nil, "a wrapper's option has no value"
			}
			opts = append(opts, opt{name: t, value: args[i+1]})
			i += 2
		case eq && strings.HasPrefix(t, "--") && contains(s.values, name):
			opts = append(opts, opt{name: name, value: Word{Text: val, Known: true}})
			i++
		case len(t) > 2 && t[1] != '-' && contains(s.values, t[:2]):
			opts = append(opts, opt{name: t[:2], value: Word{Text: t[2:], Known: true}})
			i++
		case s.numeric && len(t) > 1 && strings.Trim(t[1:], "0123456789") == "":
			i++
		default:
			return nil, nil, nil, "a wrapper's option it does not know"
		}
	}
	if len(args)-i < s.operands {
		return nil, nil, nil, "a wrapper has no command to run"
	}
	return opts, args[i : i+s.operands], args[i+s.operands:], ""
}

// splitValue is the reason a command is unreadable when one of opts has
// a value not known before it runs that the shell may make several
// words of, or none (an unquoted `env -u $X`): the words after the first
// are read by the wrapper as more options or as the command it runs
// (ar-2dyvn6zd). It is empty when there is none. The rest is still
// checked as written, so that a rule that denies it still does.
func splitValue(opts []opt) string {
	for _, o := range opts {
		if !o.value.Known && o.value.Split {
			return "a wrapper's option has a value not known before it runs that may be split into more words"
		}
	}
	return ""
}

func has(opts []opt, names ...string) (Word, bool) {
	for _, o := range opts {
		for _, n := range names {
			if o.name == n {
				return o.value, true
			}
		}
	}
	return Word{}, false
}

// wrapper checks what a wrapper runs. isWrapper says prog is one; then
// allowed says whether what it runs is allowed (the wrapper alone allows
// nothing).
func (ch *checker) wrapper(name, prog string, args []Word, tail bool, depth int) (allowed, isWrapper bool) {
	for _, w := range ch.p.Wrappers {
		if ch.progMatches(w, prog, true) {
			i := 0
			for i < len(args) && args[i].Known && strings.HasPrefix(args[i].Text, "-") {
				i++
			}
			if i < len(args) && !args[i].Known {
				ch.unread("a wrapper's option is not known before it runs")
				return false, true
			}
			if i == len(args) {
				return false, true
			}
			return ch.words(args[i:], tail, depth+1), true
		}
	}
	if shells[name] {
		return ch.shell(args, depth), true
	}
	if name == "xargs" {
		return ch.xargs(args, depth), true
	}
	spec, ok := wrappers()[name]
	if !ok {
		return false, false
	}
	opts, _, rest, why := spec.split(args)
	if why != "" {
		ch.unread(why)
		return false, true
	}
	if why := splitValue(opts); why != "" {
		ch.unread(why)
	}
	switch name {
	case "command":
		if len(rest) > 0 && rest[0].Known && (rest[0].Text == "-v" || rest[0].Text == "-V") {
			return false, true // runs nothing
		}
	case "ionice":
		if _, pids := has(opts, "-p", "-P", "-u"); pids {
			return false, true
		}
	case "env":
		return ch.env(opts, rest, tail, depth), true
	case "flock":
		if cmd, ok := has(opts, "-c", "--command"); ok {
			return ch.script(cmd, depth+1), true
		}
		if len(rest) > 0 && rest[0].Known && (rest[0].Text == "-c" || rest[0].Text == "--command") {
			if len(rest) < 2 {
				ch.unread("flock -c has no command")
				return false, true
			}
			return ch.script(rest[1], depth+1), true
		}
	case "watch":
		if _, exec := has(opts, "-x", "--exec"); !exec {
			var b strings.Builder
			for i, w := range rest {
				if !w.Known {
					ch.unread("the command watch runs is not known before it runs")
					return false, true
				}
				if i > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(w.Text)
			}
			return ch.script(Word{Text: b.String(), Known: true}, depth+1), true
		}
	}
	if len(rest) == 0 {
		return false, true
	}
	return ch.words(rest, tail, depth+1), true
}

// xargs checks the command xargs runs. Without a replace string, what
// it reads from its input is appended to the words given (tail); with
// one, each word that holds it is not known before it runs, and may be
// an option.
func (ch *checker) xargs(args []Word, depth int) bool {
	x, why := xargsSplit(args)
	if why != "" {
		ch.unread(why)
		return false
	}
	if why := splitValue(x.opts); why != "" {
		ch.unread(why)
	}
	if f, ok := has(x.opts, "-a"); ok {
		ch.secretFile(f, false)
	}
	if len(x.rest) == 0 {
		return false // echo
	}
	// xargs gives the command /dev/null for its standard input, unless
	// it reads its items from a file (-a), which leaves the command its
	// own, or opens the terminal (-o).
	_, file := has(x.opts, "-a")
	_, tty := has(x.opts, "-o")
	if !file && !tty {
		was := ch.stdin
		ch.stdin = false
		defer func() { ch.stdin = was }()
	}
	ok := ch.words(x.rest, x.tail, depth+1)
	if xargsReader(x.rest) {
		// What it reads comes from its input, which the guard does not
		// see: no decision.
		ch.xargsReads = true
		return false
	}
	return ok
}

// xargsArg is how an option of xargs takes its value: none, one it
// requires, or one it takes only attached (-iSTR, --replace=STR).
type xargsArg int

const (
	xargsNone xargsArg = iota
	xargsRequired
	xargsOptional
)

// xargsShort are GNU xargs's short options, as its getopt string has
// them ("+0a:E:e::I:i::l::L:n:oprP:s:txd:").
var xargsShort = map[byte]xargsArg{
	'0': xargsNone, 'o': xargsNone, 'p': xargsNone, 'r': xargsNone, 't': xargsNone, 'x': xargsNone,
	'a': xargsRequired, 'd': xargsRequired, 'E': xargsRequired, 'I': xargsRequired, 'L': xargsRequired,
	'n': xargsRequired, 'P': xargsRequired, 's': xargsRequired,
	'e': xargsOptional, 'i': xargsOptional, 'l': xargsOptional,
}

// xargsLong are its long options, each with the short option it stands
// for ("" for one that has none).
var xargsLong = map[string]struct {
	short string
	arg   xargsArg
}{
	"null":             {"-0", xargsNone},
	"open-tty":         {"-o", xargsNone},
	"interactive":      {"-p", xargsNone},
	"no-run-if-empty":  {"-r", xargsNone},
	"verbose":          {"-t", xargsNone},
	"exit":             {"-x", xargsNone},
	"show-limits":      {"", xargsNone},
	"help":             {"", xargsNone},
	"version":          {"", xargsNone},
	"arg-file":         {"-a", xargsRequired},
	"delimiter":        {"-d", xargsRequired},
	"max-args":         {"-n", xargsRequired},
	"max-procs":        {"-P", xargsRequired},
	"max-chars":        {"-s", xargsRequired},
	"process-slot-var": {"", xargsRequired},
	"eof":              {"-e", xargsOptional},
	"replace":          {"-i", xargsOptional},
	"max-lines":        {"-l", xargsOptional},
}

// xargsWords is what xargsSplit read of xargs's words: its options,
// by their short names, its replace string (-I, -i, --replace), and the
// command it runs, with each word that holds the replace string made
// one not known. tail says what xargs reads may be appended to it.
type xargsWords struct {
	opts    []opt
	replace string
	rest    []Word
	tail    bool
}

// xargsSplit reads xargs's words as GNU xargs's getopt_long does:
// options until the first word that is not one, short ones together
// (-0rI{}), a value attached or the next word, a value that is optional
// only attached, and a long option by a prefix of its name that names
// it alone. why says why they could not be read. With a replace string,
// xargs puts each whole line it reads into every word that holds it and
// appends nothing; a later -L, -l or -n may turn that off, and then both
// are assumed.
func xargsSplit(args []Word) (x xargsWords, why string) {
	cancelled, unknown := false, false
	set := func(name string, v Word) {
		x.opts = append(x.opts, opt{name: name, value: v})
		switch name {
		case "-I", "-i":
			x.replace, cancelled, unknown = v.Text, false, !v.Known
			if name == "-i" && v.Text == "" {
				x.replace = "{}"
			}
		case "-L", "-l", "-n":
			cancelled = cancelled || x.replace != ""
		}
	}
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if !a.Known {
			return x, "an option of xargs is not known before it runs"
		}
		t := a.Text
		if t == "--" {
			i++
			break
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		if strings.HasPrefix(t, "--") {
			name, val, eq := strings.Cut(t[2:], "=")
			long, ok := xargsLong[name]
			if !ok {
				found := 0
				for n, l := range xargsLong {
					if strings.HasPrefix(n, name) {
						long, found = l, found+1
					}
				}
				if found != 1 {
					return x, "an option of xargs it does not know"
				}
			}
			var v Word
			switch {
			case long.arg == xargsOptional:
				v = Word{Text: val, Known: true}
			case eq && long.arg == xargsNone:
				return x, "an option of xargs given a value it does not take"
			case eq:
				v = Word{Text: val, Known: true}
			case long.arg == xargsRequired:
				if i+1 >= len(args) {
					return x, "an option of xargs has no value"
				}
				i++
				v = args[i]
			}
			if long.short == "-i" && eq {
				set("-I", v) // --replace=STR, even empty, as -I STR
			} else {
				set(long.short, v)
			}
			continue
		}
		for j := 1; j < len(t); j++ {
			arg, ok := xargsShort[t[j]]
			if !ok {
				return x, "an option of xargs it does not know"
			}
			name := "-" + t[j:j+1]
			if arg == xargsNone {
				set(name, Word{})
				continue
			}
			v := Word{Text: t[j+1:], Known: true}
			if j+1 == len(t) && arg == xargsRequired {
				if i+1 >= len(args) {
					return x, "an option of xargs has no value"
				}
				i++
				v = args[i]
			}
			if name == "-i" && v.Text != "" {
				name = "-I"
			}
			set(name, v)
			break
		}
	}
	if _, ok := has(x.opts, "-I", "-i"); ok {
		switch {
		case unknown:
			return x, "xargs's replace string is not known before it runs"
		case x.replace == "":
			return x, "xargs's replace string is empty"
		}
	}
	x.tail = x.replace == "" || cancelled
	x.rest = args[i:]
	if x.replace != "" && len(x.rest) > 1 {
		// Not in the program's name, which xargs runs as given.
		x.rest = slices.Clone(x.rest)
		for k, w := range x.rest[1:] {
			x.rest[k+1] = replaced(w, x.replace)
		}
	}
	return x, ""
}

// replaced is w with each r in it standing for a line xargs reads: a
// word not known before it runs, with an expansion where r was.
func replaced(w Word, r string) Word {
	text := w.Text
	if !w.Known && w.pattern != "" {
		text = w.pattern
	}
	if !strings.Contains(text, r) {
		return w
	}
	pattern := strings.ReplaceAll(text, r, string(rune(expansion)))
	return Word{Text: strings.ReplaceAll(pattern, string(rune(expansion)), ""), pattern: pattern, line: true,
		Split: w.Split, param: w.param, subst: w.subst, params: w.params, uses: w.uses}
}

// xargsReader reports whether the command xargs runs, through the
// wrappers it may be given, is a reader or a shell, or not known.
func xargsReader(rest []Word) bool {
	for range maxDepth {
		if len(rest) == 0 {
			return false
		}
		if !rest[0].Known {
			return true
		}
		name := path.Base(filepath.ToSlash(rest[0].Text))
		if reader(name) {
			return true
		}
		if name == "xargs" {
			x, why := xargsSplit(rest[1:])
			if why != "" {
				return true
			}
			rest = x.rest
			continue
		}
		spec, ok := wrappers()[name]
		if !ok {
			return false
		}
		_, _, next, why := spec.split(rest[1:])
		if why != "" {
			return true
		}
		for name == "env" && len(next) > 0 {
			if _, ok := envAssign(next[0]); !ok {
				break
			}
			next = next[1:]
		}
		rest = next
	}
	return true
}

// envAssign is the NAME (or NAME+) of a word env takes as NAME=value:
// one that begins NAME= as env receives it, which a word not known
// before it runs does when NAME= is written out in front of its first
// expansion, glob or brace list. Quotes do not matter to env.
func envAssign(w Word) (string, bool) {
	if w.Known {
		return assignName(w.Text)
	}
	lit := w.Text
	if w.pattern != "" {
		lit = w.pattern
	}
	if i := strings.IndexAny(lit, "\x00*?[{"); i >= 0 {
		lit = lit[:i]
	}
	return assignName(lit)
}

// env checks env's assignments and the command it runs; -S's string is
// read as a command. An assignment is read by its name, its value known
// or not, as one in front of a command is (ar-rwejvgwq).
func (ch *checker) env(opts []opt, rest []Word, tail bool, depth int) bool {
	ok := true
	if _, cd := has(opts, "-C", "--chdir"); cd {
		ch.dirChanged = true
	}
	if s, split := has(opts, "-S", "--split-string"); split {
		if len(rest) > 0 {
			ch.unread("env -S with arguments after its string")
			return false
		}
		return ch.script(s, depth+1)
	}
	for len(rest) > 0 {
		w := rest[0]
		name, ok2 := envAssign(w)
		if !ok2 || strings.HasSuffix(name, "+") {
			break
		}
		// As a NAME=value in front of a command (Parse): the value as
		// the word has it after NAME=, known or not.
		value := w
		value.Text = w.Text[len(name)+1:]
		if value.pattern != "" {
			value.pattern = value.pattern[len(name)+1:]
		}
		if !ch.assign(Assign{Name: name, Value: value}) {
			ok = false
		}
		if !w.Known {
			// The value is not read, and an expansion the shell splits
			// may make words of the command: a rule on the name denies it
			// above, and otherwise it stays unreadable.
			ch.unread("a value env sets is not known before it runs")
		}
		if gitPathspecVar(name) {
			saved := ch.gitPathEnv
			defer func() { ch.gitPathEnv = saved }()
			ch.gitPathEnv = true
		}
		if gitEnvVar(name) {
			// The command env runs makes its repository there (gitWrites).
			saved := ch.gitEnvDirs
			defer func() { ch.gitEnvDirs = saved }()
			ch.gitEnvDirs = append(slices.Clip(ch.gitEnvDirs), value)
		}
		rest = rest[1:]
	}
	if len(rest) == 0 {
		ch.secretEnv(opts) // prints the environment
		return false
	}
	return ch.words(rest, tail, depth+1) && ok
}

// shellArgs are a shell's options: i is the index of its first operand
// (the -c string, or the script file), cmode, stdin and interactive say
// -c, -s and -i were given, and rc are the files --rcfile and
// --init-file name. why says why the options could not be read.
type shellArgs struct {
	i                         int
	cmode, stdin, interactive bool
	rc                        []Word
	why                       string
	unknown                   bool // args[i] is a word not known before it runs
}

// readShellArgs reads a shell's options from its arguments.
func readShellArgs(args []Word) shellArgs {
	var s shellArgs
loop:
	for s.i < len(args) {
		a := args[s.i]
		if !a.Known {
			s.why = "a shell's option is not known before it runs"
			s.unknown = true
			return s
		}
		t := a.Text
		switch {
		case t == "--" || t == "-":
			s.i++
			break loop
		case t == "--rcfile" || t == "--init-file":
			if s.i+1 < len(args) {
				s.rc = append(s.rc, args[s.i+1])
			}
			s.i += 2
		case strings.HasPrefix(t, "--"):
			switch t {
			case "--login", "--norc", "--noprofile", "--posix", "--restricted", "--noediting", "--verbose":
				s.i++
			default:
				s.why = "a shell's option it does not know"
				return s
			}
		case len(t) > 1 && (t[0] == '-' || t[0] == '+'):
			s.i++
			for _, f := range t[1:] {
				switch f {
				case 'c':
					s.cmode = true
				case 's':
					s.stdin = true
				case 'i':
					s.interactive = true
				case 'o', 'O':
					s.i++ // the option's name
				}
			}
		default:
			break loop
		}
	}
	return s
}

// script is the file a shell may run: its first operand, unless -c or
// -s gave it its commands. With -i and an operand, bash and dash run the
// operand. A word not known before it runs that does
// not begin as an option (~/.ssh/id_ed25519, "$PWD/x") may be that file.
func (s shellArgs) script(args []Word) (Word, bool) {
	if s.cmode || s.stdin || s.i >= len(args) {
		return Word{}, false
	}
	if s.unknown {
		w := args[s.i]
		if strings.HasPrefix(w.Text, "-") || strings.HasPrefix(w.Text, "+") {
			return Word{}, false
		}
		return w, true
	}
	if s.why != "" {
		return Word{}, false
	}
	return args[s.i], true
}

// shell checks what sh, bash, zsh, dash, ksh or ash runs: the string after
// -c, or a script file with its arguments. A shell that reads its
// commands from standard input cannot be read.
func (ch *checker) shell(args []Word, depth int) bool {
	s := readShellArgs(args)
	if s.why != "" {
		ch.unread(s.why)
		return false
	}
	i := s.i
	switch {
	case s.cmode && i < len(args):
		return ch.script(args[i], depth+1)
	case s.cmode, s.stdin, s.interactive, i >= len(args):
		ch.unread("a shell reads its commands from standard input")
		return false
	}
	// A script file: checked as the program it is.
	file := args[i]
	if file.Known && !strings.Contains(file.Text, "/") {
		file.Text = "./" + file.Text
	}
	return ch.words(append([]Word{file}, args[i+1:]...), false, depth+1)
}
