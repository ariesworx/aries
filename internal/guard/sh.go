package guard

import (
	"strings"
)

// The parser's limits (docs/design/guard.md §5): a longer command, or one
// nested deeper, cannot be read.
const (
	maxSource = 64 << 10
	maxDepth  = 8
)

// paramUse is one parameter expansion in a word. kind is "value" when
// the parameter's value is substituted ($name, ${name}, ${name:-word},
// ${name-word}, ${name:=word}, ${name=word}), "alt" when another word
// or nothing is substituted and the value is not (${name:+word},
// ${name+word}), and "other" for a length, a substring, a pattern, a
// transform or an indirect expansion.
type paramUse struct {
	name, kind string
}

// Word is one word of a command after quote removal. Known says its text
// is what the shell passes: false when an unquoted or double-quoted
// expansion ($VAR, $(…), `…`), a glob, a brace expansion or a tilde could
// make it something else, and then Text is only what the source held.
type Word struct {
	Text  string
	Known bool
	// Split says the shell could make several words of it, or none: an
	// unquoted expansion, a backquote, a glob or a brace list, or "$@"
	// or an array's [@] in double quotes; and, in a script that makes a
	// nameref or expands ${!…}, any parameter in double quotes (Parse).
	// Only an unknown word splits.
	Split bool
	// param says a parameter is expanded in double quotes ("$r"), which
	// a nameref or an indirection could make several words.
	param bool
	// params are the parameters this word expands (`$NAME`, `${NAME…}`):
	// the name only. A command substitution and the special parameters
	// are not among them. The shell's value is not. uses are those
	// expansions with how each is used; every name in params has one,
	// in the same order.
	params []string
	uses   []paramUse
	// pattern is Text with a NUL where each expansion, or an escape of
	// $'…' not decoded, was: what the word could become, for a match
	// against a path (secrets.go's globHit). It is empty when there is
	// none. subst says the word holds a command substitution.
	pattern string
	subst   bool
	// line says xargs puts a line it reads in this word (-I): read as
	// the arguments xargs appends are.
	line bool
}

// Assign is a NAME=value in front of a command, or a command of its own.
type Assign struct {
	Name  string
	Value Word
}

// Redir is a redirection. Write says it opens Target for writing (>,
// >>, >|, &>, &>>, <>, >&FILE); a duplication of a descriptor (2>&1)
// and a here-document have no Target to check.
type Redir struct {
	Op     string
	Target Word
	Write  bool
}

// Command is one simple command: the assignments in front of it, its
// words (the program first) and its redirections. A command of
// assignments or redirections alone has no words.
type Command struct {
	Assigns []Assign
	Words   []Word
	Redirs  []Redir
}

// Script is what Parse read of a command line: every simple command in
// it, those in pipelines, lists, compound commands and command and
// process substitutions included, each substitution before the command
// that holds it. Unreadable, when not empty, is why some part of the
// line could not be read; Commands then holds only what was.
type Script struct {
	Commands   []Command
	Unreadable string
	// LoopNames are the names for loops assign to, and LoopWords the
	// words they assign; a loop word's parameters are among Params.
	LoopNames []string
	LoopWords []Word
	// Params are parameters an unquoted here-document or a for loop's
	// list expands. A command word's own expansions are on the word.
	Params []string
	// Stdin says some command in the line may read a standard input the
	// line gives it: the line has a pipe (| or |&), or a redirection
	// that reads (<, <<, <<-, <<<, <>, <&) or names descriptor 0. The
	// parser keeps no pipelines, so which command reads it is not known.
	Stdin bool
	// Background says a command in the line runs in the background (&).
	Background bool
	// Defaults are the default assignments, ${NAME:=word} and
	// ${NAME=word}, anywhere in the line: each sets NAME for the rest of
	// it, and set -a exports it.
	Defaults []Assign
}

