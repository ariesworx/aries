package guard

import (
	"runtime"
	"slices"
	"strings"
)

// gitPathOpts are what git's options before the subcommand, and the
// variables set for it, say of how it reads the paths it is given.
type gitPathOpts struct {
	// literal says pathspecs are taken as written, with no wildcard
	// (--literal-pathspecs, --noglob-pathspecs).
	literal bool
	// why is set when the pathspecs cannot be read: they ignore case, or
	// the work tree they are read in is moved by a variable.
	why string
}

// gitPathSpecs are, for each subcommand whose paths the guard reads, the
// options that take a value given apart (fileSpec's), so that a value
// is not read as a path. It is an array, not a map, so that it costs
// nothing as aries starts (cmd/aries's TestInitAllocations).
var gitPathSpecs = [...]struct {
	sub  string
	spec fileSpec
}{
	{"rm", fileSpec{long: []string{"--pathspec-from-file"}}},
	{"mv", fileSpec{}},
	{"checkout", fileSpec{short: "bB", long: []string{"--orphan", "--pathspec-from-file"}}},
	{"restore", fileSpec{short: "s", long: []string{"--source", "--pathspec-from-file"}}},
	{"clean", fileSpec{short: "e", long: []string{"--exclude"}}},
	{"checkout-index", fileSpec{long: []string{"--prefix", "--stage"}}},
	{"merge-file", fileSpec{short: "L", long: []string{"--marker-size", "--diff-algorithm"}}},
	{"apply", fileSpec{short: "pC", long: []string{"--directory", "--exclude", "--include", "--whitespace", "--build-fake-ancestor"}}},
	{"am", fileSpec{short: "pC", long: []string{"--directory", "--exclude", "--include", "--whitespace", "--patch-format", "--resolvemsg"}}},
}

// gitWorkPaths checks the paths a git subcommand changes in the work
// tree that its arguments name (docs/design/guard.md §14, As built for
// git's paths): rm, mv, checkout and restore with paths, clean,
// checkout-index, merge-file, worktree remove and move; and refuses to
// read apply and am, whose paths are in the patch. at is a path as -C
// leads to it. Commands that move the whole tree to a commit's contents
// (switch, merge, reset --hard, stash pop) name no path and are not read.
func (ch *checker) gitWorkPaths(sub string, rest []Word, g gitPathOpts, at func(Word) Word, tail bool) {
	if sub == "worktree" {
		ch.gitWorktree(rest, at, tail)
		return
	}
	var spec fileSpec
	found := false
	for _, s := range gitPathSpecs {
		if s.sub == sub {
			spec, found = s.spec, true
		}
	}
	if !found {
		return
	}
	// Paths after -- are paths whatever they look like; before it, the
	// words that are not options.
	pre, post, dashdash := rest, []Word(nil), false
	if j := slices.IndexFunc(rest, func(w Word) bool { return w.Known && w.Text == "--" }); j >= 0 {
		pre, post, dashdash = rest[:j], rest[j+1:], true
	}
	a := spec.split(pre, "")
	paths := append(slices.Clip(a.operands), post...)

	// The forms that change nothing in the work tree.
	switch sub {
	case "rm":
		if a.has("--cached", "-n", "--dry-run") {
			return
		}
	case "mv", "clean":
		if a.has("-n", "--dry-run") {
			return
		}
	case "restore":
		if a.has("-S", "--staged") && !a.has("-W", "--worktree") {
			return
		}
	case "merge-file":
		if a.has("-p", "--stdout") {
			return
		}
	case "apply":
		if a.has("--cached") || a.has("--check", "--stat", "--numstat", "--summary") && !a.has("--apply") {
			return
		}
		ch.unread("git apply writes the paths its patch names, which are not read")
		return
	case "am":
		if a.has("--abort", "--quit", "--show-current-patch") {
			return
		}
		ch.unread("git am writes the paths its patches name, which are not read")
		return
	}
	if tail {
		ch.unread("the files it changes are not known before it runs")
		return
	}
	if g.why != "" {
		ch.unread(g.why)
		return
	}
	if a.has("--pathspec-from-file", "--stdin") {
		ch.unread("git reads the paths it changes from a file")
		return
	}
	pathspec := func(verb string, holds bool, ws []Word) {
		for _, w := range ws {
			ch.gitPathspec(at(w), verb, holds, g.literal)
		}
	}
	switch sub {
	case "rm":
		pathspec(verbRemove, true, paths)
	case "mv":
		ws := make([]Word, len(paths))
		for k, w := range paths {
			ws[k] = at(w)
		}
		for _, t := range copyTargets(fileArgs{operands: ws}, verbMove, verbMove, true, false) {
			ch.changes(t)
		}
	case "checkout":
		switch {
		case a.has("-b", "-B", "--orphan"):
			// A new branch from a start point: no path but after --.
			pathspec(verbWrite, true, post)
		case dashdash:
			pathspec(verbWrite, true, post)
		default:
			// git takes the first word for a branch or a commit when it is
			// one, which the guard cannot see: each word is read as a path.
			pathspec(verbWrite, true, paths)
		}
	case "restore":
		pathspec(verbWrite, true, paths)
	case "clean":
		if len(paths) == 0 {
			paths = []Word{{Text: ".", Known: true}}
		}
		pathspec(verbRemove, true, paths)
	case "checkout-index":
		if a.has("-a", "--all") {
			ch.changes(fileTarget{w: at(Word{Text: ".", Known: true}), verb: verbWrite, holds: true})
		}
		for _, w := range paths {
			ch.changes(fileTarget{w: at(w), verb: verbWrite})
		}
	case "merge-file":
		if len(paths) > 0 {
			ch.changes(fileTarget{w: at(paths[0]), verb: verbWrite})
		}
	}
}

