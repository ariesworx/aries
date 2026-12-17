package guard

import "strings"

// rsync runs its remote shell, the value of -e, --rsh or RSYNC_RSH, as a
// program and its arguments, which need not be ssh: `rsync -e 'sh -c
// "gh pr merge 1"' a host:b` would run anything through an allowed rsync
// (ar-7io7d2gx). The guard lets through only a plain ssh, by its bare
// name, whose options ssh's own rules allow (sshprog.go), whatever the
// policy says.

// rsyncShellRule is the built-in rule of a remote shell rsync runs that
// is not a plain ssh.
var rsyncShellRule = Rule{Fix: "rsync runs its remote shell (-e, --rsh, RSYNC_RSH) as a program the guard does not read: give it plain ssh, as `-e ssh` or `-e 'ssh -p 2222'`, with no -o ProxyCommand, LocalCommand, KnownHostsCommand or Match exec and no -F; run any other command as one of its own"}

// rsyncShellVar is the variable rsync reads its remote shell from when
// it is given no -e.
const rsyncShellVar = "RSYNC_RSH"

// rsyncValueFlags are rsync's short options that take a value, besides
// -e: --block-size, --filter, --remote-option and --temp-dir. A short
// option missing here only has its value read as options, which denies
// more.
const rsyncValueFlags = "BfMT"

// rsyncProg checks an rsync command's remote shell: -e V, -eV, -aveV,
// --rsh=V and --rsh V, wherever they are before --, since rsync's popt
// reads options among the other words. A word not known before it runs
// that may be an option there, and with tail (xargs) the words appended
// when no -- came, may be -e itself.
func (ch *checker) rsyncProg(args []Word, tail bool) {
	unknownWord := func() {
		// rsync -a "$SRC" dst: the word may be -e when it runs.
		r := rsyncShellRule
		r.Fix = "write `rsync -a -- \"$SRC\" \"$DST\"` so that no word is read as an option; " + r.Fix
		ch.deny(denial(ch.p, r, "a word that may be an option of rsync, such as a remote shell rsync runs,", true))
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		s := a.Text
		if !a.Known && a.pattern != "" {
			s = a.pattern
		}
		if a.Known && s == "--" {
			return
		}
		if mayBeOption(a) || a.Split {
			unknownWord()
			return
		}
		if name, val, ok := strings.Cut(s, "="); strings.HasPrefix(s, "--") {
			if name != "--rsh" {
				if strings.IndexByte(name, expansion) >= 0 {
					ch.deny(denial(ch.p, rsyncShellRule, "an option of rsync that may be a remote shell rsync runs", true))
					return
				}
				continue
			}
			var v Word
			switch {
			case ok && a.Known:
				v = Word{Text: val, Known: true}
			case ok:
				v = Word{Text: strings.ReplaceAll(val, "\x00", ""), pattern: val}
			case i+1 < len(args):
				i++
				v = args[i]
			default:
				continue // rsync refuses --rsh with no value
			}
			ch.rsyncShell(v, "--rsh")
			continue
		}
		if !strings.HasPrefix(s, "-") || s == "-" {
			continue
		}
		for j := 1; j < len(s); j++ {
			f := s[j]
			if f == expansion || !a.Known && strings.IndexByte("*?[{", f) >= 0 {
				ch.deny(denial(ch.p, rsyncShellRule, "an option of rsync that may be a remote shell rsync runs", true))
				return
			}
			if f != 'e' && strings.IndexByte(rsyncValueFlags, f) < 0 {
				continue
			}
			v, given := Word{}, true
			switch {
			case j+1 < len(s) && a.Known:
				v = Word{Text: s[j+1:], Known: true}
			case j+1 < len(s):
				v = Word{Text: strings.ReplaceAll(s[j+1:], "\x00", ""), pattern: s[j+1:]}
			case i+1 < len(args):
				i++
				v = args[i]
			default:
				given = false // rsync refuses it with no value
			}
			if f == 'e' && given {
				ch.rsyncShell(v, "-e")
			}
			break
		}
	}
	if tail {
		unknownWord() // xargs rsync: the words it appends may be -e
	}
}

