package main

import (
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"a", "b"}, {"--commit", "x y", "out"}, {"--nope", "out"}} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), args, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage:") {
			t.Errorf("run(%q) = %d, %q; want 2 and the usage", args, code, stderr.String())
		}
	}
	var stdout, stderr bytes.Buffer
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run(t.Context(), []string{out}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "not empty") {
		t.Errorf("run into a directory that holds a file = %d, %q; want 1, refused", code, stderr.String())
	}
}

func TestOutPath(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"README.md":               "index.html",
		"SECURITY.md":             "SECURITY.html",
		"docs/README.md":          "docs/index.html",
		"docs/cli.md":             "docs/cli.html",
		"docs/design/README.md":   "docs/design/index.html",
		"docs/releases/v0.1.0.md": "docs/releases/v0.1.0.html",
	} {
		if got := outPath(in); got != want {
			t.Errorf("outPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRelURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ from, to, want string }{
		{"index.html", "docs/cli.html", "docs/cli.html"},
		{"docs/cli.html", "docs/agents.html", "agents.html"},
		{"docs/cli.html", "index.html", "../index.html"},
		{"docs/design/aries.html", "docs/cli.html", "../cli.html"},
		{"docs/cli.html", "docs/cli.html", "cli.html"},
		{"docs/cli.html", "assets/icon/a.png", "../assets/icon/a.png"},
	} {
		if got := relURL(tc.from, tc.to); got != tc.want {
			t.Errorf("relURL(%q, %q) = %q, want %q", tc.from, tc.to, got, tc.want)
		}
	}
}

// testTree writes files under a new directory and returns it, with the
// site's icons (siteIcons), which every build needs, unless files
// names them.
func testTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	all := map[string]string{}
	for _, a := range siteIcons {
		all[a] = "icon"
	}
	maps.Copy(all, files)
	for name, body := range all {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil { //nolint:gosec // a test's own file
			t.Fatal(err)
		}
	}
	return root
}

func TestRewriteURL(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md":                   "",
		"CONTRIBUTING.md":             "",
		"go.mod":                      "",
		"assets/icon/a.png":           "",
		"docs/cli.md":                 "",
		"docs/design/aries.md":        "",
		"docs/releases/README.md":     "",
		"docs/releases/v0.1.0.md":     "",
		"deploy/observability/x.yaml": "",
	})
	repo, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	s := &site{
		repo:    repo,
		repoURL: "https://github.com/example/repo",
		commit:  "abc123",
		pages:   map[string]bool{"README.md": true, "docs/cli.md": true, "docs/design/aries.md": true, "docs/releases/README.md": true, "docs/releases/v0.1.0.md": true},
		assets:  map[string]bool{},
	}
	for _, tc := range []struct {
		page, attr, in, want string
	}{
		{"docs/cli.md", "href", "https://example.com/x", "https://example.com/x"},
		{"docs/cli.md", "href", "mailto:alice@example.com", "mailto:alice@example.com"},
		{"docs/cli.md", "href", "#commands", "#commands"},
		{"docs/cli.md", "href", "design/aries.md#14-decisions", "design/aries.html#14-decisions"},
		{"docs/design/aries.md", "href", "../cli.md", "../cli.html"},
		{"docs/design/aries.md", "href", "../../README.md", "../../index.html"},
		{"README.md", "href", "docs/cli.md#exit-codes", "docs/cli.html#exit-codes"},
		{"README.md", "href", "CONTRIBUTING.md#writing-a-test", "https://github.com/example/repo/blob/abc123/CONTRIBUTING.md#writing-a-test"},
		{"docs/cli.md", "href", "../go.mod", "https://github.com/example/repo/blob/abc123/go.mod"},
		{"docs/cli.md", "href", "../deploy/observability", "https://github.com/example/repo/tree/abc123/deploy/observability"},
		{"docs/cli.md", "href", "releases", "releases/index.html"},
		{"README.md", "src", "assets/icon/a.png", "assets/icon/a.png"},
	} {
		got, err := s.rewriteURL(tc.page, tc.attr, tc.in)
		if err != nil {
			t.Errorf("rewriteURL(%q, %q, %q): %v", tc.page, tc.attr, tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("rewriteURL(%q, %q, %q) = %q, want %q", tc.page, tc.attr, tc.in, got, tc.want)
		}
	}
	if !s.assets["assets/icon/a.png"] {
		t.Errorf("an image's src was not recorded as an asset: %v", s.assets)
	}
	for _, bad := range []string{"missing.md", "../../../etc/passwd", "../nowhere/x.go"} {
		if _, err := s.rewriteURL("docs/cli.md", "href", bad); err == nil {
			t.Errorf("rewriteURL(%q) did not fail", bad)
		}
	}
}