// pathspecWild are the characters of a wildcard in a pathspec: git's
// fnmatch, with \ escaping one, except on Windows, where \ separates a
// path's parts.
func pathspecWild() string {
	if runtime.GOOS == "windows" {
		return `*?[`
	}
	return `*?[\`
}

// gitPathspec checks one pathspec: one with magic (:(top), :!x, :/) is
// not read; one with a wildcard, unless pathspecs are literal, is read
// as its leading directory, which holds whatever it matches (git's *
// matches across /); any other is the path it names.
func (ch *checker) gitPathspec(w Word, verb string, holds, literal bool) {
	if !w.Known {
		ch.changes(fileTarget{w: w, verb: verb, holds: holds})
		return
	}
	t := w.Text
	if strings.HasPrefix(t, ":") {
		ch.unread("a pathspec with magic (:) is not read")
		return
	}
	if k := strings.IndexAny(t, pathspecWild()); k >= 0 && !literal {
		dir := "."
		if s := strings.LastIndexByte(t[:k], '/'); s >= 0 {
			dir = t[:s]
			if dir == "" {
				dir = "/"
			}
		}
		ch.changes(fileTarget{w: Word{Text: dir, Known: true}, verb: verb, holds: true})
		return
	}
	ch.changes(fileTarget{w: w, verb: verb, holds: holds})
}

// gitWorktree checks git worktree remove's directory and move's source
// and destination, as rm -r's and mv's.
func (ch *checker) gitWorktree(rest []Word, at func(Word) Word, tail bool) {
	a := fileSpec{long: []string{"--reason"}}.split(rest, "")
	if len(a.operands) == 0 || !a.operands[0].Known {
		return
	}
	verb := a.operands[0].Text
	if verb != "remove" && verb != "move" {
		return
	}
	if tail {
		ch.unread("the files it changes are not known before it runs")
		return
	}
	ws := make([]Word, 0, len(a.operands)-1)
	for _, w := range a.operands[1:] {
		ws = append(ws, at(w))
	}
	if verb == "remove" {
		for _, w := range ws {
			ch.changes(fileTarget{w: w, verb: verbRemove, holds: true})
		}
		return
	}
	for _, t := range copyTargets(fileArgs{operands: ws}, verbMove, verbMove, true, false) {
		ch.changes(t)
	}
}
