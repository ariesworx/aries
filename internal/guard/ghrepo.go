package guard

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// gh -R and --repo (docs/design/guard.md, As built: gh -R). gh acts on
// the repository its -R or --repo names instead of the checkout's, so
// an allowed gh command (gh pr create, gh pr view, gh run view) would
// act on any repository the session's token reaches. The guard holds
// that option to the checkout's own repository, the origin's
// (Call.Repo): `gh run view --job N --log-failed --repo OWNER/REPO` is
// allowed when OWNER/REPO is the origin's, and denied otherwise,
// whatever the policy says, as is any -R or --repo when the origin is
// not known. The origin is read for each call, so a policy that allows
// git remote or git config of remote.* lets an agent move it first; the
// policy's denies, not this rule, keep it where it is.
//
// gh's options are pflag's: short ones join into one word (-vR, -vRx),
// and a short option that takes a value takes the rest of the word or
// the next one. So a single-dash word whose letters hold an R is read as
// -R, whatever comes before it (failing closed: -qR could be -q's value).
// A word not known before the command runs is denied as unsure where it
// could become the option: one that begins as the option does (-R…,
// --r…, a cluster of letters before an expansion), and one that begins
// with an expansion or a glob (`$X`, `"$X"`, `*`), unless it is the
// value of an option that takes one (ghValueOpts: `--title "$T"`) and
// cannot split into words.

// ghRepoRule is the built-in rule of a gh -R or --repo that names a
// repository other than the origin's.
var ghRepoRule = Rule{Fix: "drop -R and --repo: gh reads the checkout's own repository from its origin, and acts on no other"}

// ghValueOpts are gh options that take the next word as their value,
// so that a word not known there (`--title "$T"`) is read as that value.
// Only long options, and the short ones of gh pr create and gh pr edit
// (-t, -b), gh api and --json's (-q) and gh run view's (-j): a boolean
// option missing here only makes the word after it denied.
var ghValueOpts = []string{
	"--title", "--body", "--body-file", "--base", "--head", "--label", "--reviewer", "--assignee",
	"--milestone", "--project", "--jq", "--json", "--template", "--job", "--attempt",
	"-t", "-b", "-q", "-j",
}

// ghRepoUnsureRule is ghRepoRule's for a word not known before the
// command runs: most often a number in a variable.
var ghRepoUnsureRule = Rule{Fix: "write a run's or a pull request's number as it is, not as \"$RUN\"; " + ghRepoRule.Fix}