// Parse reads src as POSIX sh, with bash's [[ … ]], |&, &>, <<<, $'…' and
// <( … ). It runs nothing and expands nothing; what it is not sure of,
// it calls unreadable rather than guess.
func Parse(src string) Script {
	p := &parser{src: src}
	if len(src) > maxSource {
		p.fail("the command is longer than 64 KiB")
		return p.out
	}
	if strings.IndexByte(src, 0) >= 0 {
		p.fail("a NUL byte")
		return p.out
	}
	p.list(0, false)
	if p.out.Unreadable == "" && p.pos < len(p.src) {
		p.fail("unexpected " + quoteChar(p.src[p.pos]))
	}
	if p.out.Unreadable == "" && len(p.pending) > 0 {
		p.fail("a here-document has no end")
	}
	// A nameref to an array's [@] (declare -n r='a[@]'), or an indirect
	// ${!x} with x=@, makes a quoted "$r" several words. Where the script
	// could do either, every quoted parameter splits.
	if p.indirect || namerefs(p.out.Commands) {
		for i := range p.out.Commands {
			for j, w := range p.out.Commands[i].Words {
				if w.param {
					p.out.Commands[i].Words[j].Split = true
				}
			}
		}
	}
	return p.out
}

// namerefs reports whether a script may make a nameref: declare,
// typeset or local, wherever it stands among a command's words
// (builtin declare), followed by a flag word holding n (-n, -rn, +n),
// or by an unknown word that could be one.
func namerefs(cmds []Command) bool {
	for _, c := range cmds {
		for i, w := range c.Words {
			if !w.Known || w.Text != "declare" && w.Text != "typeset" && w.Text != "local" {
				continue
			}
			for _, a := range c.Words[i+1:] {
				t := a.Text
				switch {
				case !a.Known && (t == "" || t[0] == '-' || t[0] == '+'):
					return true
				case a.Known && len(t) > 1 && (t[0] == '-' || t[0] == '+') && strings.ContainsRune(t[1:], 'n'):
					return true
				}
			}
		}
	}
	return false
}

// heredoc is a here-document whose body is still to be read, at the
// next newline.
type heredoc struct {
	delim string
	tabs  bool // <<-: leading tabs are stripped
	raw   bool // the delimiter was quoted: no expansion in the body
}

type parser struct {
	src     string
	pos     int
	out     Script
	pending []heredoc
	// indirect says the script expands ${!…} somewhere.
	indirect bool
}

func (p *parser) fail(why string) {
	if p.out.Unreadable == "" {
		p.out.Unreadable = why
	}
	p.pos = len(p.src)
}

func (p *parser) failed() bool { return p.out.Unreadable != "" }

func quoteChar(c byte) string { return "`" + string(c) + "`" }

func (p *parser) peek(s string) bool { return strings.HasPrefix(p.src[p.pos:], s) }

// blanks skips spaces, tabs and line continuations.
func (p *parser) blanks() {
	for p.pos < len(p.src) {
		switch {
		case p.src[p.pos] == ' ' || p.src[p.pos] == '\t':
			p.pos++
		case p.peek("\\\n"):
			p.pos += 2
		default:
			return
		}
	}
}

// comment skips a comment to the end of its line.
func (p *parser) comment() {
	for p.pos < len(p.src) && p.src[p.pos] != '\n' {
		p.pos++
	}
}

// newline consumes a newline and the bodies of the here-documents its
// line began.
func (p *parser) newline() {
	p.pos++
	pending := p.pending
	p.pending = nil
	for _, h := range pending {
		p.heredocBody(h)
		if p.failed() {
			return
		}
	}
}

func (p *parser) heredocBody(h heredoc) {
	for {
		if p.pos >= len(p.src) {
			p.fail("a here-document has no end")
			return
		}
		line := p.src[p.pos:]
		if end := strings.IndexByte(line, '\n'); end >= 0 {
			line = line[:end]
			p.pos += end + 1
		} else {
			p.pos = len(p.src)
		}
		if h.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == h.delim {
			return
		}
		if !h.raw && (strings.Contains(line, "$(") || strings.Contains(line, "`") || strings.Contains(line, "${")) {
			p.fail("a here-document runs a command substitution")
			return
		}
		if !h.raw {
			p.out.Params = append(p.out.Params, lineParams(line)...)
		}
	}
}

