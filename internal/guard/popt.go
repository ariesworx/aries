package guard

import (
	"path/filepath"
	"strings"
)

// poptRule is the built-in rule of a write to popt's alias files:
// rsync, and other programs built on popt, read aliases from ~/.popt,
// /etc/popt and the files in /etc/popt.d, so a line such as
// `rsync alias -a -e ./prog` written there makes a plain `rsync -a`
// run a program the guard never read (ar-mglq7eid). Any file named
// .popt is denied, since a home is not always known by its place.
var poptRule = Rule{Fix: "popt's alias files change what rsync and other programs run: never write ~/.popt, /etc/popt or /etc/popt.d; say in your handoff if an alias is needed"}

// poptLabel is what a denial of poptRule names.
const poptLabel = "popt's alias files (`~/.popt`, `/etc/popt`, `/etc/popt.d`)"

// poptSubject is what a denial says was done to popt's alias files.
func poptSubject(verb string) string {
	return verb + " " + poptLabel
}

// poptFile reports whether a resolved absolute path is one of popt's
// alias files: a file named .popt, /etc/popt, or /etc/popt.d or a file
// in it (with macOS's /private/etc), without case.
func poptFile(file string) bool {
	return poptComps(strings.Split(filepath.ToSlash(filepath.Clean(file)), "/"), literalSeg, false)
}

// poptHolds reports whether a resolved directory holds /etc/popt or
// /etc/popt.d: /, /etc, /private or /private/etc. A home, which holds
// ~/.popt, also holds ~/.ssh, whose rule names it first.
func poptHolds(dir string) bool {
	switch strings.ToLower(filepath.ToSlash(filepath.Clean(dir))) {
	case "/", "/etc", "/private", "/private/etc":
		return true
	}
	return false
}

// segMatch reports whether a path segment could name name.
type segMatch func(seg, name string) bool

// literalSeg is segMatch for a segment known as written.
func literalSeg(seg, name string) bool { return strings.EqualFold(seg, name) }

// poptComps reports whether a path's segments, comps[0] "" for an
// absolute path, could name one of popt's alias files. A last segment
// that is only an expansion counts as .popt when the directory before
// it could be a home (home).
func poptComps(comps []string, match segMatch, home bool) bool {
	if n := len(comps); n > 0 {
		last := comps[n-1]
		if strings.Trim(last, "\x00") == "" {
			if last != "" && home {
				return true
			}
		} else if match(last, ".popt") {
			return true
		}
	}
	if len(comps) < 3 || comps[0] != "" {
		return false
	}
	rest := comps[1:]
	if match(rest[0], "private") && len(rest) >= 3 && match(rest[1], "etc") {
		if poptEtc(rest[2:], match) {
			return true
		}
	}
	return match(rest[0], "etc") && poptEtc(rest[1:], match)
}

// poptEtc reports whether the segments after /etc could name popt or
// popt.d, or a file under popt.d.
func poptEtc(rest []string, match segMatch) bool {
	if len(rest) == 0 {
		return false
	}
	return len(rest) == 1 && match(rest[0], "popt") || match(rest[0], "popt.d")
}

// poptClimb reports whether p, a path that starts at a directory not
// known by its place (~, ~user, an expansion such as $HOME) and climbs
// with .., could reach popt's files in /etc: enough .. reach /, so
// the segments after the last .. are read from there
// (~/../../../../etc/popt). A segment that is only an expansion is not
// taken for etc, popt or popt.d here.
func poptClimb(p string, match segMatch) bool {
	segs := strings.Split(p, "/")
	if !strings.HasPrefix(segs[0], "~") && !strings.HasPrefix(segs[0], string(rune(expansion))) {
		return false
	}
	last := -1
	for i, s := range segs {
		if s == ".." {
			last = i
		}
	}
	if last < 0 {
		return false
	}
	comps := []string{""}
	for _, s := range segs[last+1:] {
		if s != "" && s != "." {
			comps = append(comps, s)
		}
	}
	literal := func(seg, name string) bool {
		return strings.Trim(seg, "\x00") != "" && match(seg, name)
	}
	return poptComps(comps, literal, false)
}

// poptWrite denies a file a command writes, by its word, that may be
// one of popt's alias files: one that names it as written (~/.popt,
// "$HOME/.popt", /etc/popt, /etc/popt.d/rsync), a relative one from
// each directory a cd may have left the command in, or one not known
// before it runs that could (a glob, a brace list). A path known in full
// is also read after its links (pathRule).
func (ch *checker) poptWrite(w Word, verb string) bool {
	if w.Known {
		text := strings.ReplaceAll(w.Text, "\\", "/")
		hit := poptClimb(text, literalSeg)
		for _, c := range ch.candidates(text) {
			hit = hit || poptComps(c.comps, literalSeg, false)
		}
		if hit {
			ch.deny(denial(ch.p, poptRule, poptSubject(verb), false))
		}
		return hit
	}
	pattern := w.pattern
	if pattern == "" {
		pattern = w.Text
	}
	alts, ok := braces(strings.ReplaceAll(pattern, "\\", "/"))
	if !ok {
		return false
	}
	dot := ch.dotglob()
	match := func(seg, name string) bool { return couldMatch(seg, name, dot) }
	for _, alt := range alts {
		if poptClimb(alt, match) {
			ch.deny(denial(ch.p, poptRule, poptSubject(verb), true))
			return true
		}
		for _, c := range ch.candidates(alt) {
			home := c.known && len(c.comps) > 1 && atOrAboveHome(strings.Join(c.comps[:len(c.comps)-1], "/"))
			if poptComps(c.comps, match, home) {
				// Certain when the name is written out: "$HOME/.popt".
				last := c.comps[len(c.comps)-1]
				ch.deny(denial(ch.p, poptRule, poptSubject(verb), strings.ContainsAny(last, "*?[\x00")))
				return true
			}
		}
	}
	return false
}
