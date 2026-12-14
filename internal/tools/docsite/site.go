package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// renderFunc turns one page's Markdown into an HTML fragment.
type renderFunc func(ctx context.Context, md []byte) ([]byte, error)

// pandoc renders with the pandoc at bin: GitHub-flavored Markdown, whose
// heading ids are GitHub's, as scripts/markdown_test.go checks the
// anchors, into an HTML fragment. --sandbox keeps pandoc from reading a
// file or fetching a URL a page names.
func pandoc(bin string) renderFunc {
	return func(ctx context.Context, md []byte) ([]byte, error) {
		cmd := exec.CommandContext(ctx, bin, "--sandbox", "--from=gfm", "--to=html5", "--wrap=none") //nolint:gosec // the person running the build names pandoc
		cmd.Stdin = bytes.NewReader(md)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("pandoc: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return stdout.Bytes(), nil
	}
}

type options struct {
	root    string // the repository's root
	out     string // where the site is written
	repoURL string // where links to files that are not pages go
	commit  string // the commit or branch those links name
	render  renderFunc
	nav     []section
	log     io.Writer
}

// refPattern is a commit or a branch name that can go into a URL as it is.
var refPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// rootPages are the pages outside docs/: the landing page and the two a
// guide links to as pages. The rest of the repository's Markdown is
// linked on GitHub.
var rootPages = []string{"README.md", "SECURITY.md", "CHANGELOG.md"}

// site is what rewriting a page's links needs.
type site struct {
	root, repoURL, commit string
	pages                 map[string]bool // the Markdown that becomes pages, by repository path
	assets                map[string]bool // files a page shows, copied into the site
}

// build renders the site into memory, checks every link on it, and only
// then writes it to o.out.
func build(ctx context.Context, o options) error {
	if err := checkOut(o.out); err != nil {
		return err
	}
	s := &site{root: o.root, repoURL: strings.TrimSuffix(o.repoURL, "/"), commit: o.commit, pages: map[string]bool{}, assets: map[string]bool{}}
	pages, err := s.findPages()
	if err != nil {
		return err
	}
	nav, err := s.expandNav(o.nav, pages)
	if err != nil {
		return err
	}

	sources := make(map[string][]byte, len(pages))
	for _, p := range pages {
		b, err := os.ReadFile(filepath.Join(o.root, filepath.FromSlash(p))) //nolint:gosec // a page of the repository
		if err != nil {
			return err
		}
		sources[p] = b
	}
	bodies, err := renderAll(ctx, o.render, pages, sources)
	if err != nil {
		return err
	}

	titles := make(map[string]string, len(pages))
	for _, p := range pages {
		titles[p] = pageTitle(bodies[p], p)
	}
	var errs []error
	for _, p := range pages {
		body, err := s.rewrite(p, bodies[p])
		if err != nil {
			errs = append(errs, err)
		}
		bodies[p] = body
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	rel := latestRelease(sources["CHANGELOG.md"])
	files := make(map[string][]byte, len(pages)+len(s.assets)+1)
	for _, p := range pages {
		b, err := s.page(p, titles, bodies[p], nav, rel)
		if err != nil {
			return err
		}
		files[outPath(p)] = b
	}
	for a := range s.assets {
		b, err := os.ReadFile(filepath.Join(o.root, filepath.FromSlash(a))) //nolint:gosec // a file of the repository a page shows
		if err != nil {
			return err
		}
		files[a] = b
	}
	// GitHub Pages serves the files as they are, with no Jekyll.
	files[".nojekyll"] = nil
	if err := checkLinks(files); err != nil {
		return err
	}
	if err := write(o.out, files); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(o.log, "docsite: %d pages and %d other files in %s\n", len(pages), len(s.assets), o.out)
	return nil
}

// checkOut refuses an output directory that holds anything: the build
// writes a new tree and removes nothing.
func checkOut(out string) error {
	ents, err := os.ReadDir(out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case len(ents) > 0:
		return fmt.Errorf("%s is not empty; fix: name a new directory, or remove it first", out)
	}
	return nil
}

// findPages returns the repository paths of the pages, sorted, and
// records them in s.pages.
func (s *site) findPages() ([]string, error) {
	var pages []string
	for _, p := range rootPages {
		if _, err := os.Stat(filepath.Join(s.root, p)); err == nil {
			pages = append(pages, p)
		}
	}
	if len(pages) == 0 || pages[0] != "README.md" {
		return nil, fmt.Errorf("%s has no README.md; fix: name the repository's root with --root", s.root)
	}
	docs := filepath.Join(s.root, "docs")
	err := filepath.WalkDir(docs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == docs {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		r, err := filepath.Rel(s.root, p)
		if err != nil {
			return err
		}
		pages = append(pages, filepath.ToSlash(r))
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(pages)
	for _, p := range pages {
		s.pages[p] = true
	}
	return pages, nil
}

// navSection is a section with its pages listed.
type navSection struct {
	Title     string
	Collapsed bool
	Items     []navItem
}

type navItem struct {
	Label  string
	Target string // a page's repository path, and an anchor in a link's
	Page   string // the page, for a link into one
}

// expandNav lists each section's pages, and fails if a section names a
// page that is not one, or a page of docs/ is in no section.
func (s *site) expandNav(nav []section, pages []string) ([]navSection, error) {
	in := map[string]bool{"README.md": true, "docs/README.md": true}
	var errs []error
	out := make([]navSection, 0, len(nav))
	for _, sec := range nav {
		ns := navSection{Title: sec.Title, Collapsed: sec.Collapsed}
		listed := slices.Clone(sec.Pages)
		for _, d := range sec.Dirs {
			listed = append(listed, dirPages(d, pages)...)
		}
		for _, p := range listed {
			if !s.pages[p] {
				errs = append(errs, fmt.Errorf("the section %q lists %s, which is not a page; fix: correct it in internal/tools/docsite/nav.go", sec.Title, p))
				continue
			}
			in[p] = true
			ns.Items = append(ns.Items, navItem{Target: p, Page: p})
		}
		for _, l := range sec.Links {
			p, _, _ := strings.Cut(l.Target, "#")
			if !s.pages[p] {
				errs = append(errs, fmt.Errorf("the section %q links %s, which is not a page; fix: correct it in internal/tools/docsite/nav.go", sec.Title, l.Target))
				continue
			}
			ns.Items = append(ns.Items, navItem{Label: l.Label, Target: l.Target, Page: p})
		}
		out = append(out, ns)
	}
	for _, p := range pages {
		if !in[p] && strings.HasPrefix(p, "docs/") {
			errs = append(errs, fmt.Errorf("%s is in no section of the site's navigation; fix: add it to internal/tools/docsite/nav.go", p))
		}
	}
	return out, errors.Join(errs...)
}

// releaseNotes matches a release's notes, by its version.
var releaseNotes = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)\.md$`)

// dirPages returns the pages directly in dir: its README.md first, then
// release notes newest first, then the rest by name.
func dirPages(dir string, pages []string) []string {
	var out []string
	for _, p := range pages {
		if path.Dir(p) == dir {
			out = append(out, p)
		}
	}
	rank := func(p string) int {
		switch {
		case path.Base(p) == "README.md":
			return 0
		case releaseNotes.MatchString(path.Base(p)):
			return 1
		}
		return 2
	}
	slices.SortFunc(out, func(a, b string) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		if rank(a) == 1 {
			va, vb := version(path.Base(a)), version(path.Base(b))
			for i := range va {
				if c := cmp.Compare(vb[i], va[i]); c != 0 {
					return c
				}
			}
		}
		return cmp.Compare(a, b)
	})
	return out
}

func version(name string) [3]int {
	var v [3]int
	m := releaseNotes.FindStringSubmatch(name)
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v
}

// renderAll renders every page, a few at a time.
func renderAll(ctx context.Context, render renderFunc, pages []string, sources map[string][]byte) (map[string][]byte, error) {
	out := make(map[string][]byte, len(pages))
	var (
		mu   sync.Mutex
		errs []error
		wg   sync.WaitGroup
	)
	sem := make(chan struct{}, runtime.NumCPU())
	for _, p := range pages {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			b, err := render(ctx, sources[p])
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", p, err))
				return
			}
			out[p] = b
		})
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

var (
	h1Pattern  = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)
	tagPattern = regexp.MustCompile(`<[^>]*>`)
)

// pageTitle is the text of a page's first heading, or its file name.
func pageTitle(body []byte, page string) string {
	if m := h1Pattern.FindSubmatch(body); m != nil {
		t := html.UnescapeString(tagPattern.ReplaceAllString(string(m[1]), ""))
		if t = strings.Join(strings.Fields(t), " "); t != "" {
			return t
		}
	}
	return strings.TrimSuffix(path.Base(page), ".md")
}

// outPath is where a page is on the site: its path with .html for .md,
// and a README as its directory's index.html.
func outPath(page string) string {
	p := strings.TrimSuffix(page, ".md")
	if path.Base(p) != "README" {
		return p + ".html"
	}
	if d := path.Dir(p); d != "." {
		return d + "/index.html"
	}
	return "index.html"
}

// relURL is the relative URL from the site's file from to its file to.
func relURL(from, to string) string {
	r, err := filepath.Rel(filepath.FromSlash(path.Dir(from)), filepath.FromSlash(to))
	if err != nil {
		// Panic: both are relative paths within the site, and Rel fails
		// only when one is absolute; the tests hold the callers to that.
		panic(err)
	}
	return filepath.ToSlash(r)
}

// attrPattern is a link's or an image's URL in the HTML pandoc writes,
// and in raw HTML a page carries, which is written with double quotes in
// this repository.
var attrPattern = regexp.MustCompile(`\b(href|src)="([^"]*)"`)

// rewrite rewrites every URL of the page's body, and fails naming every
// one that does not resolve.
func (s *site) rewrite(page string, body []byte) ([]byte, error) {
	var errs []error
	out := attrPattern.ReplaceAllFunc(body, func(m []byte) []byte {
		sub := attrPattern.FindSubmatch(m)
		attr, u := string(sub[1]), html.UnescapeString(string(sub[2]))
		r, err := s.rewriteURL(page, attr, u)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %w", page, u, err))
			return m
		}
		return []byte(attr + `="` + html.EscapeString(r) + `"`)
	})
	return out, errors.Join(errs...)
}

