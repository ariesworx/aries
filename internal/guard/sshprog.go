package guard

import (
	"path/filepath"
	"slices"
	"strings"
)

// The guard reads ssh, scp, sftp and ssh-keygen for two things alone:
// the files their options write under ~/.ssh (sshWriteRule), and the
// -o keywords whose value ssh runs as a command (sshCommandRule). It
// decides nothing else of them.

// sshCommandRule is the built-in rule of an -o keyword whose value ssh
// runs through the user's shell, which the guard never reads: `ssh -o
// ProxyCommand='git push --force origin main' x` would run anything
// through an allowed ssh (ar-2f3xnlr5).
var sshCommandRule = Rule{Fix: "ssh runs that value through the shell, which the guard does not read: set no ProxyCommand, LocalCommand, KnownHostsCommand or Match exec with -o, and give no -F but none; run the command as one of its own, and use -J for a jump host"}

// sshRunsKeys are ssh's -o keywords, lowercased, whose value ssh runs
// as a command, with the names a denial gives them. Match runs one only
// with an exec criterion (sshMatchExec).
var sshRunsKeys = map[string]string{
	"proxycommand":      "ProxyCommand",
	"localcommand":      "LocalCommand",
	"knownhostscommand": "KnownHostsCommand",
}

// sshForwardKey is ssh's -o keyword, lowercased, whose value may name a
// unix socket ssh makes on this machine: a local forward's listener.
const sshForwardKey = "localforward"

// sshProgCommands denies, for ssh, scp and sftp, an -o keyword whose
// value ssh runs as a command: ProxyCommand, LocalCommand,
// KnownHostsCommand, and Match with an exec criterion, without case and
// double quotes, as -oK=V, -o K=V, -o "K V" or -o K V. The value is not
// read as a command: any value is denied, none included. ssh refuses
// Match with -o, so its deny is defensive. -F, a configuration that may
// hold any of them and needs no file written (/dev/stdin, <(…)), is
// denied unless it is none or /dev/null. An -o whose keyword, or a
// Match's criteria, are not known before it runs cannot be ruled out,
// and nor can a word not known where ssh reads options (sshOpts), the
// words xargs appends (tail) included.
func (ch *checker) sshProgCommands(prog string, args []Word, tail bool) {
	opts, rest, unknown := sshOpts(prog, args, tail)
	if unknown {
		r := sshCommandRule
		form := "`" + prog + " -- \"$HOST\" …`"
		if tail {
			form = "`xargs " + prog + " -- …`"
		}
		r.Fix = "write " + form + " so that no word is read as an option; " + r.Fix
		what := "a command ssh runs"
		if prog != "ssh" {
			what += " or a program it runs in place of ssh (-S, -D)"
		}
		ch.deny(denial(ch.p, r, "a word that may be an option of "+prog+", such as "+what+",", true))
		return
	}
	for i, o := range opts {
		if o.flag == 'F' {
			// ssh compares none without case, and a path as it is.
			if v := o.val.Text; o.val.Known && (strings.EqualFold(v, "none") || v == "/dev/null") {
				continue
			}
			ch.deny(denial(ch.p, sshCommandRule, "`"+prog+" -F`, a configuration that may hold a command ssh runs,", !o.val.Known))
			return
		}
		if o.flag != 'o' {
			continue
		}
		text := o.val.Text
		if !o.val.Known && o.val.pattern != "" {
			text = o.val.pattern
		}
		key, val, ok := sshOptKey(text)
		if !o.val.Known && (key == "" || strings.ContainsAny(key, "\x00*?[]{}~$`\\")) {
			ch.deny(denial(ch.p, sshCommandRule, "an `-o` that may be a command ssh runs", true))
			return
		}
		if name, runs := sshRunsKeys[key]; runs {
			ch.deny(denial(ch.p, sshCommandRule, "`-o "+name+"`, a command ssh runs through the shell,", false))
			return
		}
		if key != "match" {
			continue
		}
		known := o.val.Known
		if !ok {
			// -o Match V: ssh refuses it, as -o K V; the next word is
			// read as its criteria all the same.
			if i+1 < len(opts) || len(rest) == 0 {
				continue
			}
			val, known = rest[0].Text, rest[0].Known
			if !known && rest[0].pattern != "" {
				val = rest[0].pattern
			}
		}
		switch {
		case sshMatchExec(val):
			ch.deny(denial(ch.p, sshCommandRule, "`-o Match exec`, a command ssh runs through the shell,", false))
			return
		case !known:
			ch.deny(denial(ch.p, sshCommandRule, "`-o Match exec`, a command ssh runs through the shell,", true))
			return
		}
	}
}