// list reads commands joined by operators and newlines until the end, or
// a `)` when inParen; depth is the nesting so far.
func (p *parser) list(depth int, inParen bool) {
	if depth > maxDepth {
		p.fail("the command is nested more than eight deep")
		return
	}
	needCmd := false // after &&, || or |: a command must follow
	prev := false    // a command came last: &&, || or | may follow
	for !p.failed() {
		p.blanks()
		if p.pos >= len(p.src) {
			break
		}
		c := p.src[p.pos]
		switch {
		case c == '#':
			p.comment()
		case c == '\n':
			p.newline()
		case c == ')':
			if !inParen {
				p.fail("unexpected `)`")
				return
			}
			if needCmd {
				p.fail("an operator has no command after it")
			}
			return
		case p.peek(";;"):
			p.fail("`;;` outside case")
			return
		case p.peek("&&") || p.peek("||") || p.peek("|&"):
			if needCmd || !prev {
				p.fail("an operator has no command before it")
				return
			}
			p.out.Stdin = p.out.Stdin || p.peek("|&")
			p.pos += 2
			needCmd = true
			continue
		case c == '|':
			if needCmd || !prev {
				p.fail("an operator has no command before it")
				return
			}
			p.pos++
			p.out.Stdin = true
			needCmd = true
			continue
		case c == ';' || (c == '&' && !p.peek("&>")):
			p.out.Background = p.out.Background || c == '&'
			p.pos++
		default:
			at := p.pos
			p.command(depth)
			if p.pos == at && !p.failed() {
				p.fail("unexpected " + quoteChar(c))
			}
			needCmd, prev = false, true
			continue
		}
		prev = false
		if needCmd && !p.failed() && c != '\n' && c != '#' {
			p.fail("an operator has no command after it")
		}
	}
	if needCmd && !p.failed() {
		p.fail("an operator has no command after it")
	}
}

// reserved words that open or continue a compound command, after which
// a command follows; and those that end one.
var (
	openers = map[string]bool{"if": true, "then": true, "else": true, "elif": true, "do": true,
		"while": true, "until": true, "!": true, "{": true}
	closers = map[string]bool{"fi": true, "done": true, "}": true, "esac": true}
	refused = map[string]string{
		"case": "case", "select": "select", "function": "a function", "coproc": "coproc",
	}
)

// command reads one command at the parser's position: a compound
// command's opening word, a subshell, [[ … ]] or a simple command.
func (p *parser) command(depth int) {
	if p.peek("(") {
		if p.peek("((") {
			p.fail("arithmetic")
			return
		}
		p.pos++
		p.list(depth+1, true)
		if !p.closeParen() {
			return
		}
		p.simple(depth, nil, true)
		return
	}
	if c := p.src[p.pos]; c == '<' || c == '>' || c == '&' {
		p.simple(depth, nil, false)
		return
	}
	start, seen := p.pos, len(p.out.Commands)
	w, plain, ok := p.word(depth)
	if !ok {
		return
	}
	p.out.Commands = p.out.Commands[:seen] // read again below, by simple
	if plain {
		switch {
		case openers[w.Text]:
			return // a command follows, which list reads
		case closers[w.Text]:
			p.simple(depth, nil, true) // redirections of the compound command
			return
		case refused[w.Text] != "":
			p.fail(refused[w.Text] + " is not read")
			return
		case w.Text == "for":
			p.forLoop(depth)
			return
		case w.Text == "[[":
			p.test(depth)
			return
		}
	}
	p.pos = start
	p.simple(depth, nil, false)
}

// forLoop reads `for NAME [in WORDS]` up to its separator; the body
// follows as commands after `do`.
func (p *parser) forLoop(depth int) {
	p.blanks()
	if p.peek("((") {
		p.fail("arithmetic")
		return
	}
	name, plain, ok := p.word(depth)
	if !ok || !plain {
		p.fail("a for loop without a name")
		return
	}
	p.out.LoopNames = append(p.out.LoopNames, name.Text)
	p.blanks()
	if !p.peek("in") || (len(p.src) > p.pos+2 && !isBreak(p.src[p.pos+2])) {
		return
	}
	p.pos += 2
	for !p.failed() {
		p.blanks()
		if p.pos >= len(p.src) || p.src[p.pos] == ';' || p.src[p.pos] == '\n' {
			return
		}
		if isMeta(p.src[p.pos]) {
			p.fail("unexpected " + quoteChar(p.src[p.pos]) + " in a for loop")
			return
		}
		w, _, ok := p.word(depth)
		if !ok {
			return
		}
		p.out.Params = append(p.out.Params, w.params...)
		p.out.LoopWords = append(p.out.LoopWords, w)
	}
}

