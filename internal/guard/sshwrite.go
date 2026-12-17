package guard

import (
	"path/filepath"
	"strings"
)

// sshWriteRule is the built-in rule of a write under ~/.ssh, any user's
// home as the session sees it: the configured read of origin and a push
// keep the user's ssh configuration (host aliases need it), so a Host
// block written to ~/.ssh/config, a known_hosts replaced or a key put
// there moves where they go, or makes origin look unreached
// (ar-hrn7y4gf). Reading ~/.ssh is the secret rule's (secrets.go).
var sshWriteRule = Rule{Fix: "ssh's configuration and keys are the user's: never write under ~/.ssh; say in your handoff if a setting needs changing"}

// sshWriteLabel is what a denial of sshWriteRule names.
const sshWriteLabel = "~/.ssh"

// sshWriteSubject is what a denial says was done under ~/.ssh.
func sshWriteSubject(verb string) string {
	return verb + " a file under `" + sshWriteLabel + "`"
}

// sshFile reports whether a resolved absolute path is, or is under, a
// directory named .ssh, without case.
func sshFile(file string) bool {
	return sshPath(filepath.ToSlash(file))
}

// sshHome reports whether a resolved directory holds a ~/.ssh: the
// session's $HOME's, or any home directory's by its place (/, /home,
// /home/alice, /root, /Users).
func (ch *checker) sshHome(dir string) bool {
	if atOrAboveHome(filepath.ToSlash(dir)) {
		return true
	}
	if ch.c.Getenv == nil {
		return false
	}
	home := ch.c.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return false
	}
	return within(dir, resolve(filepath.Join(filepath.Clean(home), ".ssh"), 0))
}

// sshWrite denies a file a command writes, by its word, that may be
// under ~/.ssh: one that names it as written (~/.ssh/config,
// "$HOME/.ssh/config", /home/alice/.ssh/config), one not known before
// it runs that could (a glob, a brace list), or a relative one after a
// cd into ~/.ssh. A path known in full is also read after its links
// (pathRule).
func (ch *checker) sshWrite(w Word, verb string) bool {
	if sshPath(strings.ReplaceAll(w.Text, "\\", "/")) {
		ch.deny(denial(ch.p, sshWriteRule, sshWriteSubject(verb), false))
		return true
	}
	if ch.inSSH && (relativePath(w.Text) || !w.Known && w.Text == "") {
		ch.deny(denial(ch.p, sshWriteRule, sshWriteSubject(verb), !w.Known))
		return true
	}
	if w.Known {
		return false
	}
	pattern := w.pattern
	if pattern == "" {
		pattern = w.Text
	}
	if subject, _, hit := ch.globHit(pattern); hit && strings.Contains(subject, ".ssh") {
		ch.deny(denial(ch.p, sshWriteRule, sshWriteSubject(verb), true))
		return true
	}
	return false
}