// sshMatchExec reports whether a Match's criteria hold exec, negated or
// not, without case.
func sshMatchExec(criteria string) bool {
	for _, f := range strings.Fields(criteria) {
		f = strings.TrimPrefix(strings.ToLower(strings.NewReplacer(`"`, "", "'", "").Replace(f)), "!")
		if f == "exec" {
			return true
		}
	}
	return false
}

// sshValueFlags are, for ssh, scp, sftp and ssh-keygen, the short
// options that take a value, as each one's getopt string has them: what
// tells a value from the next option.
var sshValueFlags = map[string]string{
	"ssh":        "BbcDEeFIiJLlmOoPpQRSWw",
	"scp":        "cDFiJlMoPSX",
	"sftp":       "BbcDFiJloPRSsX",
	"ssh-keygen": "abCDEfFIJMmNnOPrRsStVwYzZ",
}

// sshOpt is one short option and its value.
type sshOpt struct {
	flag byte
	val  Word
}

// sshOpts reads args as getopt would for prog: each short option, with
// its value in the same word (-oX, -fPATH) or the next, and the words
// that are not options. ssh reads options again right after its
// destination, and its command starts at the next word that is not
// one: options are read no further. The others' words are all read,
// which for scp's and sftp's options after a file or a host (getopt
// stops at the first word that is not one) and ssh-keygen's files given
// to it only denies more. unknown says a word that is not an option
// here may be one when it runs (mayBeOption): before the first word
// that is not an option, and for ssh also the first word after its
// destination. tail says words not known follow args (xargs): unknown
// too, where they would be read as options.
func sshOpts(prog string, args []Word, tail bool) (opts []sshOpt, rest []Word, unknown bool) {
	ended := false // by --, after which no word is an option
	defer func() {
		if tail && !ended && (len(rest) == 0 || prog == "ssh" && len(rest) == 1) {
			unknown = true
		}
	}()
	valued := sshValueFlags[prog]
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.Text == "--" && a.Known {
			ended = true
			rest = append(rest, args[i+1:]...)
			break
		}
		// A word not known is read by its pattern, where each expansion
		// is a NUL: -F"$C" holds its value, and -"$X" unknown flags.
		s := a.Text
		if !a.Known && a.pattern != "" {
			s = a.pattern
		}
		if !strings.HasPrefix(s, "-") || s == "-" {
			if mayBeOption(a) && (len(rest) == 0 || prog == "ssh" && len(rest) == 1) {
				unknown = true
			}
			if prog == "ssh" && len(rest) == 1 {
				return opts, append(rest, args[i:]...), unknown // the command
			}
			rest = append(rest, a)
			continue
		}
		for j := 1; j < len(s); j++ {
			f := s[j]
			if f == expansion || strings.IndexByte("*?[{", f) >= 0 && !a.Known {
				unknown = true // flags not known before it runs
				break
			}
			if strings.IndexByte(valued, f) < 0 {
				opts = append(opts, sshOpt{flag: f})
				continue
			}
			var v Word
			switch {
			case j+1 < len(s) && a.Known:
				v = Word{Text: s[j+1:], Known: true}
			case j+1 < len(s):
				v = Word{Text: strings.ReplaceAll(s[j+1:], "\x00", ""), pattern: s[j+1:]}
			case i+1 < len(args):
				i++
				v = args[i]
			}
			opts = append(opts, sshOpt{flag: f, val: v})
			break
		}
	}
	return opts, rest, unknown
}

// mayBeOption reports whether a word not known before the command runs
// could begin with a dash: one that begins with an expansion, a command
// substitution, a glob or a brace list ("$X", $OPTS, $(…), *, {-o…,x}).
func mayBeOption(w Word) bool {
	if w.Known {
		return false
	}
	t := w.pattern
	if t == "" {
		t = w.Text
	}
	return t == "" || t[0] == expansion || strings.IndexByte("*?[{", t[0]) >= 0
}

// sshWritesKeys are ssh's -o keywords, lowercased, whose value names a
// file ssh writes: the control socket, and the known hosts it adds to
// (accept-new, or a host's key confirmed).
var sshWritesKeys = []string{"controlpath", "userknownhostsfile"}