// schemePattern is a URL with a scheme, which goes out of the site as it is.
var schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// rewriteURL rewrites one URL of page (a repository path) for the site:
// to another page's .html, to an image copied into the site, or to the
// repository's file on GitHub.
func (s *site) rewriteURL(page, attr, u string) (string, error) {
	if u == "" || strings.HasPrefix(u, "#") || strings.HasPrefix(u, "//") || schemePattern.MatchString(u) {
		return u, nil
	}
	p, frag, hasFrag := strings.Cut(u, "#")
	if hasFrag {
		frag = "#" + frag
	}
	if strings.ContainsAny(p, "?\\") || strings.HasPrefix(p, "/") {
		return "", errors.New("not a relative path within the repository")
	}
	target := path.Join(path.Dir(page), p)
	if target == ".." || strings.HasPrefix(target, "../") {
		return "", errors.New("leaves the repository")
	}
	info, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(target)))
	if err != nil {
		return "", errors.New("does not resolve")
	}
	if info.IsDir() {
		if readme := path.Join(target, "README.md"); s.pages[readme] {
			target = readme
		} else {
			return s.repoURL + "/tree/" + s.commit + "/" + target + frag, nil
		}
	}
	switch {
	case s.pages[target]:
		return relURL(outPath(page), outPath(target)) + frag, nil
	case attr == "src":
		s.assets[target] = true
		return relURL(outPath(page), target), nil
	}
	return s.repoURL + "/blob/" + s.commit + "/" + target + frag, nil
}

