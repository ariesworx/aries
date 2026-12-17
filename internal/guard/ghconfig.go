package guard

import (
	"path/filepath"
	"slices"
	"strings"
)

// gh's sign-in is the person's (ar-qeuzucwc). aries sends gh's
// enterprise tokens only to a host gh's hosts.yml lists (docs/design/
// forge.md §3), and gh reads its stored tokens from the same directory,
// so a session that signs gh in to a host (gh auth login, or gh config
// set -h, which adds the host to hosts.yml), prints the token (gh auth
// token), or writes gh's configuration directory could make a host
// trusted or read what gh holds. The words are builtinDeny's; the
// directory is ghConfigRule's: ~/.config/gh in a home, the session's
// $GH_CONFIG_DIR and $XDG_CONFIG_HOME/gh, and Windows's
// %APPDATA%\GitHub CLI by its name.

// ghSignInFix is the fix of every denial of gh's sign-in, and names it.
const ghSignInFix = "gh's sign-in is the person's: never run gh auth login, gh auth token or gh config set, or write gh's configuration directory (~/.config/gh, $GH_CONFIG_DIR); gh is signed in already, and if it is not, say so in your handoff"

// ghConfigRule is the built-in rule of a write to gh's configuration
// directory.
var ghConfigRule = Rule{Fix: ghSignInFix}

// ghConfigLabel is what a denial of ghConfigRule names.
const ghConfigLabel = "gh's configuration directory (`~/.config/gh`, `$GH_CONFIG_DIR`)"

// ghConfigSubject is what a denial says was done to gh's directory.
func ghConfigSubject(verb string) string {
	return verb + " " + ghConfigLabel
}

// ghVars are the variables gh finds its directory by, and the segment
// under each, "" for the directory itself.
var ghVars = []struct{ name, sub string }{
	{"GH_CONFIG_DIR", ""},
	{"XDG_CONFIG_HOME", "gh"},
	{"APPDATA", "GitHub CLI"},
}

// ghEnvDirs are gh's directories the session's variables name, each
// absolute and with its links resolved; a relative GH_CONFIG_DIR is
// read from the call's directory, as gh reads it from its own.
func (ch *checker) ghEnvDirs() []string {
	if ch.c.Getenv == nil {
		return nil
	}
	var out []string
	for _, v := range ghVars {
		d := ch.c.Getenv(v.name)
		if d == "" {
			continue
		}
		if !filepath.IsAbs(d) {
			if v.name != "GH_CONFIG_DIR" || ch.c.Cwd == "" {
				continue
			}
			d = filepath.Join(ch.c.Cwd, d)
		}
		if v.sub != "" {
			d = filepath.Join(d, v.sub)
		}
		out = append(out, resolve(filepath.Clean(d), 0))
	}
	return out
}

// ghComps reports whether a path's segments could name gh's directory
// or a file in it by its place: a home's .config/gh, or a segment
// GitHub CLI; with holds, also a home's .config, which holds it. A
// .config elsewhere (a repository's own) is not gh's (ghHome). A
// segment that is only an expansion is not taken for either name.
func (ch *checker) ghComps(comps []string, match segMatch, holds bool) bool {
	named := func(seg, name string) bool { return strings.Trim(seg, "\x00") != "" && match(seg, name) }
	for i, seg := range comps {
		// GitHub CLI only as written: a glob segment (/home/*) could be
		// any name, and Windows's AppData is not found by one.
		if strings.EqualFold(seg, "github cli") {
			return true
		}
		if !named(seg, ".config") || !ch.ghHome(comps[:i]) {
			continue
		}
		if i+1 < len(comps) && named(comps[i+1], "gh") {
			return true
		}
		if holds && i == len(comps)-1 {
			return true
		}
	}
	return false
}