// sshProgWrites checks what ssh, scp and sftp write by their options:
// ssh's -S (its control socket) and -E (its log, appended), and -o
// ControlPath and UserKnownHostsFile, as -oK=V, -o K=V, -o "K V" or
// -o K V; and a local forward's listener (-L, LocalForward). A file
// they only read (-i, IdentityFile) is left alone. An -o value is split
// into words as ssh splits it (sshArgvSplit), and every path but -E's
// is read as ssh expands it (sshExpandedWrite). ssh -O sends a command
// to a running master and makes no control socket, so with it -S and
// ControlPath are left alone.
func (ch *checker) sshProgWrites(prog string, args []Word) {
	opts, rest, _ := sshOpts(prog, args, false)
	user := sshUser(prog, opts, rest)
	control := prog == "ssh" && slices.ContainsFunc(opts, func(o sshOpt) bool { return o.flag == 'O' })
	for i, o := range opts {
		switch {
		case prog == "ssh" && o.flag == 'S':
			if !control {
				ch.sshExpandedWrite(o.val, true, user)
			}
		case prog == "ssh" && o.flag == 'E':
			ch.sshFileWrite(o.val, true)
		case prog == "ssh" && o.flag == 'L':
			// -L's text is ssh's own argument: no words, no quotes.
			ch.sshForward(o.val, user)
		case o.flag == 'o':
			key, val, ok := sshOptKey(o.val.Text)
			forward := key == sshForwardKey
			if !forward && !slices.Contains(sshWritesKeys, key) || control && key == "controlpath" {
				continue
			}
			if !ok {
				// -o K V: ssh refuses -o K with no value, so this form
				// never runs; the guard reads the next word as the value
				// all the same, which only denies more.
				if i+1 < len(opts) || len(rest) == 0 {
					continue
				}
				val = rest[0].Text
			}
			// An unmatched quote makes ssh refuse the option, and exit.
			words, _ := sshArgvSplit(val)
			if forward {
				// ssh joins LocalForward's two words with a colon into
				// the spec -L takes.
				if len(words) > 0 {
					spec := strings.Join(words[:min(len(words), 2)], ":")
					ch.sshForward(Word{Text: spec, Known: o.val.Known}, user)
				}
				continue
			}
			for _, f := range words {
				ch.sshExpandedWrite(Word{Text: f, Known: o.val.Known}, true, user)
			}
			if !o.val.Known {
				// ControlPath=$CP: the expansion is not in the text, so
				// the file is not known even where no word is left.
				ch.unread("a file it writes is not known before it runs")
			}
		}
	}
}

// sshForward checks a local forward's listener (-L, LocalForward) for
// a unix socket under ~/.ssh, read as OpenSSH's parse_forward reads
// the spec: ${VAR} expanded over all of it first (dollar_expand), so
// one in the first field is denied; leading blanks skipped; then the
// first field (sshFwdField), a socket's path when it has a slash,
// which ssh makes on this machine after expanding its %-tokens, but
// not ~, which stays a directory named ~. The forward's target is
// connected to on the destination, and -R's local part is connected
// to, so neither makes a file here. A port, a bind address and a
// socket's path not known before it runs are left alone.
func (ch *checker) sshForward(spec Word, user string) {
	s := strings.TrimLeft(spec.Text, " \t\n\v\f\r")
	field, raw, ispath, ok := sshFwdField(s)
	if !ok {
		return
	}
	if strings.Contains(raw, "${") {
		ch.denySSHEnv()
		return
	}
	if !ispath {
		return
	}
	if strings.HasPrefix(field, "~") {
		field = "./" + field
	}
	ch.sshExpandedWrite(Word{Text: field, Known: spec.Known}, false, user)
}

// sshOptKey splits an -o value into its keyword, lowercased, and its
// value: K=V, K = V or K V. ok is false when there is no value.
// It reads the keyword as ssh's process_config_line does (readconf.c):
// trailing blanks and form feeds dropped, then strdelim (misc.c) with
// = as a separator, and a second token when the first is empty (" K",
// "=K"). val is what strdelim leaves after the keyword. A line with an
// unmatched quote, which ssh ignores, has no keyword.
func sshOptKey(s string) (key, val string, ok bool) {
	s = strings.TrimRight(s, sshBlank+"\f")
	tok, rest, more, matched := sshDelim(s)
	if matched && tok == "" && more {
		tok, rest, more, matched = sshDelim(rest)
	}
	if !matched {
		return "", "", false
	}
	return strings.ToLower(tok), rest, more
}

// sshBlank is ssh's whitespace in a configuration line.
const sshBlank = " \t\r\n"

// sshDelim is OpenSSH's strdelim with split_equals: the token up to the
// first blank, double quote or =, and the rest after it. A quote is
// removed and the token runs on to the next quote, which ends it with
// no separator needed (Proxy"Command"x is ProxyCommand, then x); after
// a blank, one = with blanks around it is skipped too. more is false
// when s held no separator; matched is false when a quote has no
// closing one.
func sshDelim(s string) (tok, rest string, more, matched bool) {
	i := strings.IndexAny(s, sshBlank+`"=`)
	if i < 0 {
		return s, "", false, true
	}
	if s[i] == '"' {
		after := s[i+1:]
		j := strings.IndexByte(after, '"')
		if j < 0 {
			return "", "", false, false
		}
		return s[:i] + after[:j], strings.TrimLeft(after[j+1:], sshBlank), true, true
	}
	rest = strings.TrimLeft(s[i+1:], sshBlank)
	if s[i] != '=' && strings.HasPrefix(rest, "=") {
		rest = strings.TrimLeft(rest[1:], sshBlank)
	}
	return s[:i], rest, true, true
}