// test reads the words of [[ … ]] after its opening, where && || < > (
// ) and ! are the test's own and run nothing.
func (p *parser) test(depth int) {
	cmd := Command{Words: []Word{{Text: "[[", Known: true}}}
	for !p.failed() {
		p.blanks()
		if p.pos >= len(p.src) || p.src[p.pos] == '\n' {
			p.fail("[[ without ]]")
			return
		}
		if p.peek("]]") && (p.pos+2 == len(p.src) || isBreak(p.src[p.pos+2])) {
			p.pos += 2
			cmd.Words = append(cmd.Words, Word{Text: "]]", Known: true})
			break
		}
		if op := p.testOp(); op != "" {
			p.pos += len(op)
			cmd.Words = append(cmd.Words, Word{Text: op, Known: true})
			continue
		}
		if w, _, ok := p.word(depth); ok {
			cmd.Words = append(cmd.Words, w)
		}
	}
	if !p.failed() {
		p.out.Commands = append(p.out.Commands, cmd)
	}
}

// testOp is the operator of [[ … ]] at the parser's position, if any.
func (p *parser) testOp() string {
	for _, op := range []string{"&&", "||", "<", ">", "(", ")", "!"} {
		if p.peek(op) {
			return op
		}
	}
	return ""
}

// closeParen consumes the `)` a list stopped at, or fails when the input
// ended first.
func (p *parser) closeParen() bool {
	if p.failed() {
		return false
	}
	if p.pos >= len(p.src) || p.src[p.pos] != ')' {
		p.fail("a `(` is not closed")
		return false
	}
	p.pos++
	return true
}

// isMeta reports whether c ends an unquoted word.
func isMeta(c byte) bool {
	switch c {
	case ' ', '\t', '\n', ';', '&', '|', '(', ')', '<', '>':
		return true
	}
	return false
}

// isBreak reports whether c may follow a reserved word.
func isBreak(c byte) bool { return isMeta(c) }

// simple reads a simple command's assignments, words and redirections.
// With redirsOnly, it reads only redirections: those after a compound
// command, which apply to it.
func (p *parser) simple(depth int, cmd *Command, redirsOnly bool) {
	if cmd == nil {
		cmd = &Command{}
	}
	for !p.failed() {
		p.blanks()
		if p.pos >= len(p.src) {
			break
		}
		c := p.src[p.pos]
		if (c == '<' || c == '>') && p.pos+1 < len(p.src) && p.src[p.pos+1] == '(' {
			if redirsOnly {
				p.fail("unexpected process substitution")
				return
			}
			p.pos += 2
			p.list(depth+1, true)
			if !p.closeParen() {
				return
			}
			cmd.Words = append(cmd.Words, Word{})
			continue
		}
		if p.redirect(depth, cmd) {
			continue
		}
		if p.failed() {
			return
		}
		if c == '(' {
			p.fail("a function or an unexpected `(`")
			return
		}
		if c == '#' || isMeta(c) {
			break
		}
		if redirsOnly {
			p.fail("unexpected word after a compound command")
			return
		}
		start := p.pos
		w, _, ok := p.word(depth)
		if !ok {
			return
		}
		if len(cmd.Words) == 0 {
			if name, ok := assignName(p.src[start:p.pos]); ok {
				v := w
				v.Text = w.Text[len(name)+1:]
				name = strings.TrimSuffix(name, "+")
				cmd.Assigns = append(cmd.Assigns, Assign{Name: name, Value: v})
				continue
			}
		}
		cmd.Words = append(cmd.Words, w)
	}
	if len(cmd.Assigns)+len(cmd.Words)+len(cmd.Redirs) > 0 {
		p.out.Commands = append(p.out.Commands, *cmd)
	}
}

// assignName is the NAME (or NAME+) of raw when raw, as written, begins
// NAME= or NAME+= with NAME unquoted.
func assignName(raw string) (string, bool) {
	i := 0
	for i < len(raw) && (raw[i] == '_' || raw[i] >= 'a' && raw[i] <= 'z' || raw[i] >= 'A' && raw[i] <= 'Z' || i > 0 && raw[i] >= '0' && raw[i] <= '9') {
		i++
	}
	if i == 0 {
		return "", false
	}
	if strings.HasPrefix(raw[i:], "=") {
		return raw[:i], true
	}
	if strings.HasPrefix(raw[i:], "+=") {
		return raw[:i+1], true
	}
	return "", false
}

// redirOps are the redirection operators, longest first.
var redirOps = []string{"&>>", "<<<", "<<-", "&>", ">>", ">|", ">&", "<<", "<>", "<&", ">", "<"}