// ghRepoFlag checks a gh command's -R and --repo against the origin.
//
// It reads the words as pflag does: a word after an option of
// ghValueOpts written in an option's place is that option's value, and
// only that, so it never makes the next word a value too, and a -- there
// does not end the options (`-t -- -Rx` is -t's value, then -R). A known
// value is still read for an R, failing closed.
func (ch *checker) ghRepoFlag(args []Word) {
	unsure := func() { ch.deny(denial(ch.p, ghRepoUnsureRule, "gh's `-R` or `--repo`", true)) }
	valueNext := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		isValue := valueNext
		valueNext = false
		var value Word
		switch {
		case !a.Known:
			if a.Split || !isValue && ghCouldBeRepo(a) {
				unsure()
				return
			}
			continue
		case a.Text == "--" && !isValue:
			return // gh reads no option after it
		case a.Text == "--repo":
			if i+1 >= len(args) {
				ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo` with no repository", false))
				return
			}
			i++
			value = args[i]
		case strings.HasPrefix(a.Text, "--repo="):
			value = Word{Text: strings.TrimPrefix(a.Text, "--repo="), Known: true}
		case ghShortR(a.Text) >= 0:
			rest := a.Text[ghShortR(a.Text)+1:]
			if rest != "" {
				value = Word{Text: rest, Known: true}
				break
			}
			if i+1 >= len(args) {
				ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo` with no repository", false))
				return
			}
			i++
			value = args[i]
		default:
			valueNext = !isValue && slices.Contains(ghValueOpts, a.Text)
			continue
		}
		if !value.Known {
			unsure()
			return
		}
		if !ch.ownRepo(value.Text) {
			ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo` naming a repository other than the origin's", false))
			return
		}
	}
}

// ghShortR is the index of R in a word of joined short options (-R,
// -vR, -vRx), and -1 for any other word: R among the letters that lead
// it after one dash.
func ghShortR(t string) int {
	if len(t) < 2 || t[0] != '-' || t[1] == '-' {
		return -1
	}
	for i := 1; i < len(t); i++ {
		c := t[i]
		switch {
		case c == 'R':
			return i
		case asciiLetter(c):
		default:
			return -1
		}
	}
	return -1
}

func asciiLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// ghCouldBeRepo reports whether a word not known before the command runs
// could become gh's -R or --repo: one the shell could split into words;
// one that begins with an expansion or a glob; or one whose written start
// is --repo, a start of it (--, --re), or a dash and letters that hold an
// R or run into the expansion.
func ghCouldBeRepo(w Word) bool {
	if w.Split {
		return true
	}
	p := w.pattern
	if p == "" {
		p = w.Text
	}
	lit := p
	if i := strings.IndexAny(p, "\x00*?["); i >= 0 {
		lit = p[:i]
	}
	switch {
	case lit == "":
		return true
	case strings.HasPrefix(lit, "--"):
		return strings.HasPrefix("--repo", lit) || strings.HasPrefix(lit, "--repo")
	case lit[0] == '-':
		for i := 1; i < len(lit); i++ {
			c := lit[i]
			if c == 'R' {
				return true
			}
			if !asciiLetter(c) {
				return false
			}
		}
		return true // -, or -v and then the expansion
	}
	return false
}

// ownRepo reports whether a -R value names the origin's repository:
// OWNER/REPO or github.com/OWNER/REPO, in any case.
func (ch *checker) ownRepo(v string) bool {
	if ch.c.Repo == "" {
		return false
	}
	v = strings.ToLower(v)
	v = strings.TrimPrefix(v, "github.com/")
	return v == strings.ToLower(ch.c.Repo)
}

// Origin is the repository of the origin remote of the checkout whose
// top is top, as OWNER/REPO in lower case, when it is on github.com; ""
// when it is not, or when the configuration could make it another: an
// include, a url.*.insteadOf, a worktree's own configuration, a second
// url, or a value the reader does not take (quoted, or continued). It
// reads the configuration's files and runs nothing.
func Origin(top string) string {
	if top == "" {
		return ""
	}
	dir := filepath.Join(top, ".git")
	fi, err := os.Stat(dir)
	if err != nil {
		return ""
	}
	common := dir
	if !fi.IsDir() {
		b, err := os.ReadFile(dir) //nolint:gosec // the checkout's own .git file
		if err != nil {
			return ""
		}
		gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if !ok {
			return ""
		}
		if !filepath.IsAbs(gitdir) {
			gitdir = filepath.Join(top, gitdir)
		}
		if worktreeConfig(gitdir) {
			return ""
		}
		common = gitdir
		if b, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil { //nolint:gosec // the worktree's own git directory
			c := strings.TrimSpace(string(b))
			if !filepath.IsAbs(c) {
				c = filepath.Join(gitdir, c)
			}
			common = c
		}
	}
	if worktreeConfig(common) {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(common, "config")) //nolint:gosec // the checkout's own configuration
	if err != nil {
		return ""
	}
	url, ok := originURL(b)
	if !ok {
		return ""
	}
	return githubRepo(url)
}

// worktreeConfig reports whether a git directory holds config.worktree,
// which git reads over config when extensions.worktreeConfig is set.
func worktreeConfig(gitDir string) bool {
	_, err := os.Stat(filepath.Join(gitDir, "config.worktree")) //nolint:gosec // the checkout's own git directory, only stat'ed
	return err == nil
}

// originURL finds remote.origin.url in a git configuration file, and
// reports false where the file could make the origin another.
func originURL(b []byte) (string, bool) {
	var url string
	n := 0
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			var ok bool
			if section, ok = gitSectionHeader(line); !ok {
				return "", false
			}
			if strings.HasPrefix(section, "include") {
				return "", false
			}
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if strings.HasSuffix(key, "insteadof") || strings.HasSuffix(value, "\\") {
			return "", false
		}
		if section == "remote\x00origin" && key == "url" {
			url = value
			n++
		}
	}
	if sc.Err() != nil || n != 1 || strings.ContainsAny(url, "\"#;") {
		return "", false
	}
	return url, true
}

// gitSectionHeader reads a section's header as git does: its name in
// lower case, then a NUL and its subsection, kept in its case when
// quoted ([remote "origin"]) and lowered in the old form
// ([remote.origin]). It reports false for a header it does not take: one
// with text after it, or a quoted subsection with an escape.
func gitSectionHeader(line string) (string, bool) {
	inner, ok := strings.CutPrefix(line, "[")
	if !ok {
		return "", false
	}
	end := strings.LastIndex(inner, "]")
	if end < 0 || strings.TrimSpace(inner[end+1:]) != "" {
		return "", false
	}
	inner = inner[:end]
	if name, sub, quoted := strings.Cut(inner, " "); quoted {
		sub = strings.TrimSpace(sub)
		if len(sub) < 2 || sub[0] != '"' || sub[len(sub)-1] != '"' || strings.ContainsAny(sub[1:len(sub)-1], "\"\\") {
			return "", false
		}
		return strings.ToLower(name) + "\x00" + sub[1:len(sub)-1], true
	}
	name, sub, dotted := strings.Cut(inner, ".")
	if dotted {
		return strings.ToLower(name) + "\x00" + strings.ToLower(sub), true
	}
	return strings.ToLower(inner), true
}

// githubRepo is OWNER/REPO, in lower case, of a github.com remote's
// URL, https, ssh or scp-like; "" for any other.
func githubRepo(url string) string {
	var path string
	for _, prefix := range []string{"https://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if p, ok := strings.CutPrefix(url, prefix); ok {
			path = p
			break
		}
	}
	path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || !ghAPIBranch.MatchString(parts[0]) || !ghAPIBranch.MatchString(parts[1]) {
		return ""
	}
	return strings.ToLower(path)
}
