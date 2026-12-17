package guard

import (
	"path/filepath"
	"slices"
	"strings"
)

// The guard reads ssh, scp, sftp and ssh-keygen for one thing alone:
// the files their options write under ~/.ssh (sshWriteRule). It
// decides nothing else of them.

// sshValueFlags are, for ssh, scp, sftp and ssh-keygen, the short
// options that take a value, as each one's getopt string has them: what
// tells a value from the next option.
var sshValueFlags = map[string]string{
	"ssh":        "BbcDEeFIiJLlmOoPpQRSWw",
	"scp":        "cDFiJlOoPSX",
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
// that are not options. Every word is read, the destination's and
// after: ssh reads options after its destination.
func sshOpts(prog string, args []Word) (opts []sshOpt, rest []Word) {
	valued := sshValueFlags[prog]
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.Text == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a.Text, "-") || a.Text == "-" {
			rest = append(rest, a)
			continue
		}
		for j := 1; j < len(a.Text); j++ {
			f := a.Text[j]
			if strings.IndexByte(valued, f) < 0 {
				opts = append(opts, sshOpt{flag: f})
				continue
			}
			var v Word
			switch {
			case j+1 < len(a.Text):
				v = Word{Text: a.Text[j+1:], Known: a.Known}
			case i+1 < len(args):
				i++
				v = args[i]
			}
			opts = append(opts, sshOpt{flag: f, val: v})
			break
		}
	}
	return opts, rest
}

// sshWritesKeys are ssh's -o keywords, lowercased, whose value names a
// file ssh writes: the control socket, and the known hosts it adds to
// (accept-new, or a host's key confirmed).
var sshWritesKeys = []string{"controlpath", "userknownhostsfile"}

// sshProgWrites checks what ssh, scp and sftp write by their options:
// ssh's -S (its control socket) and -E (its log, appended), and -o
// ControlPath and UserKnownHostsFile, as -oK=V, -o K=V, -o "K V" or
// -o K V. A file they only read (-i, IdentityFile) is left alone.
func (ch *checker) sshProgWrites(prog string, args []Word) {
	opts, rest := sshOpts(prog, args)
	for i, o := range opts {
		switch {
		case prog == "ssh" && (o.flag == 'S' || o.flag == 'E'):
			ch.sshFileWrite(o.val)
		case o.flag == 'o':
			key, val, ok := sshOptKey(o.val.Text)
			if !slices.Contains(sshWritesKeys, key) {
				continue
			}
			if !ok {
				// -o K V: ssh takes V as its destination; the guard
				// reads it as the value, which only denies more.
				if i+1 < len(opts) || len(rest) == 0 {
					continue
				}
				val = rest[0].Text
			}
			for _, f := range strings.Fields(val) {
				ch.sshFileWrite(Word{Text: f, Known: o.val.Known})
			}
		}
	}
}

// sshOptKey splits an -o value into its keyword, lowercased, and its
// value: K=V, K = V or K V. ok is false when there is no value.
func sshOptKey(s string) (key, val string, ok bool) {
	s = strings.TrimSpace(s)
	i := strings.IndexAny(s, "= \t")
	if i < 0 {
		return strings.ToLower(s), "", false
	}
	return strings.ToLower(s[:i]), strings.TrimLeft(s[i:], "= \t"), true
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
	opts, rest := sshOpts("ssh-keygen", args)
	hasF, writesDefault, noWrite := false, false, false
	for _, o := range opts {
		switch {
		case o.flag == 'f':
			hasF = true
			ch.sshFileWrite(o.val)
		case strings.IndexByte("RHpc", o.flag) >= 0:
			writesDefault = true
		case strings.IndexByte(sshKeygenNoWrite, o.flag) >= 0:
			noWrite = true
		}
	}
	for _, w := range rest {
		ch.sshFileWrite(w)
	}
	if !hasF && (writesDefault || !noWrite) {
		ch.deny(denial(ch.p, sshWriteRule, "`ssh-keygen` with no -f, "+sshWriteSubject(verbWrite)+" by default,", false))
	}
}

// sshFileWrite denies a file a program's option writes, when it is under
// ~/.ssh by its word or, known in full, after its links. Any other file
// is left as it was: the guard does not read these programs' writes
// elsewhere.
func (ch *checker) sshFileWrite(w Word) {
	if w.Text == "" && w.Known {
		return
	}
	if ch.sshWrite(w, verbWrite) || !w.Known {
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