func TestRewriteSrcset(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"assets/icon/a.png": "",
		"assets/icon/b.png": "",
		"docs/cli.md":       "",
	})
	repo, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	s := &site{repo: repo, repoURL: "https://github.com/example/repo", commit: "abc123", pages: map[string]bool{"docs/cli.md": true}, assets: map[string]bool{}}
	for _, tc := range []struct{ page, in, want string }{
		{"docs/cli.md", "../assets/icon/a.png", "../assets/icon/a.png"},
		{"README.md", "assets/icon/a.png", "assets/icon/a.png"},
		{"README.md", " assets/icon/a.png 1x,\n assets/icon/b.png 2x ", "assets/icon/a.png 1x, assets/icon/b.png 2x"},
		{"docs/cli.md", "../assets/icon/b.png 128w, https://example.com/c.png 256w", "../assets/icon/b.png 128w, https://example.com/c.png 256w"},
	} {
		got, err := s.rewriteSrcset(tc.page, tc.in)
		if err != nil {
			t.Errorf("rewriteSrcset(%q, %q): %v", tc.page, tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("rewriteSrcset(%q, %q) = %q, want %q", tc.page, tc.in, got, tc.want)
		}
	}
	for _, a := range []string{"assets/icon/a.png", "assets/icon/b.png"} {
		if !s.assets[a] {
			t.Errorf("srcset's %s was not recorded as an asset: %v", a, s.assets)
		}
	}
	for _, bad := range []string{"assets/icon/missing.png", "assets/icon/a.png, ../../etc/passwd 2x", ""} {
		if _, err := s.rewriteSrcset("README.md", bad); err == nil {
			t.Errorf("rewriteSrcset(%q) did not fail", bad)
		}
	}
}

// identity is a renderer for tests: the pages of a test tree are
// written as HTML already.
func identity(_ context.Context, md []byte) ([]byte, error) { return md, nil }

