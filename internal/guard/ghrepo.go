package guard

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

// gh -R and --repo (docs/design/guard.md, As built: gh -R). gh acts on
// the repository its -R or --repo names instead of the checkout's, so
// an allowed gh command (gh pr create, gh pr view, gh run view) would
// act on any repository the session's token reaches. The guard holds
// that option to the checkout's own repository, the origin's
// (Call.Repo): `gh run view --job N --log-failed --repo OWNER/REPO` is
// the same command as without it when OWNER/REPO is the origin's, and is
// denied otherwise, whatever the policy says, as is any -R or --repo
// when the origin is not known.
//
// The guard reads the option as written: one whose value is not known
// before the command runs is denied as unsure, and so is an unknown word
// that begins as the option does; a word that is all an expansion
// ("$X"), which could also become the option, is not read, as gh api's
// {owner}/{repo} does not see a default changed before the command.

// ghRepoRule is the built-in rule of a gh -R or --repo that names a
// repository other than the origin's.
var ghRepoRule = Rule{Fix: "drop -R and --repo: gh reads the checkout's own repository from its origin, and acts on no other"}

// ghRepoFlag checks a gh command's -R and --repo against the origin.
func (ch *checker) ghRepoFlag(args []Word) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		var value Word
		switch {
		case !a.Known:
			p := a.pattern
			if p == "" {
				p = a.Text
			}
			if strings.HasPrefix(p, "-R") || strings.HasPrefix(p, "--r") {
				ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo`", true))
				return
			}
			continue
		case a.Text == "--":
			return // gh reads no option after it
		case a.Text == "-R" || a.Text == "--repo":
			if i+1 >= len(args) {
				ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo` with no repository", false))
				return
			}
			i++
			value = args[i]
		case strings.HasPrefix(a.Text, "--repo="):
			value = Word{Text: strings.TrimPrefix(a.Text, "--repo="), Known: true}
		case strings.HasPrefix(a.Text, "-R"):
			value = Word{Text: a.Text[2:], Known: true}
		default:
			continue
		}
		if !value.Known {
			ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo`", true))
			return
		}
		if !ch.ownRepo(value.Text) {
			ch.deny(denial(ch.p, ghRepoRule, "gh's `-R` or `--repo` naming a repository other than the origin's", false))
			return
		}
	}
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
		if _, err := os.Stat(filepath.Join(gitdir, "config.worktree")); err == nil { //nolint:gosec // the checkout's own git directory, only stat'ed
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
			section = strings.ToLower(line)
			if strings.HasPrefix(section, "[include") {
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
		if section == `[remote "origin"]` && key == "url" {
			url = value
			n++
		}
	}
	if sc.Err() != nil || n != 1 || strings.ContainsAny(url, "\"#;") {
		return "", false
	}
	return url, true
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
