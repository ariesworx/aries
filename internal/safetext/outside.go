package safetext

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxQuoted is the most bytes of an [Outside] value its quoted form
// holds: the longest path on the systems aries runs on.
const MaxQuoted = 4096

// Outside is text from outside aries that aries names in its own words:
// a path or a directory's name, a config file's value, a server's or a
// proxy's text, an error's message, an environment variable's value, a
// name the server gave. It prints only quoted, so that it cannot pass for
// aries's own words, end a line or reorder one (docs/design/setup.md §3.1,
// "Whose text"): fmt prints it as [Outside.Quote] does, whatever the verb,
// and in a command [Outside.Shell] makes it one shell word, or refuses.
// The zero Outside is the empty text.
type Outside struct{ s string }

// From marks s as text from outside aries.
func From(s string) Outside { return Outside{s} }

// Cut is o cut to at most n bytes, at a rune's start, with "…" after it
// when anything was cut.
func (o Outside) Cut(n int) Outside {
	if len(o.s) <= n {
		return o
	}
	i := max(n, 0)
	for i > 0 && !utf8.RuneStart(o.s[i]) {
		i--
	}
	return Outside{o.s[:i] + "…"}
}

// Quote is o as one Go string literal on one line, as strconv.Quote
// writes it, cut to MaxQuoted bytes first: every unsafe character, and
// every other one that does not print, is an escape, and a quote within
// is \".
func (o Outside) Quote() string {
	// strconv.Quote escapes every character Unsafe names, since none
	// prints; Line holds that.
	return Line(strconv.Quote(o.Cut(MaxQuoted).s))
}

// Shell is o as one POSIX shell word, single-quoted, with each single
// quote in it written as a closing quote, an escaped quote and an opening
// quote, so that a shell expands nothing in it: what a command
// aries prints may name. It refuses, returning false, a value that would
// not print as itself on one line (one with a character that does not
// print, or invalid UTF-8) or that is longer than MaxQuoted bytes: a
// command naming it could not be read as what it runs. The word is for
// a POSIX shell, sh, bash or zsh; fish reads a backslash within single
// quotes as an escape, so a value holding one may run there as another.
// A backslash is not refused: Windows paths hold them.
func (o Outside) Shell() (string, bool) {
	if len(o.s) > MaxQuoted || !utf8.ValidString(o.s) {
		return "", false
	}
	for _, r := range o.s {
		if !strconv.IsPrint(r) {
			return "", false
		}
	}
	return "'" + strings.ReplaceAll(o.s, "'", `'\''`) + "'", true
}

// Command is cmd, a command a person may run, with o as one shell word in
// place of its first %s. Where Shell refuses o, o is quoted there as
// Quote writes it, and a note after the command says it does not run as
// printed. The command is for a POSIX shell, as Shell's word is.
func (o Outside) Command(cmd string) string {
	if w, ok := o.Shell(); ok {
		return strings.Replace(cmd, "%s", w, 1)
	}
	return strings.Replace(cmd, "%s", o.Quote(), 1) + " (not as printed: the name holds characters a command cannot carry, so rename it first)"
}

// String is o quoted, as Quote writes it.
func (o Outside) String() string { return o.Quote() }

// Format prints o quoted, as Quote writes it, for every verb.
func (o Outside) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, o.Quote()) }