// rsyncConnectVar is the variable whose value rsync runs through the
// shell to reach an rsync:// daemon, in place of a TCP connection.
const rsyncConnectVar = "RSYNC_CONNECT_PROG"

// rsyncConnectRule is the built-in rule of setting RSYNC_CONNECT_PROG,
// whatever its value.
var rsyncConnectRule = Rule{Fix: "rsync runs RSYNC_CONNECT_PROG through the shell, which the guard does not read: set no RSYNC_CONNECT_PROG, and reach an rsync:// daemon over the network or over ssh with `rsync -e ssh host::module`"}

// rsyncShellSet denies setting RSYNC_CONNECT_PROG to any value, and
// RSYNC_RSH to anything but a plain ssh with options ssh's rules allow,
// in front of a command, through env or for the rest of the line, and
// reports whether it denied. value is nil where the value is not known
// or not given (export NAME, read NAME); export NAME+=V appends to a
// value not known. A front assignment's + is dropped by the parser, so
// there V alone is checked.
func (ch *checker) rsyncShellSet(name string, value *Word) bool {
	switch strings.TrimSuffix(name, "+") {
	case rsyncConnectVar:
		ch.deny(denial(ch.p, rsyncConnectRule, "setting `"+rsyncConnectVar+"`, a command rsync runs through the shell,", false))
		return true
	case rsyncShellVar:
	default:
		return false
	}
	if value == nil || strings.HasSuffix(name, "+") {
		ch.deny(denial(ch.p, rsyncShellRule, "`"+rsyncShellVar+"`, a remote shell rsync runs,", true))
		return true
	}
	return ch.rsyncShell(*value, rsyncShellVar)
}

// rsyncShell denies a remote shell, the value of what, that is not
// known, or not ssh by its bare name, or gives ssh an option ssh's rules
// deny; and reports whether the command is denied.
func (ch *checker) rsyncShell(v Word, what string) bool {
	if !v.Known {
		ch.deny(denial(ch.p, rsyncShellRule, "`"+what+"`, a remote shell rsync runs,", true))
		return true
	}
	words, ok := rsyncSplit(v.Text)
	if !ok || len(words) == 0 || words[0] != "ssh" {
		ch.deny(denial(ch.p, rsyncShellRule, "`"+what+"` other than ssh, a remote shell rsync runs,", false))
		return true
	}
	before := ch.denied
	args := make([]Word, 0, len(words)-1)
	for _, w := range words[1:] {
		args = append(args, Word{Text: w, Known: true})
	}
	ch.sshProgCommands("ssh", args)
	ch.sshProgWrites("ssh", args)
	return ch.denied != before
}

// rsyncSplit splits a remote shell's value into words as rsync's do_cmd
// (main.c) does, with no shell: on spaces alone, a tab being part of a
// word; ' and " quote, and a quote doubled inside its own kind is a
// literal one; a backslash is itself. ok is false when a quote is not
// closed, which rsync refuses.
func rsyncSplit(s string) (words []string, ok bool) {
	for i := 0; i < len(s); {
		if s[i] == ' ' {
			i++
			continue
		}
		var w strings.Builder
		var quote byte
		for i < len(s) && (s[i] != ' ' || quote != 0) {
			c := s[i]
			if c == '\'' || c == '"' {
				if quote == 0 {
					quote = c
					i++
					continue
				}
				if c == quote {
					i++
					if i >= len(s) || s[i] != quote {
						quote = 0
						continue
					}
				}
			}
			w.WriteByte(s[i])
			i++
		}
		if quote != 0 {
			return nil, false
		}
		words = append(words, w.String())
	}
	return words, true
}