// ghHome reports whether the segments before a .config could be a home
// directory, where gh's ~/.config/gh is: one atOrAboveHome passes (~,
// ~user, /home/alice, /root, or a directory not known, ""), an
// expansion alone ("$HOME"), or the session's $HOME.
func (ch *checker) ghHome(parent []string) bool {
	p := strings.Join(parent, "/")
	if atOrAboveHome(p) || len(parent) == 1 && strings.Trim(parent[0], "\x00") == "" {
		return true
	}
	if ch.c.Getenv == nil {
		return false
	}
	home := ch.c.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return false
	}
	home = filepath.Clean(home)
	return p == filepath.ToSlash(home) || p == filepath.ToSlash(resolve(home, 0))
}

// ghConfigFile reports whether a resolved absolute path is in gh's
// directory: by its place, or under one the session's variables name.
func (ch *checker) ghConfigFile(file string) bool {
	if ch.ghComps(strings.Split(strings.ReplaceAll(file, "\\", "/"), "/"), literalSeg, false) {
		return true
	}
	return slices.ContainsFunc(ch.ghEnvDirs(), func(d string) bool { return within(d, file) })
}

// ghConfigHolds reports whether a resolved directory holds gh's: a
// home's .config, or one above a directory the session's variables name. A
// home, which holds ~/.config, also holds ~/.ssh, whose rule names it
// first.
func (ch *checker) ghConfigHolds(dir string) bool {
	if ch.ghComps(strings.Split(strings.ReplaceAll(dir, "\\", "/"), "/"), literalSeg, true) {
		return true
	}
	return slices.ContainsFunc(ch.ghEnvDirs(), func(d string) bool { return within(dir, d) })
}

// ghConfigWrite denies a file a command writes, by its word, that may
// be in gh's directory: one that names it as written (~/.config/gh/
// hosts.yml, "$HOME/.config/gh", a path under the session's
// $GH_CONFIG_DIR), a relative one from each directory a cd may have
// left the command in, or one not known before it runs that could (a
// glob, "$GH_CONFIG_DIR/hosts.yml", "$XDG_CONFIG_HOME/gh"). With holds
// the write takes a directory with it, so a home's .config counts too. A path
// known in full is also read after its links (pathRule).
func (ch *checker) ghConfigWrite(w Word, verb string, holds bool) bool {
	if w.Known {
		text := strings.ReplaceAll(w.Text, "\\", "/")
		for _, c := range ch.candidates(text) {
			if ch.ghComps(c.comps, literalSeg, holds) {
				ch.deny(denial(ch.p, ghConfigRule, ghConfigSubject(verb), false))
				return true
			}
		}
		return false
	}
	pattern := w.pattern
	if pattern == "" {
		pattern = w.Text
	}
	pattern = strings.ReplaceAll(pattern, "\\", "/")
	if ch.ghVarWord(w, pattern, holds) {
		ch.deny(denial(ch.p, ghConfigRule, ghConfigSubject(verb), true))
		return true
	}
	alts, ok := braces(pattern)
	if !ok {
		return false
	}
	dot := ch.dotglob()
	match := func(seg, name string) bool { return couldMatch(seg, name, dot) }
	for _, alt := range alts {
		for _, c := range ch.candidates(alt) {
			if ch.ghComps(c.comps, match, holds) {
				ch.deny(denial(ch.p, ghConfigRule, ghConfigSubject(verb), true))
				return true
			}
		}
	}
	return false
}

// ghVarWord reports whether a word not known before it runs could name
// gh's directory through a variable gh finds it by: any word that
// expands GH_CONFIG_DIR, or one that starts with $XDG_CONFIG_HOME or
// $APPDATA followed by gh's segment, or by nothing (which, with holds,
// takes gh's directory with it).
func (ch *checker) ghVarWord(w Word, pattern string, holds bool) bool {
	if slices.Contains(w.params, "GH_CONFIG_DIR") {
		return true
	}
	if len(w.params) == 0 || !strings.HasPrefix(pattern, string(rune(expansion))) {
		return false
	}
	for _, v := range ghVars[1:] {
		if w.params[0] != v.name {
			continue
		}
		rest := strings.Trim(pattern[1:], "/")
		if rest == "" {
			return holds
		}
		first, _, _ := strings.Cut(rest, "/")
		return couldMatch(first, strings.ToLower(v.sub), ch.dotglob())
	}
	return false
}