func TestBuild(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md":                `<h1 id="aries">Aries</h1><p><picture><source media="(prefers-color-scheme: dark)" srcset="assets/icon/d.png"><img src="assets/icon/a.png"></picture> <a href="docs/README.md">docs</a> <a href="LICENSE">license</a></p>`,
		"LICENSE":                  "",
		"SECURITY.md":              `<h1 id="security">Security</h1>`,
		"CHANGELOG.md":             "<h1 id=\"changelog\">Changelog</h1>\n## v0.2.0 (2026-02-01)\n## v0.1.0 (2026-01-01)\n",
		"assets/icon/a.png":        "png",
		"assets/icon/d.png":        "png",
		"docs/README.md":           `<h1 id="docs">Documentation</h1><p><a href="cli.md#commands">commands</a></p>`,
		"docs/cli.md":              `<h1 id="using">Using <code>aries</code></h1><h2 id="commands">Commands</h2><h2 id="exit-codes">Exit codes</h2>`,
		"docs/releases/v0.1.0.md":  `<h1 id="v010">v0.1.0</h1>`,
		"docs/releases/v0.2.0.md":  `<h1 id="v020">v0.2.0</h1>`,
		"docs/releases/v0.10.0.md": `<h1 id="v0100">v0.10.0</h1>`,
		"docs/design/README.md":    `<h1 id="design">Design</h1>`,
		"docs/design/b.md":         `<h1 id="b">B</h1><p><a href="../cli.md#exit-codes">x</a></p>`,
	})
	out := filepath.Join(t.TempDir(), "site")
	nav := []section{
		{Title: "Using Aries", Pages: []string{"docs/cli.md"}},
		{Title: "Status", Pages: []string{"CHANGELOG.md", "SECURITY.md"}, Dirs: []string{"docs/releases"}},
		{Title: "Design", Dirs: []string{"docs/design"}, Collapsed: true},
	}
	var log bytes.Buffer
	err := build(t.Context(), options{root: root, out: out, repoURL: "https://github.com/example/repo", commit: "abc123", render: identity, nav: nav, log: &log})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"index.html", "SECURITY.html", "docs/index.html", "docs/cli.html", "docs/releases/v0.10.0.html", "docs/design/b.html", "assets/icon/a.png", "assets/icon/d.png",
		"assets/icon/aries-dark.svg", "assets/icon/favicon.svg", "assets/icon/favicon.ico", "assets/icon/apple-touch-icon.png"} {
		if _, err := os.Stat(filepath.Join(out, filepath.FromSlash(f))); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	b, err := os.ReadFile(filepath.Join(out, "docs", "design", "b.html")) //nolint:gosec // the site the test built
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	for _, want := range []string{
		`<title>B · Aries</title>`,
		`href="../cli.html#exit-codes"`,
		`href="../../index.html"`,
		// The banner names the latest release from CHANGELOG.md, and its notes.
		`v0.2.0`, `href="../releases/v0.2.0.html"`,
		`https://github.com/example/repo/blob/abc123/docs/design/b.md`,
		// Release notes are listed newest first, by version.
		`v0.10.0</a>`,
		// The favicons, and the white mark in the header, which is dark in
		// both schemes.
		`<link rel="icon" href="../../assets/icon/favicon.svg" type="image/svg+xml">`,
		`<link rel="icon" href="../../assets/icon/favicon.ico" sizes="any">`,
		`<link rel="apple-touch-icon" href="../../assets/icon/apple-touch-icon.png">`,
		`<img src="../../assets/icon/aries-dark.svg" alt="" width="36" height="36">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("docs/design/b.html lacks %q", want)
		}
	}
	navHTML := page[strings.Index(page, "<nav"):strings.Index(page, "</nav>")]
	if i, j := strings.Index(navHTML, ">v0.10.0<"), strings.Index(navHTML, ">v0.2.0<"); i < 0 || j < 0 || i > j {
		t.Errorf("release notes not newest first in the nav")
	}
	idx, err := os.ReadFile(filepath.Join(out, "index.html")) //nolint:gosec // the site the test built
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(idx), `href="https://github.com/example/repo/blob/abc123/LICENSE"`) {
		t.Errorf("index.html: LICENSE not linked to the repository")
	}
}

func TestBuildRefusesBrokenAnchor(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md":   `<h1 id="aries">Aries</h1><p><a href="docs/cli.md#nowhere">x</a></p>`,
		"docs/cli.md": `<h1 id="cli">CLI</h1>`,
	})
	err := build(t.Context(), options{root: root, out: filepath.Join(t.TempDir(), "site"), repoURL: "https://github.com/example/repo", commit: "main", render: identity,
		nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "#nowhere") {
		t.Fatalf("build = %v, want a broken anchor named", err)
	}
}

func TestBuildRefusesBrokenSrcset(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md":   `<h1 id="aries">Aries</h1><picture><source srcset="assets/icon/gone.png"><img src="docs/a.png"></picture>`,
		"docs/a.png":  "png",
		"docs/cli.md": `<h1 id="cli">CLI</h1>`,
	})
	err := build(t.Context(), options{root: root, out: filepath.Join(t.TempDir(), "site"), repoURL: "https://github.com/example/repo", commit: "main", render: identity,
		nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "assets/icon/gone.png") {
		t.Fatalf("build = %v, want the srcset's missing file named", err)
	}
}

func TestBuildRefusesMissingSiteIcon(t *testing.T) {
	t.Parallel()
	for _, icon := range siteIcons {
		root := testTree(t, map[string]string{
			"README.md":   `<h1 id="aries">Aries</h1>`,
			"docs/cli.md": `<h1 id="cli">CLI</h1>`,
		})
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(icon))); err != nil {
			t.Fatal(err)
		}
		err := build(t.Context(), options{root: root, out: filepath.Join(t.TempDir(), "site"), repoURL: "https://github.com/example/repo", commit: "main", render: identity,
			nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), icon) {
			t.Errorf("build without %s = %v, want it named", icon, err)
		}
	}
}

func TestCheckLinksReadsSrcset(t *testing.T) {
	t.Parallel()
	err := checkLinks(map[string][]byte{
		"index.html":      []byte(`<picture><source srcset="assets/a.png 1x, assets/b.png 2x"><img src="assets/a.png"></picture>`),
		"assets/a.png":    nil,
		"docs/index.html": []byte(`<img srcset="../assets/a.png">`),
	})
	if err == nil || !strings.Contains(err.Error(), "assets/b.png") || strings.Contains(err.Error(), "docs/index.html") {
		t.Fatalf("checkLinks = %v, want only index.html's assets/b.png named", err)
	}
}

func TestBuildRefusesPageOutsideNav(t *testing.T) {
	t.Parallel()
	root := testTree(t, map[string]string{
		"README.md":      `<h1 id="aries">Aries</h1>`,
		"docs/cli.md":    `<h1 id="cli">CLI</h1>`,
		"docs/orphan.md": `<h1 id="orphan">Orphan</h1>`,
	})
	err := build(t.Context(), options{root: root, out: filepath.Join(t.TempDir(), "site"), repoURL: "https://github.com/example/repo", commit: "main", render: identity,
		nav: []section{{Title: "Using", Pages: []string{"docs/cli.md"}}}, log: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "docs/orphan.md") {
		t.Fatalf("build = %v, want the page outside the navigation named", err)
	}
}

// TestRepositoryDocs builds this repository's own site with pandoc, as
// the docs workflow does: every page of docs/ renders, and every link
// and anchor on the site resolves. It skips without pandoc, which the
// workflow installs and CI's test job does not.
func TestRepositoryDocs(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("pandoc"); err != nil {
		t.Skip("pandoc not on PATH; the docs workflow runs this build")
	}
	var log bytes.Buffer
	err := build(t.Context(), options{root: filepath.Join("..", "..", ".."), out: filepath.Join(t.TempDir(), "site"), repoURL: defaultRepoURL, commit: "main",
		render: pandoc("pandoc"), nav: defaultNav, log: &log})
	if err != nil {
		t.Fatal(err)
	}
}
