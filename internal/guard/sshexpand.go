package guard

import (
	"strings"
)

// ssh does not use a path option's text as it is given (ar-z3bkbpvg).
// As OpenSSH 8.7 and later read it, an -o value is first split as
// argv_split (misc.c) splits a configuration line, which removes
// quotes inside a word (~/.s"s"h/kh is ~/.ssh/kh); then ControlPath,
// -S and UserKnownHostsFile have ~ expanded, then ${VAR} from ssh's
// environment and the %-tokens (%d the home, %r the remote user, %h
// the host and the rest). A forward's spec is read by parse_forward
// (sshForward): ${VAR} over all of it, then its fields
// (sshFwdField), and its socket's path gets the %-tokens alone, no ~.
// The write rule reads a path as ssh will use
// it: %d at the start is ~, %r is the user the command line names
// where it names one, %C, %i and %p are hex or digits, and any other
// token is a name not known before ssh runs. ${VAR} may hold any text,
// slashes included, so a path with one is denied.

// sshExpandRule is the write rule for a path ssh expands from its
// environment, which the guard does not read.
var sshExpandRule = Rule{Fix: "ssh expands ${VAR} in that path from its environment, which the guard does not read: write the path out, outside ~/.ssh; " + sshWriteRule.Fix}

// sshArgvSplit splits an -o value into its words as OpenSSH's
// argv_split does, with terminate_on_comment set: blanks are spaces
// and tabs; a single or double quote outside quotes starts a quoted
// run, which the same quote ends, and neither is kept; a backslash
// before a quote, a backslash or, outside quotes, a space is removed,
// and any other is kept; a # that starts a word ends the line. ok is
// false for an unmatched quote, which ssh refuses.
func sshArgvSplit(s string) (args []string, ok bool) {
	i := 0
	for i < len(s) {
		if s[i] == ' ' || s[i] == '\t' {
			i++
			continue
		}
		if s[i] == '#' {
			break
		}
		var b strings.Builder
		var quote byte
		for ; i < len(s); i++ {
			c := s[i]
			switch {
			case c == '\\' && i+1 < len(s) && (s[i+1] == '\'' || s[i+1] == '"' || s[i+1] == '\\' || quote == 0 && s[i+1] == ' '):
				i++
				b.WriteByte(s[i])
				continue
			case quote == 0 && (c == ' ' || c == '\t'):
			case quote == 0 && (c == '"' || c == '\''):
				quote = c
				continue
			case quote != 0 && c == quote:
				quote = 0
				continue
			default:
				b.WriteByte(c)
				continue
			}
			break // a blank outside quotes ends the word
		}
		if quote != 0 {
			return nil, false
		}
		args = append(args, b.String())
	}
	return args, true
}

// sshExpand is path as ssh's %-tokens leave it: %% is %, %d at the
// start is ~ (ssh expands ~ first, so the home's own text never
// follows), %C, %i and %p are hex or digits, read as 0, %r is user
// where it is known, and any other token, %d elsewhere included, is an
// expansion that matches any text. expanded says one was left.
func sshExpand(path, user string) (out string, expanded bool) {
	if !strings.Contains(path, "%") {
		return path, false
	}
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if path[i] != '%' {
			b.WriteByte(path[i])
			continue
		}
		if i+1 == len(path) {
			// A trailing % is refused by ssh; read it as unknown,
			// which only denies more.
			b.WriteByte(expansion)
			expanded = true
			break
		}
		i++
		switch t := path[i]; {
		case t == '%':
			b.WriteByte('%')
		case t == 'd' && i == 1:
			b.WriteByte('~')
		case t == 'C' || t == 'i' || t == 'p':
			b.WriteByte('0')
		case t == 'r' && user != "":
			b.WriteString(user)
		default:
			b.WriteByte(expansion)
			expanded = true
		}
	}
	return b.String(), expanded
}