// release is the latest release CHANGELOG.md names.
type release struct {
	Tag, Date string
	Notes     string // its notes' page, if there is one
}

var changelogEntry = regexp.MustCompile(`(?m)^## (v[0-9]+\.[0-9]+\.[0-9]+) \(([0-9]{4}-[0-9]{2}-[0-9]{2})\)`)

// latestRelease reads the newest entry of CHANGELOG.md, which is written
// when a release is cut and comes first (scripts/changelog_test.go).
func latestRelease(changelog []byte) release {
	m := changelogEntry.FindSubmatch(changelog)
	if m == nil {
		return release{}
	}
	return release{Tag: string(m[1]), Date: string(m[2]), Notes: "docs/releases/" + string(m[1]) + ".md"}
}

var (
	idPattern     = regexp.MustCompile(`\bid="([^"]*)"`)
	anchorPattern = regexp.MustCompile(`\bhref="([^"]*)"`)
)

// checkLinks fails naming every relative link of the site that does not
// reach a file of it, or an anchor that is not an id on its page.
func checkLinks(files map[string][]byte) error {
	ids := map[string]map[string]bool{}
	for name, b := range files {
		if !strings.HasSuffix(name, ".html") {
			continue
		}
		set := map[string]bool{}
		for _, m := range idPattern.FindAllSubmatch(b, -1) {
			set[html.UnescapeString(string(m[1]))] = true
		}
		ids[name] = set
	}
	var errs []error
	names := make([]string, 0, len(ids))
	for name := range ids {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for _, m := range anchorPattern.FindAllSubmatch(files[name], -1) {
			u := html.UnescapeString(string(m[1]))
			if u == "" || strings.HasPrefix(u, "//") || schemePattern.MatchString(u) {
				continue
			}
			p, frag, _ := strings.Cut(u, "#")
			target := name
			if p != "" {
				target = path.Join(path.Dir(name), p)
			}
			if _, ok := files[target]; !ok {
				errs = append(errs, fmt.Errorf("%s: %s: no such file on the site", name, u))
				continue
			}
			if frag != "" && ids[target] != nil && !ids[target][frag] {
				errs = append(errs, fmt.Errorf("%s: %s: no id #%s on %s", name, u, frag, target))
			}
		}
	}
	return errors.Join(errs...)
}

// write writes the site's files under out.
func write(out string, files map[string][]byte) error {
	for name, b := range files {
		p := filepath.Join(out, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // a site anyone may read
			return err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil { //nolint:gosec // a site anyone may read
			return err
		}
	}
	return nil
}
