package guard

import (
	"path"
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

// sshHomeWord reports whether w, a word not known before the command
// runs, could name a home directory or one above it: a tilde alone
// (~, ~alice), $HOME alone, or a path or glob that atOrAboveHome
// passes (/home/*, /*). Another expansion alone ("$tmp") is not read.
func (ch *checker) sshHomeWord(w Word) bool {
	if w.Known {
		return false
	}
	pattern := w.pattern
	if pattern == "" {
		pattern = w.Text
	}
	if len(w.params) > 0 && w.params[0] == "HOME" && strings.HasPrefix(pattern, string(rune(expansion))) {
		rest := pattern[1:]
		if strings.Trim(rest, "/") == "" {
			return true
		}
		if ch.homeDotDot(rest) {
			return true
		}
	}
	alts, ok := braces(strings.ReplaceAll(pattern, "\\", "/"))
	if !ok {
		return true
	}
	for _, alt := range alts {
		for _, c := range ch.candidates(alt) {
			if c.known && atOrAboveHome(strings.Join(c.comps, "/")) {
				return true
			}
		}
	}
	return false
}

// homeDotDot reports whether $HOME followed by rest, a path whose ..
// segments climb out of it ("/../alice", "/tmp/..", "/../.."), could be
// a home directory or one above it: from a home in /home, and from the
// session's $HOME where it is known. A rest with another expansion in
// it is left to the ordinary rules.
func (ch *checker) homeDotDot(rest string) bool {
	if !strings.HasPrefix(rest, "/") || strings.ContainsRune(rest, expansion) || !strings.Contains(rest, "..") {
		return false
	}
	if atOrAboveHome(path.Clean("/home/user" + rest)) {
		return true
	}
	if ch.c.Getenv == nil {
		return false
	}
	home := ch.c.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return false
	}
	return ch.sshHome(filepath.Clean(filepath.Join(home, filepath.FromSlash(rest))))
}

// fromSSHDir reports whether w may name a file in ~/.ssh because a cd
// or pushd entered it: a relative path, or a word not known before the
// command runs, which may be made from the working directory
// ("$PWD/config", ${PWD}, "$(pwd)/config", `pwd`/config, ~+/config).
// The write rule and the secret rule (secretFile) share it.
func (ch *checker) fromSSHDir(w Word) bool {
	return ch.inSSH && (relativePath(w.Text) || !w.Known)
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
	if ch.fromSSHDir(w) {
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