// sshUser is the remote user an ssh, scp or sftp command line names,
// for %r: ssh's -l, -o User and the user@ of ssh's destination, and
// scp's and sftp's -o User. It is "" where none is named, several
// differ, or one holds a token or an expansion: then the user is not
// known before ssh runs.
func sshUser(prog string, opts []sshOpt, rest []Word) string {
	var users []string
	ok := true
	add := func(u string, known bool) {
		if !known || u == "" || strings.ContainsAny(u, "%$") {
			ok = false
			return
		}
		users = append(users, u)
	}
	for i, o := range opts {
		switch {
		case prog == "ssh" && o.flag == 'l':
			add(o.val.Text, o.val.Known)
		case o.flag == 'o':
			key, val, has := sshOptKey(o.val.Text)
			if key != "user" {
				continue
			}
			if !has {
				if i+1 < len(opts) || len(rest) == 0 {
					continue
				}
				val = rest[0].Text
			}
			args, _ := sshArgvSplit(val)
			if len(args) == 0 {
				continue
			}
			add(args[0], o.val.Known)
		}
	}
	if prog == "ssh" && len(rest) > 0 {
		dest := strings.TrimPrefix(rest[0].Text, "ssh://")
		if at := strings.LastIndexByte(dest, '@'); at > 0 {
			add(dest[:at], rest[0].Known)
		}
	}
	if !ok || len(users) == 0 {
		return ""
	}
	for _, u := range users[1:] {
		if u != users[0] {
			return ""
		}
	}
	return users[0]
}

// sshExpandedWrite checks a path ssh expands before it writes or makes
// it (ControlPath, -S, UserKnownHostsFile, a forward's socket), as ssh
// will read it: a ${VAR} in it is denied; with a token left unknown,
// the path is denied when it could name ~/.ssh, read as globHit reads
// an expansion, or when the directory before the first unknown part is
// under ~/.ssh; with every token known, it is read as any other path
// (sshFileWrite). A word not known before the command runs is read as
// it was too.
func (ch *checker) sshExpandedWrite(w Word, writes bool, user string) {
	if strings.Contains(w.Text, "${") {
		ch.denySSHEnv()
		return
	}
	text, expanded := sshExpand(w.Text, user)
	if !expanded {
		if text == w.Text {
			ch.sshFileWrite(w, writes)
		} else {
			ch.sshFileWrite(Word{Text: text, Known: w.Known}, writes)
		}
		return
	}
	// The directory before the first unknown token first, so that a
	// path that names ~/.ssh is denied as any other is.
	i := strings.IndexByte(text, expansion)
	if dir := text[:strings.LastIndexByte(text[:i], '/')+1]; dir != "" {
		ch.sshFileWrite(Word{Text: dir, Known: true}, false)
	}
	if _, _, hit := ch.globHit(text); hit {
		ch.deny(denial(ch.p, sshWriteRule, "a path whose %-tokens ssh expands, which may "+sshNameSubject+",", false))
		return
	}
	if !w.Known {
		ch.sshFileWrite(w, writes)
	}
}

// sshNameSubject is what a denial of a path ssh expands says it may do.
const sshNameSubject = "name a file under `" + sshWriteLabel + "`"

// denySSHEnv denies a path ssh expands ${VAR} in.
func (ch *checker) denySSHEnv() {
	ch.deny(denial(ch.p, sshExpandRule, "a path ssh expands from its environment (${…}), which may "+sshNameSubject+",", false))
}

// sshFwdField is the first field of a forward's spec as OpenSSH's
// parse_fwd_field reads it: in [...] taken as it is, the ] followed by
// a colon or the end; otherwise up to the first colon, with every
// backslash removed and the byte after it kept (\: does not end the
// field). raw is the spec's text the field was read from; ispath says
// it holds a slash, not one after a backslash, which makes it a unix
// socket's path. ok is false
// where ssh refuses the spec.
func sshFwdField(spec string) (field, raw string, ispath, ok bool) {
	if strings.HasPrefix(spec, "[") {
		end := strings.IndexByte(spec, ']')
		if end < 0 || end+1 < len(spec) && spec[end+1] != ':' {
			return "", "", false, false
		}
		field = spec[1:end]
		return field, spec[:end+1], strings.Contains(field, "/"), true
	}
	var b strings.Builder
	i := 0
	for ; i < len(spec) && spec[i] != ':'; i++ {
		c := spec[i]
		switch c {
		case '\\':
			// The byte after it is kept and read for nothing else.
			i++
			if i == len(spec) {
				return "", "", false, false
			}
			c = spec[i]
		case '/':
			ispath = true
		}
		b.WriteByte(c)
	}
	return b.String(), spec[:i], ispath, true
}
