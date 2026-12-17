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
// -e: --block-size, --filter, --remote-option and --temp-dir. -@
// (--modify-window) takes one too and is left out: a short option
// missing here only has its value read as options, which denies more.
const rsyncValueFlags = "BfMT"

// rsyncUnknownFix is the fix of a word, or a host, not known before
// rsync runs.
const rsyncUnknownFix = "write a local path not known as ./\"$SRC\" or /…, and the host as it is (`rsync -a -- ./\"$SRC\" host:\"$DIR\"`), not through xargs, so that no word is read as an option of rsync or of ssh; "

// rsyncProg checks an rsync command's remote shell: -e V, -eV, -aveV,
// --rsh=V and --rsh V, wherever they are before --, since rsync's popt
// reads options among the other words; and each operand's host, which
// rsync gives ssh with no -- before it, so that a host that begins with
// a dash is an option of ssh (rsyncHost). A word not known before it
// runs that may be an option, or several words, and with tail (xargs)
// the words appended, may be -e or such a host.
func (ch *checker) rsyncProg(args []Word, tail bool) {
	unknownWord := func() {
		// rsync -a "$SRC" dst: the word may be -e when it runs.
		r := rsyncShellRule
		r.Fix = rsyncUnknownFix + r.Fix
		ch.deny(denial(ch.p, r, "a word that may be an option of rsync, or a host ssh reads as an option,", true))
	}
	if tail {
		unknownWord() // xargs rsync: the words it appends may be -e, or a host
		return
	}
	operands := false // after --
	for i := 0; i < len(args); i++ {
		a := args[i]
		s := a.Text
		if !a.Known && a.pattern != "" {
			s = a.pattern
		}
		if !operands && a.Known && s == "--" {
			operands = true
			continue
		}
		if rsyncLocal(a) {
			continue // ./*.go: each word it becomes is a local path
		}
		if a.Split || !operands && mayBeOption(a) {
			unknownWord()
			return
		}
		if operands || !strings.HasPrefix(s, "-") || s == "-" {
			if !ch.rsyncHost(a, s) {
				return
			}
			continue
		}
		if strings.HasPrefix(s, "--") {
			name, val, ok := strings.Cut(s, "=")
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
		// A cluster of short options; the first that takes a value takes
		// the rest of the word, or the next, and ends it (break below).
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
}

// rsyncLocal reports whether a word not known before it runs is a
// local path whatever it becomes: its known start is / or ./, and it is
// one word (./"$SRC") or splits only by a glob or a brace list
// (./*.go), so that every word it becomes starts so too. Such a word
// never begins with a dash, and rsync takes a colon after a slash for
// part of a local path. An unquoted expansion may split off a word of
// its own (./a$X).
func rsyncLocal(a Word) bool {
	if a.Known {
		return false
	}
	t := a.pattern
	if t == "" {
		t = a.Text
	}
	return (!a.Split || strings.IndexByte(t, expansion) < 0) && (strings.HasPrefix(t, "/") || strings.HasPrefix(t, "./"))
}

// rsyncURL is the prefix of an rsync daemon's URL, which rsync matches
// without case (strncasecmp).
const rsyncURL = "rsync://"

// rsyncHost checks an operand's host, s being its text, or its pattern
// where it is not known, read as rsync's parse_hostspec reads it
// (rsyncHostspec): after rsync:// in any case (RSYNC://), or before a
// colon that comes before any slash (host:path, u@host:path,
// host::module); after the last @; and a host in brackets, where the
// host starts, without them ([-oX]:y, u@[h]:y, rsync://[h]:873/m).
// rsync runs `ssh … HOST rsync --server …` with no -- before HOST, so a
// host that begins with a dash is an option of ssh, ProxyCommand among
// them, whatever -e is. A host not known before it runs, or one after a
// part not known (a user part may hold the colon itself: "$U"@h:y with
// U='-oX:'), or an operand whose start is not known whether it holds a
// host, cannot be ruled out. It reports whether the command may go on.
func (ch *checker) rsyncHost(a Word, s string) bool {
	url := len(s) >= len(rsyncURL) && strings.EqualFold(s[:len(rsyncURL)], rsyncURL)
	spec := s
	if url {
		spec = s[len(rsyncURL):]
	}
	unknown := func(t string) bool { return !a.Known && strings.IndexByte(t, expansion) >= 0 }
	uncertain := func() bool {
		r := rsyncShellRule
		r.Fix = rsyncUnknownFix + r.Fix
		ch.deny(denial(ch.p, r, "a host that may begin with a dash, an option of the ssh rsync runs,", true))
		return false
	}
	host, end, remote := rsyncHostspec(spec, url)
	if !remote {
		// A local path, unless its start may hold a host when it runs.
		if head, _, _ := strings.Cut(spec, "/"); unknown(head) {
			return uncertain()
		}
		return true
	}
	switch {
	case strings.HasPrefix(host, "-"):
		ch.deny(denial(ch.p, rsyncShellRule, "a host that begins with a dash, an option of the ssh rsync runs,", false))
		return false
	case unknown(spec[:end]):
		return uncertain()
	}
	return true
}

// rsyncHostspec reads the host of an operand as rsync's parse_hostspec
// (main.c) does, s being what follows rsync:// for a URL: up to a colon
// or a slash, from after the last @ before it, where a slash before any
// colon makes a local path unless it is a URL; and a host in brackets
// where the host starts, up to a ] followed by a colon, a slash or the
// end, without them (an IPv6 address), whose @ and : parse_hostspec
// skips. Brackets anywhere else, or not closed so, make it no host at
// all, a local path. The host is then split as start_client splits it,
// after its last @, inside the brackets too (rsyncLastAt). end is where
// the host ends in s; remote is false for a local path.
func rsyncHostspec(s string, url bool) (host string, end int, remote bool) {
	start, end := 0, -1
	for i := 0; ; i++ {
		if i >= len(s) {
			if !url {
				return "", 0, false
			}
			if end < 0 {
				end = i
			}
			break
		}
		switch c := s[i]; c {
		case ':', '/':
			if end < 0 {
				end = i
			}
			if c == '/' && !url {
				return "", 0, false
			}
			return rsyncLastAt(s[start:end]), end, true
		case '@':
			start = i + 1
		case '[':
			if i != start {
				return "", 0, false
			}
			start++
			j := i
			for j < len(s) && s[j] != ']' && s[j] != '/' {
				j++
			}
			if j >= len(s) || s[j] != ']' || j+1 < len(s) && s[j+1] != '/' && s[j+1] != ':' || j == start {
				return "", 0, false
			}
			end, i = j, j
		}
	}
	return rsyncLastAt(s[start:end]), end, true
}

// rsyncLastAt is what follows a host's last @, as start_client (main.c)
// splits the host parse_hostspec read, brackets' contents included:
// [a@-oX]:y gives ssh `-l a -oX`.
func rsyncLastAt(host string) string {
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		return host[i+1:]
	}
	return host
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
	if _, rest, _ := sshOpts("ssh", args, false); len(rest) > 0 {
		// -e 'ssh h': ssh takes h for its host and reads the host rsync
		// appends as an option again.
		ch.deny(denial(ch.p, rsyncShellRule, "a host or a command in `"+what+"`, which rsync runs ssh with,", false))
		return true
	}
	ch.sshProgCommands("ssh", args, false)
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