// redirect reads a redirection at the parser's position, with the
// descriptor number in front of it if any, into cmd. It reports whether
// there was one.
func (p *parser) redirect(depth int, cmd *Command) bool {
	i := p.pos
	for i < len(p.src) && p.src[i] >= '0' && p.src[i] <= '9' {
		i++
	}
	op := ""
	for _, o := range redirOps {
		if strings.HasPrefix(p.src[i:], o) {
			op = o
			break
		}
	}
	if op == "" || (i > p.pos && op[0] == '&') {
		return false
	}
	if op[0] == '<' || (i > p.pos && strings.TrimLeft(p.src[p.pos:i], "0") == "") {
		p.out.Stdin = true
	}
	p.pos = i + len(op)
	p.blanks()
	if p.pos >= len(p.src) || isMeta(p.src[p.pos]) {
		p.fail("a redirection without a file")
		return false
	}
	if op == "<<" || op == "<<-" {
		start := p.pos
		w, _, ok := p.word(depth)
		if !ok {
			return false
		}
		raw := p.src[start:p.pos]
		if !w.Known && !strings.ContainsAny(raw, `'"\`) {
			p.fail("a here-document's delimiter is not plain")
			return false
		}
		p.pending = append(p.pending, heredoc{delim: w.Text, tabs: op == "<<-", raw: strings.ContainsAny(raw, `'"\`)})
		cmd.Redirs = append(cmd.Redirs, Redir{Op: op})
		return true
	}
	w, _, ok := p.word(depth)
	if !ok {
		return false
	}
	r := Redir{Op: op, Target: w}
	switch op {
	case ">", ">>", ">|", "&>", "&>>", "<>":
		r.Write = true
	case ">&":
		r.Write = !w.Known || !isDup(w.Text)
	}
	cmd.Redirs = append(cmd.Redirs, r)
	return true
}

// isDup reports whether s, after >& or <&, names a descriptor or `-`.
func isDup(s string) bool {
	if s == "-" {
		return true
	}
	s = strings.TrimSuffix(s, "-")
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// word reads one word at the parser's position, removing quotes as the
// shell would, and the commands in its substitutions into the script.
// plain says the word was written with no quoting or expansion at all,
// which a reserved word must be.
func (p *parser) word(depth int) (w Word, plain, ok bool) {
	var b strings.Builder
	var params []string
	var uses []paramUse
	known, plain, split, param, subst := true, true, false, false, false
	// An unquoted [ or { seen before, which an unquoted ] or } after it
	// makes a glob or a brace list. A quoted ] or } does not close one,
	// and the main loop alone knows what is quoted: $'…', "…" with the
	// substitutions in it.
	bracket, brace := false, false
	open := -1  // where the last unquoted { was
	first := -1 // where the first unquoted { was
	start := p.pos
	if p.pos < len(p.src) && p.src[p.pos] == '~' {
		known = false
	}
	for p.pos < len(p.src) && !p.failed() {
		c := p.src[p.pos]
		if isMeta(c) {
			break
		}
		switch c {
		case 0:
			p.fail("a NUL byte")
		case '\\':
			plain = false
			switch {
			case p.peek("\\\n"):
				p.pos += 2
			case p.pos+1 < len(p.src):
				b.WriteByte(p.src[p.pos+1])
				p.pos += 2
			default:
				b.WriteByte('\\')
				p.pos++
			}
		case '\'':
			plain = false
			end := strings.IndexByte(p.src[p.pos+1:], '\'')
			if end < 0 {
				p.fail("a single quote is not closed")
				break
			}
			b.WriteString(p.src[p.pos+1 : p.pos+1+end])
			p.pos += end + 2
		case '"':
			plain = false
			p.pos++
			k, s, pr, sub, ps, us := p.doubleQuoted(depth, &b)
			known, split, param, subst = known && k, split || s, param || pr, subst || sub
			params = append(params, ps...)
			uses = append(uses, us...)
		case '$':
			plain = false
			switch {
			case p.peek("$'"):
				if !p.ansiC(&b) {
					known = false
				}
			case p.peek("$\""):
				p.pos += 2
				k, s, pr, sub, ps, us := p.doubleQuoted(depth, &b)
				known, split, param, subst = known && k, split || s, param || pr, subst || sub
				params = append(params, ps...)
				uses = append(uses, us...)
			default:
				at := p.pos
				if name, kind, exp := p.dollar(depth, &b); exp {
					b.WriteByte(0)
					subst = subst || strings.HasPrefix(p.src[at:], "$(")
					known, split = false, true
					if name != "" {
						params = append(params, name)
						uses = append(uses, paramUse{name, kind})
					}
				}
			}
		case '`':
			plain = false
			known, split, subst = false, true, true
			p.backquote(depth)
			b.WriteByte(0)
		case '*', '?':
			known, split = false, true
			b.WriteByte(c)
			p.pos++
		case '[', '{':
			bracket, brace = bracket || c == '[', brace || c == '{'
			if c == '{' {
				open = p.pos
				if first < 0 {
					first = p.pos
				}
			}
			b.WriteByte(c)
			p.pos++
		case ']', '}':
			// An empty {} is no brace list: find's {}, and xargs's
			// -I{}, are words as they are. Nor is a {} with no comma
			// or .. in it, which bash and zsh leave as written: gh
			// api's repos/{owner}/{repo}/ (ar-rsml2u5f). The comma or
			// .. is looked for in the word's text as written from its
			// first {, quotes and all, so a quoted one, which the
			// shell would not count, makes the word unknown too.
			if c == ']' && bracket || c == '}' && brace && open != p.pos-1 && mayBeBraceList(p.src[first:p.pos]) {
				known, split = false, true
			}
			b.WriteByte(c)
			p.pos++
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	if p.failed() {
		return Word{}, false, false
	}
	if p.pos == start {
		p.fail("an empty word")
		return Word{}, false, false
	}
	text, pattern := b.String(), ""
	if strings.IndexByte(text, 0) >= 0 {
		pattern, text = text, strings.ReplaceAll(text, "\x00", "")
	}
	return Word{Text: text, Known: known, Split: split && !known, param: param, params: params,
		uses: uses, pattern: pattern, subst: subst}, plain, true
}

// mayBeBraceList says whether a word's text as written, from its first
// unquoted { to an unquoted } that closes one, could be a brace list:
// it holds a comma or .., quoted or not.
func mayBeBraceList(src string) bool {
	return strings.Contains(src, ",") || strings.Contains(src, "..")
}

// doubleQuoted reads the inside of "…" after its opening quote into b,
// and reports whether its text is known, and whether it could be split
// all the same: "$@", an expansion ${…} naming @ ("${a[@]}"), and an
// indirect one, ${!…}, whose name could be @ or an array's [@].
func (p *parser) doubleQuoted(depth int, b *strings.Builder) (known, split, param, subst bool, params []string, uses []paramUse) {
	known = true
	for p.pos < len(p.src) && !p.failed() {
		c := p.src[p.pos]
		switch c {
		case '"':
			p.pos++
			return known, split, param, subst, params, uses
		case '\\':
			if p.pos+1 < len(p.src) && strings.IndexByte("$`\"\\\n", p.src[p.pos+1]) >= 0 {
				if p.src[p.pos+1] != '\n' {
					b.WriteByte(p.src[p.pos+1])
				}
				p.pos += 2
				continue
			}
			b.WriteByte('\\')
			p.pos++
		case '$':
			start := p.pos
			name, kind, exp := p.dollar(depth, b)
			if exp {
				b.WriteByte(0)
				subst = subst || strings.HasPrefix(p.src[start:], "$(")
				known = false
				if name != "" {
					params = append(params, name)
					uses = append(uses, paramUse{name, kind})
				}
				span := p.src[start:p.pos]
				if span == "$@" || strings.HasPrefix(span, "${!") ||
					strings.HasPrefix(span, "${") && strings.Contains(span, "@") {
					split = true
				}
				// A parameter, not a command substitution.
				param = param || !strings.HasPrefix(span, "$(")
			}
		case '`':
			known, subst = false, true
			p.backquote(depth)
			b.WriteByte(0)
		case 0:
			p.fail("a NUL byte")
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	p.fail("a double quote is not closed")
	return false, false, false, false, nil, nil
}

// dollar reads what follows a `$`. name is the parameter it expands
// when it is one (`$NAME`, `${NAME…}`); a command substitution and the
// special parameters have none. kind is how a parameter is used
// (paramUse). A lone `$` is the character itself, written to b, and is
// not an expansion.
func (p *parser) dollar(depth int, b *strings.Builder) (name, kind string, exp bool) {
	p.pos++ // the $
	if p.pos >= len(p.src) {
		b.WriteByte('$')
		return "", "", false
	}
	c := p.src[p.pos]
	switch {
	case c == '(':
		if p.peek("((") {
			p.fail("arithmetic")
			return "", "", true
		}
		p.pos++
		p.list(depth+1, true)
		p.closeParen()
		return "", "", true
	case c == '{':
		end := strings.IndexByte(p.src[p.pos:], '}')
		if end < 0 {
			p.fail("a ${ is not closed")
			return "", "", true
		}
		inner := p.src[p.pos+1 : p.pos+end]
		if strings.ContainsAny(inner, "$`'\"\\{") {
			p.fail("a parameter expansion holds an expansion or quotes")
			return "", "", true
		}
		if strings.HasPrefix(inner, "!") {
			p.indirect = true
		}
		p.pos += end + 1
		if a, ok := paramDefault(inner); ok {
			p.out.Defaults = append(p.out.Defaults, a)
		}
		name, kind = paramClass(inner)
		return name, kind, true
	case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		start := p.pos
		for p.pos < len(p.src) && (p.src[p.pos] == '_' || p.src[p.pos] >= 'a' && p.src[p.pos] <= 'z' ||
			p.src[p.pos] >= 'A' && p.src[p.pos] <= 'Z' || p.src[p.pos] >= '0' && p.src[p.pos] <= '9') {
			p.pos++
		}
		return p.src[start:p.pos], "value", true
	case c >= '0' && c <= '9' || strings.IndexByte("@*#?$!-", c) >= 0:
		p.pos++
		return "", "", true
	}
	b.WriteByte('$')
	return "", "", false
}

// paramClass is the parameter ${inner} names and how the expansion uses
// it. The name is paramName's; kind is paramUse's.
func paramClass(inner string) (name, kind string) {
	name = paramName(inner)
	if name == "" || name == indirectParam {
		return name, "other"
	}
	if strings.HasPrefix(inner, "#") {
		return name, "other" // ${#name}: the length
	}
	rest := inner[len(identAt(inner)):]
	if strings.HasPrefix(rest, "[") { // ${name[i]} and an operator after ]
		i := strings.IndexByte(rest, ']')
		if i < 0 {
			return name, "other"
		}
		rest = rest[i+1:]
	}
	switch {
	case rest == "":
		return name, "value"
	case strings.HasPrefix(rest, ":+"), strings.HasPrefix(rest, "+"):
		return name, "alt"
	case strings.HasPrefix(rest, ":-"), strings.HasPrefix(rest, "-"),
		strings.HasPrefix(rest, ":="), strings.HasPrefix(rest, "="):
		return name, "value"
	default:
		return name, "other"
	}
}

// paramDefault reads ${inner} as a default assignment, ${NAME:=word} or
// ${NAME=word} (an array's element ${NAME[i]:=word} sets NAME), which
// sets NAME to word when it is unset (or empty): the assignment, and
// ok. The word is known unless a tilde could expand in it; the caller
// has refused an expansion or a quote in inner. An indirect ${!x:=…}
// is not one: it names no variable here.
func paramDefault(inner string) (Assign, bool) {
	name := identAt(inner)
	if name == "" {
		return Assign{}, false
	}
	rest := inner[len(name):]
	if strings.HasPrefix(rest, "[") {
		i := strings.IndexByte(rest, ']')
		if i < 0 {
			return Assign{}, false
		}
		rest = rest[i+1:]
	}
	v, ok := strings.CutPrefix(rest, ":=")
	if !ok {
		if v, ok = strings.CutPrefix(rest, "="); !ok {
			return Assign{}, false
		}
	}
	return Assign{Name: name, Value: Word{Text: v, Known: !strings.Contains(v, "~")}}, true
}

// paramName is the parameter ${inner} names, without its operator.
// An indirect expansion (${!name}) names whatever that variable holds,
// which is not known here: its name is indirectParam.
func paramName(inner string) string {
	if inner == "" || inner == "!" {
		return ""
	}
	if inner[0] == '!' {
		// ${!prefix*}, ${!prefix@} and ${!arr[@]} expand names or keys,
		// not values; any other ${!name…} expands what name names.
		rest := inner[1+len(identAt(inner[1:])):]
		if identAt(inner[1:]) != "" && (rest == "*" || rest == "@" || rest == "[@]" || rest == "[*]") {
			return ""
		}
		return indirectParam
	}
	if inner[0] == '#' && inner != "#" {
		inner = inner[1:]
	}
	return identAt(inner)
}

// identAt is the identifier s starts with, or "" when it does not.
func identAt(s string) string {
	if s == "" {
		return ""
	}
	if !identByte(s[0], false) {
		return ""
	}
	i := 1
	for i < len(s) && identByte(s[i], true) {
		i++
	}
	return s[:i]
}

func identByte(c byte, digit bool) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || digit && c >= '0' && c <= '9'
}

// lineParams are the parameters an unquoted here-document line expands.
func lineParams(line string) []string {
	var out []string
	for i := 0; i < len(line); i++ {
		if line[i] != '$' || i+1 >= len(line) {
			continue
		}
		rest := line[i+1:]
		if rest[0] == '{' {
			end := strings.IndexByte(rest, '}')
			if end < 0 {
				continue
			}
			if n := paramName(rest[1:end]); n != "" {
				out = append(out, n)
			}
			i += end
			continue
		}
		if n := identAt(rest); n != "" {
			out = append(out, n)
			i += len(n)
		}
	}
	return out
}

// ansiC reads $'…' into b, and reports whether it decoded every escape.
func (p *parser) ansiC(b *strings.Builder) bool {
	p.pos += 2
	known := true
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch c {
		case '\'':
			p.pos++
			return known
		case '\\':
			if p.pos+1 >= len(p.src) {
				p.fail("a $' is not closed")
				return false
			}
			e := p.src[p.pos+1]
			p.pos += 2
			if r, ok := ansiEscapes[e]; ok {
				b.WriteByte(r)
			} else {
				// \x, \u, \U, \c and octal are not decoded: the
				// pattern holds a NUL for them, and their digits are
				// skipped.
				known = false
				b.WriteByte(0)
				p.pos += ansiDigits(e, p.src[p.pos:])
			}
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	p.fail("a $' is not closed")
	return false
}

// ansiDigits is how many bytes of s, after the escape \e, the escape
// takes: hex digits after \x (2), \u (4) and \U (8), octal digits
// after \0-\7 (3 with the first), and one character after \c.
func ansiDigits(e byte, s string) int {
	limit, ok := 0, func(byte) bool { return false }
	hex := func(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }
	switch {
	case e == 'x':
		limit, ok = 2, hex
	case e == 'u':
		limit, ok = 4, hex
	case e == 'U':
		limit, ok = 8, hex
	case e >= '0' && e <= '7':
		limit, ok = 2, func(c byte) bool { return c >= '0' && c <= '7' }
	case e == 'c':
		if s != "" && s[0] != '\'' {
			return 1
		}
		return 0
	}
	n := 0
	for n < limit && n < len(s) && ok(s[n]) {
		n++
	}
	return n
}

var ansiEscapes = map[byte]byte{'a': '\a', 'b': '\b', 'e': 0x1b, 'E': 0x1b, 'f': '\f', 'n': '\n',
	'r': '\r', 't': '\t', 'v': '\v', '\\': '\\', '\'': '\'', '"': '"', '?': '?'}

// backquote reads `…` and parses what it holds as a script of its own.
func (p *parser) backquote(depth int) {
	p.pos++
	var b strings.Builder
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '`' {
			p.pos++
			if depth+1 > maxDepth {
				p.fail("the command is nested more than eight deep")
				return
			}
			inner := &parser{src: b.String()}
			inner.list(depth+1, false)
			if inner.out.Unreadable == "" && len(inner.pending) > 0 {
				inner.fail("a here-document has no end")
			}
			p.out.Commands = append(p.out.Commands, inner.out.Commands...)
			p.out.Stdin = p.out.Stdin || inner.out.Stdin
			p.out.Background = p.out.Background || inner.out.Background
			if inner.out.Unreadable != "" {
				p.fail(inner.out.Unreadable)
			}
			return
		}
		if c == '\\' && p.pos+1 < len(p.src) && strings.IndexByte("`\\$", p.src[p.pos+1]) >= 0 {
			b.WriteByte(p.src[p.pos+1])
			p.pos += 2
			continue
		}
		b.WriteByte(c)
		p.pos++
	}
	p.fail("a backquote is not closed")
}