// sshKeygenNoWrite are ssh-keygen's modes that, with no -f, write none
// of its default files under ~/.ssh: they print, read, test or work on
// files they are given. Any other run with no -f writes one: -R and -H
// rewrite known_hosts, -p and -c the default identity, and key
// generation, the mode with none of these, ~/.ssh/id_TYPE.
const sshKeygenNoWrite = "ABDeFGiKkLlMQrsTUYy"

// sshKeygenWrites checks what ssh-keygen writes: the -f file under
// ~/.ssh in any mode (a read there is the secret rule's anyway), a file
// it is given under ~/.ssh (a key it signs gets its certificate beside
// it), and with no -f, a mode that writes its default files.
func (ch *checker) sshKeygenWrites(args []Word) {
	opts, rest, _ := sshOpts("ssh-keygen", args, false)
	var f *Word
	has := func(flag byte) bool {
		return slices.ContainsFunc(opts, func(o sshOpt) bool { return o.flag == flag })
	}
	writesDefault, noWrite := false, false
	for i, o := range opts {
		switch {
		case o.flag == '-':
			// A long option (--help): ssh-keygen has none, so getopt
			// refuses it and ssh-keygen prints its usage and exits.
			return
		case o.flag == 'f':
			f = &opts[i].val
		case o.flag == 'O':
			ch.sshKeygenOption(o.val)
		case o.flag == 'K':
			// -K writes the resident keys it downloads into the working
			// directory: id_TYPE_rk and the rest.
			ch.sshFileWrite(Word{Text: "id_ed25519_sk_rk", Known: true}, true)
			noWrite = true
		case o.flag == 'H' && has('F'):
			// -H with -F hashes what it prints, and writes nothing.
		case strings.IndexByte("RHpc", o.flag) >= 0:
			writesDefault = true
		case strings.IndexByte(sshKeygenNoWrite, o.flag) >= 0:
			noWrite = true
		}
	}
	if f != nil {
		// Unreadable only where the mode may write it: -lf "$pub" reads.
		ch.sshFileWrite(*f, writesDefault || !noWrite)
	}
	for _, w := range rest {
		ch.sshFileWrite(w, false)
	}
	if f == nil && (writesDefault || !noWrite) {
		ch.deny(denial(ch.p, sshWriteRule, "`ssh-keygen` with no -f, "+sshWriteSubject(verbWrite)+" by default,", false))
	}
}

// sshKeygenAttestation is the -O option, lowercased, by which ssh-keygen
// writes a FIDO key's attestation to a file.
const sshKeygenAttestation = "write-attestation="

// sshKeygenOption checks an ssh-keygen -O for the file it writes:
// write-attestation=PATH, without case. An -O not known before it runs
// that could be one leaves the command unread.
func (ch *checker) sshKeygenOption(v Word) {
	t := v.Text
	if !v.Known && v.pattern != "" {
		t = v.pattern
	}
	if strings.HasPrefix(strings.ToLower(t), sshKeygenAttestation) {
		file := ""
		if len(v.Text) >= len(sshKeygenAttestation) {
			file = v.Text[len(sshKeygenAttestation):]
		}
		ch.sshFileWrite(Word{Text: file, Known: v.Known}, true)
		return
	}
	if v.Known {
		return
	}
	known, _, _ := strings.Cut(t, "\x00")
	if p := strings.ToLower(known); len(p) < len(sshKeygenAttestation) && strings.HasPrefix(sshKeygenAttestation, p) {
		ch.unread("a file it writes is not known before it runs")
	}
}

// sshFileWrite denies a file a program's option writes, when it is under
// ~/.ssh by its word or, known in full, after its links. A word not
// known before it runs makes the command unreadable when writes says
// the program writes it, as any other write's does under a policy
// file. Any other file is left as it was: the guard does not read these
// programs' writes elsewhere.
func (ch *checker) sshFileWrite(w Word, writes bool) {
	if w.Text == "" && w.Known {
		return
	}
	if ch.sshWrite(w, verbWrite) {
		return
	}
	if !w.Known {
		if writes {
			ch.unread("a file it writes is not known before it runs")
		}
		return
	}
	abs := w.Text
	if !filepath.IsAbs(abs) {
		if ch.dirChanged {
			return
		}
		abs = joinRaw(ch.c.Cwd, abs)
	}
	if file, known := ch.physicalPath(abs); known && sshFile(file) {
		ch.deny(denial(ch.p, sshWriteRule, sshWriteSubject(verbWrite), false))
	}
}
