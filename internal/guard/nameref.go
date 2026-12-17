package guard

import "strings"

// A nameref (declare, typeset or local -n NAME=VAR) makes every later
// setting of NAME, exports and reads included, a setting of VAR; and a
// default assignment (${VAR:=word}) sets VAR for the rest of the line,
// which set -a exports (ar-pqrdkmvz). Both are held to the rule of the
// variable they set, as identity holds NAME=VALUE.

// namerefRule is the built-in rule of setting a variable through a
// nameref whose variable is not known before the command runs.
var namerefRule = Rule{Fix: "a nameref (declare, typeset or local -n) to a variable not known could set one the guard holds (GIT_SSH_COMMAND, RSYNC_RSH, the git identity): set the variable by its own name, written out"}

// maxRefs bounds a chain of namerefs followed (a=b b=c …); bash refuses
// a loop of them.
const maxRefs = 8

// ref is a variable a name may be a nameref to. sure says the name is
// one where its declaration stands: its flags held n, not only a flag
// word not known. (A declaration with a word not known is denied by
// the secrets rule as well: it could be -p, which prints the
// environment.)
type ref struct {
	target Word
	sure   bool
}

// refFlags reports whether a declare, typeset or local with these
// arguments may make namerefs, and whether it surely does: a flag word
// holding n (-n, -rn), or a flag word not known (unknownFlag), which
// could be one. +n takes the attribute away.
func refFlags(args []Word) (may, sure bool) {
	for _, a := range args {
		t := a.Text
		switch {
		case !a.Known:
			if unknownFlag(a) {
				may = true
			}
		case t == "--":
			return may, sure
		case len(t) > 1 && t[0] == '-':
			if strings.ContainsRune(t[1:], 'n') {
				may, sure = true, true
			}
		}
	}
	return may, sure
}

// unknownFlag reports whether a word not known could be a flag: it
// could begin with - or +, as one that begins with an expansion could.
// One that begins NAME=, NAME+= or NAME[ is an assignment.
func unknownFlag(w Word) bool {
	s := w.Text
	if w.pattern != "" {
		s = w.pattern // a NUL where an expansion was
	}
	return s == "" || s[0] == 0 || s[0] == '-' || s[0] == '+'
}

// refArg reads a word of a nameref's declaration as NAME or NAME=VAR:
// its name, and its variable, which is not known when the word is not or
// none is given (declare -n r; r=VAR names it later). ok is false when
// the name is not known.
func refArg(w Word) (name string, target Word, ok bool) {
	s := w.Text
	if !w.Known && w.pattern != "" {
		s = w.pattern // a NUL where an expansion was
	}
	n, v, eq := strings.Cut(s, "=")
	if n == "" || identAt(n) != n {
		return "", Word{}, false
	}
	if !eq || !w.Known {
		return n, Word{}, true
	}
	return n, Word{Text: v, Known: true}, true
}

// namerefs records, for every name a declaration in the line may make a
// nameref, the variables it may name, wherever the declaration stands:
// a name set before it may be set after it, in a loop. A declaration
// surely of a nameref whose name is not known is denied as uncertain.
func (ch *checker) namerefs(cmds []Command) {
	for _, c := range cmds {
		for i, w := range c.Words {
			if !w.Known || w.Text != "declare" && w.Text != "typeset" && w.Text != "local" {
				continue
			}
			args := c.Words[i+1:]
			may, sure := refFlags(args)
			if !may {
				continue
			}
			for _, a := range args {
				if a.Known && len(a.Text) > 1 && (a.Text[0] == '-' || a.Text[0] == '+') {
					continue
				}
				if !a.Known && unknownFlag(a) {
					// A flag, or a name not known.
					if sure {
						ch.deny(denial(ch.p, namerefRule, "a nameref whose name is not known", true))
					}
					continue
				}
				name, target, ok := refArg(a)
				switch {
				case ok:
					if ch.refs == nil {
						ch.refs = map[string][]ref{}
					}
					ch.refs[name] = append(ch.refs[name], ref{target, sure})
				case sure:
					ch.deny(denial(ch.p, namerefRule, "a nameref whose name is not known", true))
				}
			}
		}
	}
}

// identity denies setting a variable as identityOf does, and setting a
// nameref to one, with value as the variable's, and reports whether it
// denied. A nameref whose variable is not known is denied as uncertain,
// and a setting through a name that may not be a nameref is uncertain.
func (ch *checker) identity(name string, value *Word, uncertain bool) bool {
	return ch.identityRef(name, value, uncertain, 0)
}

func (ch *checker) identityRef(name string, value *Word, uncertain bool, depth int) bool {
	denied := ch.identityOf(name, value, uncertain)
	n, plus := strings.CutSuffix(name, "+")
	for _, r := range ch.refs[n] {
		v := identAt(r.target.Text)
		if !r.target.Known || v == "" || depth >= maxRefs {
			ch.deny(denial(ch.p, namerefRule, "setting a variable through a nameref (`"+n+"`)", true))
			return true
		}
		if plus {
			v += "+"
		}
		if ch.identityRef(v, value, uncertain || !r.sure, depth+1) {
			denied = true
		}
	}
	return denied
}

// defaults checks the line's default assignments as NAME=VALUE.
func (ch *checker) defaults(as []Assign) {
	for _, a := range as {
		if ghRepoVar(a.Name) {
			ch.ghEnv = true
		}
		if gitEnvVar(a.Name) {
			ch.gitEnvSet = true
		}
		if gitPathspecVar(a.Name) {
			ch.gitPathEnv = true
		}
		ch.identity(a.Name, &a.Value, false)
	}
}
