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
	"net/url"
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
	// repo is the repository's root. Every read goes through it, so a
	// symbolic link out of the repository is refused, not followed.
	repo            *os.Root
	repoURL, commit string
	pages           map[string]bool // the Markdown that becomes pages, by repository path
	assets          map[string]bool // files a page shows, copied into the site
}

// build renders the site into memory, checks every link on it, and only
// then writes it to o.out.
func build(ctx context.Context, o options) error {
	if err := checkOut(o.out); err != nil {
		return err
	}
	repo, err := os.OpenRoot(o.root)
	if err != nil {
		return err
	}
	defer func() { _ = repo.Close() }()
	s := &site{repo: repo, repoURL: strings.TrimSuffix(o.repoURL, "/"), commit: o.commit, pages: map[string]bool{}, assets: map[string]bool{}}
	for _, a := range siteIcons {
		s.assets[a] = true
	}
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
		b, err := repo.ReadFile(p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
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
		body, err := dropOffsite(bodies[p])
		if err == nil {
			body, err = s.rewrite(p, body)
		}
		if err != nil {
			errs = append(errs, err)
		}
		bodies[p] = body
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	rel := latestRelease(sources["CHANGELOG.md"])
	files := make(map[string][]byte, len(pages)+len(s.assets))
	for _, p := range pages {
		b, err := s.page(p, titles, bodies[p], nav, rel)
		if err != nil {
			return err
		}
		files[outPath(p)] = b
	}
	for a := range s.assets {
		b, err := repo.ReadFile(a)
		if err != nil {
			return fmt.Errorf("%s: %w", a, err)
		}
		files[a] = b
	}
	if err := errors.Join(checkLinks(files), checkOffsite(files)); err != nil {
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
		if _, err := s.repo.Lstat(p); err == nil {
			pages = append(pages, p)
		}
	}
	if len(pages) == 0 || pages[0] != "README.md" {
		return nil, fmt.Errorf("%s has no README.md; fix: name the repository's root with --root", s.repo.Name())
	}
	err := fs.WalkDir(s.repo.FS(), "docs", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == "docs" {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		pages = append(pages, p)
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

// rewrite rewrites every href, src and srcset of the page's tags
// (eachAttr, so never text in code), and fails naming every one that
// does not resolve.
func (s *site) rewrite(page string, body []byte) ([]byte, error) {
	var errs []error
	out, err := eachAttr(body, func(name, u string) (string, bool, error) {
		var r string
		var err error
		switch name {
		case "href", "src":
			r, err = s.rewriteURL(page, name, u)
		case "srcset":
			r, err = s.rewriteSrcset(page, u)
		default:
			return "", false, nil
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %w", page, u, err))
			return "", false, nil
		}
		return r, true, nil
	})
	return out, errors.Join(append(errs, err)...)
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
	info, err := s.repo.Stat(target)
	if err != nil {
		return "", fmt.Errorf("does not resolve: %w", err)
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

// srcsetURLs splits a srcset's value into its candidates' URLs and
// descriptors ("1x", "128w" or none). A candidate's URL here is a path,
// which holds no comma or space, so the value splits on commas.
func srcsetURLs(v string) (urls, descs []string) {
	for c := range strings.SplitSeq(v, ",") {
		f := strings.Fields(c)
		if len(f) == 0 {
			continue
		}
		urls = append(urls, f[0])
		descs = append(descs, strings.Join(f[1:], " "))
	}
	return urls, descs
}

// rewriteSrcset rewrites each URL of a srcset as rewriteURL does an
// image's src, copying each file into the site.
func (s *site) rewriteSrcset(page, v string) (string, error) {
	urls, descs := srcsetURLs(v)
	if len(urls) == 0 {
		return "", errors.New("an empty srcset")
	}
	out := make([]string, len(urls))
	for i, u := range urls {
		r, err := s.rewriteURL(page, "src", u)
		if err != nil {
			return "", fmt.Errorf("%s: %w", u, err)
		}
		out[i] = strings.TrimSpace(r + " " + descs[i])
	}
	return strings.Join(out, ", "), nil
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

// pageLinks is what checkLinks reads of one page's tags: its ids, and
// the URLs of its links and images, a srcset's each.
func pageLinks(b []byte) (ids map[string]bool, urls []string, err error) {
	ids = map[string]bool{}
	_, err = eachAttr(b, func(name, v string) (string, bool, error) {
		switch name {
		case "id":
			ids[v] = true
		case "href", "src":
			urls = append(urls, v)
		case "srcset":
			u, _ := srcsetURLs(v)
			urls = append(urls, u...)
		}
		return "", false, nil
	})
	return ids, urls, err
}

// checkLinks fails naming every relative link or image of the site that
// does not reach a file of it, or an anchor that is not an id on its
// page. An anchor is compared percent-decoded, as a browser does.
func checkLinks(files map[string][]byte) error {
	ids := map[string]map[string]bool{}
	urls := map[string][]string{}
	var errs []error
	for name, b := range files {
		if !strings.HasSuffix(name, ".html") {
			continue
		}
		var err error
		if ids[name], urls[name], err = pageLinks(b); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	names := make([]string, 0, len(ids))
	for name := range ids {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for _, u := range urls[name] {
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
			if d, err := url.PathUnescape(frag); err == nil {
				frag = d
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
